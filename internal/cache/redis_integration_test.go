//go:build integration

package cache

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startRedis spins up a Redis container and returns address + cleanup func.
func startRedis(t *testing.T) (string, func()) {
	t.Helper()
	ctx := context.Background()

	redisContainer, err := tcredis.Run(ctx,
		"redis:7-alpine",
		testcontainers.WithWaitStrategy(
			wait.ForLog("Ready to accept connections").
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("failed to start redis container: %v", err)
	}

	host, err := redisContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get redis host: %v", err)
	}

	port, err := redisContainer.MappedPort(ctx, "6379")
	if err != nil {
		t.Fatalf("failed to get redis port: %v", err)
	}

	addr := host + ":" + port.Port()

	return addr, func() {
		if err := redisContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate redis container: %v", err)
		}
	}
}

// ─── NewRedisCache Tests ────────────────────────────────────────────────────────

func TestNewRedisCache_Success(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	defer cache.Close()
}

func TestNewRedisCache_InvalidAddress(t *testing.T) {
	_, err := NewRedisCache("127.0.0.1:1", "", 0, false)
	if err == nil {
		t.Fatal("expected error for invalid address")
	}
}

// ─── Set + Get Round-Trip Tests ─────────────────────────────────────────────────

func TestSetGet_RoundTrip(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("failed to create cache: %v", err)
	}
	defer cache.Close()

	ctx := context.Background()

	if err := cache.Set(ctx, "test-key", "test-value"); err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	val, err := cache.Get(ctx, "test-key")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if val != "test-value" {
		t.Errorf("expected 'test-value', got %q", val)
	}
}

// ─── Get Not Found Tests ────────────────────────────────────────────────────────

func TestGet_NotFound(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("failed to create cache: %v", err)
	}
	defer cache.Close()

	_, err = cache.Get(context.Background(), "nonexistent-key")
	if err == nil {
		t.Fatal("expected error for missing key")
	}
	if !cache.IsNotFound(err) {
		t.Errorf("expected IsNotFound=true for redis.Nil error")
	}
}

// ─── IsNotFound Tests ───────────────────────────────────────────────────────────

func TestIsNotFound_RedisNil(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("failed to create cache: %v", err)
	}
	defer cache.Close()

	if !cache.IsNotFound(redis.Nil) {
		t.Error("expected true for redis.Nil")
	}
}

func TestIsNotFound_OtherError(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("failed to create cache: %v", err)
	}
	defer cache.Close()

	if cache.IsNotFound(context.DeadlineExceeded) {
		t.Error("expected false for non-redis.Nil error")
	}
}

// ─── Delete Tests ───────────────────────────────────────────────────────────────

func TestDelete_RemovesKey(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("failed to create cache: %v", err)
	}
	defer cache.Close()

	ctx := context.Background()

	// Set a key
	if err := cache.Set(ctx, "del-key", "del-value"); err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	// Delete it
	if err := cache.Delete(ctx, "del-key"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	// Verify it's gone
	_, err = cache.Get(ctx, "del-key")
	if !cache.IsNotFound(err) {
		t.Errorf("expected key to be deleted, got err=%v", err)
	}
}

// ─── Close Tests ────────────────────────────────────────────────────────────────

func TestClose_Success(t *testing.T) {
	addr, cleanup := startRedis(t)
	defer cleanup()

	cache, err := NewRedisCache(addr, "", 0, false)
	if err != nil {
		t.Fatalf("failed to create cache: %v", err)
	}

	if err := cache.Close(); err != nil {
		t.Errorf("expected no error on close, got %v", err)
	}
}
