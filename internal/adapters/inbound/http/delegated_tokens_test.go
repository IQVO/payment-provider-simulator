package http_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// rawPost sends a POST and returns the raw body and the replay header, to
// compare answers byte for byte.
func (r *rig) rawPost(t *testing.T, path, key, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, r.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Idempotency-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), resp.Header.Get("Idempotency-Replayed")
}

func TestNewScenariosAre402PaymentDeclinedWithTheirCode(t *testing.T) {
	r := newRig(t, nil)
	for token, code := range map[string]string{
		"tok_insufficient-funds":    "INSUFFICIENT_FUNDS",
		"tok_authentication-denied": "AUTHENTICATION_DENIED",
	} {
		status, ctype, out := r.do(t, http.MethodPost, "/authorizations", "k-"+code, strings.Replace(authBody, "%s", token, 1))
		if status != http.StatusPaymentRequired || ctype != "application/problem+json" || out["type"] != "/problems/payment-declined" || out["code"] != code {
			t.Errorf("%s = %d %s %v", token, status, ctype, out)
		}
	}
}

func TestTokenLimitsOverHTTP(t *testing.T) {
	r := newRig(t, nil)
	status, out := r.post(t, "/tokens", "m1", `{"scenario":"approve","limits":{"currency":"EUR","maxAmountMinor":1000,"expiresInSeconds":60}}`)
	limits, _ := out["limits"].(map[string]any)
	if status != http.StatusCreated || limits["maxAmountMinor"] != float64(1000) || limits["currency"] != "EUR" || limits["expiresInSeconds"] != float64(60) || limits["expiresAt"] != "2026-10-26T09:01:00Z" {
		t.Fatalf("limited token = %d %v", status, out)
	}
	token, _ := out["token"].(string)

	// The token answer without limits is today's: no limits member at all.
	if _, plain := r.post(t, "/tokens", "m2", `{"scenario":"approve"}`); plain["limits"] != nil {
		t.Fatalf("a token without limits carries limits: %v", plain)
	}

	// A decline of the limit is the 402 problem, replayed byte for byte.
	body := strings.Replace(authBody, "%s", token, 1)
	body = strings.Replace(body, `"amountMinor":1000`, `"amountMinor":1001`, 1)
	status, first, replayed := r.rawPost(t, "/authorizations", "a1", body)
	if status != http.StatusPaymentRequired || replayed != "" || !strings.Contains(first, `"code":"TOKEN_LIMIT_EXCEEDED"`) || !strings.Contains(first, "maxAmountMinor") {
		t.Fatalf("over the limit = %d %s", status, first)
	}
	status, second, replayed := r.rawPost(t, "/authorizations", "a1", body)
	if status != http.StatusPaymentRequired || second != first || replayed != "true" {
		t.Fatalf("replay = %d %q replayed=%q, want the first answer byte for byte", status, second, replayed)
	}
}

func TestTokenLimitsAreValidatedAndStrict(t *testing.T) {
	r := newRig(t, nil)
	for name, tc := range map[string]struct {
		body   string
		status int
	}{
		"unknown limit":     {`{"scenario":"approve","limits":{"currency":"EUR","pan":"4111"}}`, http.StatusBadRequest},
		"limits not object": {`{"scenario":"approve","limits":"EUR"}`, http.StatusBadRequest},
		"empty limits":      {`{"scenario":"approve","limits":{}}`, http.StatusUnprocessableEntity},
		"amount w/o ccy":    {`{"scenario":"approve","limits":{"maxAmountMinor":5}}`, http.StatusUnprocessableEntity},
		"limits on decline": {`{"scenario":"decline","limits":{"currency":"EUR"}}`, http.StatusUnprocessableEntity},
		"null limits":       {`{"scenario":"approve","limits":null}`, http.StatusCreated},
	} {
		if status, out := r.post(t, "/tokens", "k-"+name, tc.body); status != tc.status {
			t.Errorf("%s = %d %v, want %d", name, status, out, tc.status)
		}
	}
}

func TestCaptureOnALimitedHoldIs402(t *testing.T) {
	r := newRig(t, nil)
	_, tok := r.post(t, "/tokens", "m", `{"scenario":"approve","limits":{"currency":"EUR","maxAmountMinor":5000}}`)
	_, hold := authorizeWith(t, r, "a", tok["token"].(string))
	id := hold["id"].(string)
	status, ctype, out := r.do(t, http.MethodPost, "/authorizations/"+id+"/captures", "c1", `{"amountMinor":5001}`)
	if status != http.StatusPaymentRequired || ctype != "application/problem+json" || out["code"] != "TOKEN_LIMIT_EXCEEDED" || out["instance"] != "/authorizations/"+id+"/captures" {
		t.Fatalf("capture = %d %s %v", status, ctype, out)
	}
	if status, _ := r.post(t, "/authorizations/"+id+"/captures", "c2", `{"amountMinor":1000}`); status != http.StatusCreated {
		t.Fatalf("a capture within the limit = %d", status)
	}
}
