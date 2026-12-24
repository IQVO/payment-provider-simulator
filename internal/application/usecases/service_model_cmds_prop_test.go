package usecases_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/application/ports"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// The commands of the service model: one generator per use case, each returning a request whose expectation
// is evaluated against the model when it is sent.

func svcNone() (string, error) { return "", nil }

func svcUpperISO(c string) bool {
	if len(c) != 3 {
		return false
	}
	for i := range len(c) {
		if c[i] < 'A' || c[i] > 'Z' {
			return false
		}
	}
	return true
}

// svcScenarioOf reads a token the documented way: tok_<scenario> or tok_<scenario>_<anything>; anything else
// (a card number included) is refused.
func svcScenarioOf(token string) (providertoken.Scenario, bool) {
	for _, sc := range []string{"approve", "decline", "timeout", "expire-early", "insufficient-funds", "authentication-denied"} {
		if token == "tok_"+sc || strings.HasPrefix(token, "tok_"+sc+"_") {
			return providertoken.Scenario(sc), true
		}
	}
	return "", false
}

// svcDeclineCode is the documented final code of each declining scenario ("" for the others).
func svcDeclineCode(sc providertoken.Scenario) string {
	return map[providertoken.Scenario]string{
		"decline": "CARD_DECLINED", "insufficient-funds": "INSUFFICIENT_FUNDS", "authentication-denied": "AUTHENTICATION_DENIED",
	}[sc]
}

func (h *svcHarness) limitsView(token string) *views.TokenLimits {
	l, ok := h.limits[token]
	if !ok {
		return nil
	}
	return svcLimitsAnswer(l)
}

// --- mint -----------------------------------------------------------------------------------------------

type svcLimitChoice struct {
	limits *providertoken.Limits
	valid  bool
}

// svcCeiling is the amount ceiling of the limited tokens the model mints.
const svcCeiling int64 = 20

var svcLimitChoices = []svcLimitChoice{
	{nil, true}, {nil, true},
	{&providertoken.Limits{Currency: "EUR", MaxAmountMinor: svcCeiling}, true},
	{&providertoken.Limits{ExpiresInSeconds: 600}, true},
	{&providertoken.Limits{Currency: "USD"}, true},
	{&providertoken.Limits{}, false},                  // empty limits
	{&providertoken.Limits{MaxAmountMinor: 5}, false}, // a ceiling without its currency
}

func (h *svcHarness) mint(t *rapid.T) { h.send(t, h.genMint(t, h.key(t))) }

func (h *svcHarness) genMint(t *rapid.T, key string) *svcReq {
	name := rapid.SampledFrom([]string{"", "approve", "expire-early", "decline", "bogus"}).Draw(t, "scenario")
	suffixes := []*string{nil, new(string), ptr("lim"), ptr("lim"), ptr("Bad!")}
	suffix := suffixes[rapid.IntRange(0, len(suffixes)-1).Draw(t, "suffix")]
	lc := svcLimitChoices[rapid.IntRange(0, len(svcLimitChoices)-1).Draw(t, "limits")]
	return h.mintReq(key, name, suffix, lc)
}

// remint mints the fixed token tok_approve_lim again under a fresh key, with valid limits or none: the first
// mint of a token fixes its limits, so this reaches the same-limits, other-limits and limited-before answers.
func (h *svcHarness) remint(t *rapid.T) {
	h.nkey++
	lc := svcLimitChoices[rapid.IntRange(0, 4).Draw(t, "remintLimits")]
	h.send(t, h.mintReq(fmt.Sprintf("k%d", h.nkey), "approve", ptr("lim"), lc))
}

