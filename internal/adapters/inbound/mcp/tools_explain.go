package mcp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

const (
	// holdIDPrefix is the vocabulary of a hold id ("hold_..."): an id of any
	// other shape, a card number included, is refused before any lookup.
	holdIDPrefix = "hold_"
	maxHoldIDLen = 64

	stepHoldPlaced   = "HOLD_PLACED"
	stepCapture      = "CAPTURE"
	stepRefund       = "REFUND"
	stepReauthorized = "REAUTHORIZED"
)

type explainInput struct {
	AuthorizationID string `json:"authorizationId" jsonschema:"the hold id the provider returned from an authorization, e.g. hold_3f9a1c2b7d40; a card number is never accepted"`
}

// timelineStep is one step of the story of a hold, in order. A step carries
// only what the hold records: the reauthorization has no instant and the hold
// placement no amount (the hold keeps only what it covers now).
type timelineStep struct {
	Step         int       `json:"step"`
	Kind         string    `json:"kind"`
	At           time.Time `json:"at,omitzero"`
	ID           string    `json:"id,omitempty"`
	AmountMinor  int64     `json:"amountMinor,omitempty"`
	SupersededBy string    `json:"supersededBy,omitempty"`
}

// paymentView is the explanation of one hold: its state now, the ordered
// steps and what they mean in words (derived by code from the state, never by
// a model).
type paymentView struct {
	AuthorizationID string         `json:"authorizationId"`
	Status          string         `json:"status"`
	Scenario        string         `json:"scenario"`
	Reference       string         `json:"reference"`
	Currency        string         `json:"currency"`
	HeldMinor       int64          `json:"heldMinor"`
	CapturedMinor   int64          `json:"capturedMinor"`
	RefundedMinor   int64          `json:"refundedMinor"`
	RemainingMinor  int64          `json:"remainingMinor"`
	RefundableMinor int64          `json:"refundableMinor"`
	CreatedAt       time.Time      `json:"createdAt"`
	ExpiresAt       time.Time      `json:"expiresAt"`
	SupersededBy    string         `json:"supersededBy,omitempty"`
	TokenLimits     *limitsView    `json:"tokenLimits,omitempty"`
	Timeline        []timelineStep `json:"timeline"`
	Notes           []string       `json:"notes"`
}

