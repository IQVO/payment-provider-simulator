package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	inboundhttp "github.com/IQVO/payment-provider-simulator/internal/adapters/inbound/http"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/memory"
	"github.com/IQVO/payment-provider-simulator/internal/application/ports"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// The service model. This service publishes no CloudEvents (no outbox, no Kafka producer in the use cases), so
// "no second event" is checked as "no second write": after every request every hold read back through
// GetAuthorization equals the model and the idempotency store holds exactly the keys the model stored.

const (
	svcTTL             = 24 * time.Hour // the documented replay window (ADR 0005 addendum)
	svcApproveValidity = 7 * 24 * time.Hour
	svcEarlyValidity   = 5 * time.Minute
)

type svcHold struct {
	view views.Hold // the read model the service must answer, built from the model alone
	// limitToken is the delegated token the hold was placed with ("" for none).
	limitToken string
}

type svcKey struct {
	fp        string
	answer    views.Answer
	claimedAt time.Time
}

type svcLimit struct {
	limits   providertoken.Limits
	mintedAt time.Time
}

// svcOutcome is what the model predicts for the effect of a claimed request.
type svcOutcome struct {
	label string
	err   error                        // the refusal, or nil
	check func(*rapid.T, views.Answer) // the postcondition on an accepted answer
	apply func(views.Answer)           // the model change of an accepted answer
}

// svcReq is one request: how to send it, and what the model expects of it, evaluated when it is sent (a retry
// re-evaluates the same request against the state at that moment).
type svcReq struct {
	op, key, fp string
	pre         func() (string, error) // a refusal before the key is claimed (nothing stored)
	effect      func() svcOutcome
	exec        func() (views.Answer, error)
}

type svcHarness struct {
	cov    *modelCoverage
	store  *memory.Store
	clock  *memory.Clock
	deps   usecases.Deps
	holds  map[string]*svcHold
	order  []string
	limits map[string]svcLimit
	keys   map[string]*svcKey
	tokens []string // tokens minted so far
	seen   map[string]bool
	last   *svcReq
	// lastAuth are the inputs of the last authorize sent (tweak changes one of them).
	lastAuth *svcAuthArgs
	nkey     int
}

func newSvcHarness(cov *modelCoverage) *svcHarness {
	clock := memory.NewClock(t0)
	s := memory.NewStoreClock(clock)
	return &svcHarness{
		cov: cov, store: s, clock: clock,
		deps: usecases.Deps{
			UoW: memory.NewUnitOfWork(s), Authorizations: memory.NewAuthorizations(s), TokenLimits: memory.NewTokenLimits(s),
			Idempotency: memory.NewIdempotency(s), Clock: clock, IDs: &memory.IDs{}, Refusals: inboundhttp.NewRefusals(),
		},
		holds: map[string]*svcHold{}, limits: map[string]svcLimit{}, keys: map[string]*svcKey{}, seen: map[string]bool{},
	}
}

// svcSlug is the replay class table of the problem catalogue as the README documents it: every refusal a use
// case can return is FINAL (stored under its slug) except over-refund, which is RETRYABLE (released).
func svcSlug(err error) (slug string, stored bool) {
	for _, c := range []struct {
		err  error
		slug string
	}{
		{ports.ErrNotFound, "not-found"}, {providerauth.ErrOverCapture, "over-capture"},
		{providerauth.ErrHoldExpired, "hold-expired"}, {providerauth.ErrNotAReduction, "not-a-reduction"},
		{shared.ErrIllegalTransition, "illegal-transition"}, {shared.ErrValidation, "validation-failed"},
	} {
		if errors.Is(err, c.err) {
			return c.slug, true
		}
	}
	return "", false
}

func (h *svcHarness) now() time.Time { return h.clock.Now() }

func (h *svcHarness) live(k *svcKey) bool { return h.now().Sub(k.claimedAt) < svcTTL }

// key draws the Idempotency-Key of a new request: a fresh key mostly, sometimes one already used, rarely none.
func (h *svcHarness) key(t *rapid.T) string {
	switch rapid.IntRange(0, 9).Draw(t, "keyKind") {
	case 0:
		return ""
	case 1:
		if len(h.keys) > 0 {
			used := make([]string, 0, len(h.keys))
			for k := range h.keys {
				used = append(used, k)
			}
			sort.Strings(used)
			return rapid.SampledFrom(used).Draw(t, "usedKey")
		}
	}
	h.nkey++
	return fmt.Sprintf("k%d", h.nkey)
}

// send runs one request and checks it against the model: pre-key refusals, the required key, replay and reuse
// of a live key, then the effect's prediction and its replay class.
func (h *svcHarness) send(t *rapid.T, r *svcReq) {
	h.last = r
	ans, err := r.exec()
	switch label, want := r.pre(); {
	case want != nil:
		h.expectErr(t, r.op+":pre:"+label, err, want)
	case r.key == "":
		h.expectErr(t, r.op+":nokey", err, usecases.ErrIdempotencyKeyRequired)
	default:
		h.keyed(t, r, ans, err)
	}
	h.compare(t, r.op)
}