func (h *svcHarness) mintReq(key, name string, suffix *string, lc svcLimitChoice) *svcReq {
	sc := providertoken.Scenario(name)
	if name == "" {
		sc = providertoken.Approve
	}
	fp := fmt.Sprintf("tokens|%s|%s|%s", sc, describe(suffix), describe(lc.limits))
	r := &svcReq{op: "mint", key: key, fp: fp, pre: func() (string, error) {
		bad := name == "bogus" || (suffix != nil && *suffix == "Bad!") || !lc.valid ||
			(lc.limits != nil && sc == providertoken.Decline)
		if bad {
			return "invalid", shared.ErrValidation
		}
		return "", nil
	}}
	r.effect = func() svcOutcome { return h.mintOutcome(sc, suffix, lc.limits) }
	r.exec = func() (views.Answer, error) {
		return usecases.IssueToken{Deps: h.deps}.Execute(context.Background(), usecases.IssueTokenInput{Key: key, Scenario: name, Suffix: suffix, Limits: lc.limits})
	}
	return r
}

func ptr(s string) *string { return &s }

func describe[T any](p *T) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%+v", *p)
}

// svcTokenOf is the documented token of a scenario and caller-chosen suffix (tok_<scenario>[_<suffix>]); ""
// when the service draws the suffix itself.
func svcTokenOf(sc providertoken.Scenario, suffix *string) string {
	switch {
	case suffix == nil:
		return ""
	case *suffix == "":
		return "tok_" + string(sc)
	}
	return "tok_" + string(sc) + "_" + *suffix
}

func (h *svcHarness) mintOutcome(sc providertoken.Scenario, suffix *string, limits *providertoken.Limits) svcOutcome {
	token := svcTokenOf(sc, suffix)
	rec, found := h.limits[token]
	switch {
	case limits == nil && found:
		return svcOutcome{label: "limited-before", err: shared.ErrValidation}
	case limits != nil && found && rec.limits != *limits:
		return svcOutcome{label: "other-limits", err: shared.ErrValidation}
	}
	label := "token"
	if limits != nil {
		label = "limited"
	}
	now := h.now()
	var wantLimits *views.TokenLimits
	if limits != nil {
		if !found {
			rec = svcLimit{limits: *limits, mintedAt: now}
		}
		wantLimits = svcLimitsAnswer(rec)
	}
	return svcOutcome{label: label, check: func(t *rapid.T, a views.Answer) {
		want := views.Answer{Kind: views.KindToken, Token: token, Scenario: string(sc), Limits: wantLimits}
		if suffix == nil {
			want.Token = a.Token
			if !strings.HasPrefix(a.Token, "tok_"+string(sc)+"_") || len(a.Token) == len("tok_"+string(sc)+"_") {
				t.Fatalf("minted token %q is not tok_%s_<suffix>", a.Token, sc)
			}
			h.fresh(t, "token", a.Token)
		}
		assertSameAnswer(t, a, want)
	}, apply: func(a views.Answer) {
		if limits != nil && !found {
			h.limits[a.Token] = svcLimit{limits: *limits, mintedAt: now}
		}
		h.tokens = append(h.tokens, a.Token)
	}}
}

func svcLimitsAnswer(l svcLimit) *views.TokenLimits {
	v := &views.TokenLimits{Currency: l.limits.Currency, MaxAmountMinor: l.limits.MaxAmountMinor, ExpiresInSeconds: l.limits.ExpiresInSeconds}
	if l.limits.ExpiresInSeconds > 0 {
		v.ExpiresAt = l.mintedAt.Add(time.Duration(l.limits.ExpiresInSeconds) * time.Second)
	}
	return v
}

// assertSameAnswer compares two answers field by field (Limits by value).
func assertSameAnswer(t *rapid.T, got, want views.Answer) {
	t.Helper()
	gl, wl := got.Limits, want.Limits
	got.Limits, want.Limits = nil, nil
	if got != want || (gl == nil) != (wl == nil) || (gl != nil && *gl != *wl) {
		t.Fatalf("answer = %+v (limits %+v), want %+v (limits %+v)", got, gl, want, wl)
	}
}

// --- authorize ------------------------------------------------------------------------------------------

func (h *svcHarness) authorize(t *rapid.T) { h.send(t, h.genAuthorize(t, h.key(t))) }

