package kafka

import (
	"context"
	"fmt"
	"strings"
	"testing"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/cloudevents"
)

// A decode error quotes the payload; the dead-letter headers must not.
func TestPublishDeadLetter_ErrorHeaderCarriesNoPayload(t *testing.T) {
	e, err := cloudevents.Decode([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"t","data":{"n":"s3cret"}}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	_, cause := decodeData[struct {
		N int `json:"n"`
	}](e)
	if cause == nil || !strings.Contains(cause.Error(), "s3cret") {
		t.Fatalf("the cause must quote the value, got %v", cause)
	}

	w := &capturingDLQ{}
	if err := publishDeadLetter(context.Background(), w, "t.dlq", kafkago.Message{Topic: "t"}, fmt.Errorf("%w: %w", errPoison, cause)); err != nil {
		t.Fatalf("publishDeadLetter: %v", err)
	}
	for _, h := range w.msgs[0].Headers {
		if strings.Contains(string(h.Value), "s3cret") {
			t.Errorf("header %s carries the payload: %s", h.Key, h.Value)
		}
	}
}

type capturingDLQ struct{ msgs []kafkago.Message }

func (w *capturingDLQ) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	w.msgs = append(w.msgs, msgs...)
	return nil
}

func (w *capturingDLQ) Close() error { return nil }
