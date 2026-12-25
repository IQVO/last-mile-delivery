package a2a_test

import (
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The skill span has a bounded name and never repeats client text.
func TestSkillSpansBoundClientText(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	w := newWire(t, newFixture(t).agentDeps())
	const secret = "client-chosen-text"
	w.skill(t, secret, nil)
	w.skill(t, "get_route", map[string]any{"routeId": secret})

	var names []string
	for _, s := range rec.Ended() {
		if !strings.HasPrefix(s.Name(), "a2a.skill") {
			continue
		}
		names = append(names, s.Name())
		if dump := fmt.Sprint(s.Attributes(), s.Events(), s.Status()); strings.Contains(dump, secret) {
			t.Errorf("%s repeats client text: %s", s.Name(), dump)
		}
	}
	if got := strings.Join(names, ","); got != "a2a.skill unknown,a2a.skill get_route" {
		t.Errorf("spans = %s", got)
	}
}
