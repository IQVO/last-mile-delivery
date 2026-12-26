package mcp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Every tools/call gets one span with a bounded name; a failure marks it
// without repeating client text.
func TestToolCallsAreTraced(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	session := newHarness(t).session
	const secret = "client-chosen-text"
	for _, p := range []*sdk.CallToolParams{
		{Name: "get_route", Arguments: map[string]any{"routeId": secret}},
		{Name: secret},
	} {
		_, _ = session.CallTool(context.Background(), p)
	}

	spans := rec.Ended()
	if len(spans) != 2 || spans[0].Name() != "mcp.tool get_route" || spans[1].Name() != "mcp.tool unknown" {
		t.Fatalf("spans = %v", spans)
	}
	for _, s := range spans {
		if s.Status().Code != codes.Error {
			t.Errorf("%s status = %v, want Error", s.Name(), s.Status())
		}
		if dump := fmt.Sprint(s.Attributes(), s.Events(), s.Status()); strings.Contains(dump, secret) {
			t.Errorf("%s repeats client text: %s", s.Name(), dump)
		}
	}
}
