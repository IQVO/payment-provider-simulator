package mcp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

// list_scenarios answers the domain's vocabulary: one entry per scenario of
// providertoken.All, in that order, with the text the domain owns.
func TestListScenariosReadsTheDomainVocabulary(t *testing.T) {
	h := newHarness(t)
	out := h.ok(t, "list_scenarios", map[string]any{})
	if out["tokenFormat"] != "tok_<scenario>[_<suffix>]" {
		t.Errorf("tokenFormat = %v", out["tokenFormat"])
	}
	if rule, _ := out["suffixRule"].(string); !strings.Contains(rule, "32") || !strings.Contains(rule, "12 digits") {
		t.Errorf("suffixRule = %q, want the length and digit limits of providertoken.ValidateSuffix", rule)
	}
	list, _ := out["scenarios"].([]any)
	all := providertoken.All()
	if len(list) != len(all) {
		t.Fatalf("scenarios = %d, want %d (providertoken.All)", len(list), len(all))
	}
	for i, sc := range all {
		checkScenarioEntry(t, sc, list[i].(map[string]any))
	}
	early := list[3].(map[string]any)
	if early["name"] != "expire-early" || early["holdValiditySeconds"] != float64((5*time.Minute).Seconds()) {
		t.Errorf("expire-early = %v, want a 300 s hold", early)
	}
}

// checkScenarioEntry compares one list_scenarios entry with what the domain says
// about the scenario.
func checkScenarioEntry(t *testing.T, sc providertoken.Scenario, got map[string]any) {
	t.Helper()
	if got["name"] != string(sc) || got["description"] != sc.Description() || got["outcome"] != string(sc.Outcome()) ||
		got["exampleToken"] != providertoken.Issue(sc, "") {
		t.Errorf("scenario = %v, want the domain's %s", got, sc)
	}
	_, hasValidity := got["holdValiditySeconds"]
	if want := sc.Outcome() == providertoken.OutcomeHold; hasValidity != want {
		t.Errorf("%s: holdValiditySeconds present = %v, want %v", sc, hasValidity, want)
	}
	if code, has := got["declineCode"]; has != (sc.Outcome() == providertoken.OutcomeDeclined) || (has && code != sc.DeclineCode()) {
		t.Errorf("%s: declineCode = %v", sc, code)
	}
}

// explain_payment lists the hold, then the captures and refunds in order, with
// the remaining amount.
func TestExplainPaymentReadsTheHoldAndItsMovements(t *testing.T) {
	h := newHarness(t)
	id := h.seedHold(t, "auth-1", 5000)
	ctx := context.Background()
	hold := func(amount int64, key string) usecases.HoldCommand {
		return usecases.HoldCommand{Key: key, HoldID: id, AmountMinor: amount}
	}
	h.clock.Advance(time.Minute)
	if _, err := (usecases.Capture{Deps: h.deps}).Execute(ctx, hold(2000, "cap-1")); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	if _, err := (usecases.Capture{Deps: h.deps}).Execute(ctx, hold(1000, "cap-2")); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	if _, err := (usecases.Refund{Deps: h.deps}).Execute(ctx, hold(500, "ref-1")); err != nil {
		t.Fatal(err)
	}

	out := h.ok(t, "explain_payment", map[string]any{"authorizationId": id})
	want := map[string]any{
		"authorizationId": id, "status": "AUTHORIZED", "scenario": "approve", "reference": "cs-1", "currency": "EUR",
		"heldMinor": 5000.0, "capturedMinor": 3000.0, "refundedMinor": 500.0, "remainingMinor": 2000.0, "refundableMinor": 2500.0,
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("%s = %v, want %v", k, out[k], v)
		}
	}
	if out["createdAt"] != now.Format(time.RFC3339) || out["expiresAt"] != now.Add(providertoken.DefaultHoldValidity).Format(time.RFC3339) {
		t.Errorf("createdAt/expiresAt = %v / %v", out["createdAt"], out["expiresAt"])
	}
	timeline, _ := out["timeline"].([]any)
	wantKinds := []string{"HOLD_PLACED", "CAPTURE", "CAPTURE", "REFUND"}
	wantAmounts := []float64{0, 2000, 1000, 500}
	if len(timeline) != len(wantKinds) {
		t.Fatalf("timeline = %v, want %d steps", timeline, len(wantKinds))
	}
	checkTimeline(t, timeline, wantKinds, wantAmounts)
	if notes, _ := out["notes"].([]any); len(notes) == 0 || !strings.Contains(notes[0].(string), "2000") {
		t.Errorf("notes = %v, want the remaining amount explained", out["notes"])
	}
}

