package providerauth_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// The hold validities as the scenario vocabulary documents them (README, apis/openapi.yaml), written as
// literals so the model never reads them back from the code under test.
const (
	modelApproveValidity = 7 * 24 * time.Hour
	modelEarlyValidity   = 5 * time.Minute
)

func modelValidity(sc providertoken.Scenario) time.Duration {
	if sc == providertoken.ExpireEarly {
		return modelEarlyValidity
	}
	return modelApproveValidity
}

// authModel is the independent, deliberately naive model of one hold: the fields the caller can observe,
// three counters, a status and a list of movements. It never calls the aggregate's code.
type authModel struct {
	id                       providerauth.ID
	scenario                 providertoken.Scenario
	reference, currency      string
	held, captured, refunded int64
	status                   providerauth.Status
	expiresAt, createdAt     time.Time
	supersededBy             providerauth.ID
	movements                []providerauth.Movement
	limitToken               string
}

// authView is everything the getters of one hold say.
type authView struct {
	ID                                  providerauth.ID
	Scenario                            providertoken.Scenario
	Reference, Currency                 string
	Held, Captured, Refunded, Remaining int64
	Status                              providerauth.Status
	ExpiresAt, CreatedAt                time.Time
	SupersededBy                        providerauth.ID
	Movements                           []providerauth.Movement
	LimitToken                          string
}

func viewOf(a *providerauth.Authorization) authView {
	return authView{
		ID: a.ID(), Scenario: a.Scenario(), Reference: a.Reference(), Currency: a.Currency(),
		Held: a.HeldMinor(), Captured: a.CapturedMinor(), Refunded: a.RefundedMinor(), Remaining: a.RemainingMinor(),
		Status: a.Status(), ExpiresAt: a.ExpiresAt(), CreatedAt: a.CreatedAt(), SupersededBy: a.SupersededBy(),
		Movements: a.Movements(), LimitToken: a.LimitToken(),
	}
}

func (m *authModel) view() authView {
	return authView{
		ID: m.id, Scenario: m.scenario, Reference: m.reference, Currency: m.currency,
		Held: m.held, Captured: m.captured, Refunded: m.refunded, Remaining: m.held - m.captured,
		Status: m.status, ExpiresAt: m.expiresAt, CreatedAt: m.createdAt, SupersededBy: m.supersededBy,
		Movements: slices.Clone(m.movements), LimitToken: m.limitToken,
	}
}

func (m *authModel) snapshot() providerauth.Snapshot {
	return providerauth.Snapshot{
		ID: m.id, Scenario: m.scenario, Reference: m.reference, Currency: m.currency,
		HeldMinor: m.held, CapturedMinor: m.captured, RefundedMinor: m.refunded, Status: m.status,
		ExpiresAt: m.expiresAt, CreatedAt: m.createdAt, SupersededBy: m.supersededBy,
		Movements: slices.Clone(m.movements), LimitToken: m.limitToken,
	}
}

// settle is the documented closing rule: nothing left to capture closes the hold, CAPTURED when something
// was captured, VOIDED when nothing was.
func (m *authModel) settle() {
	if m.held-m.captured > 0 {
		return
	}
	m.status = providerauth.StatusVoided
	if m.captured > 0 {
		m.status = providerauth.StatusCaptured
	}
}

func (m *authModel) refuseUnlessAuthorized() (string, error) {
	if m.status != providerauth.StatusAuthorized {
		return "illegal", shared.ErrIllegalTransition
	}
	return "", nil
}

func predictCapture(m *authModel, amt int64, now time.Time) (string, error) {
	if label, err := m.refuseUnlessAuthorized(); err != nil {
		return label, err
	}
	switch {
	case now.Compare(m.expiresAt) >= 0:
		return "expired", providerauth.ErrHoldExpired
	case amt <= 0:
		return "invalid", shared.ErrValidation
	case amt > m.held-m.captured:
		return "over", providerauth.ErrOverCapture
	}
	return "", nil
}

func predictRefund(m *authModel, amt int64) (string, error) {
	switch {
	case amt <= 0:
		return "invalid", shared.ErrValidation
	case m.refunded+amt > m.captured:
		return "over", providerauth.ErrOverRefund
	}
	return "", nil
}

func predictReduce(m *authModel, to int64) (string, error) {
	if label, err := m.refuseUnlessAuthorized(); err != nil {
		return label, err
	}
	switch {
	case to < 0:
		return "invalid", shared.ErrValidation
	case to > m.held-m.captured:
		return "raise", providerauth.ErrNotAReduction
	}
	return "", nil
}

