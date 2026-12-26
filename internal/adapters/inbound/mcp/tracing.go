package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// tracerName is the OTel instrumentation scope of the MCP tool spans.
const tracerName = "github.com/claudioed/last-mile-delivery/internal/adapters/inbound/mcp"

// toolCallMethod is the JSON-RPC method of a tool invocation.
const toolCallMethod = "tools/call"

// spanToolName bounds the span name: the tool name is chosen by the client, so
// anything not registered is reported as "unknown".
func spanToolName(name string) string {
	switch name {
	case "list_waves", "get_wave_stops", "get_route":
		return name
	default:
		return "unknown"
	}
}

// traceToolCalls gives every tools/call one "mcp.tool <name>" span, including
// the calls the SDK refuses before a handler runs. A failure marks the span
// without its text, which quotes client input.
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != toolCallMethod {
			return next(ctx, method, req)
		}
		name := "unknown"
		if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
			name = spanToolName(params.Name)
		}
		ctx, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool "+name)
		defer span.End()
		span.SetAttributes(attribute.String("mcp.tool.name", name))

		res, err := next(ctx, method, req)
		if result, ok := res.(*mcp.CallToolResult); err != nil || (ok && result != nil && result.IsError) {
			span.AddEvent("exception")
			span.SetStatus(codes.Error, "tool call failed")
		}
		return res, err
	}
}
