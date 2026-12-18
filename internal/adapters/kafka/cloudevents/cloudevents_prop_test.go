package cloudevents_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/cloudevents/sdk-go/v2/event"
	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/adapters/kafka/cloudevents"
)

// FuzzDecode: Decode never panics on any bytes; it either returns a CloudEvents 1.0 event with the mandatory
// attributes (id, source, type) or an error wrapping ErrNotCloudEvent (the deterministic, never-retried class).
func FuzzDecode(f *testing.F) {
	valid, err := cloudevents.New(cloudevents.Spec{
		ID: "7b0c3b2e-0000-4000-8000-000000000001", Entity: "hold", EventName: "HoldPlaced", Subject: "hold_1",
		Time: time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC), Stream: cloudevents.StreamEvents, Version: 1, Data: map[string]any{"a": 1},
	})
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range [][]byte{valid, []byte(`{}`), []byte(`{"specversion":"1.0"}`), []byte(`{"specversion":"0.3","id":"1","source":"/s","type":"t"}`),
		[]byte(`{"specversion":"1.0","id":"","source":"/s","type":"t"}`), []byte(`null`), []byte(`[]`), []byte(``), []byte(`{"a":`)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, value []byte) {
		e, err := cloudevents.Decode(value)
		if err != nil {
			if !errors.Is(err, cloudevents.ErrNotCloudEvent) {
				t.Fatalf("Decode(%q) error %v does not wrap ErrNotCloudEvent", value, err)
			}
			return
		}
		if e.SpecVersion() != cloudevents.SpecVersion || e.ID() == "" || e.Source() == "" || e.Type() == "" {
			t.Fatalf("Decode(%q) accepted an event without the mandatory attributes: %v", value, e)
		}
		if !json.Valid(value) {
			t.Fatalf("Decode accepted invalid JSON %q", value)
		}
	})
}

// TestEnvelopeRoundTripProp: whatever a publisher builds with New, a consumer reads back with Decode: same id,
// subject, time, type, source, dataschema, data content type and payload; and New refuses an empty subject.
func TestEnvelopeRoundTripProp(t *testing.T) {
	word := rapid.StringMatching(`[A-Za-z][A-Za-z0-9]{0,15}`)
	rapid.Check(t, func(t *rapid.T) {
		spec := cloudevents.Spec{
			ID:        rapid.StringMatching(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).Draw(t, "id"),
			Entity:    word.Draw(t, "entity"),
			EventName: word.Draw(t, "event"),
			Subject:   rapid.StringMatching(`[a-z0-9_-]{1,40}`).Draw(t, "subject"),
			Time:      time.Unix(rapid.Int64Range(0, 4_000_000_000).Draw(t, "sec"), rapid.Int64Range(0, 999_999_999).Draw(t, "nsec")).UTC(),
			Stream:    rapid.SampledFrom([]string{cloudevents.StreamEvents, cloudevents.StreamAnalytics}).Draw(t, "stream"),
			Version:   rapid.IntRange(-1, 5).Draw(t, "version"),
			Data:      rapid.MapOf(rapid.StringMatching(`[a-z]{1,8}`), rapid.String()).Draw(t, "data"),
		}
		raw, err := cloudevents.New(spec)
		if err != nil {
			t.Fatalf("New(%+v): %v", spec, err)
		}
		e, err := cloudevents.Decode(raw)
		if err != nil {
			t.Fatalf("Decode(New(...)) = %v for %s", err, raw)
		}
		checkEnvelope(t, e, spec, raw)

		spec.Subject = ""
		if _, err := cloudevents.New(spec); err == nil {
			t.Fatal("New accepted an empty subject")
		}
	})
}

func checkEnvelope(t *rapid.T, e event.Event, spec cloudevents.Spec, raw []byte) {
	t.Helper()
	version := max(spec.Version, 1)
	if e.ID() != spec.ID || e.Subject() != spec.Subject || !e.Time().Equal(spec.Time) ||
		e.Type() != cloudevents.Type(spec.Entity, spec.EventName) || e.Source() != cloudevents.Source ||
		e.DataSchema() != cloudevents.DataSchema(spec.Stream, spec.EventName, version) || e.DataContentType() != cloudevents.DataContentType {
		t.Fatalf("attributes changed on the round trip: %s", raw)
	}
	var got map[string]string
	if err := json.Unmarshal(e.Data(), &got); err != nil {
		t.Fatalf("data: %v", err)
	}
	want := spec.Data.(map[string]string)
	if len(want) == 0 && len(got) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("data %v, want %v", got, want)
	}
}
