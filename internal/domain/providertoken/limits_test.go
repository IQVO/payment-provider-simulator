package providertoken_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

var minted = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func TestLimitsValidate(t *testing.T) {
	ok := []providertoken.Limits{
		{Currency: "BRL", MaxAmountMinor: 5000},
		{Currency: "BRL", MaxAmountMinor: 5000, ExpiresInSeconds: 60},
		{Currency: "EUR"},
		{ExpiresInSeconds: 1},
		{ExpiresInSeconds: providertoken.MaxExpiresInSeconds},
	}
	for _, l := range ok {
		if err := l.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", l, err)
		}
	}
	bad := map[string]providertoken.Limits{
		"empty":                {},
		"lower-case currency":  {Currency: "brl"},
		"short currency":       {Currency: "BR"},
		"negative max":         {Currency: "BRL", MaxAmountMinor: -1},
		"max without currency": {MaxAmountMinor: 5000},
		"negative expiry":      {Currency: "BRL", ExpiresInSeconds: -5},
		"expiry beyond bound":  {Currency: "BRL", ExpiresInSeconds: providertoken.MaxExpiresInSeconds + 1},
	}
	for name, l := range bad {
		if err := l.Validate(); !errors.Is(err, shared.ErrValidation) {
			t.Errorf("%s: Validate(%+v) = %v, want validation", name, l, err)
		}
	}
}

func TestNewDelegationDatesTheExpiryFromTheMint(t *testing.T) {
	d, err := providertoken.NewDelegation("tok_approve_a", providertoken.Limits{Currency: "BRL", ExpiresInSeconds: 90}, minted)
	if err != nil {
		t.Fatal(err)
	}
	if want := minted.Add(90 * time.Second); !d.ExpiresAt.Equal(want) || !d.MintedAt.Equal(minted) {
		t.Errorf("delegation = %+v, want expiry %v", d, want)
	}
	noExpiry, err := providertoken.NewDelegation("tok_approve_a", providertoken.Limits{Currency: "BRL"}, minted)
	if err != nil || !noExpiry.ExpiresAt.IsZero() {
		t.Errorf("without expiresInSeconds ExpiresAt = %v, %v; want zero", noExpiry.ExpiresAt, err)
	}
}

func TestNewDelegationOnlyForHoldScenarios(t *testing.T) {
	l := providertoken.Limits{Currency: "BRL"}
	for _, tok := range []string{"tok_approve", "tok_expire-early_x"} {
		if _, err := providertoken.NewDelegation(tok, l, minted); err != nil {
			t.Errorf("%s: %v", tok, err)
		}
	}
	for _, tok := range []string{"tok_decline", "tok_timeout", "tok_insufficient-funds", "tok_authentication-denied_x"} {
		if _, err := providertoken.NewDelegation(tok, l, minted); !errors.Is(err, shared.ErrValidation) {
			t.Errorf("%s: err = %v, want validation (the scenario never reaches an amount)", tok, err)
		}
	}
	if _, err := providertoken.NewDelegation("pm_1", l, minted); !errors.Is(err, shared.ErrValidation) {
		t.Errorf("unknown token: err = %v", err)
	}
	if _, err := providertoken.NewDelegation("tok_approve", providertoken.Limits{}, minted); !errors.Is(err, shared.ErrValidation) {
		t.Errorf("empty limits: err = %v", err)
	}
}

func TestDelegationCheck(t *testing.T) {
	d, err := providertoken.NewDelegation("tok_approve_a", providertoken.Limits{Currency: "BRL", MaxAmountMinor: 5000, ExpiresInSeconds: 600}, minted)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		amount    int64
		currency  string
		at        time.Time
		wantLimit string
	}{
		{"at the ceiling", 5000, "BRL", minted, ""},
		{"one over the ceiling", 5001, "BRL", minted, providertoken.LimitMaxAmountMinor},
		{"another currency", 100, "EUR", minted, providertoken.LimitCurrency},
		{"last second", 100, "BRL", minted.Add(599 * time.Second), ""},
		{"at the expiry instant", 100, "BRL", minted.Add(600 * time.Second), providertoken.LimitExpiresAt},
		{"expired and over: expiry first", 9999, "EUR", minted.Add(time.Hour), providertoken.LimitExpiresAt},
		{"wrong currency and over: currency first", 9999, "EUR", minted, providertoken.LimitCurrency},
	}
	for _, c := range cases {
		err := d.Check(c.amount, c.currency, c.at)
		if c.wantLimit == "" {
			if err != nil {
				t.Errorf("%s: %v, want within limits", c.name, err)
			}
			continue
		}
		var exceeded *providertoken.LimitExceeded
		if !errors.As(err, &exceeded) || !errors.Is(err, providertoken.ErrTokenLimitExceeded) {
			t.Errorf("%s: err = %v, want a LimitExceeded", c.name, err)
			continue
		}
		if exceeded.Limit != c.wantLimit || !strings.Contains(exceeded.Detail, c.wantLimit) {
			t.Errorf("%s: limit %q detail %q, want the limit %q named", c.name, exceeded.Limit, exceeded.Detail, c.wantLimit)
		}
	}
}

func TestDelegationWithoutCeilingOrCurrencyChecksOnlyWhatIsSet(t *testing.T) {
	d, _ := providertoken.NewDelegation("tok_approve_a", providertoken.Limits{ExpiresInSeconds: 60}, minted)
	if err := d.Check(1_000_000_000, "JPY", minted); err != nil {
		t.Errorf("only an expiry is set: %v", err)
	}
	c, _ := providertoken.NewDelegation("tok_approve_b", providertoken.Limits{Currency: "BRL"}, minted)
	if err := c.Check(1_000_000_000, "BRL", minted.Add(1000*time.Hour)); err != nil {
		t.Errorf("only a currency is set: %v", err)
	}
}
