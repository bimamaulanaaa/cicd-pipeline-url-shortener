package tracing

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func newRecorder(t *testing.T) (*tracetest.SpanRecorder, func()) {
	t.Helper()
	prev := otel.GetTracerProvider()
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	otel.SetTracerProvider(tp)
	return sr, func() { otel.SetTracerProvider(prev) }
}

func TestEndSpan_NilError_NoStatusSet(t *testing.T) {
	sr, restore := newRecorder(t)
	defer restore()

	_, span := otel.Tracer("test").Start(context.Background(), "op")
	EndSpan(span, nil)

	spans := sr.Ended()
	if len(spans) != 1 {
		t.Fatalf("want 1 span, got %d", len(spans))
	}
	if got := spans[0].Status().Code; got != codes.Unset {
		t.Errorf("want Unset status, got %v", got)
	}
}

func TestEndSpan_RealError_RecordsAndSetsStatus(t *testing.T) {
	sr, restore := newRecorder(t)
	defer restore()

	_, span := otel.Tracer("test").Start(context.Background(), "op")
	EndSpan(span, errors.New("boom"))

	spans := sr.Ended()
	if got := spans[0].Status().Code; got != codes.Error {
		t.Errorf("want Error status, got %v", got)
	}
	if len(spans[0].Events()) == 0 {
		t.Errorf("expected RecordError to add an event")
	}
}

func TestEndSpan_BenignError_DoesNotPoisonStatus(t *testing.T) {
	sr, restore := newRecorder(t)
	defer restore()

	benign := errors.New("not found")
	wrapped := errors.Join(errors.New("ctx"), benign)

	_, span := otel.Tracer("test").Start(context.Background(), "op")
	EndSpan(span, wrapped, benign)

	spans := sr.Ended()
	if got := spans[0].Status().Code; got != codes.Unset {
		t.Errorf("want Unset for benign err, got %v", got)
	}
	if len(spans[0].Events()) != 0 {
		t.Errorf("benign err must not RecordError, got %d events", len(spans[0].Events()))
	}
}

func TestEndSpan_MultipleBenignSentinels(t *testing.T) {
	sr, restore := newRecorder(t)
	defer restore()

	b1 := errors.New("b1")
	b2 := errors.New("b2")

	_, span := otel.Tracer("test").Start(context.Background(), "op")
	EndSpan(span, b2, b1, b2)

	if got := sr.Ended()[0].Status().Code; got != codes.Unset {
		t.Errorf("want Unset, got %v", got)
	}
}
