//go:build integration

package analytics

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/modules/rabbitmq"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/user/url_shortener/internal/database"
	"github.com/user/url_shortener/internal/logger"
)

// startRabbitMQ spins up a RabbitMQ container and returns the AMQP URL + cleanup.
func startRabbitMQ(t *testing.T) (string, func()) {
	t.Helper()
	ctx := context.Background()

	rmqContainer, err := rabbitmq.Run(ctx,
		"rabbitmq:3.13-management-alpine",
		testcontainers.WithWaitStrategy(
			wait.ForLog("started TCP listener on").
				WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("failed to start rabbitmq container: %v", err)
	}

	amqpURL, err := rmqContainer.AmqpURL(ctx)
	if err != nil {
		t.Fatalf("failed to get amqp url: %v", err)
	}

	return amqpURL, func() {
		if err := rmqContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate rabbitmq: %v", err)
		}
	}
}

// startPostgresForAnalytics spins up a Postgres container with migrations and returns db + cleanup.
func startPostgresForAnalytics(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	ctx := context.Background()

	pgContainer, err := postgres.Run(ctx,
		"postgres:16-alpine",
		postgres.WithDatabase("testdb"),
		postgres.WithUsername("testuser"),
		postgres.WithPassword("testpass"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("failed to start postgres: %v", err)
	}

	connStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("failed to get postgres connection string: %v", err)
	}

	db, err := database.NewPostgresDB(connStr)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}

	if err := database.RunMigrations(db); err != nil {
		t.Fatalf("migrations failed: %v", err)
	}

	return db, func() {
		db.Close()
		if err := pgContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate postgres: %v", err)
		}
	}
}

// ─── Publisher Tests ────────────────────────────────────────────────────────────

func TestNewPublisher_Success(t *testing.T) {
	amqpURL, cleanup := startRabbitMQ(t)
	defer cleanup()

	pub, err := NewPublisher(amqpURL)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	pub.Close()
}

func TestNewPublisher_InvalidURL(t *testing.T) {
	_, err := NewPublisher("amqp://guest:guest@127.0.0.1:1/")
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
}

func TestPublish_Success(t *testing.T) {
	amqpURL, cleanup := startRabbitMQ(t)
	defer cleanup()

	pub, err := NewPublisher(amqpURL)
	if err != nil {
		t.Fatalf("failed to create publisher: %v", err)
	}
	defer pub.Close()

	err = pub.Publish(context.Background(), "test123", "10.0.0.1", "TestAgent/1.0")
	if err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
}

func TestPublisher_Close(t *testing.T) {
	amqpURL, cleanup := startRabbitMQ(t)
	defer cleanup()

	pub, err := NewPublisher(amqpURL)
	if err != nil {
		t.Fatalf("failed to create publisher: %v", err)
	}

	// Should not panic
	pub.Close()
}

func TestPublisher_Close_NilFields(t *testing.T) {
	// Close with nil channel and conn should not panic
	p := &Publisher{}
	p.Close()
}

// ─── Consumer Tests ─────────────────────────────────────────────────────────────

func TestNewConsumer_Success(t *testing.T) {
	amqpURL, cleanup := startRabbitMQ(t)
	defer cleanup()

	db, dbCleanup := startPostgresForAnalytics(t)
	defer dbCleanup()

	consumer, err := NewConsumer(amqpURL, db, &logger.Logger{})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	consumer.Close()
}

func TestNewConsumer_InvalidURL(t *testing.T) {
	_, err := NewConsumer("amqp://guest:guest@127.0.0.1:1/", nil, &logger.Logger{})
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
}

func TestConsumer_Close_NilFields(t *testing.T) {
	// Close with nil channel and conn should not panic
	c := &Consumer{}
	c.Close()
}

// ─── End-to-End: Publish → Consume → DB ─────────────────────────────────────────

func TestPublishAndConsume_EndToEnd(t *testing.T) {
	amqpURL, rmqCleanup := startRabbitMQ(t)
	defer rmqCleanup()

	db, dbCleanup := startPostgresForAnalytics(t)
	defer dbCleanup()

	// Insert a URL record so the FK constraint in url_analytics is satisfied
	_, err := db.Exec(
		`INSERT INTO urls (short_code, original_url) VALUES ($1, $2)`,
		"e2e1234", "https://e2e.com",
	)
	if err != nil {
		t.Fatalf("failed to insert URL: %v", err)
	}

	// Create publisher and publish an event
	pub, err := NewPublisher(amqpURL)
	if err != nil {
		t.Fatalf("failed to create publisher: %v", err)
	}
	defer pub.Close()

	if err := pub.Publish(context.Background(), "e2e1234", "192.168.1.1", "E2ETestAgent"); err != nil {
		t.Fatalf("publish failed: %v", err)
	}

	// Create consumer and start consuming
	consumer, err := NewConsumer(amqpURL, db, &logger.Logger{})
	if err != nil {
		t.Fatalf("failed to create consumer: %v", err)
	}
	defer consumer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := consumer.Start(ctx); err != nil {
		t.Fatalf("consumer.Start failed: %v", err)
	}

	// Wait for the message to be processed
	deadline := time.After(10 * time.Second)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	var count int
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for analytics row (got %d)", count)
		case <-ticker.C:
			err := db.QueryRow(
				`SELECT COUNT(*) FROM url_analytics WHERE short_code = $1`,
				"e2e1234",
			).Scan(&count)
			if err != nil {
				t.Fatalf("query failed: %v", err)
			}
			if count > 0 {
				// Verify the click_count was incremented too
				var clickCount int64
				err := db.QueryRow(
					`SELECT click_count FROM urls WHERE short_code = $1`,
					"e2e1234",
				).Scan(&clickCount)
				if err != nil {
					t.Fatalf("query click_count failed: %v", err)
				}
				if clickCount != 1 {
					t.Errorf("expected click_count=1, got %d", clickCount)
				}
				return // success!
			}
		}
	}
}
