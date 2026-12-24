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
	for _, w := range []string{"limits", "limits.first", "limits.rest"} {
		for _, f := range []string{"", ".pct", ".bar", ".bar:8", ".dial", ".moon", ".resets", ".bar.pct.resets:6"} {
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

// ShowsSessionTree and ShowsDailyTotals are true for exactly the placeholders
// whose rendering changes when the values they stand for are left out: a
// missed one would print -- in the statusline, an extra one would read the
// logs for nothing (#581, #582).
func TestShowsMatchesTemplate(t *testing.T) {
	for _, c := range []struct {
		name  string
		shows func(tmpl string) bool
		clear func(s *schema.Status)
		want  int // placeholders that show one of the values
	}{
		{"ShowsSessionTree", ShowsSessionTree, func(s *schema.Status) {
			s.Tools[0].Session.Tokens = nil
			s.Tools[0].SessionToday = nil
		}, 4}, // claude.tokens, .session, .session.today, claude.cost.session.today
		{"ShowsDailyTotals", ShowsDailyTotals, func(s *schema.Status) {
			s.Tools[0].Daily = nil
			s.Tools[1].Daily = nil
		}, 4}, // tokens.all and cost.all of both tools
	} {
		t.Run(c.name, func(t *testing.T) {
			now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
			full, without := everyValue(now), everyValue(now)
			c.clear(&without)

			shown := 0
			for _, p := range allPlaceholders() {
				got := Template(p, full, now, Style{})
				if got == "" || strings.Contains(got, Missing) || strings.Contains(got, DialMissing) {
					t.Errorf("%s = %q: the status has no value for it, so the test can't tell", p, got)
				}
				changes := got != Template(p, without, now, Style{})
				if changes {
					shown++
				}
				// After others that don't show one, and with a width, it is
				// found all the same.
				tmpls := []string{p, "{claude.model} {claude.cost} x " + p + " {codex.tokens}"}
				if !strings.Contains(p, ":") {
					tmpls = append(tmpls, strings.Replace(p, "}", ":3}", 1))
				}
				for _, tmpl := range tmpls {
					if c.shows(tmpl) != changes {
						t.Errorf("%s(%q) = %v, but leaving the values out changes it: %v", c.name, tmpl, !changes, changes)
					}
				}
			}
			if shown != c.want {
				t.Errorf("%d placeholders show one of the values, want %d", shown, c.want)
			}

			// What Template doesn't resolve needs nothing.
			for _, tmpl := range []string{
				"", "claude.tokens", "{claude}", "{claude.}", "{claude.tokens.}", "{claude.tokens.week}", "{claude.tokens.session.today.x}",
				"{claude.tokens.all.x}", "{other.tokens}", "{other.tokens.all}", "{Claude.tokens}", "{Claude.tokens.all}",
			} {
				if c.shows(tmpl) {
					t.Errorf("%s(%q) = true, want false (it renders %q)", c.name, tmpl, Template(tmpl, full, now, Style{}))
				}
			}
		})
	}
}

// Of the presets, only cost shows the session's tokens, and none shows today's
// totals: what the statusline skips by default (#581, #582).
func TestPresetsShow(t *testing.T) {
	for _, p := range Presets {
		if got, want := ShowsSessionTree(p.Template), p.Name == "cost"; got != want {
			t.Errorf("ShowsSessionTree(preset %s) = %v, want %v", p.Name, got, want)
		}
		if ShowsDailyTotals(p.Template) {
			t.Errorf("ShowsDailyTotals(preset %s) = true, want false", p.Name)
		}
	}
}
