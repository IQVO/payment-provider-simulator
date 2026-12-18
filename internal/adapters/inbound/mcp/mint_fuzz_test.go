package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/memory"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

// FuzzMintTestTokenArgs: whatever arguments a model sends to mint_test_token, the tool never panics and never
// answers an untyped "internal-error": it either refuses with a typed, slugged error or mints
// tok_<scenario>[_<suffix>] that reads back as the scenario, and the same call again is a replay of the same token.
func FuzzMintTestTokenArgs(f *testing.F) {
	f.Add("approve", "saga-7", "k1", true, "BRL", int64(5000), int64(60))
	f.Add("decline", "", "k2", false, "", int64(0), int64(0))
	f.Add("expire-early", "x", "k3", true, "", int64(1), int64(0))
	f.Add("", "", "", false, "", int64(0), int64(0))
	f.Add("approve", "4111111111111111", "k4", false, "", int64(0), int64(0))
	f.Add("approve", "a", "k5", true, "eur", int64(-1), int64(1<<40))
	f.Fuzz(func(t *testing.T, scenario, suffix, key string, withLimits bool, currency string, maxAmount, expiresIn int64) {
		store := memory.NewStore()
		clock := memory.NewClock(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))
		d := Deps{IssueToken: usecases.IssueToken{Deps: usecases.Deps{
			UoW: memory.NewUnitOfWork(store), Authorizations: memory.NewAuthorizations(store), TokenLimits: memory.NewTokenLimits(store),
			Idempotency: memory.NewIdempotency(store), Clock: clock, IDs: &memory.IDs{},
		}}}
		in := mintInput{Scenario: scenario, Suffix: suffix, IdempotencyKey: key}
		if withLimits {
			in.Limits = &limitsInput{Currency: currency, MaxAmountMinor: maxAmount, ExpiresInSeconds: expiresIn}
		}
		out, err := d.mintTestToken(context.Background(), in)
		if err != nil {
			if strings.HasPrefix(err.Error(), "internal-error") {
				t.Fatalf("mint_test_token(%+v) failed with an internal error: %v", in, err)
			}
			return
		}
		sc, err := providertoken.ScenarioOf(out.Token)
		if err != nil || string(sc) != out.Scenario || out.Token != providertoken.Issue(sc, suffix) {
			t.Fatalf("mint_test_token(%+v) = %+v, which does not read back as its scenario (%q, %v)", in, out, sc, err)
		}
		again, err := d.mintTestToken(context.Background(), in)
		if err != nil || !again.Replayed || again.Token != out.Token {
			t.Fatalf("the same call again = %+v, %v; want a replay of %q", again, err, out.Token)
		}
	})
}
