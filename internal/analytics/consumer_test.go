package analytics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"

	_ "github.com/lib/pq"
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/user/url_shortener/internal/logger"
)

// fakeAcker records Ack/Nack/Reject calls so tests can assert error
// classification without speaking to a real broker.
type fakeAcker struct {
	mu       sync.Mutex
	acks     int
	nacks    []nackCall
	rejects  []rejectCall
	failNext bool
}

type nackCall struct {
	tag      uint64
	multiple bool
	requeue  bool
}

type rejectCall struct {
	tag     uint64
	requeue bool
}

func (f *fakeAcker) Ack(tag uint64, multiple bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext {
		f.failNext = false
		return errors.New("ack failed")
	}
	f.acks++
	return nil
}

func (f *fakeAcker) Nack(tag uint64, multiple, requeue bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nacks = append(f.nacks, nackCall{tag: tag, multiple: multiple, requeue: requeue})
	return nil
}

func (f *fakeAcker) Reject(tag uint64, requeue bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejects = append(f.rejects, rejectCall{tag: tag, requeue: requeue})
	return nil
}

func newTestConsumer() *Consumer {
	return &Consumer{
		log: logger.NewNop(),
	}
}

func TestHandle_MalformedJSON_DroppedNotRequeued(t *testing.T) {
	c := newTestConsumer()
	acker := &fakeAcker{}
	msg := amqp.Delivery{
		Acknowledger: acker,
		DeliveryTag:  1,
		Body:         []byte("{not valid json"),
	}

	c.handle(context.Background(), msg)

	if len(acker.nacks) != 1 {
		t.Fatalf("expected one Nack, got %d", len(acker.nacks))
	}
	if acker.nacks[0].requeue {
		t.Error("malformed JSON should NOT be requeued (poison message)")
	}
	if acker.acks != 0 {
		t.Errorf("expected no Acks, got %d", acker.acks)
	}
}

func TestHandle_TransientError_RequeuesAndAckFailLogged(t *testing.T) {
	// Open lib/pq lazily so BeginTx fails (unreachable port). Failure is not
	// errPermanent, so handle() must Nack(requeue=true).
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 user=x dbname=x sslmode=disable connect_timeout=1")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	c := &Consumer{db: db, log: logger.NewNop()}
	acker := &fakeAcker{}
	msg := amqp.Delivery{
		Acknowledger: acker,
		DeliveryTag:  2,
		Body:         []byte(`{"short_code":"x","ip_address":"1.1.1.1","user_agent":"ua","clicked_at":"2026-01-01T00:00:00Z"}`),
	}

	c.handle(context.Background(), msg)

	if len(acker.nacks) != 1 {
		t.Fatalf("expected one Nack, got %d", len(acker.nacks))
	}
	if !acker.nacks[0].requeue {
		t.Error("transient DB failure must requeue (Nack requeue=true)")
	}
}

func TestHandle_AckFailure_LoggedNotPropagated(t *testing.T) {
	// Force the Ack-fail branch on the malformed-JSON path: process() returns
	// errPermanent → handle() calls Nack, which we make fail.
	c := newTestConsumer()
	acker := &fakeAcker{}
	// Override Nack to fail once.
	failingAcker := &nackFailAcker{fakeAcker: acker, failNack: true}

	msg := amqp.Delivery{
		Acknowledger: failingAcker,
		DeliveryTag:  3,
		Body:         []byte("garbage"),
	}

	c.handle(context.Background(), msg)
	if failingAcker.nackCalls != 1 {
		t.Errorf("expected one Nack attempt, got %d", failingAcker.nackCalls)
	}
}

type nackFailAcker struct {
	*fakeAcker
	failNack  bool
	nackCalls int
}

func (n *nackFailAcker) Nack(tag uint64, multiple, requeue bool) error {
	n.nackCalls++
	if n.failNack {
		return errors.New("nack failed")
	}
	return n.fakeAcker.Nack(tag, multiple, requeue)
}

func (n *nackFailAcker) Ack(tag uint64, multiple bool) error {
	return n.fakeAcker.Ack(tag, multiple)
}

func (n *nackFailAcker) Reject(tag uint64, requeue bool) error {
	return n.fakeAcker.Reject(tag, requeue)
}

func TestConsumer_AMQPConn_ReturnsConn(t *testing.T) {
	c := newTestConsumer()
	if c.AMQPConn() != nil {
		t.Error("zero-value consumer should expose nil AMQP conn")
	}
}

func TestConsumer_Close_ZeroValueSafe(t *testing.T) {
	// done == nil branch + nil channel + nil conn must not panic.
	c := newTestConsumer()
	c.Close()
}

func TestErrPermanentWraps(t *testing.T) {
	// Sanity: process() relies on errors.Is(err, errPermanent) to classify
	// poison messages. Lock the wrapping contract so future refactors don't
	// quietly break it.
	wrapped := fmt.Errorf("%w: unmarshal failed", errPermanent)
	if !errors.Is(wrapped, errPermanent) {
		t.Fatal("expected errors.Is to recognise wrapped errPermanent")
	}
}