func predictReauthorize(m *authModel, newID providerauth.ID, amt int64) (string, error) {
	if label, err := m.refuseUnlessAuthorized(); err != nil {
		return label, err
	}
	if newID == "" || amt <= 0 {
		return "invalid", shared.ErrValidation
	}
	return "", nil
}

// authHarness drives every hold of one reauthorization chain (index 0 is the first hold, the last one is the
// current hold) against its model.
type authHarness struct {
	cov    *modelCoverage
	now    time.Time
	aggs   []*providerauth.Authorization
	models []*authModel
	nextID int
}

// pick is the hold a command goes to: mostly the current one, sometimes an older (superseded) hold.
func (h *authHarness) pick(t *rapid.T) int {
	last := len(h.aggs) - 1
	if last == 0 || rapid.IntRange(0, 3).Draw(t, "older") > 0 {
		return last
	}
	return rapid.IntRange(0, last-1).Draw(t, "hold")
}

// amount draws around the boundaries of hold i: zero, negative, exactly the remaining or the refundable
// total, one above either, and small free amounts.
func (h *authHarness) amount(t *rapid.T, i int, label string) int64 {
	m := h.models[i]
	remaining, refundable := m.held-m.captured, m.captured-m.refunded
	return rapid.OneOf(
		rapid.Int64Range(-2, 2),
		rapid.Just(remaining), rapid.Just(remaining+1), rapid.Just(remaining-1),
		rapid.Just(refundable), rapid.Just(refundable+1),
		rapid.Int64Range(1, 25),
	).Draw(t, label)
}

// expect asserts the command's error against the model's prediction, applies the model change for an
// accepted command and then compares every hold with its model (a refusal must change nothing).
func (h *authHarness) expect(t *rapid.T, name, label string, got, want error, apply func()) {
	t.Helper()
	switch {
	case want != nil && !errors.Is(got, want):
		t.Fatalf("%s: error = %v, want %v", name, got, want)
	case want == nil && got != nil:
		t.Fatalf("%s: unexpected error %v", name, got)
	case want == nil:
		apply()
		h.cov.ran("ok:" + name)
	default:
		h.cov.ran("refused:" + name + ":" + label)
	}
	h.compareAll(t, name)
}

func (h *authHarness) compareAll(t *rapid.T, after string) {
	t.Helper()
	for i, a := range h.aggs {
		if got, want := viewOf(a), h.models[i].view(); !reflect.DeepEqual(got, want) {
			t.Fatalf("after %s hold %d = %+v, model %+v", after, i, got, want)
		}
	}
}

func (h *authHarness) movementID(t *rapid.T) string {
	return rapid.SampledFrom([]string{"capture_1", "refund_2", "", "mv-x"}).Draw(t, "movementID")
}

func (h *authHarness) capture(t *rapid.T) {
	i := h.pick(t)
	amt, id := h.amount(t, i, "capture"), h.movementID(t)
	m := h.models[i]
	label, want := predictCapture(m, amt, h.now)
	h.expect(t, "capture", label, h.aggs[i].Capture(id, amt, h.now), want, func() {
		m.captured += amt
		m.movements = append(m.movements, providerauth.Movement{ID: id, Kind: providerauth.KindCapture, AmountMinor: amt, At: h.now})
		m.settle()
	})
}

func (h *authHarness) refund(t *rapid.T) {
	i := h.pick(t)
	amt, id := h.amount(t, i, "refund"), h.movementID(t)
	m := h.models[i]
	label, want := predictRefund(m, amt)
	h.expect(t, "refund", label, h.aggs[i].Refund(id, amt, h.now), want, func() {
		m.refunded += amt
		m.movements = append(m.movements, providerauth.Movement{ID: id, Kind: providerauth.KindRefund, AmountMinor: amt, At: h.now})
	})
}

func (h *authHarness) void(t *rapid.T) {
	i := h.pick(t)
	m := h.models[i]
	label, want := m.refuseUnlessAuthorized()
	h.expect(t, "void", label, h.aggs[i].Void(), want, func() {
		m.held = m.captured
		m.status = providerauth.StatusVoided
	})
}

func (h *authHarness) reduce(t *rapid.T) {
	i := h.pick(t)
	m := h.models[i]
	rem := m.held - m.captured
	to := rapid.OneOf(rapid.Just(int64(-1)), rapid.Just(int64(0)), rapid.Just(rem), rapid.Just(rem+1), rapid.Just(rem-1),
		rapid.Int64Range(-3, 30)).Draw(t, "reduceTo")
	label, want := predictReduce(m, to)
	h.expect(t, "reduce", label, h.aggs[i].Reduce(to), want, func() {
		m.held = m.captured + to
		m.settle()
	})
}

