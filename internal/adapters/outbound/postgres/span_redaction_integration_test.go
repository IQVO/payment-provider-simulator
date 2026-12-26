//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/postgres"
	"github.com/IQVO/payment-provider-simulator/internal/testing/pgtest"
)

// Postgres error texts quote values; query spans must not carry them.
func TestQuerySpansNeverCarryErrorText(t *testing.T) {
	ctx := context.Background()
	url := pgtest.URL(t)
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	for name, open := range map[string]func(context.Context, string) (*pgxpool.Pool, error){
		"read-write": postgres.NewPool,
		"read-only":  postgres.NewReadOnlyPool,
	} {
		rec.Reset()
		pool, err := open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		c, parent := otel.Tracer("test").Start(ctx, "parent")
		var n int
		err = pool.QueryRow(c, "SELECT CAST($1::text AS int)", "s3cret").Scan(&n)
		parent.End()
		if err == nil || !strings.Contains(err.Error(), "s3cret") {
			t.Fatalf("%s: want a quoting Postgres error, got %v", name, err)
		}
		assertRedacted(t, name, rec.Ended())
	}
}

func assertRedacted(t *testing.T, name string, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	keptState := false
	for _, s := range spans {
		out := s.Status().Description + fmt.Sprint(s.Attributes())
		for _, ev := range s.Events() {
			out += fmt.Sprint(ev.Attributes)
		}
		if strings.Contains(out, "s3cret") {
			t.Errorf("%s: span %s carries the value: %s", name, s.Name(), out)
		}
		keptState = keptState || strings.Contains(out, "22P02")
	}
	if !keptState {
		t.Errorf("%s: the failed query span lost the SQLSTATE", name)
	}
}
