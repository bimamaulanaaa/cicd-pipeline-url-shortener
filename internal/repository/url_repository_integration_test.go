//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/user/url_shortener/internal/database"
	"github.com/user/url_shortener/internal/model"
)

// startPostgres spins up a PostgreSQL container, runs migrations, and returns a repo + cleanup.
func startPostgresWithRepo(t *testing.T) (*URLRepository, func()) {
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
		t.Fatalf("failed to get connection string: %v", err)
	}

	db, err := database.NewPostgresDB(connStr)
	if err != nil {
		t.Fatalf("failed to connect to postgres: %v", err)
	}

	if err := database.RunMigrations(db); err != nil {
		t.Fatalf("failed to run migrations: %v", err)
	}

	repo := NewURLRepository(db)
	return repo, func() {
		db.Close()
		if err := pgContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate postgres: %v", err)
		}
	}
}

// ─── nullableString Tests ───────────────────────────────────────────────────────

func TestNullableString_Nil(t *testing.T) {
	result := nullableString(nil)
	if result != nil {
		t.Errorf("expected nil, got %v", result)
	}
}

func TestNullableString_NonNil(t *testing.T) {
	s := "hello"
	result := nullableString(&s)
	if result != "hello" {
		t.Errorf("expected 'hello', got %v", result)
	}
}

// ─── Create Tests ───────────────────────────────────────────────────────────────

func TestCreate_Success(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	url := &model.URL{
		ShortCode:   "abc1234",
		OriginalURL: "https://example.com",
	}

	err := repo.Create(context.Background(), url)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if url.ID == 0 {
		t.Error("expected ID to be populated")
	}
	if url.CreatedAt.IsZero() {
		t.Error("expected CreatedAt to be populated")
	}
}

func TestCreate_WithQRKey(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	qrKey := "qr/test123.png"
	url := &model.URL{
		ShortCode:   "qr12345",
		OriginalURL: "https://example.com/qr",
		QRS3Key:     &qrKey,
	}

	err := repo.Create(context.Background(), url)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if url.ID == 0 {
		t.Error("expected ID to be populated")
	}
}

func TestCreate_DuplicateShortCode(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	url1 := &model.URL{ShortCode: "dup1234", OriginalURL: "https://one.com"}
	if err := repo.Create(context.Background(), url1); err != nil {
		t.Fatalf("first create failed: %v", err)
	}

	url2 := &model.URL{ShortCode: "dup1234", OriginalURL: "https://two.com"}
	err := repo.Create(context.Background(), url2)
	if err == nil {
		t.Fatal("expected error for duplicate short code")
	}
}

// ─── GetByShortCode Tests ───────────────────────────────────────────────────────

func TestGetByShortCode_Found(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	url := &model.URL{ShortCode: "get1234", OriginalURL: "https://found.com"}
	if err := repo.Create(context.Background(), url); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	result, err := repo.GetByShortCode(context.Background(), "get1234")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result.ShortCode != "get1234" {
		t.Errorf("expected short code get1234, got %s", result.ShortCode)
	}
	if result.OriginalURL != "https://found.com" {
		t.Errorf("expected https://found.com, got %s", result.OriginalURL)
	}
}

func TestGetByShortCode_NotFound(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	_, err := repo.GetByShortCode(context.Background(), "missing")
	if err != ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestGetByShortCode_WithQRKey(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	qrKey := "qr/getqr.png"
	url := &model.URL{ShortCode: "getqr12", OriginalURL: "https://qr.com", QRS3Key: &qrKey}
	if err := repo.Create(context.Background(), url); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	result, err := repo.GetByShortCode(context.Background(), "getqr12")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result.QRS3Key == nil {
		t.Fatal("expected QRS3Key to be populated")
	}
	if *result.QRS3Key != qrKey {
		t.Errorf("expected %s, got %s", qrKey, *result.QRS3Key)
	}
}

func TestGetByShortCode_WithoutQRKey(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	url := &model.URL{ShortCode: "noqr123", OriginalURL: "https://noqr.com"}
	if err := repo.Create(context.Background(), url); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	result, err := repo.GetByShortCode(context.Background(), "noqr123")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result.QRS3Key != nil {
		t.Errorf("expected nil QRS3Key, got %v", result.QRS3Key)
	}
}

// ─── GetByOriginalURL Tests ────────────────────────────────────────────────────

func TestGetByOriginalURL_Found(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	url := &model.URL{ShortCode: "orig123", OriginalURL: "https://original.com"}
	if err := repo.Create(context.Background(), url); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	result, err := repo.GetByOriginalURL(context.Background(), "https://original.com")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result.ShortCode != "orig123" {
		t.Errorf("expected orig123, got %s", result.ShortCode)
	}
}

func TestGetByOriginalURL_NotFound(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	_, err := repo.GetByOriginalURL(context.Background(), "https://nonexistent.com")
	if err != ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestGetByOriginalURL_WithQRKey(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	qrKey := "qr/origqr.png"
	url := &model.URL{ShortCode: "origqr1", OriginalURL: "https://origqr.com", QRS3Key: &qrKey}
	if err := repo.Create(context.Background(), url); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	result, err := repo.GetByOriginalURL(context.Background(), "https://origqr.com")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result.QRS3Key == nil || *result.QRS3Key != qrKey {
		t.Errorf("expected QRS3Key %s, got %v", qrKey, result.QRS3Key)
	}
}

// ─── ShortCodeExists Tests ──────────────────────────────────────────────────────

func TestShortCodeExists_True(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	url := &model.URL{ShortCode: "exist12", OriginalURL: "https://exists.com"}
	if err := repo.Create(context.Background(), url); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	exists, err := repo.ShortCodeExists(context.Background(), "exist12")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !exists {
		t.Error("expected true, got false")
	}
}

func TestShortCodeExists_False(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	exists, err := repo.ShortCodeExists(context.Background(), "nope123")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if exists {
		t.Error("expected false, got true")
	}
}

// ─── GetAnalytics Tests ─────────────────────────────────────────────────────────

func TestGetAnalytics_WithData(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	ctx := context.Background()

	// Create a URL first (FK constraint)
	url := &model.URL{ShortCode: "anal123", OriginalURL: "https://analytics.com"}
	if err := repo.Create(ctx, url); err != nil {
		t.Fatalf("create url failed: %v", err)
	}

	// Insert analytics rows directly
	for i := 0; i < 3; i++ {
		_, err := repo.db.ExecContext(ctx,
			`INSERT INTO url_analytics (short_code, ip_address, user_agent, clicked_at)
			 VALUES ($1, $2, $3, $4)`,
			"anal123", "10.0.0.1", "TestAgent", time.Now().Add(-time.Duration(i)*time.Hour),
		)
		if err != nil {
			t.Fatalf("insert analytics failed: %v", err)
		}
	}

	results, err := repo.GetAnalytics(ctx, "anal123")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(results) != 3 {
		t.Errorf("expected 3 results, got %d", len(results))
	}

	// Verify DESC order (most recent first)
	if len(results) >= 2 {
		if results[0].ClickedAt.Before(results[1].ClickedAt) {
			t.Error("expected DESC order by clicked_at")
		}
	}
}

func TestGetAnalytics_Empty(t *testing.T) {
	repo, cleanup := startPostgresWithRepo(t)
	defer cleanup()

	results, err := repo.GetAnalytics(context.Background(), "nodata12")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}
