package usecases_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

func (r *rig) mintLimited(t *testing.T, key, scenario string, suffix *string, l providertoken.Limits) (views.Answer, error) {
	t.Helper()
	return usecases.IssueToken{Deps: r.deps}.Execute(context.Background(), usecases.IssueTokenInput{Key: key, Scenario: scenario, Suffix: suffix, Limits: &l})
}

func (r *rig) authorizeIn(t *testing.T, key, token, currency string, amount int64) views.Answer {
	t.Helper()
	a, err := usecases.Authorize{Deps: r.deps}.Execute(context.Background(), usecases.AuthorizeInput{
		Key: key, AmountMinor: amount, Currency: currency, PaymentMethodToken: token, Reference: "cs-1",
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	return a
}

func TestNewDecliningScenariosAnswerTheirOwnFinalCode(t *testing.T) {
	for token, code := range map[string]string{
		"tok_decline":                 "CARD_DECLINED",
		"tok_insufficient-funds":      "INSUFFICIENT_FUNDS",
		"tok_insufficient-funds_x":    "INSUFFICIENT_FUNDS",
		"tok_authentication-denied":   "AUTHENTICATION_DENIED",
		"tok_authentication-denied_y": "AUTHENTICATION_DENIED",
	} {
		r := newRig()
		a := r.authorize(t, "k", token, 500)
		if a.Kind != views.KindDeclined || a.Code != code || a.Detail != "" {
			t.Errorf("%s = %+v, want a declined answer with code %s", token, a, code)
		}
		if b := r.authorize(t, "k", token, 500); b != replayOf(a) {
			t.Errorf("%s: a replay must return the stored decline, got %+v", token, b)
		}
		if _, err := (usecases.Authorize{Deps: r.deps}).Execute(context.Background(), usecases.AuthorizeInput{
			Key: "k0", AmountMinor: 0, Currency: "EUR", PaymentMethodToken: token, Reference: "cs-1"}); !errors.Is(err, shared.ErrValidation) {
			t.Errorf("%s: a zero amount err = %v, want validation", token, err)
		}
	}
}

func TestMintWithLimitsRecordsThemAndEchoesThem(t *testing.T) {
	r := newRig()
	a, err := r.mintLimited(t, "m1", "approve", strp("lim"), providertoken.Limits{Currency: "BRL", MaxAmountMinor: 5000, ExpiresInSeconds: 600})
	if err != nil {
		t.Fatal(err)
	}
	if a.Token != "tok_approve_lim" || a.Limits == nil || a.Limits.MaxAmountMinor != 5000 || a.Limits.Currency != "BRL" ||
		!a.Limits.ExpiresAt.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("answer = %+v limits %+v", a, a.Limits)
	}
	// Same key and arguments: the stored answer, replayed.
	again, err := r.mintLimited(t, "m1", "approve", strp("lim"), providertoken.Limits{Currency: "BRL", MaxAmountMinor: 5000, ExpiresInSeconds: 600})
	if err != nil || !again.Replayed || again.Token != a.Token || again.Limits.ExpiresAt != a.Limits.ExpiresAt {
		t.Fatalf("replay = %+v, %v", again, err)
	}
	// Same key, other limits: a different request.
	if _, err := r.mintLimited(t, "m1", "approve", strp("lim"), providertoken.Limits{Currency: "BRL", MaxAmountMinor: 9000, ExpiresInSeconds: 600}); !errors.Is(err, usecases.ErrIdempotencyKeyReused) {
		t.Fatalf("same key other limits err = %v", err)
	}
}

func TestMintedLimitsAreFixedByTheFirstMintOfTheToken(t *testing.T) {
	r := newRig()
	first, err := r.mintLimited(t, "m1", "approve", strp("fix"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 100, ExpiresInSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(30 * time.Second)
	// The same limits under a new key return the same token with the FIRST expiry.
	again, err := r.mintLimited(t, "m2", "approve", strp("fix"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 100, ExpiresInSeconds: 60})
	if err != nil || again.Token != first.Token || !again.Limits.ExpiresAt.Equal(first.Limits.ExpiresAt) || again.Replayed {
		t.Fatalf("second mint = %+v, %v; want the first expiry %v", again, err, first.Limits.ExpiresAt)
	}
	// Other limits for the same token are refused, and so is minting it bare.
	if _, err := r.mintLimited(t, "m3", "approve", strp("fix"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 200, ExpiresInSeconds: 60}); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("other limits err = %v, want validation", err)
	}
	if _, err := (usecases.IssueToken{Deps: r.deps}).Execute(context.Background(), usecases.IssueTokenInput{Key: "m4", Scenario: "approve", Suffix: strp("fix")}); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("minting a limited token bare err = %v, want validation", err)
	}
	// A refused request stored its refusal (validation-failed is FINAL) but changed no limit.
	if a := r.authorizeIn(t, "a1", first.Token, "EUR", 100); a.Kind != views.KindHold {
		t.Fatalf("the first limits must still hold: %+v", a)
	}
}

func TestMintRefusesNonsenseLimitsBeforeClaimingTheKey(t *testing.T) {
	r := newRig()
	for name, in := range map[string]struct {
		scenario string
		l        providertoken.Limits
	}{
		"empty":              {"approve", providertoken.Limits{}},
		"amount no currency": {"approve", providertoken.Limits{MaxAmountMinor: 5}},
		"decline scenario":   {"decline", providertoken.Limits{Currency: "EUR"}},
		"timeout scenario":   {"timeout", providertoken.Limits{Currency: "EUR"}},
	} {
		if _, err := r.mintLimited(t, "k", in.scenario, strp("x"), in.l); !errors.Is(err, shared.ErrValidation) {
			t.Errorf("%s: err = %v, want validation", name, err)
		}
	}
	// The key was never claimed: the same key still mints a plain token.
	if a, err := (usecases.IssueToken{Deps: r.deps}).Execute(context.Background(), usecases.IssueTokenInput{Key: "k", Scenario: "approve", Suffix: strp("x")}); err != nil || a.Token != "tok_approve_x" || a.Limits != nil {
		t.Fatalf("plain mint under the same key = %+v, %v", a, err)
	}
}

func TestAuthorizeEnforcesTheLimitsOfADelegatedToken(t *testing.T) {
	r := newRig()
	tok, _ := r.mintLimited(t, "m", "approve", strp("a"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 5000, ExpiresInSeconds: 60})
	ok := r.authorizeIn(t, "k1", tok.Token, "EUR", 5000)
	if ok.Kind != views.KindHold {
		t.Fatalf("at the ceiling = %+v", ok)
	}
	over := r.authorizeIn(t, "k2", tok.Token, "EUR", 5001)
	if over.Kind != views.KindDeclined || over.Code != "TOKEN_LIMIT_EXCEEDED" || !strings.Contains(over.Detail, "maxAmountMinor") {
		t.Fatalf("over the ceiling = %+v", over)
	}
	other := r.authorizeIn(t, "k3", tok.Token, "BRL", 10)
	if other.Code != "TOKEN_LIMIT_EXCEEDED" || !strings.Contains(other.Detail, "currency") {
		t.Fatalf("another currency = %+v", other)
	}
	r.clock.Advance(61 * time.Second)
	late := r.authorizeIn(t, "k4", tok.Token, "EUR", 10)
	if late.Code != "TOKEN_LIMIT_EXCEEDED" || !strings.Contains(late.Detail, "expiresAt") {
		t.Fatalf("after the expiry = %+v", late)
	}
	// The decline is stored and replays byte for byte, the detail included.
	if again := r.authorizeIn(t, "k4", tok.Token, "EUR", 10); again != replayOf(late) {
		t.Fatalf("replay = %+v, want %+v", again, late)
	}
}

func TestAuthorizeValidatesBeforeTheLimits(t *testing.T) {
	r := newRig()
	tok, _ := r.mintLimited(t, "m", "approve", strp("v"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 5000})
	_, err := usecases.Authorize{Deps: r.deps}.Execute(context.Background(), usecases.AuthorizeInput{
		Key: "k", AmountMinor: 0, Currency: "EUR", PaymentMethodToken: tok.Token, Reference: "cs-1"})
	if !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("zero amount on a limited token err = %v, want validation", err)
	}
}

