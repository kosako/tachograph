package render

import (
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// allPlaceholders is every {tool.field} Template knows, for both tools.
func allPlaceholders() []string {
	fields := []string{
		"stale", "age", "model", "effort", "ctx", "plan", "credits", "cwd",
		"tokens", "tokens.session", "tokens.session.today", "tokens.all",
		"cost", "cost.session", "cost.session.today", "cost.all",
	}
	for _, w := range []string{"5h", "wk"} {
		for _, f := range []string{"", ".pct", ".bar", ".bar:8", ".dial", ".moon", ".resets"} {
			fields = append(fields, w+f)
		}
	}
	var out []string
	for _, tool := range []string{"claude", "codex"} {
		for _, f := range fields {
			out = append(out, "{"+tool+"."+f+"}")
		}
	}
	return out
}

// everyValue is a status in which every placeholder of allPlaceholders has a
// value of its own, so none reads as absent.
func everyValue(now time.Time) schema.Status {
	tool := func(name string, n int64) schema.Tool {
		str := func(s string) *string { return &s }
		f := float64(n)
		collected := now.Add(-24 * time.Hour).Format(time.RFC3339)
		resets := now.Add(time.Hour).Format(time.RFC3339)
		window := func(name string, used float64) schema.Limit {
			return schema.Limit{Window: name, UsedPct: &used, ResetsAt: &resets, ObservedAt: &collected}
		}
		cost := func(v float64) *float64 { return &v }
		return schema.Tool{
			Tool: name, Available: true, Stale: true, CollectedAt: &collected,
			Model: &schema.Model{ID: "model-" + name, Effort: str("high")},
			Plan:  str("plan-" + name), Credits: cost(f + 0.5),
			Session: &schema.Session{
				CWD: str("/dir-" + name), ContextUsedPct: cost(f + 1),
				Tokens: &schema.Tokens{Total: n*1000 + 1},
			},
			Fallback:     &schema.Fallback{EstimatedCostUSD: cost(f + 0.01)},
			SessionToday: &schema.Daily{Tokens: n*1000 + 2000, CostUSD: cost(f + 0.02)},
			Daily:        &schema.Daily{Tokens: n*1000 + 3000, CostUSD: cost(f + 0.03)},
			Limits:       []schema.Limit{window(schema.WindowFiveHour, f+2), window(schema.WindowWeekly, f+3)},
		}
	}
	return schema.Status{Tools: []schema.Tool{tool(schema.ToolClaudeCode, 10), tool(schema.ToolCodex, 20)}}
}

// ShowsSessionTree is true for exactly the placeholders whose rendering
// changes when the values counted from the session's transcripts are left
// out: a missed one would print -- in the statusline, an extra one would read
// the transcripts for nothing (#581).
func TestShowsSessionTreeMatchesTemplate(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	full, without := everyValue(now), everyValue(now)
	without.Tools[0].Session.Tokens = nil
	without.Tools[0].SessionToday = nil

	shown := 0
	for _, p := range allPlaceholders() {
		got := Template(p, full, now, Style{})
		if got == Missing || got == DialMissing || got == "" || strings.Contains(got, Missing) {
			t.Errorf("%s = %q: the status has no value for it, so the test can't tell", p, got)
		}
		changes := got != Template(p, without, now, Style{})
		if changes {
			shown++
		}
		// Among others, and with a width, it is found all the same.
		for _, tmpl := range []string{p, "{claude.model} {claude.cost} x " + p + " {codex.tokens}", strings.Replace(p, "}", ":3}", 1)} {
			if strings.Count(tmpl, ":") > 1 {
				continue // the placeholder has a width already
			}
			if ShowsSessionTree(tmpl) != changes {
				t.Errorf("ShowsSessionTree(%q) = %v, but leaving the values out changes it: %v", tmpl, !changes, changes)
			}
		}
	}
	if shown != 4 { // claude.tokens, .session, .session.today, claude.cost.session.today
		t.Errorf("%d placeholders show the session tree, want 4", shown)
	}

	// What Template doesn't resolve needs nothing.
	for _, tmpl := range []string{"", "claude.tokens", "{claude}", "{claude.}", "{claude.tokens.}", "{claude.tokens.week}", "{claude.tokens.session.today.x}", "{other.tokens}", "{Claude.tokens}"} {
		if ShowsSessionTree(tmpl) {
			t.Errorf("ShowsSessionTree(%q) = true, want false (it renders %q)", tmpl, Template(tmpl, full, now, Style{}))
		}
	}
	// The presets: only cost shows the session's tokens.
	for _, p := range Presets {
		if got, want := ShowsSessionTree(p.Template), p.Name == "cost"; got != want {
			t.Errorf("ShowsSessionTree(preset %s) = %v, want %v", p.Name, got, want)
		}
	}
}
