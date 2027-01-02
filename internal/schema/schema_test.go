package schema

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
)

// The schema contract: keys are always present, missing values are explicit nulls.
func TestToolMarshalsAllKeysWithNulls(t *testing.T) {
	b, err := json.Marshal(Unavailable(ToolCodex))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	keys := []string{
		"tool", "available", "error", "stale", "collected_at", "backend",
		"plan", "model", "session", "limits", "credits", "fallback",
		"daily", "session_today",
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			t.Errorf("key %q missing from marshaled Tool", k)
			continue
		}
		switch k {
		case "tool", "available", "stale", "backend":
			// non-nullable
		default:
			if string(v) != "null" {
				t.Errorf("key %q = %s, want null for unavailable tool", k, v)
			}
		}
	}
	if string(m["backend"]) != `"unknown"` {
		t.Errorf("backend = %s, want \"unknown\"", m["backend"])
	}
}

// model.effort follows the same key-always-present / explicit-null contract:
// a nil Effort must marshal to "effort": null, never be omitted.
func TestModelEffortMarshalsNull(t *testing.T) {
	b, err := json.Marshal(Model{ID: "claude-opus-4-8"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	v, ok := m["effort"]
	if !ok {
		t.Fatal(`key "effort" missing from marshaled Model`)
	}
	if string(v) != "null" {
		t.Errorf(`effort = %s, want null`, v)
	}
}

func TestStatusRoundTrip(t *testing.T) {
	pct := 5.0
	mins := 300
	resets := "2026-06-13T02:00:58+09:00"
	s := Status{
		SchemaVersion: Version,
		GeneratedAt:   "2026-06-12T21:00:00+09:00",
		Tools: []Tool{{
			Tool:      ToolCodex,
			Available: true,
			Backend:   BackendSubscription,
			Limits: []Limit{{
				Window:        WindowFiveHour,
				WindowMinutes: &mins,
				UsedPct:       &pct,
				ResetsAt:      &resets,
			}},
		}},
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got Status
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != Version || len(got.Tools) != 1 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	l := got.Tools[0].Limits[0]
	if l.Window != WindowFiveHour || *l.UsedPct != 5.0 || *l.ResetsAt != resets {
		t.Errorf("limit round trip mismatch: %+v", l)
	}
}

// TestStatusJSON pins the JSON docs/schema.md specifies, written out here
// rather than read from the Go types: a changed json tag fails the test, as
// does a key left out for having no value (#591). session.transcript_path is
// the one key that is, by the contract.
func TestStatusJSON(t *testing.T) {
	str := func(s string) *string { return &s }
	count := func(n int64) *int64 { return &n }
	num := func(f float64) *float64 { return &f }
	minutes := 300
	for _, c := range []struct {
		value any
		want  string
	}{
		{Status{SchemaVersion: "v", GeneratedAt: "g", Tools: []Tool{{
			Tool:        "t",
			Available:   true,
			Error:       &Error{Code: "c", Message: "m"},
			CollectedAt: str("at"),
			Backend:     "b",
			Plan:        str("p"),
			Model:       &Model{ID: "id", DisplayName: str("name"), Effort: str("high")},
			Session: &Session{ID: str("s"), CWD: str("/x"), ContextWindow: count(1), ContextUsedPct: num(2),
				Tokens: &Tokens{Input: 3, CachedInput: 4, Output: 5, Total: 6}, TranscriptPath: str("/x/s.jsonl")},
			Limits: []Limit{{Window: "5h", WindowMinutes: &minutes, UsedPct: num(7), ResetsAt: str("r"), SavedResets: 8, ObservedAt: str("o"),
				Projection: Projection{Method: "w", ElapsedPctAtObservation: num(9), PacePctPerHour: num(10), UsedPctAtReset: num(11), HeadroomPctAtReset: num(12), UnavailableReason: str("why")}}},
			Credits:      num(13),
			Fallback:     &Fallback{SessionTokens: count(14), EstimatedCostUSD: num(15)},
			Daily:        &Daily{Tokens: 16, Input: 17, CachedInput: 18, Output: 19, CostUSD: num(20)},
			SessionToday: &Daily{Tokens: 21, Input: 22, CachedInput: 23, Output: 24, CostUSD: num(25)},
		}}}, `{"schema_version": "v", "generated_at": "g", "tools": [{
			"tool": "t", "available": true, "error": {"code": "c", "message": "m"}, "stale": false, "collected_at": "at",
			"backend": "b", "plan": "p", "model": {"id": "id", "display_name": "name", "effort": "high"},
			"session": {"id": "s", "cwd": "/x", "context_window": 1, "context_used_pct": 2,
				"tokens": {"input": 3, "cached_input": 4, "output": 5, "total": 6}, "transcript_path": "/x/s.jsonl"},
			"limits": [{"window": "5h", "window_minutes": 300, "used_pct": 7, "resets_at": "r", "saved_resets": 8, "observed_at": "o",
				"projection": {"method": "w", "elapsed_pct_at_observation": 9, "pace_pct_per_hour": 10, "used_pct_at_reset": 11, "headroom_pct_at_reset": 12, "unavailable_reason": "why"}}],
			"credits": 13, "fallback": {"session_tokens": 14, "estimated_cost_usd": 15},
			"daily": {"tokens": 16, "input": 17, "cached_input": 18, "output": 19, "cost_usd": 20},
			"session_today": {"tokens": 21, "input": 22, "cached_input": 23, "output": 24, "cost_usd": 25}}]}`},
		// Each part with nothing set.
		{Status{Tools: []Tool{}}, `{"schema_version": "", "generated_at": "", "tools": []}`},
		{Tool{}, `{"tool": "", "available": false, "error": null, "stale": false, "collected_at": null, "backend": "", "plan": null, "model": null,
			"session": null, "limits": null, "credits": null, "fallback": null, "daily": null, "session_today": null}`},
		{Error{}, `{"code": "", "message": ""}`},
		{Model{}, `{"id": "", "display_name": null, "effort": null}`},
		{Session{}, `{"id": null, "cwd": null, "context_window": null, "context_used_pct": null, "tokens": null}`},
		{Tokens{}, `{"input": 0, "cached_input": 0, "output": 0, "total": 0}`},
		{Limit{}, `{"window": "", "window_minutes": null, "used_pct": null, "resets_at": null, "saved_resets": null, "observed_at": null,
			"projection": {"method": "", "elapsed_pct_at_observation": null, "pace_pct_per_hour": null, "used_pct_at_reset": null, "headroom_pct_at_reset": null, "unavailable_reason": null}}`},
		{Fallback{}, `{"session_tokens": null, "estimated_cost_usd": null}`},
		{Daily{}, `{"tokens": 0, "input": 0, "cached_input": 0, "output": 0, "cost_usd": null}`},
	} {
		b, err := json.Marshal(c.value)
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%T: the JSON\n%s\nisn't docs/schema.md's\n%s", c.value, b, c.want)
		}
	}
}

// Every view lists the windows in this order; the Codex collector and the merge
// of Claude's snapshot with the payload sort with SortLimits (#704).
func TestSortLimits(t *testing.T) {
	limit := func(name string, mins int) Limit {
		l := Limit{Window: name}
		if mins > 0 {
			l.WindowMinutes = &mins
		}
		return l
	}
	got := []Limit{
		limit("unknown-1", 0), limit("longest", math.MaxInt), limit("weekly-1", 10080), limit("five_hour", 300),
		limit("unknown-2", 0), limit("weekly-2", 10080), limit("monthly", 43200),
	}
	SortLimits(got)
	var names []string
	for _, l := range got {
		names = append(names, l.Window)
	}
	if want := []string{"five_hour", "weekly-1", "weekly-2", "monthly", "longest", "unknown-1", "unknown-2"}; !slices.Equal(names, want) {
		t.Errorf("SortLimits = %v, want %v", names, want)
	}
}
