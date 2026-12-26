package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/IQVO/payment-provider-simulator/internal/application/errdesc"
	"github.com/IQVO/payment-provider-simulator/internal/application/ports"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// errKeyInvalid marks an idempotencyKey that is not 1-128 printable ASCII
// characters (the rule of the REST Idempotency-Key header).
var errKeyInvalid = errors.New("idempotencyKey must be 1-128 printable ASCII characters")

// errorCatalogue names each typed error a tool can meet with the same stable
// slug the REST adapter uses as the last segment of its RFC 9457 "type" URI
// (internal/adapters/inbound/http/errors.go), so a client sees one error
// vocabulary over both surfaces. Only the errors these three tools can raise
// are listed.
var errorCatalogue = []struct {
	target error
	slug   string
}{
	{ports.ErrNotFound, "not-found"},
	{errKeyInvalid, "idempotency-key-invalid"},
	{usecases.ErrIdempotencyKeyRequired, "idempotency-key-required"},
	{usecases.ErrIdempotencyKeyReused, "idempotency-key-reused"},
	{shared.ErrValidation, "validation-failed"},
}

// slugFor returns the REST slug of err; ok is false for an untyped error.
func slugFor(err error) (slug string, ok bool) {
	for _, entry := range errorCatalogue {
		if errors.Is(err, entry.target) {
			return entry.slug, true
		}
	}
	return "", false
}

// toolError builds a tool-level error "<slug>: <detail>". Returned from a
// handler it becomes an isError tool result, never a transport failure.
func toolError(slug, detail string) error {
	return fmt.Errorf("%s: %s", slug, detail)
}

// mapError turns a use-case/repository error into the tool error the model
// sees. Typed errors are prefixed with their REST slug and keep their
// message; anything else is logged and reported generically so
// infrastructure details (DSNs, SQL) never reach the model.
func mapError(ctx context.Context, err error) error {
	if slug, ok := slugFor(err); ok {
		return toolError(slug, err.Error())
	}
	slog.ErrorContext(ctx, "mcp tool failed with an unexpected error", "error", logReplacer.Replace(errdesc.Safe(err)))
	return toolError("internal-error", "an unexpected internal error occurred")
}
