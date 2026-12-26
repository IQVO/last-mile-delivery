package kafka

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/telemetry"
	"github.com/claudioed/last-mile-delivery/internal/analytics/report"
)

const quoted = "secret-payload-value"

func TestErrTextNeverQuotesThePayload(t *testing.T) {
	cause := errors.New(`parsing time "` + quoted + `"`)
	for name, err := range map[string]error{
		"payload":   fmt.Errorf("%w: %w", errBadPayload, cause),
		"invalid":   fmt.Errorf("%w: %w", report.ErrInvalidEvent, cause),
		"rejected":  fmt.Errorf("%w: %w", report.ErrRejected, cause),
		"postgres":  &pgconn.PgError{Code: "22007", Message: quoted},
		"transient": nil,
	} {
		if got := errText(err); strings.Contains(got, quoted) {
			t.Errorf("%s: %q quotes the payload", name, got)
		}
	}
	if got := errText(errors.New("connection refused")); got != "connection refused" {
		t.Errorf("an infrastructure error lost its text: %q", got)
	}
}

// onceReader serves one message, then blocks until the context ends.
type onceReader struct {
	msg       *kafkago.Message
	committed chan struct{}
}

func (r *onceReader) FetchMessage(ctx context.Context) (kafkago.Message, error) {
	if m := r.msg; m != nil {
		r.msg = nil
		return *m, nil
	}
	<-ctx.Done()
	return kafkago.Message{}, ctx.Err()
}

func (r *onceReader) CommitMessages(context.Context, ...kafkago.Message) error {
	close(r.committed)
	return nil
}

func (r *onceReader) Close() error { return nil }

// A poison message's log lines, consume span and dead letter share one trace,
// and neither the logs nor the spans repeat its payload.
func TestPoisonMessageStaysInItsTraceWithoutQuotingThePayload(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous, previousProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(previous); otel.SetTextMapPropagator(previousProp) })

	var logs bytes.Buffer
	dlq := &analyticsDLQ{}
	reader := &onceReader{committed: make(chan struct{}), msg: &kafkago.Message{Topic: "t", Value: []byte(`{"specversion":"` + quoted + `"}`)}}
	consumer := &Consumer{Name: "probe", Topic: "t", Reader: reader, DLQ: dlq,
		Logger: slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(&logs, nil)))}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- consumer.Run(ctx) }()
	select {
	case <-reader.committed:
	case <-time.After(5 * time.Second):
		t.Fatal("never committed")
	}
	cancel()
	<-done

	spans := rec.Ended()
	if len(spans) != 2 || spans[0].Name() != "t process" || spans[1].Name() != "t.dlq publish" {
		t.Fatalf("spans = %v", spans)
	}
	consume, publish := spans[0], spans[1]
	if publish.Parent().SpanID() != consume.SpanContext().SpanID() {
		t.Error("the dead letter is not parented to the failed consume span")
	}
	if len(dlq.msgs) != 1 {
		t.Fatalf("dead letters = %d", len(dlq.msgs))
	}
	if dump := logs.String() + fmt.Sprint(consume.Status(), consume.Events()); strings.Contains(dump, quoted) {
		t.Errorf("payload quoted: %s", dump)
	}
	trace := consume.SpanContext().TraceID().String()
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if !strings.Contains(line, trace) {
			t.Errorf("log line outside the message's trace: %s", line)
		}
	}
}
