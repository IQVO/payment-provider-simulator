// Package http is the REST inbound adapter: every route of apis/openapi.yaml on
// a chi router, RFC 9457 problem documents for every error and the liveness and
// readiness endpoints. It has no auth middleware (fleet decision 2026-09-11;
// internal/architecture's TestNoAuthMiddlewareReintroduced).
package http

import (
	"log/slog"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/IQVO/payment-provider-simulator/internal/adapters/inbound/requestlog"

	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
)

// Server holds the use cases the handlers call.
type Server struct {
	IssueToken       usecases.IssueToken
	Authorize        usecases.Authorize
	GetAuthorization usecases.GetAuthorization
	Void             usecases.Void
	Reauthorize      usecases.Reauthorize
	Reduce           usecases.Reduce
	Capture          usecases.Capture
	Refund           usecases.Refund

	// Readiness backs GET /readyz; nil means always ready (unit tests).
	Readiness *Readiness
}

// NewRouter builds the chi router for every endpoint of apis/openapi.yaml.
//
// The middleware order is the fleet observability standard: RequestID,
// otelchi (a server span named after the route pattern), the
// request-duration histogram, RequestLogger, Recoverer; rejectNUL stays
// after these. telemetry.Setup must have run before this call.
func NewRouter(s *Server, logger *slog.Logger, serviceName string) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if serviceName == "" {
		serviceName = "payment-provider-simulator"
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	// A NUL (U+0000) in the path, the query or a body is a uniform client error,
	// never a Postgres 22021 -> 500.
	r.Use(rejectNUL)

	r.Get("/healthz", handleHealthz)
	r.Get("/readyz", s.handleReadyz)

	r.Get("/authorizations/{id}", s.handleGetAuthorization)
	// Every POST is keyed (fleet REST guideline section 2).
	r.Group(func(r chi.Router) {
		r.Use(requireIdempotencyKey)
		r.Post("/tokens", s.handleIssueToken)
		r.Post("/authorizations", s.handleAuthorize)
		r.Post("/authorizations/{id}/voids", s.handleVoid)
		r.Post("/authorizations/{id}/reauthorizations", s.handleReauthorize)
		r.Post("/authorizations/{id}/reductions", s.handleReduce)
		r.Post("/authorizations/{id}/captures", s.handleCapture)
		r.Post("/authorizations/{id}/refunds", s.handleRefund)
	})
	return r
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusBody{Status: "ok"})
}
