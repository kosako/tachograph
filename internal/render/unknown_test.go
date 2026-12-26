package render

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// full is a status with every value a placeholder can show, none of them "--".
func full(now time.Time) schema.Status {
	pct, n, cost, text := 40.0, int64(1200), 1.5, "text"
	resets, at := now.Add(time.Hour).Format(time.RFC3339), now.Format(time.RFC3339)
	var s schema.Status
	for _, name := range []string{schema.ToolClaudeCode, schema.ToolCodex} {
		s.Tools = append(s.Tools, schema.Tool{
			Tool: name, Available: true, CollectedAt: &at, Plan: &text, Credits: &cost,
			Model:        &schema.Model{ID: text, DisplayName: &text, Effort: &text},
			Session:      &schema.Session{CWD: &text, ContextUsedPct: &pct, Tokens: &schema.Tokens{Total: n}},
			SessionToday: &schema.Daily{Tokens: n, CostUSD: &cost},
			Daily:        &schema.Daily{Tokens: n, CostUSD: &cost},
			Fallback:     &schema.Fallback{EstimatedCostUSD: &cost},
			Limits: []schema.Limit{
				{Window: schema.WindowFiveHour, UsedPct: &pct, ResetsAt: &resets},
				{Window: schema.WindowWeekly, UsedPct: &pct, ResetsAt: &resets},
			},
		})
	}
	return s
}

// A placeholder is unknown exactly when it reads "--" with every value there,
// whatever is missing (#605).
func TestUnknownPlaceholders(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	names := []string{
		"model", "effort", "stale", "age", "ctx", "tokens", "cost", "plan", "credits", "cwd", "5h", "wk", "limits",
		"session", "today", "all", "first", "rest", "pct", "bar", "dial", "moon", "resets",
		"week", "models", "x", "",
	}
	unknown, known := 0, 0
	for _, tool := range []string{"claude", "codex", "gemini", ""} {
		for _, a := range append(names, "none") {
			for _, b := range append(names, "none") {
				for _, c := range append(names, "none") {
					path := tool
					for _, p := range []string{a, b, c} {
						if p == "none" {
							break
						}
						path += "." + p
					}
					if path == "" {
						continue // {} isn't a placeholder
					}
					p := "{" + path + "}"
					got := UnknownPlaceholders(p)
					if Template(p, full(now), now, Style{}) == Missing {
						unknown++
						if !slices.Equal(got, []string{p}) {
							t.Fatalf("%s reads -- with every value there, but UnknownPlaceholders = %q", p, got)
						}
					} else if known++; got != nil {
						t.Fatalf("%s shows a value, but UnknownPlaceholders = %q", p, got)
					}
				}
			}
		}
	}
	if unknown == 0 || known == 0 {
		t.Errorf("%d unknown and %d known placeholders tried, want both", unknown, known)
	}
}

// They are listed as written, each once, and what isn't a placeholder isn't
// (#605). The presets and the example have none.
func TestUnknownPlaceholdersInALine(t *testing.T) {
	got := UnknownPlaceholders("{claude.week.pct} {claude.model} {codex.foo:8} {claude.week.pct} {Claude.model} {claude.cost_all} {limits}")
	if want := []string{"{claude.week.pct}", "{codex.foo:8}", "{limits}"}; !slices.Equal(got, want) {
		t.Errorf("UnknownPlaceholders = %q, want %q", got, want)
	}
	example, err := os.ReadFile("../../contrib/statusline.tmpl.example")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(example), "\n")
	for _, p := range Presets {
		lines = append(lines, p.Template)
	}
	for _, line := range append(lines, DefaultTemplate) {
		if got := UnknownPlaceholders(line); got != nil && !strings.Contains(line, "{tool.") {
			t.Errorf("%q: %q", line, got)
		}
	}
}

// A byte order mark before the first line isn't part of it (#605).
func TestFirstTemplateLineSkipsABOM(t *testing.T) {
	for in, want := range map[string]string{
		"\ufeff# comment\n{claude.model}\n":  "{claude.model}",
		"\ufeff{claude.model}\n":             "{claude.model}",
		"\ufeff":                             "",
		"\ufeff\r\n# x\r\n{codex.model}\r\n": "{codex.model}",
	} {
		if got := FirstTemplateLine(in); got != want {
			t.Errorf("FirstTemplateLine(%q) = %q, want %q", in, got, want)
		}
	}
}
