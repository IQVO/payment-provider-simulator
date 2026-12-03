//go:build integration

package main

import (
	"context"
	"os"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/IQVO/payment-provider-simulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/clock"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/ids"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/postgres"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pgtest.Shutdown()
	os.Exit(code)
}

// The binary migrates a database itself (idempotently: pgtest's databases are
// already migrated, a second run must be a no-op), then reads a hold the REST
// use cases persisted, mints a token under an idempotency key, and the reads
// write nothing: only the mint adds a row, and only an idempotency record.
func TestMCPAgainstPostgres_ReadsWhatTheAPIWroteAndOnlyMintWrites(t *testing.T) {
	url := pgtest.URL(t) // a fresh, already migrated database
	ctx := context.Background()

	pool, err := postgres.NewPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	count := func(table string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}

	// Seed through the REST use cases (cmd/api's wiring).
	d := usecases.Deps{
		UoW: postgres.NewUnitOfWork(pool), Authorizations: postgres.NewAuthorizationRepository(pool),
		Idempotency: postgres.NewIdempotencyStore(pool), Clock: clock.System{}, IDs: ids.Generator{},
	}
	hold, err := usecases.Authorize{Deps: d}.Execute(ctx, usecases.AuthorizeInput{
		Key: "seed-auth", AmountMinor: 5000, Currency: "EUR", PaymentMethodToken: "tok_approve", Reference: "cs-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (usecases.Capture{Deps: d}).Execute(ctx, usecases.HoldCommand{Key: "seed-cap", HoldID: hold.ID, AmountMinor: 2000}); err != nil {
		t.Fatal(err)
	}

	deps, closeFn, err := buildDeps(ctx, quietLogger(), url, url)
	if err != nil {
		t.Fatalf("buildDeps: %v", err)
	}
	t.Cleanup(closeFn)

	ct, st := sdk.NewInMemoryTransports()
	ss, err := inboundmcp.NewServer(deps).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s = %+v, %v", name, res, err)
		}
		sc, _ := res.StructuredContent.(map[string]any)
		sc = plainJSON(t, sc) // numbers as float64 (go-sdk 1.9)
		return sc
	}

	holdsBefore, keysBefore := count("provider_authorizations"), count("idempotency_records")

	explained := call("explain_payment", map[string]any{"authorizationId": hold.ID})
	if explained["capturedMinor"] != 2000.0 || explained["remainingMinor"] != 3000.0 || len(explained["timeline"].([]any)) != 2 {
		t.Fatalf("explain_payment = %v", explained)
	}
	if list := call("list_scenarios", map[string]any{}); len(list["scenarios"].([]any)) != 4 {
		t.Fatalf("list_scenarios = %v", list)
	}
	if count("provider_authorizations") != holdsBefore || count("idempotency_records") != keysBefore {
		t.Fatal("a read tool wrote a row")
	}

	minted := call("mint_test_token", map[string]any{"scenario": "decline", "suffix": "pg-1", "idempotencyKey": "mint-1"})
	if minted["token"] != "tok_decline_pg-1" || minted["replayed"] != false {
		t.Fatalf("mint_test_token = %v", minted)
	}
	if again := call("mint_test_token", map[string]any{"scenario": "decline", "suffix": "pg-1", "idempotencyKey": "mint-1"}); again["replayed"] != true || again["token"] != minted["token"] {
		t.Fatalf("a retry with the same key = %v, want the same token replayed", again)
	}
	if count("provider_authorizations") != holdsBefore || count("idempotency_records") != keysBefore+1 {
		t.Fatalf("the mint must add exactly one idempotency record and no hold: holds %d->%d, keys %d->%d",
			holdsBefore, count("provider_authorizations"), keysBefore, count("idempotency_records"))
	}

	// The key is the REST key space: POST /tokens with the same key and the
	// same scenario would replay this answer; another request is refused.
	if _, err := (usecases.IssueToken{Deps: d}).Execute(ctx, usecases.IssueTokenInput{Key: "mint-1", Scenario: "approve"}); err == nil {
		t.Fatal("the key the MCP mint claimed must be refused for another request on REST")
	}
}