func (h *svcHarness) expectErr(t *rapid.T, outcome string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", outcome, err, want)
	}
	h.cov.ran(outcome)
}

func (h *svcHarness) keyed(t *rapid.T, r *svcReq, ans views.Answer, err error) {
	if k, ok := h.keys[r.key]; ok && h.live(k) {
		if k.fp != r.fp {
			h.expectErr(t, "reuse", err, usecases.ErrIdempotencyKeyReused)
			return
		}
		want := k.answer
		want.Replayed = true
		if err != nil || !reflect.DeepEqual(ans, want) {
			t.Fatalf("replay of %s under %s = %+v, %v; want %+v", r.op, r.key, ans, err, want)
		}
		h.cov.ran("replay:" + string(want.Kind))
		return
	}
	if _, ok := h.keys[r.key]; ok {
		h.cov.ran("expired-key")
	}
	o := r.effect()
	if o.err == nil {
		h.accepted(t, r, o, ans, err)
		return
	}
	h.refused(t, r, o, ans, err)
}

func (h *svcHarness) accepted(t *rapid.T, r *svcReq, o svcOutcome, ans views.Answer, err error) {
	if err != nil || ans.Replayed {
		t.Fatalf("%s: %+v, %v; want an accepted first answer (%s)", r.op, ans, err, o.label)
	}
	o.check(t, ans)
	o.apply(ans)
	h.keys[r.key] = &svcKey{fp: r.fp, answer: ans, claimedAt: h.now()}
	h.cov.ran("ok:" + r.op + ":" + o.label)
}

func (h *svcHarness) refused(t *rapid.T, r *svcReq, o svcOutcome, ans views.Answer, err error) {
	if !errors.Is(err, o.err) || !reflect.DeepEqual(ans, views.Answer{}) {
		t.Fatalf("%s: %+v, %v; want refusal %v (%s)", r.op, ans, err, o.err, o.label)
	}
	slug, stored := svcSlug(o.err)
	if stored {
		h.keys[r.key] = &svcKey{fp: r.fp, claimedAt: h.now(), answer: views.Answer{Kind: views.KindProblem, Slug: slug, Detail: err.Error()}}
	}
	h.cov.ran(fmt.Sprintf("refused:%s:%s:stored=%v", r.op, o.label, stored))
}

// compare is the "no second write" check: every hold equals its model and the store holds a record for
// exactly the keys the model stored.
func (h *svcHarness) compare(t *rapid.T, after string) {
	t.Helper()
	for _, id := range h.order {
		got, err := usecases.GetAuthorization{Deps: h.deps}.Execute(context.Background(), id)
		if want := h.holds[id].view; err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("after %s hold %s = %+v, %v\nmodel %+v", after, id, got, err, want)
		}
	}
	for i := 1; i <= h.nkey; i++ {
		k := fmt.Sprintf("k%d", i)
		_, stored := h.keys[k]
		if held := h.store.Held(k); held != map[bool]int{true: 1, false: 0}[stored] {
			t.Fatalf("after %s the store holds %d records for %s, model stored=%v", after, held, k, stored)
		}
	}
}

// fresh fails unless id is a new, non-empty id the service never answered before.
func (h *svcHarness) fresh(t *rapid.T, what, id string) {
	t.Helper()
	if id == "" || h.seen[id] {
		t.Fatalf("%s id %q is not fresh", what, id)
	}
	h.seen[id] = true
}

func runServiceModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newSvcHarness(cov)
		cov.repeat(t, map[string]func(*rapid.T){
			"mint": h.mint, "authorize": h.authorize, "capture": h.capture, "refund": h.refund,
			"void": h.void, "reduce": h.reduce, "reauthorize": h.reauthorize,
			"retry": h.retry, "reuse": h.reuse, "tick": h.tick, "advance": h.advance, "remint": h.remint, "tweak": h.tweak,
		}, func(t *rapid.T) { h.compare(t, "check") }, h.states)
	})
}

func (h *svcHarness) states() []string {
	out := make([]string, 0, len(h.holds))
	for _, id := range h.order {
		out = append(out, h.holds[id].view.Status)
	}
	return out
}

// retry re-sends the previous request with the same key and body.
func (h *svcHarness) retry(t *rapid.T) {
	if h.last == nil {
		return
	}
	h.send(t, h.last)
}

