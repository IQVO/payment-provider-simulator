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

// TestAuthorizeRefusesProp: Authorize accepts exactly a hold-placing scenario, a non-empty id and reference, a
// three-letter upper-case currency and a positive amount; whatever else is refused with a validation or illegal
// transition error and returns no hold. An accepted hold is AUTHORIZED for the whole amount, expires after the
// scenario's documented validity and carries the id, reference, scenario and currency it was asked for.
func TestAuthorizeRefusesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sc := rapid.SampledFrom(providertoken.All()).Draw(t, "scenario")
		id := rapid.SampledFrom([]providerauth.ID{"", "hold_1"}).Draw(t, "id")
		ref := rapid.SampledFrom([]string{"", "cs-1"}).Draw(t, "ref")
		cur := rapid.OneOf(rapid.SampledFrom([]string{"", "EU", "eur", "EURO", "E1R", "BRL", "USD", "AZZ", "@AA", "AA["}), rapid.StringN(0, 4, -1)).Draw(t, "currency")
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
		want := authView{
			ID: id, Scenario: sc, Reference: ref, Currency: cur, Held: amt, Remaining: amt,
			Status: providerauth.StatusAuthorized, ExpiresAt: now.Add(modelValidity(sc)), CreatedAt: now,
		}
		if got := viewOf(a); !reflect.DeepEqual(got, want) {
			t.Fatalf("new hold = %+v, want %+v", got, want)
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
