package features_test

import (
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// registerDelegatedSteps are the steps of delegated_tokens.feature (ADR 0007):
// tokens minted with limits and the requests that exercise them.
func registerDelegatedSteps(sc *godog.ScenarioContext, get func() *world) {
	sc.Step(`^a token for scenario "([^"]*)" limited to (\d+) minor units of ([A-Z]{3})$`, func(s string, max int, cur string) error {
		return get().issueLimited(s, fmt.Sprintf(`{"currency":%q,"maxAmountMinor":%d}`, cur, max))
	})
	sc.Step(`^a token for scenario "([^"]*)" limited to (\d+) minor units of ([A-Z]{3}) for (\d+) seconds$`, func(s string, max int, cur string, secs int) error {
		return get().issueLimited(s, fmt.Sprintf(`{"currency":%q,"maxAmountMinor":%d,"expiresInSeconds":%d}`, cur, max, secs))
	})
	sc.Step(`^I mint a token for scenario "([^"]*)" with limits (\{.*\})$`, func(s, limits string) error {
		return get().issueLimited(s, limits)
	})
	sc.Step(`^I authorize (\d+) in ([A-Z]{3}) with that token$`, func(n int, cur string) error {
		return get().authorizeIn(n, cur, "")
	})
	sc.Step(`^I authorize (\d+) in ([A-Z]{3}) with that token under key "([^"]*)"$`, func(n int, cur, key string) error {
		return get().authorizeIn(n, cur, key)
	})
	sc.Step(`^I capture (\d+) under key "([^"]*)"$`, func(n int, key string) error {
		w := get()
		return w.do("POST", "/authorizations/"+w.holdID+"/captures", key, fmt.Sprintf(`{"amountMinor":%d}`, n))
	})
	sc.Step(`^(\d+) seconds pass$`, func(n int) error { return get().advanceSeconds(n) })
	sc.Step(`^the problem detail names the limit "([^"]*)"$`, func(limit string) error {
		w := get()
		if d, _ := w.body["detail"].(string); !strings.Contains(d, limit) {
			return fmt.Errorf("detail %q does not name the limit %s", d, limit)
		}
		return nil
	})
	sc.Step(`^the token answer echoes the limit "([^"]*)" as (\d+)$`, func(field string, n int) error {
		w := get()
		limits, _ := w.body["limits"].(map[string]any)
		if limits[field] != float64(n) {
			return fmt.Errorf("limits.%s = %v, want %d (%v)", field, limits[field], n, w.body)
		}
		return nil
	})
	sc.Step(`^the answer is a replay$`, func() error {
		if !get().replayed {
			return fmt.Errorf("the answer is not marked Idempotency-Replayed")
		}
		return nil
	})
	sc.Step(`^the last two answers are byte for byte the same$`, func() error {
		r := get().raws
		if len(r) < 2 || r[len(r)-1] != r[len(r)-2] {
			return fmt.Errorf("the last two answers differ: %v", r[max(0, len(r)-2):])
		}
		return nil
	})
}

// issueLimited mints a token with the given limits JSON through POST /tokens
// and keeps it as the scenario's token when the mint succeeded.
func (w *world) issueLimited(scenario, limits string) error {
	if err := w.do("POST", "/tokens", "", fmt.Sprintf(`{"scenario":%q,"limits":%s}`, scenario, limits)); err != nil {
		return err
	}
	if tok, _ := w.body["token"].(string); w.status == 201 && tok != "" {
		w.token = tok
	}
	return nil
}

func (w *world) authorizeIn(amount int, currency, key string) error {
	body := fmt.Sprintf(`{"amountMinor":%d,"currency":%q,"paymentMethodToken":%q,"reference":"cs-1"}`, amount, currency, w.token)
	if err := w.do("POST", "/authorizations", key, body); err != nil {
		return err
	}
	if id, ok := w.body["id"].(string); ok && w.status == 201 {
		w.holdID = id
	}
	return nil
}

func (w *world) advanceSeconds(n int) error {
	w.clock.Advance(time.Duration(n) * time.Second)
	return nil
}