// reuse sends a different request under the previous request's key.
func (h *svcHarness) reuse(t *rapid.T) {
	if h.last == nil || h.last.key == "" {
		return
	}
	key := h.last.key
	gens := []func(*rapid.T, string) *svcReq{h.genAuthorize, h.genMint, h.genCapture, h.genVoid}
	h.send(t, gens[rapid.IntRange(0, len(gens)-1).Draw(t, "reuseWith")](t, key))
}

func (h *svcHarness) tick(t *rapid.T) {
	switch rapid.IntRange(0, 3).Draw(t, "tickKind") {
	case 0:
		h.clock.Advance(svcTTL) // every stored key leaves its replay window
	case 1:
		h.clock.Advance(time.Duration(rapid.Int64Range(0, int64(2*svcEarlyValidity+time.Minute)).Draw(t, "short")))
	default:
		h.clock.Advance(time.Duration(rapid.Int64Range(0, int64(2*time.Hour)).Draw(t, "advance")))
	}
}

// TestServiceModelProp: random token mints (with and without limits), authorizations over every scenario,
// captures, refunds, voids, reductions and reauthorizations through the real use cases over the in-memory
// adapters, with retries of the previous request, reused and missing Idempotency-Keys and time passing the
// replay window and the hold and token expiries. Every answer and refusal equals what an independent model
// predicts; a replay returns the first answer (or the stored FINAL refusal) marked Replayed and writes nothing;
// a reused key is refused; a RETRYABLE refusal stores nothing; every hold read back equals the model.
func TestServiceModelProp(t *testing.T) {
	runServiceModel(t, nil)
}

// TestServiceModelPropCoverage: the generator of TestServiceModelProp produces every accepted and refused
// outcome and reaches every hold state at rapid's default 100 checks; three runs are pooled because the model
// has ~40 required outcomes (verified stable with -count=300).
func TestServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		runServiceModel(t, cov)
	}
	cov.require(t, svcRequiredOutcomes(),
		[]string{string(providerauth.StatusCaptured), string(providerauth.StatusVoided), string(providerauth.StatusSuperseded)})
}

func svcRequiredOutcomes() []string {
	out := []string{
		"replay:" + string(views.KindHold), "replay:" + string(views.KindToken), "replay:" + string(views.KindMovement),
		"replay:" + string(views.KindDone), "replay:" + string(views.KindDeclined), "replay:" + string(views.KindProblem),
		"reuse", "expired-key", "authorize:pre:token", "authorize:pre:timeout", "mint:pre:invalid", "capture:nokey",
		"ok:mint:token", "ok:mint:limited", "ok:authorize:hold", "ok:authorize:declined", "ok:authorize:limit-" + providertoken.LimitMaxAmountMinor,
		"ok:authorize:limit-" + providertoken.LimitCurrency, "ok:authorize:limit-" + providertoken.LimitExpiresAt,
		"ok:capture:movement", "ok:capture:limit-" + providertoken.LimitMaxAmountMinor, "ok:refund:movement",
		"ok:void:done", "ok:reduce:done", "ok:reauthorize:hold",
		"refused:mint:limited-before:stored=true", "refused:mint:other-limits:stored=true",
		"refused:authorize:invalid:stored=true", "refused:capture:not-found:stored=true",
		"refused:capture:over:stored=true", "refused:capture:expired:stored=true", "refused:capture:illegal:stored=true",
		"refused:refund:over:stored=false", "refused:void:illegal:stored=true", "refused:reduce:raise:stored=true",
		"refused:reauthorize:illegal:stored=true",
	}
	return out
}

// svcValidity is the documented hold validity of a scenario.
func svcValidity(sc providertoken.Scenario) time.Duration {
	if sc == providertoken.ExpireEarly {
		return svcEarlyValidity
	}
	return svcApproveValidity
}

// svcLimitBroken is the first limit of l a request breaks, in the documented order (expiry, currency, amount).
func svcLimitBroken(l svcLimit, amount int64, currency string, now time.Time) string {
	switch {
	case l.limits.ExpiresInSeconds > 0 && !now.Before(l.mintedAt.Add(time.Duration(l.limits.ExpiresInSeconds)*time.Second)):
		return providertoken.LimitExpiresAt
	case l.limits.Currency != "" && l.limits.Currency != currency:
		return providertoken.LimitCurrency
	case l.limits.MaxAmountMinor > 0 && amount > l.limits.MaxAmountMinor:
		return providertoken.LimitMaxAmountMinor
	}
	return ""
}

// declineFor is the outcome of a request that breaks the limit named broken.
func declineFor(broken string) svcOutcome {
	return svcOutcome{label: "limit-" + broken, check: func(t *rapid.T, a views.Answer) {
		if a.Kind != views.KindDeclined || a.Code != providertoken.LimitExceededCode || !strings.Contains(a.Detail, broken) {
			t.Fatalf("limit decline = %+v, want %s naming %s", a, providertoken.LimitExceededCode, broken)
		}
	}, apply: func(views.Answer) {}}
}
