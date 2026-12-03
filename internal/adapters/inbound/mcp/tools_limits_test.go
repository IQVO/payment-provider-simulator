package mcp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
)

// mint_test_token with limits mints a delegated test token: the token is still
// a pure function of (scenario, suffix), the limits are recorded under it and
// the REST use cases enforce them.
func TestMintTestTokenWithLimitsIsEnforcedByAuthorizeAndCapture(t *testing.T) {
	h := newHarness(t)
	args := map[string]any{
		"scenario": "approve", "suffix": "lim", "idempotencyKey": "m1",
		"limits": map[string]any{"currency": "EUR", "maxAmountMinor": 5000, "expiresInSeconds": 600},
	}
	out := h.ok(t, "mint_test_token", args)
	limits, _ := out["limits"].(map[string]any)
	if out["token"] != "tok_approve_lim" || limits["maxAmountMinor"] != float64(5000) || limits["currency"] != "EUR" ||
		limits["expiresAt"] != now.Add(10*time.Minute).Format(time.RFC3339) || out["replayed"] != false {
		t.Fatalf("mint = %v", out)
	}
	if again := h.ok(t, "mint_test_token", args); again["replayed"] != true || again["token"] != out["token"] {
		t.Fatalf("retry = %v", again)
	}

	ctx := context.Background()
	auth := func(key string, amount int64) (string, string) {
		a, err := usecases.Authorize{Deps: h.deps}.Execute(ctx, usecases.AuthorizeInput{
			Key: key, AmountMinor: amount, Currency: "EUR", PaymentMethodToken: "tok_approve_lim", Reference: "cs-1"})
		if err != nil {
			t.Fatal(err)
		}
		return a.ID, a.Code
	}
	if _, code := auth("a1", 5001); code != "TOKEN_LIMIT_EXCEEDED" {
		t.Fatalf("authorize above the maximum: code %q", code)
	}
	holdID, _ := auth("a2", 5000)
	c, err := usecases.Capture{Deps: h.deps}.Execute(ctx, usecases.HoldCommand{Key: "c1", HoldID: holdID, AmountMinor: 5001})
	if err != nil || c.Code != "TOKEN_LIMIT_EXCEEDED" || !strings.Contains(c.Detail, "maxAmountMinor") {
		t.Fatalf("capture 5001 = %+v, %v", c, err)
	}

	assertExplainShowsTheLimits(t, h, holdID)
}

// explain_payment shows the limits of the token the hold was placed with.
func assertExplainShowsTheLimits(t *testing.T, h *harness, holdID string) {
	t.Helper()
	ex := h.ok(t, "explain_payment", map[string]any{"authorizationId": holdID})
	tl, _ := ex["tokenLimits"].(map[string]any)
	if tl["maxAmountMinor"] != float64(5000) || tl["currency"] != "EUR" {
		t.Fatalf("explain tokenLimits = %v", ex["tokenLimits"])
	}
	if !strings.Contains(strings.Join(notesOf(ex), " "), "TOKEN_LIMIT_EXCEEDED") {
		t.Fatalf("explain notes do not mention the limit decision: %v", ex["notes"])
	}
}

func notesOf(ex map[string]any) []string {
	var out []string
	for _, n := range ex["notes"].([]any) {
		out = append(out, n.(string))
	}
	return out
}

func TestExplainPaymentOfAnUnlimitedTokenShowsNoLimits(t *testing.T) {
	h := newHarness(t)
	ex := h.ok(t, "explain_payment", map[string]any{"authorizationId": h.seedHold(t, "a", 1000)})
	if _, has := ex["tokenLimits"]; has {
		t.Fatalf("tokenLimits on a token without limits: %v", ex["tokenLimits"])
	}
}

func TestMintTestTokenWithLimitsRefusals(t *testing.T) {
	h := newHarness(t)
	for name, limits := range map[string]map[string]any{
		"empty":              {},
		"amount no currency": {"maxAmountMinor": 100},
		"bad currency":       {"currency": "eur"},
		"negative expiry":    {"currency": "EUR", "expiresInSeconds": -1},
	} {
		failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "idempotencyKey": "k-" + name, "limits": limits}, "validation-failed")
	}
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "decline", "idempotencyKey": "kd", "limits": map[string]any{"currency": "EUR"}}, "validation-failed")

	// The first mint fixes the limits of a token: other limits, or none, are refused.
	h.ok(t, "mint_test_token", map[string]any{"scenario": "approve", "suffix": "fix", "idempotencyKey": "f1", "limits": map[string]any{"currency": "EUR"}})
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "suffix": "fix", "idempotencyKey": "f2", "limits": map[string]any{"currency": "BRL"}}, "validation-failed")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "suffix": "fix", "idempotencyKey": "f3"}, "validation-failed")
}

func TestMintTestTokenForTheNewScenarios(t *testing.T) {
	h := newHarness(t)
	for scenario, token := range map[string]string{"insufficient-funds": "tok_insufficient-funds_s1", "authentication-denied": "tok_authentication-denied_s1"} {
		out := h.ok(t, "mint_test_token", map[string]any{"scenario": scenario, "suffix": "s1", "idempotencyKey": "k-" + scenario})
		if out["token"] != token || out["outcome"] != "declined" {
			t.Errorf("mint %s = %v", scenario, out)
		}
	}
}