func (h *svcHarness) genAuthorize(t *rapid.T, key string) *svcReq {
	token := rapid.SampledFrom([]string{
		"tok_approve", "tok_approve", "tok_expire-early", "tok_decline", "tok_insufficient-funds", "tok_timeout",
		"tok_bogus", "4111 1111 1111 1111",
	}).Draw(t, "token")
	if len(h.tokens) > 0 && rapid.Bool().Draw(t, "mintedToken") {
		token = rapid.SampledFrom(h.tokens).Draw(t, "minted")
	}
	amt := rapid.OneOf(rapid.Int64Range(-1, 1), rapid.Int64Range(1, 30)).Draw(t, "amount")
	cur := rapid.SampledFrom([]string{"EUR", "EUR", "EUR", "EUR", "USD", "eur"}).Draw(t, "currency")
	ref := rapid.SampledFrom([]string{"cs-1", "cs-1", "cs-2", ""}).Draw(t, "reference")
	return h.authorizeReq(key, token, amt, cur, ref)
}

// svcAuthArgs are the inputs of the last authorize sent, for tweak.
type svcAuthArgs struct {
	key, token, cur, ref string
	amt                  int64
}

// tweak re-sends the last authorize under the same key with exactly one input changed (the reference, the
// currency or the amount): every input is part of the request, so the key must answer the reuse conflict.
func (h *svcHarness) tweak(t *rapid.T) {
	a := h.lastAuth
	if a == nil || a.key == "" {
		return
	}
	switch rapid.IntRange(0, 2).Draw(t, "tweak") {
	case 0:
		a.ref = flip(a.ref, "cs-1", "cs-2")
	case 1:
		a.cur = flip(a.cur, "EUR", "USD")
	default:
		a.amt++
	}
	h.send(t, h.authorizeReq(a.key, a.token, a.amt, a.cur, a.ref))
}

// flip returns y for x, else x.
func flip(v, x, y string) string {
	if v == x {
		return y
	}
	return x
}

func (h *svcHarness) authorizeReq(key, token string, amt int64, cur, ref string) *svcReq {
	h.lastAuth = &svcAuthArgs{key: key, token: token, cur: cur, ref: ref, amt: amt}
	sc, known := svcScenarioOf(token)
	r := &svcReq{op: "authorize", key: key, fp: fmt.Sprintf("authorize|%d|%s|%s|%s", amt, cur, token, ref), pre: func() (string, error) {
		switch {
		case !known:
			return "token", shared.ErrValidation
		case sc == providertoken.Timeout:
			return "timeout", usecases.ErrProviderTimeout
		}
		return "", nil
	}}
	r.effect = func() svcOutcome { return h.authorizeOutcome(sc, token, amt, cur, ref) }
	r.exec = func() (views.Answer, error) {
		return usecases.Authorize{Deps: h.deps}.Execute(context.Background(), usecases.AuthorizeInput{
			Key: key, AmountMinor: amt, Currency: cur, PaymentMethodToken: token, Reference: ref})
	}
	return r
}

func (h *svcHarness) authorizeOutcome(sc providertoken.Scenario, token string, amt int64, cur, ref string) svcOutcome {
	if code := svcDeclineCode(sc); code != "" {
		if amt <= 0 {
			return svcOutcome{label: "invalid", err: shared.ErrValidation}
		}
		return svcOutcome{label: "declined", check: func(t *rapid.T, a views.Answer) {
			if a != (views.Answer{Kind: views.KindDeclined, Code: code}) {
				t.Fatalf("decline = %+v, want code %s", a, code)
			}
		}, apply: func(views.Answer) {}}
	}
	if ref == "" || !svcUpperISO(cur) || amt <= 0 {
		return svcOutcome{label: "invalid", err: shared.ErrValidation}
	}
	now := h.now()
	lim, limited := h.limits[token]
	if limited {
		if broken := svcLimitBroken(lim, amt, cur, now); broken != "" {
			return declineFor(broken)
		}
	}
	return h.newHold(sc, ref, cur, amt, now, map[bool]string{true: token}[limited])
}

