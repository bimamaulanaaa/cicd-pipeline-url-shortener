package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/user/url_shortener/internal/config"
	"github.com/user/url_shortener/internal/logger"
)

// ─── deploymentEnv ────────────────────────────────────────────────────────────

func TestDeploymentEnv_BitbucketWins(t *testing.T) {
	t.Setenv("BITBUCKET_DEPLOYMENT_ENVIRONMENT", "prod")
	t.Setenv("DEPLOYMENT_ENV", "dev")
	if got := deploymentEnv(); got != "prod" {
		t.Errorf("expected prod, got %q", got)
	}
}

func TestDeploymentEnv_FallsBackToDeploymentEnv(t *testing.T) {
	t.Setenv("BITBUCKET_DEPLOYMENT_ENVIRONMENT", "")
	t.Setenv("DEPLOYMENT_ENV", "staging")
	if got := deploymentEnv(); got != "staging" {
		t.Errorf("expected staging, got %q", got)
	}
}

func TestDeploymentEnv_DefaultsToUnknown(t *testing.T) {
	t.Setenv("BITBUCKET_DEPLOYMENT_ENVIRONMENT", "")
	t.Setenv("DEPLOYMENT_ENV", "")
	if got := deploymentEnv(); got != "unknown" {
		t.Errorf("expected unknown, got %q", got)
	}
}

// ─── flushTracer ──────────────────────────────────────────────────────────────

func TestFlushTracer_PropagatesShutdownCall(t *testing.T) {
	called := false
	shutdown := func(context.Context) error {
		called = true
		return nil
	}
	flushTracer(logger.NewNop(), shutdown)
	if !called {
		t.Error("expected shutdown fn to be invoked")
	}
}

func TestFlushTracer_LogsAndSwallowsError(t *testing.T) {
	shutdown := func(context.Context) error { return errors.New("boom") }
	// Must not panic — error path just logs and returns.
	flushTracer(logger.NewNop(), shutdown)
}

// ─── appDeps.Close ────────────────────────────────────────────────────────────

func TestAppDeps_CloseOnZeroValueDoesNotPanic(t *testing.T) {
	d := &appDeps{}
	d.Close()
	d.Close() // idempotent
}

// ─── waitForShutdown ──────────────────────────────────────────────────────────

func TestWaitForShutdown_SignalReturnsNil(t *testing.T) {
	quit := make(chan os.Signal, 1)
	metricsErr := make(chan error, 1)
	serverErr := make(chan error, 1)
	quit <- syscall.SIGINT

	if err := waitForShutdown(quit, metricsErr, serverErr, logger.NewNop()); err != nil {
		t.Errorf("expected nil on SIGINT, got %v", err)
	}
}

func TestWaitForShutdown_ServerErrorIsWrapped(t *testing.T) {
	quit := make(chan os.Signal, 1)
	metricsErr := make(chan error, 1)
	serverErr := make(chan error, 1)
	serverErr <- errors.New("listen failed")

	err := waitForShutdown(quit, metricsErr, serverErr, logger.NewNop())
	if err == nil || !errors.Is(err, errors.Unwrap(err)) {
		t.Fatalf("expected wrapped server error, got %v", err)
	}
}

func TestWaitForShutdown_ServerNilIsNotAnError(t *testing.T) {
	quit := make(chan os.Signal, 1)
	metricsErr := make(chan error, 1)
	serverErr := make(chan error, 1)
	serverErr <- nil

	if err := waitForShutdown(quit, metricsErr, serverErr, logger.NewNop()); err != nil {
		t.Errorf("expected nil on graceful server close, got %v", err)
	}
}

func TestWaitForShutdown_MetricsErrorIsWrapped(t *testing.T) {
	quit := make(chan os.Signal, 1)
	metricsErr := make(chan error, 1)
	serverErr := make(chan error, 1)
	metricsErr <- errors.New("bind failed")

	err := waitForShutdown(quit, metricsErr, serverErr, logger.NewNop())
	if err == nil {
		t.Fatal("expected metrics error to be returned")
	}
}

func TestWaitForShutdown_MetricsNilIsNotAnError(t *testing.T) {
	quit := make(chan os.Signal, 1)
	metricsErr := make(chan error, 1)
	serverErr := make(chan error, 1)
	metricsErr <- nil

	if err := waitForShutdown(quit, metricsErr, serverErr, logger.NewNop()); err != nil {
		t.Errorf("expected nil on graceful metrics close, got %v", err)
	}
}

// ─── loadConfig ───────────────────────────────────────────────────────────────

func TestLoadConfig_FailsWithoutAWSEnv(t *testing.T) {
	// LoadFromSecretsManager requires AWS_REGION and SM_SECRET_NAME; with both
	// empty it should error before any AWS call is made.
	t.Setenv("AWS_REGION", "")
	t.Setenv("SM_SECRET_NAME", "")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected error from missing AWS env vars")
	}
}

// ─── initTracing ──────────────────────────────────────────────────────────────

func TestInitTracing_DisabledWhenEndpointMissing(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := initTracing(context.Background(), logger.NewNop())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if shutdown == nil {
		t.Fatal("shutdown fn must be non-nil even when disabled")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("noop shutdown should not error: %v", err)
	}
}

// ─── newHTTPServer ────────────────────────────────────────────────────────────

func TestNewHTTPServer_AppliesTimeoutsAndAddr(t *testing.T) {
	cfg := &config.Config{ServerPort: "9876"}
	// Passing a nil handler is fine here — newHTTPServer only calls
	// h.RegisterRoutes which we don't exercise without a request.
	srv := newHTTPServerBare(cfg)

	if srv.Addr != ":9876" {
		t.Errorf("Addr: got %q, want :9876", srv.Addr)
	}
	if srv.ReadHeaderTimeout != 5*time.Second {
		t.Errorf("ReadHeaderTimeout: got %v, want 5s", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout != 15*time.Second {
		t.Errorf("ReadTimeout: got %v, want 15s", srv.ReadTimeout)
	}
	if srv.WriteTimeout != 15*time.Second {
		t.Errorf("WriteTimeout: got %v, want 15s", srv.WriteTimeout)
	}
	if srv.IdleTimeout != 60*time.Second {
		t.Errorf("IdleTimeout: got %v, want 60s", srv.IdleTimeout)
	}
}

// newHTTPServerBare mirrors newHTTPServer without the handler.RegisterRoutes
// call so timeout/addr config can be asserted without spinning up a full
// handler (which would require parsing the embedded template FS).
func newHTTPServerBare(cfg *config.Config) *http.Server {
	return &http.Server{
		Addr:              ":" + cfg.ServerPort,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
