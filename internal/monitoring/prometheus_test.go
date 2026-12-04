package monitoring

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/user/url_shortener/internal/logger"
)

func TestNewPrometheus_DefaultAddr(t *testing.T) {
	p := NewPrometheus()
	if p.srv.Addr != ":9091" {
		t.Errorf("expected default addr :9091, got %s", p.srv.Addr)
	}
}

func TestNewPrometheus_WithPromHTTP(t *testing.T) {
	p := NewPrometheus(WithPromHTTP())
	if p.mx == nil {
		t.Error("expected mux to be initialized")
	}
	// The /metrics handler should be registered (no easy way to check directly,
	// but at least we confirm no panic during setup).
}

func TestNewPrometheus_WithHostEnv(t *testing.T) {
	os.Setenv("MONITORING_HOST", ":9999")
	defer os.Unsetenv("MONITORING_HOST")

	p := NewPrometheus(WithHostEnv())
	if p.srv.Addr != ":9999" {
		t.Errorf("expected :9999, got %s", p.srv.Addr)
	}
}

func TestNewPrometheus_WithHostEnv_Empty(t *testing.T) {
	os.Unsetenv("MONITORING_HOST")

	p := NewPrometheus(WithHostEnv())
	if p.srv.Addr != ":9091" {
		t.Errorf("expected default :9091 when env empty, got %s", p.srv.Addr)
	}
}

func TestNewPrometheus_MultipleConfigs(t *testing.T) {
	os.Setenv("MONITORING_HOST", ":8888")
	defer os.Unsetenv("MONITORING_HOST")

	p := NewPrometheus(WithPromHTTP(), WithHostEnv())
	if p.srv.Addr != ":8888" {
		t.Errorf("expected :8888, got %s", p.srv.Addr)
	}
}

func TestNewPrometheus_NilConfig(t *testing.T) {
	// nil config should be skipped without panic
	p := NewPrometheus(nil, WithPromHTTP())
	if p.srv.Addr != ":9091" {
		t.Errorf("expected :9091, got %s", p.srv.Addr)
	}
}

// TestServe_ReturnsNilOnGracefulShutdown verifies that Serve translates
// http.ErrServerClosed into a clean nil return, which is how the run() loop
// in main.go distinguishes "we asked it to stop" from "it crashed."
func TestServe_ReturnsNilOnGracefulShutdown(t *testing.T) {
	p := bindEphemeral(t, WithPromHTTP())

	done := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		done <- p.Serve()
	}()

	// Wait for the listener to be ready before shutting down.
	waitForServerReady(t, "http://"+p.srv.Addr+"/metrics")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	wg.Wait()
	if err := <-done; err != nil {
		t.Errorf("Serve should return nil on graceful shutdown, got %v", err)
	}
}

// TestServe_ReturnsErrorOnBindFailure makes sure a port already in use is
// surfaced rather than silently logged.
func TestServe_ReturnsErrorOnBindFailure(t *testing.T) {
	// Grab a port first, then point Prometheus at the same address.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	addr := ln.Addr().String()
	t.Setenv("MONITORING_HOST", addr)
	p := NewPrometheus(WithPromHTTP(), WithHostEnv())

	if err := p.Serve(); err == nil {
		t.Error("expected bind failure, got nil")
	}
}

// TestServe_HandlesMetricsRequest is the happy path — bring the server up,
// hit /metrics, and confirm we got Prometheus output back.
func TestServe_HandlesMetricsRequest(t *testing.T) {
	p := bindEphemeral(t, WithPromHTTP())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = p.Serve()
	}()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.srv.Shutdown(ctx)
		wg.Wait()
	}()

	url := "http://" + p.srv.Addr + "/metrics"
	waitForServerReady(t, url)

	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "go_goroutines") {
		t.Errorf("expected Prometheus exposition output, got: %s", string(body))
	}
}

// TestMonitor_LogsAndExits exercises the legacy Monitor entrypoint by giving
// it a server that's already been shut down — it must log and return rather
// than block.
func TestMonitor_ReturnsAfterShutdown(t *testing.T) {
	p := bindEphemeral(t, WithPromHTTP())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.Monitor(logger.NewNop())
	}()

	waitForServerReady(t, "http://"+p.srv.Addr+"/metrics")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	// Monitor should return promptly once the server is shut down.
	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("Monitor did not return after shutdown")
	}
}

// bindEphemeral configures a Prometheus to listen on an OS-chosen port so
// tests can run in parallel without colliding on :9091.
func bindEphemeral(t *testing.T, cfgs ...PrometheusConfig) *Prometheus {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close() // hand the port back; the server will re-bind it

	t.Setenv("MONITORING_HOST", addr)
	all := append([]PrometheusConfig{WithHostEnv()}, cfgs...)
	return NewPrometheus(all...)
}

// waitForServerReady polls the URL until it responds or the deadline passes.
// Avoids a flaky race between the goroutine starting and the test issuing a
// request.
func waitForServerReady(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server at %s did not come up in time", url)
}