// checkTimeline requires the steps to be numbered from 1, of the given kinds and
// amounts, and in chronological order.
func checkTimeline(t *testing.T, timeline []any, kinds []string, amounts []float64) {
	t.Helper()
	var prev string
	for i, raw := range timeline {
		step := raw.(map[string]any)
		if step["step"] != float64(i+1) || step["kind"] != kinds[i] {
			t.Errorf("step %d = %v, want kind %s", i+1, step, kinds[i])
		}
		if amount, _ := step["amountMinor"].(float64); amount != amounts[i] {
			t.Errorf("step %d amount = %v, want %v", i+1, step["amountMinor"], amounts[i])
		}
		at, _ := step["at"].(string)
		if at < prev {
			t.Errorf("step %d at %s is before the previous step %s: the timeline is not in order", i+1, at, prev)
		}
		prev = at
	}
}

// A reauthorization supersedes the hold: the old id explains the pointer to
// the new one, and the new hold explains itself.
func TestExplainPaymentFollowsAReauthorization(t *testing.T) {
	h := newHarness(t)
	id := h.seedHoldWith(t, "auth-1", "tok_expire-early", 4000)
	h.clock.Advance(time.Minute)
	a, err := usecases.Reauthorize{Deps: h.deps}.Execute(context.Background(), usecases.HoldCommand{Key: "re-1", HoldID: id, AmountMinor: 4000})
	if err != nil {
		t.Fatal(err)
	}

	old := h.ok(t, "explain_payment", map[string]any{"authorizationId": id})
	if old["status"] != "SUPERSEDED" || old["supersededBy"] != a.ID {
		t.Fatalf("old hold = %v, want SUPERSEDED by %s", old, a.ID)
	}
	timeline := old["timeline"].([]any)
	last := timeline[len(timeline)-1].(map[string]any)
	if last["kind"] != "REAUTHORIZED" || last["supersededBy"] != a.ID {
		t.Errorf("last step = %v, want REAUTHORIZED pointing at %s", last, a.ID)
	}
	fresh := h.ok(t, "explain_payment", map[string]any{"authorizationId": a.ID})
	if fresh["status"] != "AUTHORIZED" || fresh["remainingMinor"] != 4000.0 {
		t.Errorf("new hold = %v", fresh)
	}
}

