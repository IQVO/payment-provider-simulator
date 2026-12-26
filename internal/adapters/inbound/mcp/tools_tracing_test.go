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

// Every tool call gets one span; a failed call records the error slug on it,
// never the client-chosen text of the detail.
func TestToolSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	h := newHarness(t)
	const secret = "client-chosen-secret"
	for _, call := range []*sdk.CallToolParams{
		{Name: "list_scenarios"},
		{Name: "explain_payment", Arguments: map[string]any{"authorizationId": secret}},
	} {
		if _, err := h.session.CallTool(context.Background(), call); err != nil {
			t.Fatalf("call %s: %v", call.Name, err)
		}
	}

	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	ok, failed := spans[0], spans[1]
	if ok.Name() != "mcp.tool list_scenarios" || ok.Status().Code == codes.Error {
		t.Errorf("success span = %q %v", ok.Name(), ok.Status())
	}
	if failed.Name() != "mcp.tool explain_payment" || failed.Status().Code != codes.Error {
		t.Errorf("failure span = %q %v", failed.Name(), failed.Status())
	}
	if len(failed.Events()) != 1 || failed.Events()[0].Name != "exception" {
		t.Errorf("events = %v, want the recorded error", failed.Events())
	}
	dump := failed.Status().Description + fmt.Sprint(failed.Events(), failed.Attributes())
	if strings.Contains(dump, secret) {
		t.Errorf("span carries the client-chosen input: %s", dump)
	}
}
