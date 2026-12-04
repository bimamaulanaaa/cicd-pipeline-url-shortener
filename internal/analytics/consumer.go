package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/tracing"
)

const processTimeout = 10 * time.Second

// errPermanent flags a message that must not be requeued (poison message).
var errPermanent = errors.New("permanent processing failure")

type Consumer struct {
	conn    *amqp.Connection
	channel *amqp.Channel
	db      *sql.DB
	log     *logger.Logger
	done    chan struct{} // closed when runLoop exits; signals Close() it is safe to tear down AMQP
}

func NewConsumer(amqpURL string, db *sql.DB, log *logger.Logger) (*Consumer, error) {
	conn, err := amqp.Dial(amqpURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to RabbitMQ: %w", err)
	}

	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to open RabbitMQ channel: %w", err)
	}

	if err := declareQueue(ch); err != nil {
		ch.Close()
		conn.Close()
		return nil, err
	}

	if err := ch.Qos(10, 0, false); err != nil {
		ch.Close()
		conn.Close()
		return nil, fmt.Errorf("failed to set QoS: %w", err)
	}

	return &Consumer{conn: conn, channel: ch, db: db, log: log, done: make(chan struct{})}, nil
}

// Start begins consuming analytics events in the background. The goroutine
// exits when ctx is cancelled or the AMQP delivery channel closes.
func (c *Consumer) Start(ctx context.Context) error {
	msgs, err := c.channel.Consume(
		queueName,
		"",
		false, // manual ack
		false,
		false,
		false,
		nil,
	)
	if err != nil {
		return fmt.Errorf("failed to register consumer: %w", err)
	}

	go c.runLoop(ctx, msgs)
	c.log.Info("analytics: consumer started, listening on queue %q", queueName)
	return nil
}

func (c *Consumer) runLoop(ctx context.Context, msgs <-chan amqp.Delivery) {
	defer close(c.done) // signal Close() that the goroutine has exited
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-msgs:
			if !ok {
				c.log.Info("analytics: message channel closed")
				return
			}
			c.handle(ctx, msg)
		}
	}
}

func (c *Consumer) handle(ctx context.Context, msg amqp.Delivery) {
	err := c.process(ctx, msg)
	switch {
	case err == nil:
		if ackErr := msg.Ack(false); ackErr != nil {
			c.log.Error("analytics: ack failed: %v", ackErr)
		}
	case errors.Is(err, errPermanent):
		// Poison message — drop, do not requeue.
		c.log.Error("analytics: dropping bad message: %v", err)
		if nackErr := msg.Nack(false, false); nackErr != nil {
			c.log.Error("analytics: nack failed: %v", nackErr)
		}
	default:
		// Transient — requeue for retry.
		c.log.Error("analytics: transient error, requeueing: %v", err)
		if nackErr := msg.Nack(false, true); nackErr != nil {
			c.log.Error("analytics: nack failed: %v", nackErr)
		}
	}
}

func (c *Consumer) process(parent context.Context, msg amqp.Delivery) (err error) {
	ctx, cancel := context.WithTimeout(parent, processTimeout)
	defer cancel()

	// Start a new root span — AMQP transport does not carry trace context, so
	// the consumer side is its own trace, not a continuation of the producer's.
	ctx, span := tracer.Start(ctx, "analytics.Consumer.process "+queueName,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(messagingAttrs("process")...),
		trace.WithAttributes(attribute.Int("messaging.message.body.size", len(msg.Body))),
	)
	defer func() { tracing.EndSpan(span, err) }()

	var event model.AnalyticsEvent
	if err = json.Unmarshal(msg.Body, &event); err != nil {
		return fmt.Errorf("%w: unmarshal: %v", errPermanent, err)
	}
	span.SetAttributes(attribute.String("short_code", event.ShortCode))

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO url_analytics (short_code, ip_address, user_agent, clicked_at)
		 VALUES ($1, $2, $3, $4)`,
		event.ShortCode, event.IPAddress, event.UserAgent, event.ClickedAt,
	)
	if err != nil {
		return fmt.Errorf("insert analytics: %w", err)
	}

	_, err = tx.ExecContext(ctx,
		`UPDATE urls SET click_count = click_count + 1 WHERE short_code = $1`,
		event.ShortCode,
	)
	if err != nil {
		return fmt.Errorf("increment click count: %w", err)
	}

	err = tx.Commit()
	return err
}

// AMQPConn returns the underlying AMQP connection. Used by the health checker
// to test broker reachability via Connection.IsClosed().
func (c *Consumer) AMQPConn() *amqp.Connection {
	return c.conn
}

// Close waits for the runLoop goroutine to finish (up to 5 seconds) before
// tearing down the AMQP channel and connection. This prevents a race where
// runLoop tries to ack/nack a message on an already-closed channel.
//
// The caller is expected to have cancelled the context passed to Start() before
// calling Close(), so the goroutine exits promptly.
func (c *Consumer) Close() {
	if c.done != nil {
		select {
		case <-c.done:
			// goroutine exited cleanly
		case <-time.After(5 * time.Second):
			// safety valve: proceed anyway after timeout
		}
	}
	if c.channel != nil {
		c.channel.Close()
	}
	if c.conn != nil {
		c.conn.Close()
	}
}
