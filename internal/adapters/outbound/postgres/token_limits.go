package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/IQVO/payment-provider-simulator/internal/application/ports"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

// TokenLimitRepository is the Postgres ports.TokenLimitRepository (table
// token_limits, migration 0003).
type TokenLimitRepository struct{ pool *pgxpool.Pool }

var _ ports.TokenLimitRepository = (*TokenLimitRepository)(nil)

// NewTokenLimitRepository constructs the repository over pool.
func NewTokenLimitRepository(pool *pgxpool.Pool) *TokenLimitRepository {
	return &TokenLimitRepository{pool: pool}
}

const selectLimitsRow = `
	SELECT token, currency, max_amount_minor, expires_in_seconds, minted_at, expires_at
	FROM token_limits WHERE token = $1`

// Get implements ports.TokenLimitRepository.
func (r *TokenLimitRepository) Get(ctx context.Context, token string) (providertoken.Delegation, bool, error) {
	d, err := scanDelegation(queryFor(ctx, r.pool).QueryRow(ctx, selectLimitsRow, token))
	if errors.Is(err, pgx.ErrNoRows) {
		return providertoken.Delegation{}, false, nil
	}
	if err != nil {
		return providertoken.Delegation{}, false, err
	}
	return d, true, nil
}

// insertLimitsRow records the row unless the token has one; the no-op
// update makes RETURNING hand back the existing row, so concurrent first
// mints of one token agree on the winner.
const insertLimitsRow = `
	INSERT INTO token_limits (token, currency, max_amount_minor, expires_in_seconds, minted_at, expires_at)
	VALUES ($1, $2, $3, $4, $5, $6)
	ON CONFLICT (token) DO UPDATE SET token = token_limits.token
	RETURNING token, currency, max_amount_minor, expires_in_seconds, minted_at, expires_at`

// PutIfAbsent implements ports.TokenLimitRepository.
func (r *TokenLimitRepository) PutIfAbsent(ctx context.Context, d providertoken.Delegation) (providertoken.Delegation, error) {
	var expiresAt *time.Time
	if !d.ExpiresAt.IsZero() {
		expiresAt = &d.ExpiresAt
	}
	return scanDelegation(queryFor(ctx, r.pool).QueryRow(ctx, insertLimitsRow,
		d.Token, d.Limits.Currency, d.Limits.MaxAmountMinor, d.Limits.ExpiresInSeconds, d.MintedAt, expiresAt))
}

func scanDelegation(row pgx.Row) (providertoken.Delegation, error) {
	var (
		d         providertoken.Delegation
		expiresAt *time.Time
	)
	if err := row.Scan(&d.Token, &d.Limits.Currency, &d.Limits.MaxAmountMinor, &d.Limits.ExpiresInSeconds, &d.MintedAt, &expiresAt); err != nil {
		return providertoken.Delegation{}, err
	}
	d.MintedAt = d.MintedAt.UTC()
	if expiresAt != nil {
		d.ExpiresAt = expiresAt.UTC()
	}
	return d, nil
}
