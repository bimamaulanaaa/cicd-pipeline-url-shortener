// Package tracing wires up a global OpenTelemetry TracerProvider that exports
// spans via OTLP/HTTP. The exporter target is read from the standard
// OTEL_EXPORTER_OTLP_ENDPOINT environment variable; when it is empty the
// package leaves the no-op tracer in place so local/dev runs do not require
// a collector.
package tracing

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// ShutdownFn flushes any pending spans. Always non-nil; callers should defer
// it regardless of whether tracing was enabled.
type ShutdownFn func(context.Context) error

// Static deployment labels attached to every span as resource attributes.
// They mirror the labels Alloy attaches to metrics and logs so Grafana's
// "trace to logs / metrics" correlation matches without manual rewriting,
// and so the same {team, service, env, role} filter scopes all three
// pillars in queries and alerts.
//
// `role` is "stateless" because the Go app only runs on the stateless node.
const (
	teamLabel = "urlshortener"
	roleLabel = "stateless"
)

// Init configures and installs a global TracerProvider. `version` should come
// from build-time ldflags (-X main.BuildVersion=...) or an env var; pass an
// empty string when unavailable. The returned bool is true when an exporter
// was wired up, false when tracing is disabled.
func Init(ctx context.Context, serviceName, version, env string) (ShutdownFn, bool, error) {
	noop := func(context.Context) error { return nil }

	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return noop, false, nil
	}

	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		return noop, false, fmt.Errorf("tracing: otlp exporter: %w", err)
	}

	attrs := []attribute.KeyValue{
		semconv.ServiceName(serviceName),
		semconv.DeploymentEnvironment(env),
		attribute.String("team", teamLabel),
		attribute.String("role", roleLabel),
	}
	if version != "" {
		attrs = append(attrs, semconv.ServiceVersion(version))
	}

	// Build the resource directly — do NOT merge with resource.Default().
	// The OTel SDK's Default uses a newer semconv schema URL than our pinned
	// semconv v1.26.0 import, and Merge rejects schema-URL mismatches. The
	// SDK still attaches telemetry.sdk.* attributes automatically at export
	// time, so dropping the merge costs us nothing.
	res := resource.NewWithAttributes(semconv.SchemaURL, attrs...)

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler()),
	)

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	return tp.Shutdown, true, nil
}

// sampler returns a parent-aware ratio-based sampler. Ratio is read from
// OTEL_TRACES_SAMPLER_ARG (0.0–1.0); defaults to 1.0 (sample everything),
// which is fine for low-traffic services. Set the env var in prod to cap
// Tempo spend.
func sampler() sdktrace.Sampler {
	ratio := 1.0
	if v := os.Getenv("OTEL_TRACES_SAMPLER_ARG"); v != "" {
		if parsed, err := strconv.ParseFloat(v, 64); err == nil && parsed >= 0 && parsed <= 1 {
			ratio = parsed
		}
	}
	return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))
}
