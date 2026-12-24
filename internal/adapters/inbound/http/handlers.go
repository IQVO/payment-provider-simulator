package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

const (
	idempotencyKeyHeader = "Idempotency-Key"
	// replayedHeader marks an answer that is the stored replay of an earlier
	// request with the same Idempotency-Key (never set on the first execution).
	replayedHeader = "Idempotency-Replayed"
)

type tokenRequest struct {
	Scenario string `json:"scenario"`
	// Limits mints a delegated test token (ADR 0007); absent means no limits.
	Limits *limitsRequest `json:"limits"`
}

// limitsRequest is the optional `limits` member of POST /tokens.
type limitsRequest struct {
	Currency         string `json:"currency"`
	MaxAmountMinor   int64  `json:"maxAmountMinor"`
	ExpiresInSeconds int64  `json:"expiresInSeconds"`
}

// limitsResponse echoes the limits of a delegated token, with the instant its
// expiry resolves to.
type limitsResponse struct {
	Currency         string     `json:"currency,omitempty"`
	MaxAmountMinor   int64      `json:"maxAmountMinor,omitempty"`
	ExpiresInSeconds int64      `json:"expiresInSeconds,omitempty"`
	ExpiresAt        *time.Time `json:"expiresAt,omitempty"`
}

type authorizeRequest struct {
	AmountMinor        int64  `json:"amountMinor"`
	Currency           string `json:"currency"`
	PaymentMethodToken string `json:"paymentMethodToken"`
	Reference          string `json:"reference"`
}

type amountRequest struct {
	AmountMinor int64 `json:"amountMinor"`
}

type tokenResponse struct {
	Token    string          `json:"token"`
	Scenario string          `json:"scenario"`
	Limits   *limitsResponse `json:"limits,omitempty"`
}

type holdResponse struct {
	ID          string    `json:"id"`
	ExpiresAt   time.Time `json:"expiresAt"`
	AmountMinor int64     `json:"amountMinor"`
	Currency    string    `json:"currency"`
}

type movementResponse struct {
	ID          string `json:"id"`
	AmountMinor int64  `json:"amountMinor"`
	Currency    string `json:"currency"`
}

type idResponse struct {
	ID string `json:"id"`
}

// writeAnswer renders a use case outcome: a decline is the final 402, anything
// else its resource with 201 (created) or 200 (done).
func writeAnswer(w http.ResponseWriter, r *http.Request, a views.Answer, err error) {
	if err != nil {
		writeError(w, r, err)
		return
	}
	if a.Replayed {
		w.Header().Set(replayedHeader, "true")
	}
	switch a.Kind {
	case views.KindDeclined:
		detail := a.Detail
		if detail == "" {
			detail = "the payment method was declined: " + a.Code
		}
		body := problemBody(r, paymentDeclined, detail)
		body.Code = a.Code
		writeBody(w, paymentDeclined.status, body)
	case views.KindProblem:
		// The stored replay of a FINAL/OUTCOME refusal: rendered from the
		// catalogue entry its slug names, with the stored detail, so it is
		// byte for byte the first refusal.
		p, ok := problemBySlug(a.Slug)
		if !ok {
			p = internalProblem
		}
		writeBody(w, p.status, problemBody(r, p, a.Detail))
	case views.KindToken:
		writeJSON(w, http.StatusCreated, tokenResponse{Token: a.Token, Scenario: a.Scenario, Limits: limitsBody(a.Limits)})
	case views.KindHold:
		writeJSON(w, http.StatusCreated, holdResponse{ID: a.ID, ExpiresAt: a.ExpiresAt, AmountMinor: a.AmountMinor, Currency: a.Currency})
	case views.KindMovement:
		writeJSON(w, http.StatusCreated, movementResponse{ID: a.ID, AmountMinor: a.AmountMinor, Currency: a.Currency})
	default:
		writeJSON(w, http.StatusOK, idResponse{ID: a.ID})
	}
}