// Closed holds explain why nothing is left: fully captured, and voided.
func TestExplainPaymentClosedHolds(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	captured := h.seedHold(t, "auth-1", 1000)
	if _, err := (usecases.Capture{Deps: h.deps}).Execute(ctx, usecases.HoldCommand{Key: "c", HoldID: captured, AmountMinor: 1000}); err != nil {
		t.Fatal(err)
	}
	voided := h.seedHold(t, "auth-2", 1000)
	if _, err := (usecases.Void{Deps: h.deps}).Execute(ctx, usecases.HoldCommand{Key: "v", HoldID: voided}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{captured: "CAPTURED", voided: "VOIDED"} {
		out := h.ok(t, "explain_payment", map[string]any{"authorizationId": id})
		if out["status"] != want || out["remainingMinor"] != 0.0 {
			t.Errorf("%s = %v, want %s with nothing remaining", id, out, want)
		}
		if notes, _ := out["notes"].([]any); len(notes) == 0 {
			t.Errorf("%s has no notes", id)
		}
	}
}

func TestExplainPaymentRefusals(t *testing.T) {
	h := newHarness(t)
	failWith(t, h.session, "explain_payment", map[string]any{"authorizationId": "hold_nope"}, "not-found")
	for _, bad := range []string{"", "4111111111111111", "tok_approve", "hold_" + strings.Repeat("a", 80), "hold_\x00x", "hold_a b"} {
		failWith(t, h.session, "explain_payment", map[string]any{"authorizationId": bad}, "validation-failed")
	}
}

// mint_test_token returns the token the domain constructor builds, and the
// same arguments always give the same token.
func TestMintTestTokenIsDeterministic(t *testing.T) {
	h := newHarness(t)
	for _, tc := range []struct {
		args    map[string]any
		want    string
		outcome string
	}{
		{map[string]any{"scenario": "approve", "idempotencyKey": "m1"}, "tok_approve", "hold"},
		{map[string]any{"scenario": "decline", "suffix": "saga-7", "idempotencyKey": "m2"}, "tok_decline_saga-7", "declined"},
		{map[string]any{"scenario": "timeout", "idempotencyKey": "m3"}, "tok_timeout", "timeout"},
		{map[string]any{"scenario": "expire-early", "suffix": "x", "idempotencyKey": "m4"}, "tok_expire-early_x", "hold"},
	} {
		out := h.ok(t, "mint_test_token", tc.args)
		if out["token"] != tc.want || out["scenario"] != tc.args["scenario"] || out["outcome"] != tc.outcome || out["replayed"] != false {
			t.Errorf("mint %v = %v, want token %s outcome %s", tc.args, out, tc.want, tc.outcome)
		}
		sc, err := providertoken.ScenarioOf(out["token"].(string))
		if err != nil || string(sc) != tc.args["scenario"] {
			t.Errorf("the minted token %v does not read back as %v: %v", out["token"], tc.args["scenario"], err)
		}
		again := h.ok(t, "mint_test_token", tc.args)
		if again["token"] != tc.want || again["replayed"] != true {
			t.Errorf("retry with the same key = %v, want the same token replayed", again)
		}
	}
}

// The minted token drives the REST authorize path to the outcome list_scenarios
// promised: tokens from the MCP surface are the tokens of the REST surface.
func TestMintedTokenAuthorizesLikeAnyToken(t *testing.T) {
	h := newHarness(t)
	token := h.ok(t, "mint_test_token", map[string]any{"scenario": "decline", "suffix": "e2e", "idempotencyKey": "m1"})["token"].(string)
	a, err := usecases.Authorize{Deps: h.deps}.Execute(context.Background(), usecases.AuthorizeInput{
		Key: "a1", AmountMinor: 100, Currency: "EUR", PaymentMethodToken: token, Reference: "cs-9",
	})
	if err != nil || a.Code != providertoken.DeclineCode {
		t.Fatalf("authorize with the minted token = %+v, %v; want the decline", a, err)
	}
}

func TestMintTestTokenRefusals(t *testing.T) {
	h := newHarness(t)
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "bogus", "idempotencyKey": "k"}, "validation-failed")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "", "idempotencyKey": "k"}, "validation-failed")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "suffix": "UPPER", "idempotencyKey": "k"}, "validation-failed")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "suffix": "4111111111111111", "idempotencyKey": "k"}, "validation-failed")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "idempotencyKey": ""}, "idempotency-key-required")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "idempotencyKey": "bad\nkey"}, "idempotency-key-invalid")
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "approve", "idempotencyKey": strings.Repeat("k", 129)}, "idempotency-key-invalid")

	// The same key with other arguments is another request.
	h.ok(t, "mint_test_token", map[string]any{"scenario": "approve", "idempotencyKey": "same"})
	failWith(t, h.session, "mint_test_token", map[string]any{"scenario": "decline", "idempotencyKey": "same"}, "idempotency-key-reused")
	// A refusal claimed nothing: the key of a refused request is still free.
	h.ok(t, "mint_test_token", map[string]any{"scenario": "approve", "suffix": "ok", "idempotencyKey": "k"})
}

// An error that is not one of the catalogue's is reported generically: no
// infrastructure detail reaches the model.
func TestUnexpectedErrorsAreGeneric(t *testing.T) {
	session := connectSession(t, inboundmcpDepsFailing())
	failWith(t, session, "explain_payment", map[string]any{"authorizationId": "hold_1"}, "internal-error")
	res := call(t, session, "explain_payment", map[string]any{"authorizationId": "hold_1"})
	if strings.Contains(text(res), "postgres://") {
		t.Errorf("the error leaked infrastructure detail: %s", text(res))
	}
	failWith(t, session, "mint_test_token", map[string]any{"scenario": "approve", "idempotencyKey": "k"}, "internal-error")
}