func TestCaptureAndReauthorizeEnforceTheLimitsBeforeTheHoldRules(t *testing.T) {
	r := newRig()
	tok, _ := r.mintLimited(t, "m", "approve", strp("c"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 5000, ExpiresInSeconds: 3600})
	hold := r.authorizeIn(t, "a", tok.Token, "EUR", 5000)
	ctx := context.Background()
	cmd := func(key string, amount int64) usecases.HoldCommand {
		return usecases.HoldCommand{Key: key, HoldID: hold.ID, AmountMinor: amount}
	}
	// 5001 would also be an over-capture; the limit answers first, nothing is captured.
	d, err := usecases.Capture{Deps: r.deps}.Execute(ctx, cmd("c1", 5001))
	if err != nil || d.Kind != views.KindDeclined || d.Code != "TOKEN_LIMIT_EXCEEDED" || !strings.Contains(d.Detail, "maxAmountMinor") {
		t.Fatalf("capture 5001 = %+v, %v", d, err)
	}
	if h, _ := (usecases.GetAuthorization{Deps: r.deps}).Execute(ctx, hold.ID); h.CapturedMinor != 0 || h.TokenLimits == nil || h.TokenLimits.MaxAmountMinor != 5000 {
		t.Fatalf("hold after the refused capture = %+v", h)
	}
	if c, err := (usecases.Capture{Deps: r.deps}).Execute(ctx, cmd("c2", 2000)); err != nil || c.Kind != views.KindMovement {
		t.Fatalf("capture 2000 = %+v, %v", c, err)
	}
	// Within the token's limits but over the hold: the hold rule answers (409).
	if _, err := (usecases.Capture{Deps: r.deps}).Execute(ctx, cmd("c3", 4000)); err == nil {
		t.Fatal("capture 4000 over the 3000 left must still be an over-capture")
	}
	rd, err := usecases.Reauthorize{Deps: r.deps}.Execute(ctx, cmd("r1", 5001))
	if err != nil || rd.Code != "TOKEN_LIMIT_EXCEEDED" {
		t.Fatalf("reauthorize 5001 = %+v, %v", rd, err)
	}
	if h, _ := (usecases.GetAuthorization{Deps: r.deps}).Execute(ctx, hold.ID); h.Status != "AUTHORIZED" {
		t.Fatalf("a refused reauthorization must leave the hold as it was: %s", h.Status)
	}
}

