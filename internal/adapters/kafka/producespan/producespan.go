// Package producespan is the producer span of every message this service
// publishes: the outbox relay and the dead-letter writers.
package producespan

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/claudioed/last-mile-delivery/internal/adapters/kafka/producespan"

// Start begins the "<topic> publish" producer span of msg and replaces the
// W3C context in msg.Headers with the span's, so the consumer parents on it.
// The span's parent is the span on ctx (the failed consume span of a dead
// letter), else the context stored in the headers (the outbox row).
// msg.Headers is copied, never mutated in place. Call the returned function
// with the write's error.
func Start(ctx context.Context, msg *kafkago.Message) func(error) {
	carrier := &headerCarrier{headers: append([]kafkago.Header(nil), msg.Headers...)}
	if !trace.SpanContextFromContext(ctx).IsValid() {
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	ctx, span := otel.Tracer(tracerName).Start(ctx, msg.Topic+" publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("publish"),
		),
	)
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	msg.Headers = carrier.headers
	return func(err error) {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "kafka write failed")
		}
		span.End()
	}
}

type headerCarrier struct{ headers []kafkago.Header }

var _ propagation.TextMapCarrier = (*headerCarrier)(nil)

func (c *headerCarrier) Get(key string) string {
	for _, h := range c.headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

// Set replaces the header named key, or appends it.
func (c *headerCarrier) Set(key, value string) {
	for i := range c.headers {
		if c.headers[i].Key == key {
			c.headers[i].Value = []byte(value)
			return
		}
	}
	c.headers = append(c.headers, kafkago.Header{Key: key, Value: []byte(value)})
}

func (c *headerCarrier) Keys() []string {
	keys := make([]string, 0, len(c.headers))
	for _, h := range c.headers {
		keys = append(keys, h.Key)
	}
	return keys
}
