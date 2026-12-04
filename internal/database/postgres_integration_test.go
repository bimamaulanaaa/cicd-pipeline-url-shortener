//go:build integration

package database

import (
	"context"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	testDBName = "testdb"
	testDBUser = "testuser"
	testDBPass = "testpass"
)

// startPostgres spins up a PostgreSQL container and returns DSN + cleanup func.
func startPostgres(t *testing.T) (string, func()) {
	t.Helper()
	ctx := context.Background()

	pgContainer, err := postgres.Run(ctx,
		"postgres:16-alpine",
		postgres.WithDatabase(testDBName),
		postgres.WithUsername(testDBUser),
		postgres.WithPassword(testDBPass),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}

	connStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("failed to get connection string: %v", err)
	}

	return connStr, func() {
		if err := pgContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate postgres container: %v", err)
		}
	}
}

// ─── NewPostgresDB Tests ────────────────────────────────────────────────────────

func TestNewPostgresDB_Success(t *testing.T) {
	dsn, cleanup := startPostgres(t)
	defer cleanup()

	db, err := NewPostgresDB(dsn)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		t.Errorf("expected db to be pingable, got %v", err)
	}
}

func TestNewPostgresDB_InvalidDSN(t *testing.T) {
	_, err := NewPostgresDB("host=127.0.0.1 port=1 user=x password=x dbname=x sslmode=disable connect_timeout=1")
	if err == nil {
		t.Fatal("expected error for invalid DSN")
	}
}

// ─── RunMigrations Tests ────────────────────────────────────────────────────────

func TestRunMigrations_Success(t *testing.T) {
	dsn, cleanup := startPostgres(t)
	defer cleanup()

	db, err := NewPostgresDB(dsn)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer db.Close()

	if err := RunMigrations(db); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Verify the tables were created
	var exists bool
	err = db.QueryRow(`SELECT EXISTS (
		SELECT FROM information_schema.tables WHERE table_name = 'urls'
	)`).Scan(&exists)
	if err != nil {
		t.Fatalf("failed to check table existence: %v", err)
	}
	if !exists {
		t.Error("expected urls table to exist after migration")
	}

	// Check url_analytics table
	err = db.QueryRow(`SELECT EXISTS (
		SELECT FROM information_schema.tables WHERE table_name = 'url_analytics'
	)`).Scan(&exists)
	if err != nil {
		t.Fatalf("failed to check url_analytics table: %v", err)
	}
	if !exists {
		t.Error("expected url_analytics table to exist after migration")
	}

	// Check qr_s3_key column was added
	var colExists bool
	err = db.QueryRow(`SELECT EXISTS (
		SELECT FROM information_schema.columns 
		WHERE table_name = 'urls' AND column_name = 'qr_s3_key'
	)`).Scan(&colExists)
	if err != nil {
		t.Fatalf("failed to check qr_s3_key column: %v", err)
	}
	if !colExists {
		t.Error("expected qr_s3_key column to exist after migration")
	}
}

func TestRunMigrations_Idempotent(t *testing.T) {
	dsn, cleanup := startPostgres(t)
	defer cleanup()

	db, err := NewPostgresDB(dsn)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer db.Close()

	// Run twice — should not fail
	if err := RunMigrations(db); err != nil {
		t.Fatalf("first migration failed: %v", err)
	}
	if err := RunMigrations(db); err != nil {
		t.Fatalf("second migration (idempotent) failed: %v", err)
	}
}
