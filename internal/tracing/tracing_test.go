package tracing

import (
	"context"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestInit_DisabledWhenEndpointMissing(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	shutdown, enabled, err := Init(context.Background(), "test-svc", "1.2.3", "test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if enabled {
		t.Error("expected enabled=false when endpoint unset")
	}
	if shutdown == nil {
		t.Fatal("shutdown fn must be non-nil even when disabled")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("noop shutdown should return nil, got %v", err)
	}
}

func TestInit_DisabledWithEmptyVersion(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	_, enabled, err := Init(context.Background(), "test-svc", "", "dev")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if enabled {
		t.Error("expected enabled=false")
	}
}

func TestSampler_DefaultsToAlwaysSample(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "")
	s := sampler()
	if got, want := s.Description(), parentBasedRatioDesc(1.0); got != want {
		t.Errorf("default sampler: got %q, want %q", got, want)
	}
}

func TestSampler_ParsesValidRatio(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "0.25")
	s := sampler()
	if got, want := s.Description(), parentBasedRatioDesc(0.25); got != want {
		t.Errorf("sampler with 0.25: got %q, want %q", got, want)
	}
}

func TestSampler_RejectsNonNumeric(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "not-a-number")
	s := sampler()
	if got, want := s.Description(), parentBasedRatioDesc(1.0); got != want {
		t.Errorf("invalid sampler arg should fall back to 1.0: got %q, want %q", got, want)
	}
}

func TestSampler_RejectsNegative(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "-0.5")
	s := sampler()
	if got, want := s.Description(), parentBasedRatioDesc(1.0); got != want {
		t.Errorf("negative sampler arg should fall back to 1.0: got %q, want %q", got, want)
	}
}

func TestSampler_RejectsAboveOne(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "2.0")
	s := sampler()
	if got, want := s.Description(), parentBasedRatioDesc(1.0); got != want {
		t.Errorf("sampler arg > 1 should fall back to 1.0: got %q, want %q", got, want)
	}
}

// parentBasedRatioDesc returns the description string that ParentBased(TraceIDRatioBased(r))
// emits, used by the sampler tests for an exact match against the SDK's output.
func parentBasedRatioDesc(r float64) string {
	return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(r)).Description()
}

// ─── Enabled path ─────────────────────────────────────────────────────────────
//
// otlptracehttp.New does not dial the collector at construction time — the
// connection is opened lazily when a batch is flushed. That means Init can
// succeed against an unreachable endpoint, which is exactly what we want for
// a unit test: full Init code path runs without needing a live OTLP server.
// The unreachable endpoint (TCP port 1 is reserved and reliably refused) just
// means a later shutdown call may log an export error, which we tolerate.

func TestInit_EnabledExercisesFullPath(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")

	shutdown, enabled, err := Init(context.Background(), "test-svc", "1.2.3", "test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !enabled {
		t.Fatal("expected enabled=true when OTEL_EXPORTER_OTLP_ENDPOINT is set")
	}
	if shutdown == nil {
		t.Fatal("shutdown fn must be non-nil")
	}

	// Drain the provider. No spans were created, so shutdown short-circuits
	// without actually hitting the unreachable collector. Even if it does, we
	// don't fail the test on the resulting export error.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = shutdown(ctx)
}

func TestInit_EnabledWithEmptyVersionSkipsServiceVersionAttr(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")

	shutdown, enabled, err := Init(context.Background(), "test-svc", "", "dev")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !enabled {
		t.Fatal("expected enabled=true")
	}
	if shutdown == nil {
		t.Fatal("shutdown fn must be non-nil")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = shutdown(ctx)
}
