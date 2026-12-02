// Package ports declares the application's OUT ports: interfaces only
// (enforced by internal/architecture), plus the sentinels their adapters
// return. Inside a UnitOfWork every repository joins the transaction carried
// by the ctx the unit handed to its function.
package ports

import (
	"context"
	"errors"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/application/idempotency"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

// ErrNotFound is what a repository returns for a Get that matches nothing
// (problem type not-found, 404).
var ErrNotFound = errors.New("not found")

// AuthorizationRepository persists ProviderAuthorization aggregates.
type AuthorizationRepository interface {
	// Get returns the authorization, or ErrNotFound. Inside a unit of work the
	// row is locked until the unit ends, so concurrent commands on one hold
	// serialize.
	Get(ctx context.Context, id providerauth.ID) (*providerauth.Authorization, error)
	// Save inserts or updates the authorization.
	Save(ctx context.Context, a *providerauth.Authorization) error
}

// TokenLimitRepository persists the limits of delegated test tokens (ADR 0007),
// keyed by the token id (the token string). A token minted without limits has
// no record.
type TokenLimitRepository interface {
	// Get returns the limits recorded for token; found is false for a token
	// without limits.
	Get(ctx context.Context, token string) (d providertoken.Delegation, found bool, err error)
	// PutIfAbsent records d unless the token already has a record, and returns
	// the record the token ends up with (d itself, or the earlier one): the
	// first mint of a token fixes its limits, also under concurrent mints.
	PutIfAbsent(ctx context.Context, d providertoken.Delegation) (stored providertoken.Delegation, err error)
}

// IdempotencyStore makes every POST idempotent on its Idempotency-Key.
type IdempotencyStore interface {
	// Claim reserves (operation, key) inside the current unit of work. When the
	// pair was claimed before (and that unit committed) it returns the stored
	// record and claimed == false. A concurrent claim of the same pair waits
	// for the other unit to end.
	Claim(ctx context.Context, operation, key, fingerprint string) (rec idempotency.Record, claimed bool, err error)
	// Complete stores the answer of a claimed pair.
	Complete(ctx context.Context, operation, key string, answer views.Answer) error
	// PurgeExpired deletes at most limit records older than
	// idempotency.RetentionTTL, oldest first, and returns how many it
	// deleted. It runs OUTSIDE any unit of work (the background retention
	// worker's call) and must never delete a record a request holds nor wait
	// on one: expiry is enforced at read, so the purge only stops the table
	// from growing.
	PurgeExpired(ctx context.Context, limit int) (int, error)
}

// Refusals maps a typed error of a keyed operation to the refusal its problem
// catalogue entry declares (the slug and the replay class). It is the port
// through which the keyed-run engine learns a refusal's replay class; ok is
// false for an error no catalogue entry matches, which the engine treats like
// RETRYABLE (nothing stored, the key released): the fleet's safe fallback.
type Refusals interface {
	RefusalOf(err error) (refusal idempotency.Refusal, ok bool)
}

// UnitOfWork runs fn as ONE atomic unit: every repository and store call fn
// makes with the ctx it is handed commits together when fn returns nil, or
// rolls back together when fn returns an error. Do is re-entrant; the error fn
// returns is returned unchanged.
type UnitOfWork interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

// Clock is the service's notion of "now".
type Clock interface {
	Now() time.Time
}

// IDGenerator mints the identifiers the simulator hands out.
type IDGenerator interface {
	// NewHoldID mints a hold id.
	NewHoldID() providerauth.ID
	// NewMovementID mints the id of a capture or refund.
	NewMovementID(kind providerauth.MovementKind) string
	// NewTokenSuffix mints the unique tail of an issued payment-method token.
	NewTokenSuffix() string
}
