package providerauth_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// holdModel is the independent, deliberately naive model of one hold: three counters, a status and an expiry.
type holdModel struct {
	held, captured, refunded int64
	status                   providerauth.Status
	expiresAt                time.Time
}

// holdHarness drives one Authorization and its model through random commands.
type holdHarness struct {
	a          *providerauth.Authorization
	m          holdModel
	now        time.Time
	sc         providertoken.Scenario
	superseded []*providerauth.Authorization
	movements  int
}

func (h *holdHarness) amount(t *rapid.T, label string) int64 {
	// Amounts around the interesting boundaries: zero, negative, within, exactly the remaining, above it.
	remaining := h.m.held - h.m.captured
	return rapid.OneOf(
		rapid.Int64Range(-3, 3),
		rapid.Int64Range(0, remaining+2),
		rapid.Just(remaining),
		rapid.Just(h.m.captured-h.m.refunded),
		rapid.Int64Range(1, 5000),
	).Draw(t, label)
}

func (h *holdHarness) wantErr(t *rapid.T, op string, err, want error) {
	t.Helper()
	switch {
	case want == nil && err != nil:
		t.Fatalf("%s: unexpected error %v (model %+v)", op, err, h.m)
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s: error = %v, want %v (model %+v)", op, err, want, h.m)
	}
}

func (h *holdHarness) capture(t *rapid.T) {
	amt := h.amount(t, "capture")
	var want error
	switch {
	case h.m.status != providerauth.StatusAuthorized:
		want = shared.ErrIllegalTransition
	case !h.now.Before(h.m.expiresAt):
		want = providerauth.ErrHoldExpired
	case amt <= 0:
		want = shared.ErrValidation
	case amt > h.m.held-h.m.captured:
		want = providerauth.ErrOverCapture
	}
	err := h.a.Capture("m", amt, h.now)
	h.wantErr(t, "capture", err, want)
	if want == nil {
		h.m.captured += amt
		h.movements++
		h.settle()
	}
}

func (h *holdHarness) refund(t *rapid.T) {
	amt := h.amount(t, "refund")
	var want error
	switch {
	case amt <= 0:
		want = shared.ErrValidation
	case h.m.refunded+amt > h.m.captured:
		want = providerauth.ErrOverRefund
	}
	err := h.a.Refund("m", amt, h.now)
	h.wantErr(t, "refund", err, want)
	if want == nil {
		h.m.refunded += amt
		h.movements++
	}
}

func (h *holdHarness) void(t *rapid.T) {
	var want error
	if h.m.status != providerauth.StatusAuthorized {
		want = shared.ErrIllegalTransition
	}
	err := h.a.Void()
	h.wantErr(t, "void", err, want)
	if want == nil {
		h.m.held = h.m.captured
		h.m.status = providerauth.StatusVoided
	}
}

func (h *holdHarness) reduce(t *rapid.T) {
	to := h.amount(t, "reduceTo")
	var want error
	switch {
	case h.m.status != providerauth.StatusAuthorized:
		want = shared.ErrIllegalTransition
	case to < 0:
		want = shared.ErrValidation
	case to > h.m.held-h.m.captured:
		want = providerauth.ErrNotAReduction
	}
	err := h.a.Reduce(to)
	h.wantErr(t, "reduce", err, want)
	if want == nil {
		h.m.held = h.m.captured + to
		h.settle()
	}
}

func (h *holdHarness) reauthorize(t *rapid.T) {
	amt := rapid.Int64Range(-1, 5000).Draw(t, "reauthorizeAmount")
	var want error
	switch {
	case h.m.status != providerauth.StatusAuthorized:
		want = shared.ErrIllegalTransition
	case amt <= 0:
		want = shared.ErrValidation
	}
	id := providerauth.ID("hold_next")
	next, err := h.a.Reauthorize(id, amt, h.now)
	h.wantErr(t, "reauthorize", err, want)
	if want != nil {
		if next != nil {
			t.Fatalf("a refused reauthorize returned a hold: %+v", next.Snapshot())
		}
		return
	}
	if h.a.Status() != providerauth.StatusSuperseded || h.a.SupersededBy() != id || h.a.RemainingMinor() != 0 {
		t.Fatalf("old hold after reauthorize: %+v", h.a.Snapshot())
	}
	if next.HeldMinor() != amt || next.CapturedMinor() != 0 || next.Status() != providerauth.StatusAuthorized {
		t.Fatalf("new hold after reauthorize: %+v", next.Snapshot())
	}
	h.superseded = append(h.superseded, h.a)
	h.a = next
	h.m = holdModel{held: amt, status: providerauth.StatusAuthorized, expiresAt: h.now.Add(h.sc.HoldValidity())}
	h.movements = 0
}

func (h *holdHarness) tick(t *rapid.T) {
	h.now = h.now.Add(time.Duration(rapid.Int64Range(0, int64(3*24*time.Hour)).Draw(t, "advance")))
}

// settle mirrors the closing rule: nothing left to capture closes the hold.
func (h *holdHarness) settle() {
	if h.m.held-h.m.captured > 0 {
		return
	}
	h.m.status = providerauth.StatusVoided
	if h.m.captured > 0 {
		h.m.status = providerauth.StatusCaptured
	}
}

// check holds after every action: the aggregate agrees with the model and keeps its invariants.
func (h *holdHarness) check(t *rapid.T) {
	h.checkAmounts(t)
	h.checkMovements(t)
	if got := providerauth.Restore(h.a.Snapshot()).Snapshot(); !reflect.DeepEqual(got, h.a.Snapshot()) {
		t.Fatalf("Restore(Snapshot()) = %+v, want %+v", got, h.a.Snapshot())
	}
	for _, old := range h.superseded {
		h.checkFrozen(t, old)
	}
}