func (h *authHarness) reauthorize(t *rapid.T) {
	i := h.pick(t)
	amt := rapid.OneOf(rapid.Int64Range(-1, 1), rapid.Int64Range(1, 25)).Draw(t, "reauthorizeAmount")
	newID := providerauth.ID(fmt.Sprintf("hold_%d", h.nextID+1))
	if rapid.IntRange(0, 7).Draw(t, "emptyID") == 0 {
		newID = ""
	}
	m := h.models[i]
	label, want := predictReauthorize(m, newID, amt)
	next, err := h.aggs[i].Reauthorize(newID, amt, h.now)
	if want != nil && next != nil {
		t.Fatalf("a refused reauthorize returned a hold: %+v", viewOf(next))
	}
	h.expect(t, "reauthorize", label, err, want, func() {
		h.nextID++
		fresh := &authModel{
			id: newID, scenario: m.scenario, reference: m.reference, currency: m.currency, held: amt,
			status: providerauth.StatusAuthorized, expiresAt: h.now.Add(modelValidity(m.scenario)), createdAt: h.now,
			limitToken: m.limitToken,
		}
		m.held = m.captured
		m.status = providerauth.StatusSuperseded
		m.supersededBy = newID
		h.aggs = append(h.aggs, next)
		h.models = append(h.models, fresh)
	})
}

// advance runs the next legal money movement on the current hold through the same checked path (a partial
// capture while it is open and not expired, else a partial refund of what was captured), so the generator
// spends its steps on holds with money on them instead of on closed ones.
func (h *authHarness) advance(t *rapid.T) {
	i := len(h.models) - 1
	m := h.models[i]
	remaining, refundable := m.held-m.captured, m.captured-m.refunded
	open := m.status == providerauth.StatusAuthorized && h.now.Before(m.expiresAt)
	switch {
	case open && remaining > 0:
		amt := rapid.Int64Range(1, remaining).Draw(t, "advanceCapture")
		label, want := predictCapture(m, amt, h.now)
		h.expect(t, "capture", label, h.aggs[i].Capture("adv", amt, h.now), want, func() {
			m.captured += amt
			m.movements = append(m.movements, providerauth.Movement{ID: "adv", Kind: providerauth.KindCapture, AmountMinor: amt, At: h.now})
			m.settle()
		})
	case refundable > 0:
		amt := rapid.Int64Range(1, refundable).Draw(t, "advanceRefund")
		label, want := predictRefund(m, amt)
		h.expect(t, "refund", label, h.aggs[i].Refund("adv", amt, h.now), want, func() {
			m.refunded += amt
			m.movements = append(m.movements, providerauth.Movement{ID: "adv", Kind: providerauth.KindRefund, AmountMinor: amt, At: h.now})
		})
	}
}

func (h *authHarness) bind(t *rapid.T) {
	i := h.pick(t)
	token := rapid.SampledFrom([]string{"", "tok_approve_lim", "tok_expire-early_x"}).Draw(t, "limitToken")
	h.aggs[i].BindLimitToken(token)
	h.models[i].limitToken = token
	h.cov.ran("ok:bind")
	h.compareAll(t, "bind")
}

func (h *authHarness) tick(t *rapid.T) {
	d := rapid.OneOf(
		rapid.Int64Range(0, int64(10*time.Minute)),
		rapid.Int64Range(0, int64(3*24*time.Hour)),
	).Draw(t, "advance")
	h.now = h.now.Add(time.Duration(d))
}

// tickToExpiry moves the clock to just before, exactly at or just after the current hold's expiry (never
// backwards), so the capture boundary is exercised at every validity.
func (h *authHarness) tickToExpiry(t *rapid.T) {
	m := h.models[len(h.models)-1]
	target := m.expiresAt.Add(time.Duration(rapid.Int64Range(-1, 1).Draw(t, "aroundExpiry")))
	if target.After(h.now) {
		h.now = target
	}
}

// check is the invariant action: every hold equals its model through the getters, Snapshot and
// Restore(Snapshot); the amounts stay within bounds; the copies handed out never alias the aggregate.
func (h *authHarness) check(t *rapid.T) {
	h.compareAll(t, "check")
	for i, a := range h.aggs {
		m := h.models[i]
		if got := a.Snapshot(); !reflect.DeepEqual(got, m.snapshot()) {
			t.Fatalf("Snapshot of hold %d = %+v, model %+v", i, got, m.snapshot())
		}
		if got := viewOf(providerauth.Restore(m.snapshot())); !reflect.DeepEqual(got, m.view()) {
			t.Fatalf("Restore(Snapshot) of hold %d = %+v, model %+v", i, got, m.view())
		}
		checkBounds(t, viewOf(a))
		checkNoAlias(t, a, m)
	}
}

