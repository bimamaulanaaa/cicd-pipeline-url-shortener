package tracing

import (
	"errors"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// EndSpan records err on span and ends it. Errors matching any benign sentinel
// are treated as control-flow signals and do not poison the span status — for
// example, a cache miss (redis.Nil) or a row-not-found is expected and should
// not surface as a Tempo error trace. Pass benign sentinels per call site.
func EndSpan(span trace.Span, err error, benign ...error) {
	if err != nil && !isBenign(err, benign) {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

func isBenign(err error, benign []error) bool {
	for _, b := range benign {
		if errors.Is(err, b) {
			return true
		}
	}
	return false
}