func (h *holdHarness) checkAmounts(t *rapid.T) {
	a := h.a
	if a.HeldMinor() != h.m.held || a.CapturedMinor() != h.m.captured || a.RefundedMinor() != h.m.refunded || a.Status() != h.m.status {
		t.Fatalf("aggregate %+v diverged from model %+v", a.Snapshot(), h.m)
	}
	if a.CapturedMinor() < 0 || a.CapturedMinor() > a.HeldMinor() || a.RefundedMinor() < 0 || a.RefundedMinor() > a.CapturedMinor() {
		t.Fatalf("invariant broken: %+v", a.Snapshot())
	}
	if a.RemainingMinor() != a.HeldMinor()-a.CapturedMinor() || a.RemainingMinor() < 0 {
		t.Fatalf("remaining %d of %+v", a.RemainingMinor(), a.Snapshot())
	}
	if a.Status() == providerauth.StatusAuthorized && a.RemainingMinor() == 0 {
		t.Fatalf("an AUTHORIZED hold with nothing left: %+v", a.Snapshot())
	}
}

func (h *holdHarness) checkMovements(t *rapid.T) {
	var captured, refunded int64
	for _, mv := range h.a.Movements() {
		switch mv.Kind {
		case providerauth.KindCapture:
			captured += mv.AmountMinor
		case providerauth.KindRefund:
			refunded += mv.AmountMinor
		}
	}
	if captured != h.a.CapturedMinor() || refunded != h.a.RefundedMinor() || len(h.a.Movements()) != h.movements {
		t.Fatalf("movements %+v do not add up to %+v", h.a.Movements(), h.a.Snapshot())
	}
}

// checkFrozen: a superseded hold accepts no hold change at all.
func (h *holdHarness) checkFrozen(t *rapid.T, old *providerauth.Authorization) {
	before := old.Snapshot()
	if old.Void() == nil || old.Reduce(0) == nil || old.Capture("x", 1, h.now) == nil {
		t.Fatalf("a superseded hold accepted a change: %+v", old.Snapshot())
	}
	if _, err := old.Reauthorize("again", 1, h.now); err == nil {
		t.Fatalf("a superseded hold was reauthorized twice")
	}
	if !reflect.DeepEqual(before, old.Snapshot()) {
		t.Fatalf("a refused command changed the hold: %+v -> %+v", before, old.Snapshot())
	}
}

// TestAuthorizationModelProp: random capture / refund / void / reduce / reauthorize / time passing against a
// naive model: every command succeeds or fails exactly as the model says (with the right error class), a refusal
// never changes the hold, captures never exceed the hold, refunds never exceed captures, the movement log adds
// up, a superseded hold is frozen and Snapshot/Restore round-trips.
func TestAuthorizationModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		start := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
		sc := rapid.SampledFrom([]providertoken.Scenario{providertoken.Approve, providertoken.ExpireEarly}).Draw(t, "scenario")
		held := rapid.Int64Range(1, 5000).Draw(t, "held")
		a, err := providerauth.Authorize("hold_1", sc, "cs-1", "EUR", held, start)
		if err != nil {
			t.Fatal(err)
		}
		h := &holdHarness{a: a, sc: sc, now: start, m: holdModel{held: held, status: providerauth.StatusAuthorized, expiresAt: start.Add(sc.HoldValidity())}}
		t.Repeat(map[string]func(*rapid.T){
			"capture": h.capture, "refund": h.refund, "void": h.void, "reduce": h.reduce,
			"reauthorize": h.reauthorize, "tick": h.tick, "": h.check,
		})
	})
}

// TestAuthorizeRefusesProp: Authorize accepts exactly a hold-placing scenario, a non-empty id and reference, a
// three-letter upper-case currency and a positive amount; whatever else is refused with a validation or illegal
// transition error and returns no hold.
func TestAuthorizeRefusesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sc := rapid.SampledFrom(providertoken.All()).Draw(t, "scenario")
		id := rapid.SampledFrom([]providerauth.ID{"", "hold_1"}).Draw(t, "id")
		ref := rapid.SampledFrom([]string{"", "cs-1"}).Draw(t, "ref")
		cur := rapid.OneOf(rapid.SampledFrom([]string{"", "EU", "eur", "EURO", "E1R", "BRL", "USD"}), rapid.StringN(0, 4, -1)).Draw(t, "currency")
		amt := rapid.Int64Range(-2, 100).Draw(t, "amount")
		now := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)

		a, err := providerauth.Authorize(id, sc, ref, cur, amt, now)
		valid := (sc == providertoken.Approve || sc == providertoken.ExpireEarly) && id != "" && ref != "" && upperISO(cur) && amt > 0
		if valid != (err == nil) {
			t.Fatalf("Authorize(%q,%q,%q,%q,%d): err = %v, want valid = %v", id, sc, ref, cur, amt, err, valid)
		}
		if err != nil {
			if a != nil || (!errors.Is(err, shared.ErrValidation) && !errors.Is(err, shared.ErrIllegalTransition)) {
				t.Fatalf("a refusal must return no hold and a domain error: %v, %v", a, err)
			}
			return
		}
		if !a.ExpiresAt().Equal(now.Add(sc.HoldValidity())) || a.HeldMinor() != amt || a.Status() != providerauth.StatusAuthorized {
			t.Fatalf("new hold: %+v", a.Snapshot())
		}
	})
}

func upperISO(c string) bool {
	if len(c) != 3 {
		return false
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}
