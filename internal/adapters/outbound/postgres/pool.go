// Package postgres provides pgxpool-backed implementations of the outbound
// ports plus a golang-migrate runner over the SQL migrations EMBEDDED in this
// package (migrations/), so the binary needs no migrations directory on disk.
package postgres

import (
	"context"
	"fmt"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"

	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/pgtrace"
)

// MaxConns is this adapter's per-process connection ceiling.
const MaxConns = 10

// StatementTimeout bounds how long a single query may hold a connection.
const StatementTimeout = "5s"

// NewPool opens a connection pool against databaseURL with MaxConns and
// StatementTimeout applied to every connection.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	config.MaxConns = MaxConns
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET statement_timeout = '"+StatementTimeout+"'")
		return err
	}
	config.ConnConfig.Tracer = pgtrace.New()
	return newInstrumentedPool(ctx, config)
}

// ReadOnlyMaxConns is the connection ceiling of the read-only pool: the MCP
// reads are single-row lookups.
const ReadOnlyMaxConns = 5

// NewReadOnlyPool opens the READER pool the MCP L1 tools read through: every
// session defaults to a READ ONLY transaction (default_transaction_read_only),
// so Postgres refuses any write on it (SQLSTATE 25006) whatever SQL a future
// change sends. It applies the same StatementTimeout as NewPool.
func NewReadOnlyPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	config.MaxConns = ReadOnlyMaxConns
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET statement_timeout = '"+StatementTimeout+"'")
		return err
	}
	config.ConnConfig.Tracer = pgtrace.New()
	// Both pools of cmd/mcp dial the same database: the default pool name
	// (host:port/database) would merge their statistics.
	return newInstrumentedPool(ctx, config, otelpgx.WithStatsAttributes(attribute.String("db.client.connection.pool.name", "read-only")))
}

// newInstrumentedPool opens the pool and registers its statistics gauges. The
// tracer set by the callers records statement text only, never bound values.
func newInstrumentedPool(ctx context.Context, config *pgxpool.Config, opts ...otelpgx.StatsOption) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	if err := otelpgx.RecordStats(pool, opts...); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: record pool stats: %w", err)
	}
	return pool, nil
}