func limitsBody(l *views.TokenLimits) *limitsResponse {
	if l == nil {
		return nil
	}
	out := &limitsResponse{Currency: l.Currency, MaxAmountMinor: l.MaxAmountMinor, ExpiresInSeconds: l.ExpiresInSeconds}
	if !l.ExpiresAt.IsZero() {
		out.ExpiresAt = &l.ExpiresAt
	}
	return out
}

func (s *Server) handleIssueToken(w http.ResponseWriter, r *http.Request) {
	var req tokenRequest
	if err := decodeOptional(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	in := usecases.IssueTokenInput{Key: r.Header.Get(idempotencyKeyHeader), Scenario: req.Scenario}
	if req.Limits != nil {
		in.Limits = &providertoken.Limits{Currency: req.Limits.Currency, MaxAmountMinor: req.Limits.MaxAmountMinor, ExpiresInSeconds: req.Limits.ExpiresInSeconds}
	}
	a, err := s.IssueToken.Execute(r.Context(), in)
	writeAnswer(w, r, a, err)
}

func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	var req authorizeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	a, err := s.Authorize.Execute(r.Context(), usecases.AuthorizeInput{
		Key: r.Header.Get(idempotencyKeyHeader), AmountMinor: req.AmountMinor, Currency: req.Currency,
		PaymentMethodToken: req.PaymentMethodToken, Reference: req.Reference,
	})
	writeAnswer(w, r, a, err)
}

func (s *Server) handleGetAuthorization(w http.ResponseWriter, r *http.Request) {
	h, err := s.GetAuthorization.Execute(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, holdBody(h))
}

// holdOp runs an operation on the hold of the path; withAmount selects whether
// the body carries amountMinor.
func holdOp(withAmount bool, run func(s *Server, r *http.Request, c usecases.HoldCommand) (views.Answer, error)) func(*Server) http.HandlerFunc {
	return func(s *Server) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req amountRequest
			var err error
			if withAmount {
				err = decodeJSON(r, &req)
			} else {
				err = decodeOptional(r, &struct{}{})
			}
			if err != nil {
				writeError(w, r, err)
				return
			}
			a, err := run(s, r, usecases.HoldCommand{Key: r.Header.Get(idempotencyKeyHeader), HoldID: chi.URLParam(r, "id"), AmountMinor: req.AmountMinor})
			writeAnswer(w, r, a, err)
		}
	}
}

func (s *Server) handleVoid(w http.ResponseWriter, r *http.Request) {
	holdOp(false, func(s *Server, r *http.Request, c usecases.HoldCommand) (views.Answer, error) {
		return s.Void.Execute(r.Context(), c)
	})(s)(w, r)
}

func (s *Server) handleReauthorize(w http.ResponseWriter, r *http.Request) {
	holdOp(true, func(s *Server, r *http.Request, c usecases.HoldCommand) (views.Answer, error) {
		return s.Reauthorize.Execute(r.Context(), c)
	})(s)(w, r)
}

func (s *Server) handleReduce(w http.ResponseWriter, r *http.Request) {
	holdOp(true, func(s *Server, r *http.Request, c usecases.HoldCommand) (views.Answer, error) {
		return s.Reduce.Execute(r.Context(), c)
	})(s)(w, r)
}

func (s *Server) handleCapture(w http.ResponseWriter, r *http.Request) {
	holdOp(true, func(s *Server, r *http.Request, c usecases.HoldCommand) (views.Answer, error) {
		return s.Capture.Execute(r.Context(), c)
	})(s)(w, r)
}

func (s *Server) handleRefund(w http.ResponseWriter, r *http.Request) {
	holdOp(true, func(s *Server, r *http.Request, c usecases.HoldCommand) (views.Answer, error) {
		return s.Refund.Execute(r.Context(), c)
	})(s)(w, r)
}

// decodeOptional is decodeJSON that also accepts an empty body.
func decodeOptional(r *http.Request, dest any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		return errMalformedRequest
	}
	if len(body) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytesReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil || dec.More() {
		return errors.Join(errMalformedRequest, err)
	}
	return nil
}
