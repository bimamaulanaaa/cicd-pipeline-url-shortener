package health

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

func TestNopChecker_AllOk(t *testing.T) {
	c := NewNop()
	statuses := c.Check(context.Background())

	for _, k := range []string{"db", "redis", "rabbitmq"} {
		if statuses[k] != "ok" {
			t.Errorf("nop %s: want ok, got %q", k, statuses[k])
		}
	}
	if !c.Ready(context.Background()) {
		t.Error("nop checker must report Ready=true")
	}
}

func TestNewNop_ReturnsDependency(t *testing.T) {
	var _ Dependency = NewNop()
}

func TestNew_NilHandles_ReportsNotConnected(t *testing.T) {
	c := New(nil, nil, nil)
	statuses := c.Check(context.Background())

	for _, k := range []string{"db", "redis", "rabbitmq"} {
		if statuses[k] != "not connected" {
			t.Errorf("%s with nil handle: want 'not connected', got %q", k, statuses[k])
		}
	}
	if c.Ready(context.Background()) {
		t.Error("checker with nil handles must not be Ready")
	}
}

func TestChecker_Ready_FalseWhenAnyComponentDown(t *testing.T) {
	c := New(nil, nil, nil)
	if c.Ready(context.Background()) {
		t.Fatal("Ready must be false when components report not connected")
	}
}

// TestChecker_Check_PingFailures exercises the err-but-not-nil branches in
// Check() for db and redis without spinning up containers. lib/pq opens lazily,
// go-redis dials on Ping — both will fail against a bogus port.
func TestChecker_Check_PingFailures(t *testing.T) {
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 dbname=x sslmode=disable connect_timeout=1")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rdb := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 200 * time.Millisecond,
	})
	t.Cleanup(func() { _ = rdb.Close() })

	c := New(db, rdb, nil) // amqpConn nil → "not connected"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	statuses := c.Check(ctx)

	if statuses["db"] == "ok" || statuses["db"] == "not connected" {
		t.Errorf("db status should be a ping error, got %q", statuses["db"])
	}
	if statuses["redis"] == "ok" || statuses["redis"] == "not connected" {
		t.Errorf("redis status should be a ping error, got %q", statuses["redis"])
	}
	if statuses["rabbitmq"] != "not connected" {
		t.Errorf("rabbitmq nil handle should be 'not connected', got %q", statuses["rabbitmq"])
	}

	if c.Ready(ctx) {
		t.Error("Ready must be false when components are unreachable")
	}
}