// newHold is the outcome of an accepted authorize or reauthorize: a fresh hold of amt, valid for the
// scenario's documented validity from now.
func (h *svcHarness) newHold(sc providertoken.Scenario, ref, cur string, amt int64, now time.Time, limitToken string) svcOutcome {
	expires := now.Add(svcValidity(sc))
	return svcOutcome{label: "hold", check: func(t *rapid.T, a views.Answer) {
		h.fresh(t, "hold", a.ID)
		if want := (views.Answer{Kind: views.KindHold, ID: a.ID, ExpiresAt: expires, AmountMinor: amt, Currency: cur}); a != want {
			t.Fatalf("hold answer = %+v, want %+v", a, want)
		}
	}, apply: func(a views.Answer) {
		h.holds[a.ID] = &svcHold{limitToken: limitToken, view: views.Hold{
			ID: a.ID, Status: string(providerauth.StatusAuthorized), Scenario: string(sc), Reference: ref, Currency: cur,
			HeldMinor: amt, RemainingMinor: amt, ExpiresAt: expires, CreatedAt: now, TokenLimits: h.limitsView(limitToken),
		}}
		h.order = append(h.order, a.ID)
	}}
}

// --- hold commands --------------------------------------------------------------------------------------

type svcHoldCmd struct {
	op     string
	id     string
	amount int64
}

func (h *svcHarness) genHold(t *rapid.T, op string) svcHoldCmd {
	id := "hold_unknown"
	if len(h.order) > 0 && rapid.IntRange(0, 7).Draw(t, "unknownHold") > 0 {
		id = h.order[len(h.order)-1]
		if rapid.Bool().Draw(t, "olderHold") {
			id = rapid.SampledFrom(h.order).Draw(t, "hold")
		}
	}
	var rem, refundable int64
	if m, ok := h.holds[id]; ok {
		rem, refundable = m.view.RemainingMinor, m.view.CapturedMinor-m.view.RefundedMinor
	}
	amt := rapid.OneOf(rapid.Int64Range(-1, 1), rapid.Just(rem), rapid.Just(rem+1), rapid.Just(refundable),
		rapid.Just(refundable+1), rapid.Just(svcCeiling+1), rapid.Int64Range(1, 30)).Draw(t, "amount")
	return svcHoldCmd{op: op, id: id, amount: amt}
}

func (h *svcHarness) holdExec(op string, c usecases.HoldCommand) (views.Answer, error) {
	ctx := context.Background()
	switch op {
	case "capture":
		return usecases.Capture{Deps: h.deps}.Execute(ctx, c)
	case "refund":
		return usecases.Refund{Deps: h.deps}.Execute(ctx, c)
	case "void":
		return usecases.Void{Deps: h.deps}.Execute(ctx, c)
	case "reduce":
		return usecases.Reduce{Deps: h.deps}.Execute(ctx, c)
	}
	return usecases.Reauthorize{Deps: h.deps}.Execute(ctx, c)
}

func (h *svcHarness) holdReq(key string, c svcHoldCmd) *svcReq {
	return &svcReq{
		op: c.op, key: key, fp: fmt.Sprintf("%s|%s|%d", c.op, c.id, c.amount), pre: svcNone,
		effect: func() svcOutcome { return h.holdOutcome(c) },
		exec: func() (views.Answer, error) {
			return h.holdExec(c.op, usecases.HoldCommand{Key: key, HoldID: c.id, AmountMinor: c.amount})
		},
	}
}

func (h *svcHarness) genHoldReq(t *rapid.T, key, op string) *svcReq {
	return h.holdReq(key, h.genHold(t, op))
}