// Past the token's expiry every capture is refused; a refund and a void are not.
func TestAfterTheExpiryCaptureIsRefusedButReleasingMoneyIsNot(t *testing.T) {
	r := newRig()
	tok, _ := r.mintLimited(t, "m", "approve", strp("e"), providertoken.Limits{Currency: "EUR", MaxAmountMinor: 5000, ExpiresInSeconds: 3600})
	hold := r.authorizeIn(t, "a", tok.Token, "EUR", 5000)
	ctx := context.Background()
	cmd := func(key string, amount int64) usecases.HoldCommand {
		return usecases.HoldCommand{Key: key, HoldID: hold.ID, AmountMinor: amount}
	}
	if _, err := (usecases.Capture{Deps: r.deps}).Execute(ctx, cmd("c0", 1000)); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Hour)
	late, _ := usecases.Capture{Deps: r.deps}.Execute(ctx, cmd("c4", 100))
	if late.Code != "TOKEN_LIMIT_EXCEEDED" || !strings.Contains(late.Detail, "expiresAt") {
		t.Fatalf("late capture = %+v", late)
	}
	if rf, err := (usecases.Refund{Deps: r.deps}).Execute(ctx, cmd("f1", 500)); err != nil || rf.Kind != views.KindMovement {
		t.Fatalf("refund after the expiry = %+v, %v", rf, err)
	}
	if v, err := (usecases.Void{Deps: r.deps}).Execute(ctx, usecases.HoldCommand{Key: "v1", HoldID: hold.ID}); err != nil {
		t.Fatalf("void after the expiry = %+v, %v", v, err)
	}
}

func TestAHoldOfAnUnlimitedTokenIsNeverChecked(t *testing.T) {
	r := newRig()
	hold := r.authorize(t, "a", "tok_approve", 100000)
	if h, _ := (usecases.GetAuthorization{Deps: r.deps}).Execute(context.Background(), hold.ID); h.TokenLimits != nil {
		t.Fatalf("limits = %+v on a token without any", h.TokenLimits)
	}
	r.clock.Advance(24 * time.Hour)
	if c, err := (usecases.Capture{Deps: r.deps}).Execute(context.Background(), usecases.HoldCommand{Key: "c", HoldID: hold.ID, AmountMinor: 100000}); err != nil || c.Kind != views.KindMovement {
		t.Fatalf("capture = %+v, %v", c, err)
	}
}
