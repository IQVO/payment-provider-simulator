//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/postgres"
	"github.com/IQVO/payment-provider-simulator/internal/application/ports"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/testing/pgtest"
)

// The read-only pool is what the MCP L1 tools read through: every session of
// it defaults to a READ ONLY transaction, so a write is refused by Postgres
// itself (SQLSTATE 25006), not by a convention.
func TestReadOnlyPoolRefusesWrites(t *testing.T) {
	ctx := context.Background()
	url := pgtest.URL(t)
	ro, err := postgres.NewReadOnlyPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)

	for _, stmt := range []string{
		`INSERT INTO idempotency_records (operation, key, fingerprint) VALUES ('x', 'y', 'z')`,
		`DELETE FROM provider_authorizations`,
		`CREATE TABLE sneaky (id int)`,
	} {
		_, err := ro.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
			t.Errorf("%q on the read-only pool = %v, want SQLSTATE 25006 read_only_sql_transaction", stmt, err)
		}
	}
	var on string
	if err := ro.QueryRow(ctx, `SHOW default_transaction_read_only`).Scan(&on); err != nil || on != "on" {
		t.Fatalf("default_transaction_read_only = %q, %v; want on", on, err)
	}
	var timeout string
	if err := ro.QueryRow(ctx, `SHOW statement_timeout`).Scan(&timeout); err != nil || timeout != "5s" {
		t.Fatalf("statement_timeout = %q, %v; want 5s", timeout, err)
	}
}

// The authorization repository reads through the read-only pool exactly what
// the write pool stored, and an unknown id is ports.ErrNotFound.
func TestReadOnlyPoolReadsWhatTheWritePoolStored(t *testing.T) {
	ctx := context.Background()
	url := pgtest.URL(t)
	rw, err := postgres.NewPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rw.Close)
	ro, err := postgres.NewReadOnlyPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)

	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	hold, err := providerauth.Authorize("hold_ro1", providertoken.Approve, "cs-1", "EUR", 5000, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := hold.Capture("capture_1", 2000, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewAuthorizationRepository(rw).Save(ctx, hold); err != nil {
		t.Fatal(err)
	}

	got, err := postgres.NewAuthorizationRepository(ro).Get(ctx, "hold_ro1")
	if err != nil || got.CapturedMinor() != 2000 || got.RemainingMinor() != 3000 || len(got.Movements()) != 1 {
		t.Fatalf("read through the read-only pool = %+v, %v", got, err)
	}
	if _, err := postgres.NewAuthorizationRepository(ro).Get(ctx, "hold_nope"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("unknown hold err = %v, want ErrNotFound", err)
	}
}