// advance runs the next legal step through the same checked path, so the generator spends its steps on holds
// with money on them: a capture or refund within bounds on the newest open hold (or, on a hold of a limited
// token, one minor unit above the token's ceiling), else a valid authorize (often with a minted, possibly
// limited, token).
func (h *svcHarness) advance(t *rapid.T) {
	h.nkey++
	key := fmt.Sprintf("k%d", h.nkey)
	if n := len(h.order); n > 0 && rapid.IntRange(0, 3).Draw(t, "advanceKind") > 0 {
		id := h.order[n-1]
		m := h.holds[id]
		refundable := m.view.CapturedMinor - m.view.RefundedMinor
		switch {
		case refundable > 0 && rapid.IntRange(0, 2).Draw(t, "advanceRefund") == 0:
			h.send(t, h.holdReq(key, svcHoldCmd{op: "refund", id: id, amount: rapid.Int64Range(1, refundable).Draw(t, "refundAmount")}))
			return
		case m.limitToken != "" && rapid.IntRange(0, 2).Draw(t, "advanceBeyondCeiling") == 0:
			h.send(t, h.holdReq(key, svcHoldCmd{op: "capture", id: id, amount: svcCeiling + 1}))
			return
		case m.view.RemainingMinor > 0:
			h.send(t, h.holdReq(key, svcHoldCmd{op: "capture", id: id, amount: rapid.Int64Range(1, m.view.RemainingMinor).Draw(t, "captureAmount")}))
			return
		}
	}
	token := rapid.SampledFrom([]string{"tok_approve", "tok_expire-early"}).Draw(t, "advanceToken")
	if len(h.tokens) > 0 && rapid.Bool().Draw(t, "advanceMinted") {
		token = rapid.SampledFrom(h.tokens).Draw(t, "advanceMintedToken")
	}
	h.send(t, h.authorizeReq(key, token, rapid.Int64Range(1, 30).Draw(t, "advanceAmount"), "EUR", "cs-1"))
}

func (h *svcHarness) genCapture(t *rapid.T, key string) *svcReq {
	return h.genHoldReq(t, key, "capture")
}
func (h *svcHarness) genVoid(t *rapid.T, key string) *svcReq { return h.genHoldReq(t, key, "void") }

func (h *svcHarness) capture(t *rapid.T)     { h.send(t, h.genHoldReq(t, h.key(t), "capture")) }
func (h *svcHarness) refund(t *rapid.T)      { h.send(t, h.genHoldReq(t, h.key(t), "refund")) }
func (h *svcHarness) void(t *rapid.T)        { h.send(t, h.genHoldReq(t, h.key(t), "void")) }
func (h *svcHarness) reduce(t *rapid.T)      { h.send(t, h.genHoldReq(t, h.key(t), "reduce")) }
func (h *svcHarness) reauthorize(t *rapid.T) { h.send(t, h.genHoldReq(t, h.key(t), "reauthorize")) }

// holdOutcome predicts a command on an existing hold: not found, then the token limits (capture and
// reauthorize only), then the hold rules.
func (h *svcHarness) holdOutcome(c svcHoldCmd) svcOutcome {
	m, ok := h.holds[c.id]
	if !ok {
		return svcOutcome{label: "not-found", err: ports.ErrNotFound}
	}
	if lim, limited := h.limits[m.limitToken]; limited && (c.op == "capture" || c.op == "reauthorize") {
		if broken := svcLimitBroken(lim, c.amount, m.view.Currency, h.now()); broken != "" {
			return declineFor(broken)
		}
	}
	open := m.view.Status == string(providerauth.StatusAuthorized)
	if !open && c.op != "refund" {
		return svcOutcome{label: "illegal", err: shared.ErrIllegalTransition}
	}
	switch c.op {
	case "capture":
		return h.captureOutcome(m, c.amount)
	case "refund":
		return h.refundOutcome(m, c.amount)
	case "void":
		return h.doneOutcome(c.id, func() { m.view.HeldMinor = m.view.CapturedMinor; m.view.Status = string(providerauth.StatusVoided) }, m)
	case "reduce":
		return h.reduceOutcome(m, c)
	}
	return h.reauthorizeOutcome(m, c.amount)
}

