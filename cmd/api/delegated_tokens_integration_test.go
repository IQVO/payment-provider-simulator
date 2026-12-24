//go:build integration

package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/testing/pgtest"
)

// TestRealBinaryEnforcesDelegatedTokenLimits boots the real entry point on a
// real Postgres: a token minted with limits over REST is checked by authorize
// and capture (ADR 0007), a refused request replays under its key, and the new
// scenarios decline with their own codes.
func TestRealBinaryEnforcesDelegatedTokenLimits(t *testing.T) {
	addr := freeAddr(t)
	t.Setenv("DATABASE_URL", pgtest.URL(t))
	t.Setenv("HTTP_ADDR", addr)
	t.Setenv("SHUTDOWN_DRAIN_DELAY", "0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	base := "http://" + addr
	waitReady(t, base)

	status, tok := call(t, http.MethodPost, base+"/tokens", "t1", `{"scenario":"approve","limits":{"currency":"EUR","maxAmountMinor":5000,"expiresInSeconds":3600}}`)
	if status != http.StatusCreated || tok["limits"] == nil {
		t.Fatalf("mint = %d %v", status, tok)
	}
	body := func(amount int64, token string) string {
		return fmt.Sprintf(`{"amountMinor":%d,"currency":"EUR","paymentMethodToken":%q,"reference":"cs-1"}`, amount, token)
	}
	token := tok["token"].(string)

	status, over := call(t, http.MethodPost, base+"/authorizations", "a1", body(5001, token))
	if status != http.StatusPaymentRequired || over["code"] != "TOKEN_LIMIT_EXCEEDED" {
		t.Fatalf("authorize 5001 = %d %v", status, over)
	}
	if status, again := call(t, http.MethodPost, base+"/authorizations", "a1", body(5001, token)); status != http.StatusPaymentRequired || again["detail"] != over["detail"] {
		t.Fatalf("replay of the refusal = %d %v", status, again)
	}
	status, hold := call(t, http.MethodPost, base+"/authorizations", "a2", body(5000, token))
	if status != http.StatusCreated {
		t.Fatalf("authorize 5000 = %d %v", status, hold)
	}
	path := base + "/authorizations/" + hold["id"].(string)
	if status, out := call(t, http.MethodPost, path+"/captures", "c1", `{"amountMinor":5001}`); status != http.StatusPaymentRequired || out["code"] != "TOKEN_LIMIT_EXCEEDED" {
		t.Fatalf("capture 5001 = %d %v", status, out)
	}
	if status, out := call(t, http.MethodPost, path+"/reauthorizations", "r1", `{"amountMinor":5001}`); status != http.StatusPaymentRequired || out["code"] != "TOKEN_LIMIT_EXCEEDED" {
		t.Fatalf("reauthorize 5001 = %d %v", status, out)
	}
	if status, _ = call(t, http.MethodPost, path+"/captures", "c2", `{"amountMinor":5000}`); status != http.StatusCreated {
		t.Fatalf("capture 5000 = %d", status)
	}
	for scenario, code := range map[string]string{"insufficient-funds": "INSUFFICIENT_FUNDS", "authentication-denied": "AUTHENTICATION_DENIED"} {
		if status, out := call(t, http.MethodPost, base+"/authorizations", "d-"+scenario, body(100, "tok_"+scenario)); status != http.StatusPaymentRequired || out["code"] != code {
			t.Fatalf("%s = %d %v", scenario, status, out)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not stop")
	}
}
