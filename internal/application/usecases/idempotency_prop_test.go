package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
)

// idemHarness runs authorize / capture / refund through the real use cases over the in-memory doubles, with keys
// drawn from a tiny pool so that keys collide often.
type idemHarness struct {
	r     *rig
	done  map[string]idemCall // key -> the first SUCCESSFUL call under it
	holds []string
}

type idemCall struct {
	cmd    string
	answer views.Answer
}

func (h *idemHarness) key(t *rapid.T) string {
	return rapid.SampledFrom([]string{"k0", "k1", "k2", "k3"}).Draw(t, "key")
}

func (h *idemHarness) holdID(t *rapid.T) string {
	if len(h.holds) == 0 || rapid.IntRange(0, 9).Draw(t, "unknown") == 0 {
		return "hold_unknown"
	}
	return rapid.SampledFrom(h.holds).Draw(t, "hold")
}

// views of every hold, to prove a replay changes nothing.
func (h *idemHarness) state(t *rapid.T) []views.Hold {
	var out []views.Hold
	for _, id := range h.holds {
		v, err := (usecases.GetAuthorization{Deps: h.r.deps}).Execute(context.Background(), id)
		if err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		out = append(out, v)
	}
	return out
}

// run executes call under key and checks the idempotency contract against what the model remembers.
func (h *idemHarness) run(t *rapid.T, key, cmd string, call func() (views.Answer, error)) (views.Answer, error) {
	before := h.state(t)
	ans, err := call()
	first, seen := h.done[key]
	switch {
	case seen && first.cmd != cmd:
		if !errors.Is(err, usecases.ErrIdempotencyKeyReused) {
			t.Fatalf("key %s reused for %q (first %q): err = %v, want ErrIdempotencyKeyReused", key, cmd, first.cmd, err)
		}
	case seen:
		want := first.answer
		want.Replayed = true
		if err != nil || !reflect.DeepEqual(ans, want) {
			t.Fatalf("replay of %q under %s = %+v, %v; want %+v", cmd, key, ans, err, want)
		}
	case err == nil:
		h.done[key] = idemCall{cmd: cmd, answer: ans}
	}
	if seen && !reflect.DeepEqual(before, h.state(t)) {
		t.Fatalf("a replay or a reused key changed a hold under %s", key)
	}
	return ans, err
}

func (h *idemHarness) authorize(t *rapid.T) {
	key := h.key(t)
	amt := rapid.Int64Range(-1, 3000).Draw(t, "amount")
	token := rapid.SampledFrom([]string{"tok_approve", "tok_expire-early", "tok_decline", "tok_approve_x"}).Draw(t, "token")
	cmd := fmt.Sprint("authorize ", amt, " ", token)
	ans, err := h.run(t, key, cmd, func() (views.Answer, error) {
		return usecases.Authorize{Deps: h.r.deps}.Execute(context.Background(), usecases.AuthorizeInput{
			Key: key, AmountMinor: amt, Currency: "EUR", PaymentMethodToken: token, Reference: "cs-1"})
	})
	if err == nil && ans.Kind == views.KindHold && !ans.Replayed {
		h.holds = append(h.holds, ans.ID)
	}
}

func (h *idemHarness) movement(t *rapid.T, op string, exec func(usecases.HoldCommand) (views.Answer, error)) {
	key, id := h.key(t), h.holdID(t)
	amt := rapid.Int64Range(-1, 1500).Draw(t, "amount")
	h.run(t, key, fmt.Sprint(op, " ", id, " ", amt), func() (views.Answer, error) {
		return exec(usecases.HoldCommand{Key: key, HoldID: id, AmountMinor: amt})
	})
}

func (h *idemHarness) capture(t *rapid.T) {
	h.movement(t, "capture", func(c usecases.HoldCommand) (views.Answer, error) {
		return usecases.Capture{Deps: h.r.deps}.Execute(context.Background(), c)
	})
}

func (h *idemHarness) refund(t *rapid.T) {
	h.movement(t, "refund", func(c usecases.HoldCommand) (views.Answer, error) {
		return usecases.Refund{Deps: h.r.deps}.Execute(context.Background(), c)
	})
}

func (h *idemHarness) check(t *rapid.T) {
	for _, v := range h.state(t) {
		if v.CapturedMinor < 0 || v.CapturedMinor > v.HeldMinor || v.RefundedMinor < 0 || v.RefundedMinor > v.CapturedMinor {
			t.Fatalf("hold amounts out of bounds: %+v", v)
		}
	}
	if _, err := (usecases.Capture{Deps: h.r.deps}).Execute(context.Background(), usecases.HoldCommand{HoldID: "hold_1", AmountMinor: 1}); !errors.Is(err, usecases.ErrIdempotencyKeyRequired) {
		t.Fatalf("an empty key must be ErrIdempotencyKeyRequired, got %v", err)
	}
}

// TestIdempotencyReplayProp: under any interleaving of authorize / capture / refund with colliding keys, a key
// whose first call succeeded answers the same request with the first answer byte for byte (marked Replayed),
// refuses a different request with ErrIdempotencyKeyReused, and neither changes any hold; holds never
// over-capture or over-refund; an empty key is always refused.
func TestIdempotencyReplayProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := &idemHarness{r: newRig(), done: map[string]idemCall{}}
		t.Repeat(map[string]func(*rapid.T){"authorize": h.authorize, "capture": h.capture, "refund": h.refund, "": h.check})
	})
}