func (h *svcHarness) captureOutcome(m *svcHold, amt int64) svcOutcome {
	switch {
	case !h.now().Before(m.view.ExpiresAt):
		return svcOutcome{label: "expired", err: providerauth.ErrHoldExpired}
	case amt <= 0:
		return svcOutcome{label: "invalid", err: shared.ErrValidation}
	case amt > m.view.RemainingMinor:
		return svcOutcome{label: "over", err: providerauth.ErrOverCapture}
	}
	return h.movementOutcome(m, providerauth.KindCapture, amt)
}

func (h *svcHarness) refundOutcome(m *svcHold, amt int64) svcOutcome {
	switch {
	case amt <= 0:
		return svcOutcome{label: "invalid", err: shared.ErrValidation}
	case m.view.RefundedMinor+amt > m.view.CapturedMinor:
		return svcOutcome{label: "over", err: providerauth.ErrOverRefund}
	}
	return h.movementOutcome(m, providerauth.KindRefund, amt)
}

func (h *svcHarness) movementOutcome(m *svcHold, kind providerauth.MovementKind, amt int64) svcOutcome {
	now := h.now()
	return svcOutcome{label: "movement", check: func(t *rapid.T, a views.Answer) {
		h.fresh(t, "movement", a.ID)
		if want := (views.Answer{Kind: views.KindMovement, ID: a.ID, AmountMinor: amt, Currency: m.view.Currency}); a != want {
			t.Fatalf("movement answer = %+v, want %+v", a, want)
		}
	}, apply: func(a views.Answer) {
		if kind == providerauth.KindCapture {
			m.view.CapturedMinor += amt
		} else {
			m.view.RefundedMinor += amt
		}
		m.view.Movements = append(m.view.Movements, views.Movement{ID: a.ID, Kind: string(kind), AmountMinor: amt, At: now})
		svcSettle(m)
	}}
}

func (h *svcHarness) reduceOutcome(m *svcHold, c svcHoldCmd) svcOutcome {
	switch {
	case c.amount < 0:
		return svcOutcome{label: "invalid", err: shared.ErrValidation}
	case c.amount > m.view.RemainingMinor:
		return svcOutcome{label: "raise", err: providerauth.ErrNotAReduction}
	}
	return h.doneOutcome(c.id, func() { m.view.HeldMinor = m.view.CapturedMinor + c.amount }, m)
}

func (h *svcHarness) doneOutcome(id string, change func(), m *svcHold) svcOutcome {
	return svcOutcome{label: "done", check: func(t *rapid.T, a views.Answer) {
		if a != (views.Answer{Kind: views.KindDone, ID: id}) {
			t.Fatalf("answer = %+v, want done for %s", a, id)
		}
	}, apply: func(views.Answer) { change(); svcSettle(m) }}
}

func (h *svcHarness) reauthorizeOutcome(m *svcHold, amt int64) svcOutcome {
	if amt <= 0 {
		return svcOutcome{label: "invalid", err: shared.ErrValidation}
	}
	o := h.newHold(providertoken.Scenario(m.view.Scenario), m.view.Reference, m.view.Currency, amt, h.now(), m.limitToken)
	add := o.apply
	o.apply = func(a views.Answer) {
		add(a)
		m.view.HeldMinor = m.view.CapturedMinor
		m.view.RemainingMinor = 0
		m.view.Status = string(providerauth.StatusSuperseded)
		m.view.SupersededBy = a.ID
	}
	return o
}

// svcSettle is the documented closing rule: nothing left to capture closes the hold, CAPTURED when something
// was captured, VOIDED when nothing was.
func svcSettle(m *svcHold) {
	m.view.RemainingMinor = m.view.HeldMinor - m.view.CapturedMinor
	if m.view.Status != string(providerauth.StatusAuthorized) || m.view.RemainingMinor > 0 {
		return
	}
	m.view.Status = string(providerauth.StatusVoided)
	if m.view.CapturedMinor > 0 {
		m.view.Status = string(providerauth.StatusCaptured)
	}
}