func checkBounds(t *rapid.T, v authView) {
	t.Helper()
	if v.Refunded < 0 || v.Refunded > v.Captured || v.Captured > v.Held || v.Remaining != v.Held-v.Captured {
		t.Fatalf("amounts out of bounds: %+v", v)
	}
	open := v.Status == providerauth.StatusAuthorized
	if open != (v.Remaining > 0) {
		t.Fatalf("status %s with %d remaining", v.Status, v.Remaining)
	}
	if (v.Status == providerauth.StatusSuperseded) != (v.SupersededBy != "") {
		t.Fatalf("status %s superseded by %q", v.Status, v.SupersededBy)
	}
}

// checkNoAlias writes into every slice handed out (Movements, Snapshot, the snapshot given to Restore) and
// requires the aggregate unchanged.
func checkNoAlias(t *rapid.T, a *providerauth.Authorization, m *authModel) {
	t.Helper()
	if len(m.movements) == 0 {
		return
	}
	a.Movements()[0].AmountMinor = -99
	a.Snapshot().Movements[0].AmountMinor = -98
	s := m.snapshot()
	r := providerauth.Restore(s)
	s.Movements[0].AmountMinor = -97
	if !reflect.DeepEqual(viewOf(a), m.view()) || !reflect.DeepEqual(viewOf(r), m.view()) {
		t.Fatalf("a copy handed out aliases the hold's movements: %+v / %+v, model %+v", viewOf(a), viewOf(r), m.view())
	}
}

func (h *authHarness) states() []string {
	out := make([]string, 0, len(h.models))
	for _, m := range h.models {
		s := string(m.status)
		if m.status == providerauth.StatusAuthorized && !h.now.Before(m.expiresAt) {
			s += "-EXPIRED"
		}
		out = append(out, s)
	}
	return out
}

func runAuthorizationModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		start := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
		sc := rapid.SampledFrom([]providertoken.Scenario{providertoken.Approve, providertoken.ExpireEarly}).Draw(t, "scenario")
		held := rapid.OneOf(rapid.Just(int64(1)), rapid.Int64Range(1, 25)).Draw(t, "held")
		a, err := providerauth.Authorize("hold_0", sc, "cs-1", "EUR", held, start)
		if err != nil {
			t.Fatal(err)
		}
		h := &authHarness{cov: cov, now: start, aggs: []*providerauth.Authorization{a}, models: []*authModel{{
			id: "hold_0", scenario: sc, reference: "cs-1", currency: "EUR", held: held,
			status: providerauth.StatusAuthorized, expiresAt: start.Add(modelValidity(sc)), createdAt: start,
		}}}
		h.compareAll(t, "authorize")
		cov.repeat(t, map[string]func(*rapid.T){
			"capture": h.capture, "refund": h.refund, "void": h.void, "reduce": h.reduce,
			"reauthorize": h.reauthorize, "bind": h.bind, "tick": h.tick, "tickToExpiry": h.tickToExpiry,
			"advance": h.advance,
		}, h.check, h.states)
	})
}

// TestAuthorizationModelProp: random capture / refund / void / reduce / reauthorize / bind-limit-token / time
// passing (including the exact expiry instant) over a whole reauthorization chain, legal and illegal: every
// command is accepted or refused exactly as an independent model predicts (errors.Is the documented error), a
// refusal changes no hold, the getters, Snapshot and Restore(Snapshot) all equal the model, the amounts stay
// within bounds, the status agrees with what remains, and no slice handed out aliases the hold.
func TestAuthorizationModelProp(t *testing.T) {
	runAuthorizationModel(t, nil)
}

// TestAuthorizationModelPropCoverage: the generator of TestAuthorizationModelProp reaches every state
// (including an expired AUTHORIZED hold), runs every action and produces every accepted and refused outcome
// at rapid's default 100 checks. A hold closes after a few commands, so the twin pools three rapid.Check runs
// into one count (verified stable with -count=300).
func TestAuthorizationModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		runAuthorizationModel(t, cov)
	}
	cov.require(t,
		[]string{
			"ok:capture", "ok:refund", "ok:void", "ok:reduce", "ok:reauthorize", "ok:bind",
			"refused:capture:illegal", "refused:capture:expired", "refused:capture:invalid", "refused:capture:over",
			"refused:refund:invalid", "refused:refund:over", "refused:void:illegal",
			"refused:reduce:illegal", "refused:reduce:invalid", "refused:reduce:raise",
			"refused:reauthorize:illegal", "refused:reauthorize:invalid",
		},
		[]string{
			string(providerauth.StatusCaptured), string(providerauth.StatusVoided), string(providerauth.StatusSuperseded),
			string(providerauth.StatusAuthorized) + "-EXPIRED",
		})
}
