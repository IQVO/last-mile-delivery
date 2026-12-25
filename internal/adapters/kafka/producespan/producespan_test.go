package producespan_test

import (
	"context"
	"errors"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/producespan"
)

const stored = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func recorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	previous, previousProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(previous); otel.SetTextMapPropagator(previousProp) })
	return rec
}

func TestStartContinuesTheStoredTraceAndReplacesTheHeader(t *testing.T) {
	rec := recorder(t)
	original := []kafkago.Header{{Key: "traceparent", Value: []byte(stored)}}
	msg := kafkago.Message{Topic: "t", Headers: original}

	producespan.Start(context.Background(), &msg)(errors.New("broker down"))

	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "t publish" || spans[0].SpanKind() != trace.SpanKindProducer {
		t.Fatalf("spans = %v", spans)
	}
	s := spans[0]
	if s.Parent().SpanID().String() != "00f067aa0ba902b7" || s.Status().Code != codes.Error {
		t.Errorf("parent = %s status = %v", s.Parent().SpanID(), s.Status())
	}
	want := "00-4bf92f3577b34da6a3ce929d0e0e4736-" + s.SpanContext().SpanID().String() + "-01"
	if len(msg.Headers) != 1 || string(msg.Headers[0].Value) != want {
		t.Errorf("headers = %v, want one traceparent %s", msg.Headers, want)
	}
	if string(original[0].Value) != stored {
		t.Error("the caller's headers were mutated")
	}
}

func TestStartPrefersTheSpanOnTheContext(t *testing.T) {
	rec := recorder(t)
	ctx, parent := otel.Tracer("test").Start(context.Background(), "consume")
	msg := kafkago.Message{Topic: "t.dlq", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(stored)}}}

	producespan.Start(ctx, &msg)(nil)
	parent.End()

	if got := rec.Ended()[0].Parent().SpanID(); got != parent.SpanContext().SpanID() {
		t.Errorf("parent = %s, want the consume span %s", got, parent.SpanContext().SpanID())
	}
}