func (d Deps) registerExplainPayment(server *mcp.Server) {
	closedWorld := false
	addTool(server, &mcp.Tool{
		Name: "explain_payment",
		Description: "Explain one authorization (hold) of the payment provider simulator: its status (AUTHORIZED, CAPTURED, VOIDED or SUPERSEDED), the scenario " +
			"of its token, what it covers now (heldMinor), what was captured and refunded, the remaining amount that can still be captured and the " +
			"refundable amount, the limits of its delegated test token when it has any (tokenLimits), and the timeline in order: the hold placed, then each capture and refund, and the reauthorization that replaced it, " +
			"if any. Notes say what the state means. A void and a reduction are not recorded as steps: they show only as a lowered heldMinor and the " +
			"status. Amounts are minor units. Read-only; an unknown id fails with not-found, a malformed one with validation-failed.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.explainPayment)
}

func (d Deps) explainPayment(ctx context.Context, in explainInput) (paymentView, error) {
	if err := validateHoldID(in.AuthorizationID); err != nil {
		return paymentView{}, mapError(ctx, err)
	}
	hold, err := d.GetAuthorization.Execute(ctx, in.AuthorizationID)
	if err != nil {
		return paymentView{}, mapError(ctx, err)
	}
	return explain(hold), nil
}

// validateHoldID refuses anything that is not a hold id before it reaches the
// repository (or an error message): the prefix, a bounded length and a plain
// character set. A card number has no hold_ prefix, so it is refused here.
func validateHoldID(id string) error {
	bad := shared.Validation("authorizationId must be a hold id: %q followed by letters, digits, '-' or '_', at most %d characters", holdIDPrefix, maxHoldIDLen)
	if !strings.HasPrefix(id, holdIDPrefix) || len(id) > maxHoldIDLen {
		return bad
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return bad
		}
	}
	return nil
}

// explain turns the hold read model into its story.
func explain(h views.Hold) paymentView {
	out := paymentView{
		AuthorizationID: h.ID, Status: h.Status, Scenario: h.Scenario, Reference: h.Reference, Currency: h.Currency,
		HeldMinor: h.HeldMinor, CapturedMinor: h.CapturedMinor, RefundedMinor: h.RefundedMinor, RemainingMinor: h.RemainingMinor,
		RefundableMinor: h.CapturedMinor - h.RefundedMinor, CreatedAt: h.CreatedAt, ExpiresAt: h.ExpiresAt, SupersededBy: h.SupersededBy,
	}
	out.Timeline = append(out.Timeline, timelineStep{Step: 1, Kind: stepHoldPlaced, At: h.CreatedAt, ID: h.ID})
	movements := append([]views.Movement(nil), h.Movements...)
	sort.SliceStable(movements, func(i, j int) bool { return movements[i].At.Before(movements[j].At) })
	for _, m := range movements {
		kind := stepCapture
		if strings.EqualFold(m.Kind, "REFUND") {
			kind = stepRefund
		}
		out.Timeline = append(out.Timeline, timelineStep{Step: len(out.Timeline) + 1, Kind: kind, At: m.At, ID: m.ID, AmountMinor: m.AmountMinor})
	}
	if h.SupersededBy != "" {
		out.Timeline = append(out.Timeline, timelineStep{Step: len(out.Timeline) + 1, Kind: stepReauthorized, SupersededBy: h.SupersededBy})
	}
	out.TokenLimits = limitsOf(h.TokenLimits)
	out.Notes = notesFor(h, out.RefundableMinor)
	if h.TokenLimits != nil {
		out.Notes = append(out.Notes, limitNote(h.TokenLimits))
	}
	return out
}

// limitNote words the limits of the delegated token the hold was placed with:
// what a capture or reauthorization is checked against, and that a refusal is
// the final decline TOKEN_LIMIT_EXCEEDED. It states the expiry instant, never
// a verdict at "now": the read has no clock of its own.
func limitNote(l *views.TokenLimits) string {
	var parts []string
	if l.Currency != "" {
		parts = append(parts, "currency "+l.Currency)
	}
	if l.MaxAmountMinor > 0 {
		parts = append(parts, fmt.Sprintf("at most %d minor units per request", l.MaxAmountMinor))
	}
	if !l.ExpiresAt.IsZero() {
		parts = append(parts, "usable until "+l.ExpiresAt.Format(time.RFC3339))
	}
	return "The token is a delegated test token (" + strings.Join(parts, ", ") +
		"): a capture or reauthorization outside these limits is refused with the final decline TOKEN_LIMIT_EXCEEDED, whatever the state of the hold; void, reduce and refund are never limited."
}

// notesFor words the state of a hold: what is left, why nothing is, and what
// the numbers do not tell.
func notesFor(h views.Hold, refundable int64) []string {
	unit := "minor units of " + h.Currency
	var notes []string
	switch h.Status {
	case "AUTHORIZED":
		notes = append(notes,
			fmt.Sprintf("Open: %d %s can still be captured until %s.", h.RemainingMinor, unit, h.ExpiresAt.Format(time.RFC3339)),
			fmt.Sprintf("heldMinor (%d) is what the hold covers now: a reduction lowers it and is not recorded as a step.", h.HeldMinor))
	case "CAPTURED":
		notes = append(notes, fmt.Sprintf("Fully captured: nothing remains on the hold (remaining 0 %s).", unit))
	case "VOIDED":
		notes = append(notes, fmt.Sprintf("Closed without a full capture: the hold was voided or reduced to nothing (remaining 0 %s). "+
			"A void or a reduction is not recorded as a step; it shows only in heldMinor and the status.", unit))
	case "SUPERSEDED":
		notes = append(notes, fmt.Sprintf("Replaced by reauthorization %s: this hold accepts no more changes; explain %s for the current hold.", h.SupersededBy, h.SupersededBy))
	}
	if h.CapturedMinor > 0 {
		notes = append(notes, fmt.Sprintf("Captured %d, refunded %d: up to %d %s can still be refunded.", h.CapturedMinor, h.RefundedMinor, refundable, unit))
	}
	return notes
}
