package core

import (
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// projectionKeys is the projection object's key set as docs/schema.md
// specifies it, written out here rather than read from the Go type, so a
// changed json tag or an added omitempty fails the test (#558).
var projectionKeys = []string{
	"elapsed_pct_at_observation",
	"headroom_pct_at_reset",
	"method",
	"pace_pct_per_hour",
	"unavailable_reason",
	"used_pct_at_reset",
}

// TestProjectionJSON checks the emitted JSON of a projection, not its Go
// fields: every key is present, the figures are numbers, a missing figure is
// an explicit null, and the reason is null exactly when the figures are
// there. One limit can be projected; one lacks its use, so the elapsed share
// stays and the other three figures are null with a reason; one lacks its
// reset time, so all four figures are null.
func TestProjectionJSON(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T12:05:00Z")
	observed := now.Add(-time.Minute)
	mins := 300
	tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Limits: []schema.Limit{
		{Window: schema.WindowFiveHour, WindowMinutes: &mins, UsedPct: fptr(20),
			ResetsAt: rfc(observed.Add(240 * time.Minute)), ObservedAt: rfc(observed)},
		{Window: schema.WindowFiveHour, WindowMinutes: &mins,
			ResetsAt: rfc(observed.Add(240 * time.Minute)), ObservedAt: rfc(observed)},
		{Window: schema.WindowFiveHour, WindowMinutes: &mins, UsedPct: fptr(20), ObservedAt: rfc(observed)},
	}}
	AddProjections(&tool, now, nil)
	b, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Limits []struct {
			Projection map[string]json.RawMessage `json:"projection"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Limits) != 3 {
		t.Fatalf("limits = %s, want 3", b)
	}
	want := []map[string]any{
		{"method": "window_average", "elapsed_pct_at_observation": 20.0, "pace_pct_per_hour": 20.0,
			"used_pct_at_reset": 100.0, "headroom_pct_at_reset": 0.0, "unavailable_reason": nil},
		{"method": "window_average", "elapsed_pct_at_observation": 20.0, "pace_pct_per_hour": nil,
			"used_pct_at_reset": nil, "headroom_pct_at_reset": nil, "unavailable_reason": "missing_input"},
		{"method": "window_average", "elapsed_pct_at_observation": nil, "pace_pct_per_hour": nil,
			"used_pct_at_reset": nil, "headroom_pct_at_reset": nil, "unavailable_reason": "missing_input"},
	}
	for i, l := range doc.Limits {
		var keys []string
		for k := range l.Projection {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) != len(projectionKeys) {
			t.Errorf("limit %d: projection keys = %v, want %v", i, keys, projectionKeys)
		} else {
			for j := range keys {
				if keys[j] != projectionKeys[j] {
					t.Errorf("limit %d: projection keys = %v, want %v", i, keys, projectionKeys)
					break
				}
			}
		}
		for k, w := range want[i] {
			raw, ok := l.Projection[k]
			if !ok {
				continue // reported above
			}
			var got any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Errorf("limit %d: %s = %s: %v", i, k, raw, err)
				continue
			}
			switch w := w.(type) {
			case nil:
				if got != nil {
					t.Errorf("limit %d: %s = %s, want null", i, k, raw)
				}
			case float64:
				if g, ok := got.(float64); !ok || !near(g, w) {
					t.Errorf("limit %d: %s = %s, want %v", i, k, raw, w)
				}
			case string:
				if got != w {
					t.Errorf("limit %d: %s = %s, want %q", i, k, raw, w)
				}
			}
		}
	}
}
