// Command mcp is the composition root for the payment-provider-simulator MCP
// server (docs/adr/0006-mcp-surface-for-test-agents.md): it wires env config
// to the Postgres adapters, the adapters to the SAME use cases the REST
// adapter exposes (GetAuthorization, IssueToken), and those to the inbound MCP
// adapter, then serves MCP over Streamable HTTP (and nothing else: no stdio,
// no SSE). It is a second, independent deployable alongside cmd/api.
//
// Two pools, on purpose. The L1 tools (list_scenarios, explain_payment) read
// through a READ-ONLY pool whose sessions default to READ ONLY transactions,
// so Postgres refuses any write on them. The one L3 tool (mint_test_token)
// reaches the unit of work, the idempotency store and the token-limits
// repository (ADR 0007) plus the clock that dates a token's expiry: no
// authorization repository, no ID generator, so it can neither touch a hold
// nor draw randomness. The binary never starts the idempotency purge (cmd/api
// owns it), never dials Kafka (the simulator publishes and consumes nothing,
// ADR 0002 A16) and makes no call to any sibling context.
//
// There is NO auth of any kind (fleet-wide revert 2026-09-11): no keys, no
// bearer checks. Access control is the in-cluster ClusterIP boundary.
//
// Environment:
//
//	MCP_ADDR                 listen address (default :8090)
//	DATABASE_URL             REQUIRED. Postgres DSN (the service database cmd/api owns)
//	MIGRATIONS_DATABASE_URL  direct DSN for the boot migrations (default DATABASE_URL)
//	LOG_LEVEL                debug | info | warn | error (default info)
//	OTEL_SERVICE_NAME        service.name of spans and metrics (default payment-provider-simulator-mcp)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint (default telemetry.DefaultEndpoint); export never blocks
//	SERVICE_VERSION          service.version, logged at boot too (default dev)
//	ENVIRONMENT              deployment.environment.name, logged at boot too (default dev in the boot line, local in telemetry)
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	inboundmcp "github.com/IQVO/payment-provider-simulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/clock"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/postgres"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/telemetry"
	"github.com/IQVO/payment-provider-simulator/internal/application/errdesc"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/bootretry"
)

// shutdownTimeout bounds the HTTP server's graceful drain.
const shutdownTimeout = 10 * time.Second

// errNoDatabase is the boot error of a missing DATABASE_URL: this binary has
// no in-memory mode.
var errNoDatabase = errors.New("DATABASE_URL is required: this service runs on real Postgres, there is no in-memory mode")

func main() {
	if err := run(); err != nil {
		slog.Error("mcp server exited with error", "error", errdesc.Safe(err))
		os.Exit(1)
	}
}

func run() error {
	logger := newLogger(getenv("LOG_LEVEL", "info"))
	slog.SetDefault(logger)

	// Telemetry comes up before the router is built (otelchimetric binds the
	// global MeterProvider at construction) and is flushed last.
	tel := loadTelemetryEnv(os.Getenv)
	flushTelemetry, err := startTelemetry(logger, tel)
	if err != nil {
		return err
	}
	defer flushTelemetry()

	databaseURL := os.Getenv("DATABASE_URL")
	deps, closeAdapters, err := buildDeps(context.Background(), logger, databaseURL, getenv("MIGRATIONS_DATABASE_URL", databaseURL))
	if err != nil {
		return err
	}
	defer closeAdapters()

	logger.Info("mcp server starting",
		"version", getenv("SERVICE_VERSION", "dev"), "environment", getenv("ENVIRONMENT", "dev"))

	srv := &http.Server{
		Addr:              getenv("MCP_ADDR", ":8090"),
		Handler:           newRouter(inboundmcp.Handler(inboundmcp.NewServer(deps)), logger, tel.serviceName),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return serveMCP(logger, srv)
}

// buildDeps migrates the database, connects the pools and wires the two use
// cases over the Postgres adapters — the same two the REST adapter serves
// GET /authorizations/{id} and POST /tokens from. The returned close func
// releases both pools. An empty databaseURL is a boot error: there is no
// fallback runtime.
//
// Like cmd/api this binary runs the idempotent embedded migrations on start,
// so it can boot against a fresh database before cmd/api has; golang-migrate's
// advisory lock makes concurrent starts safe. migrationsDatabaseURL is used
// ONLY for that step (a DIRECT Postgres DSN where DATABASE_URL points at a
// pooled connection, which cannot honour the session-scoped advisory lock);
// the runtime pools always use databaseURL.
func buildDeps(ctx context.Context, logger *slog.Logger, databaseURL, migrationsDatabaseURL string) (inboundmcp.Deps, func(), error) {
	noop := func() {}
	if databaseURL == "" {
		return inboundmcp.Deps{}, noop, errNoDatabase
	}
	// The first outbound dial of an injected pod can be reset (native
	// sidecars), so migrations and the first ping retry with backoff; on
	// exhaustion the process refuses to boot.
	if err := bootretry.Retry(ctx, logger, "run migrations", func() error {
		return postgres.RunMigrations(migrationsDatabaseURL)
	}); err != nil {
		return inboundmcp.Deps{}, noop, err
	}
	writer, err := postgres.NewPool(ctx, databaseURL)
	if err != nil {
		return inboundmcp.Deps{}, noop, err
	}
	reader, err := postgres.NewReadOnlyPool(ctx, databaseURL)
	if err != nil {
		writer.Close()
		return inboundmcp.Deps{}, noop, err
	}
	closePools := func() { reader.Close(); writer.Close() }
	if err := bootretry.Retry(ctx, logger, "ping postgres", func() error { return writer.Ping(ctx) }); err != nil {
		closePools()
		return inboundmcp.Deps{}, noop, err
	}
	logger.Info("postgres adapters configured")
	// The L1 reads: the authorization repository over the READ-ONLY pool.
	reads := usecases.Deps{Authorizations: postgres.NewAuthorizationRepository(reader), TokenLimits: postgres.NewTokenLimitRepository(reader)}
	// The L3 mint: the unit of work, the idempotency store and the token-limits
	// repository over the write pool, plus the clock that dates a token's
	// expiry (no authorization repository, no ID generator).
	mint := usecases.Deps{
		UoW: postgres.NewUnitOfWork(writer), Idempotency: postgres.NewIdempotencyStore(writer),
		TokenLimits: postgres.NewTokenLimitRepository(writer), Clock: clock.System{},
	}
	return inboundmcp.Deps{
		GetAuthorization: usecases.GetAuthorization{Deps: reads},
		IssueToken:       usecases.IssueToken{Deps: mint},
	}, closePools, nil
}

// serveMCP runs srv until it fails or SIGINT/SIGTERM arrives, then drains it
// gracefully.
func serveMCP(logger *slog.Logger, srv *http.Server) error {
	serverErr := make(chan error, 1)
	go func() {
		logger.Info("mcp server listening (Streamable HTTP)", "addr", srv.Addr)
		serverErr <- srv.ListenAndServe()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// newLogger builds the process-wide JSON logger. LOG_LEVEL maps
// debug|info|warn|warning|error (case-insensitive; "warning" is accepted
// like "warn" fleet-wide), defaulting to Info.
func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
