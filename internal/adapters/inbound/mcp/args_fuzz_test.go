package mcp

import (
	"errors"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

var printableASCII = func() []rune {
	var rs []rune
	for c := rune(0x20); c <= 0x7e; c++ {
		rs = append(rs, c)
	}
	return rs
}()

func isHoldIDChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
}

// FuzzValidateHoldID: any string is either accepted as "hold_" plus letters, digits, '-' or '_' within 64 bytes,
// or refused with a validation error; it never panics, so nothing but a plain hold id reaches the repository.
func FuzzValidateHoldID(f *testing.F) {
	for _, s := range []string{"", "hold_", "hold_3f9a1c2b7d40", "hold_a b", "HOLD_1", "4111111111111111", "hold_é", "hold_\x00", "hold_" + strings.Repeat("a", 59), "hold_" + strings.Repeat("a", 60)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, id string) {
		want := strings.HasPrefix(id, "hold_") && len(id) <= 64
		for _, r := range id {
			want = want && isHoldIDChar(r)
		}
		err := validateHoldID(id)
		if want != (err == nil) {
			t.Fatalf("validateHoldID(%q) = %v, want accepted = %v", id, err, want)
		}
		if err != nil && !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("a refused id must be a validation error: %v", err)
		}
	})
}

// TestIdempotencyKeyRuleProp: the MCP idempotencyKey rule is the REST one: 1-128 printable ASCII characters;
// empty is the "required" refusal, anything else broken is errKeyInvalid.
func TestIdempotencyKeyRuleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.OneOf(
			rapid.StringN(0, 140, -1),
			rapid.StringOfN(rapid.RuneFrom(printableASCII), 0, 140, -1),
		).Draw(t, "key")
		printable := true
		for i := 0; i < len(key); i++ {
			printable = printable && key[i] >= 0x20 && key[i] <= 0x7e
		}
		err := validateIdempotencyKey(key)
		switch {
		case key == "":
			if err == nil || errors.Is(err, errKeyInvalid) {
				t.Fatalf("empty key must be the required refusal, got %v", err)
			}
		case printable && len(key) <= 128:
			if err != nil {
				t.Fatalf("%q must be valid, got %v", key, err)
			}
		default:
			if !errors.Is(err, errKeyInvalid) {
				t.Fatalf("%q must be errKeyInvalid, got %v", key, err)
			}
		}
	})
}
