package render

import (
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

func testStatus() schema.Status {
	claude := limitsTool()
	tokens := int64(989120)
	cost := 0.05
	claude.Session.Tokens = &schema.Tokens{Total: tokens}
	claude.Fallback = &schema.Fallback{SessionTokens: &tokens, EstimatedCostUSD: &cost}
	dailyTokens := int64(12_700_000)
	dailyCost := 1.2
	claude.Daily = &schema.Daily{Tokens: dailyTokens, CostUSD: &dailyCost}
	todayTokens := int64(120_000)
	todayCost := 0.03
	claude.SessionToday = &schema.Daily{Tokens: todayTokens, CostUSD: &todayCost}
	cwd := "/Users/example/dev/project"
	claude.Session.CWD = &cwd
	credits := 23.50
	claude.Credits = &credits

	codex := schema.Unavailable(schema.ToolCodex)
	return schema.Status{Tools: []schema.Tool{claude, codex}}
}

// Limits render their headroom but are colored by their use (#223): 59%
// used shows "41%" in the warning color, not the green a 41% usage would get.
func TestTemplateLimitHeadroomColoredByUse(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00") // before limitsTool()'s 5h reset
	used := 59.0
	tool := limitsTool()
	tool.Limits[0].UsedPct = &used // 5h window
	s := schema.Status{Tools: []schema.Tool{tool}}
	color := Style{Color: true}
	if got, want := Template("{claude.5h.pct}", s, now, color), cYellow+"41%"+cReset; got != want {
		t.Errorf("pct = %q, want %q (headroom text, warn color)", got, want)
	}
	if got, want := Template("{claude.5h.bar:4}", s, now, color), cYellow+"██░░"+cReset; got != want {
		t.Errorf("bar = %q, want %q (bar fills with headroom)", got, want)
	}
	if got, want := Template("{claude.5h.dial}", s, now, plain), "◑"; got != want {
		t.Errorf("dial = %q, want %q (41%% left)", got, want)
	}
	if got, want := Template("{claude.5h.moon}", s, now, plain), "🌓"; got != want {
		t.Errorf("moon = %q, want %q (41%% left)", got, want)
	}
}

// With the used display the same limit reads as its use, still colored by
// use (#228): 59% used shows "59%" in the warning color, and the gauges fill
// with use instead of draining.
func TestTemplateLimitUsedDisplayColoredByUse(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00") // before limitsTool()'s 5h reset
	used := 59.0
	tool := limitsTool()
	tool.Limits[0].UsedPct = &used // 5h window
	s := schema.Status{Tools: []schema.Tool{tool}}
	color := Style{Color: true, Limits: LimitUsed}
	usedPlain := Style{Limits: LimitUsed}
	if got, want := Template("{claude.5h.pct}", s, now, color), cYellow+"59%"+cReset; got != want {
		t.Errorf("pct = %q, want %q (used text, warn color)", got, want)
	}
	if got, want := Template("{claude.5h.bar:4}", s, now, color), cYellow+"██░░"+cReset; got != want {
		t.Errorf("bar = %q, want %q (bar fills with use)", got, want)
	}
	if got, want := Template("{claude.5h.dial}", s, now, usedPlain), "◑"; got != want {
		t.Errorf("dial = %q, want %q (59%% used)", got, want)
	}
	if got, want := Template("{claude.5h.moon}", s, now, usedPlain), "🌓"; got != want {
		t.Errorf("moon = %q, want %q (59%% used)", got, want)
	}
	// A value where headroom and use fall in different dial buckets.
	used = 85
	if got, want := Template("{claude.5h.dial} {claude.5h.moon} {claude.5h.pct}", s, now, usedPlain), "◕ 🌔 85%"; got != want {
		t.Errorf("used 85%% = %q, want %q", got, want)
	}
	if got, want := Template("{claude.5h.dial} {claude.5h.moon} {claude.5h.pct}", s, now, plain), "◔ 🌒 15%"; got != want {
		t.Errorf("remaining 85%% used = %q, want %q", got, want)
	}
}

func TestTemplateBasics(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	s := testStatus()

	cases := map[string]string{
		"{claude.model}":                "Fable 5",
		"{claude.effort}":               "⚡xhi ", // xhigh, trailing space like {stale}
		"{codex.effort}":                "",      // unavailable tool → no effort
		"{claude.ctx}":                  "8%",
		"{claude.5h.pct}":               "76%",  // 23.5% used → 76% left (limits show headroom)
		"{claude.5h}":                   "76%",  // bare window defaults to pct
		"{claude.wk.pct}":               "59%",  // 41.2% used → 59% left
		"{claude.5h.bar:4}":             "███░", // bar fills with headroom
		"{claude.5h.dial}":              "◕",    // 76% left
		"{claude.wk.dial}":              "◑",    // 59% left
		"{codex.5h.dial}":               DialMissing,
		"{claude.5h.moon}":              "🌔", // 76% left
		"{codex.5h.moon}":               DialMissing,
		"{claude.5h.resets}":            "↻10:00", // 02:00+09:00 in resetZone
		"{claude.tokens}":               "989k",
		"{claude.tokens.session}":       "989k",
		"{claude.tokens.session.today}": "120k",
		"{claude.tokens.all}":           "12.7M/d",
		"{claude.cost}":                 "$0.05",
		"{claude.cost.session}":         "$0.05",
		"{claude.cost.session.today}":   "$0.03",
		"{claude.cost.all}":             "$1.20/d",
		"{codex.ctx}":                   Missing, // codex unavailable
		"{codex.cwd}":                   Missing,
		"{codex.tokens}":                Missing,
		"{codex.tokens.session.today}":  Missing,
		"{codex.tokens.all}":            Missing,
		"{codex.cost}":                  Missing,
		"{codex.cost.session.today}":    Missing, // codex has no session.today
		"{claude.cwd}":                  "project",
		"{claude.stale}":                "",
		"{codex.model}":                 Missing, // unavailable tool
		"{codex.5h.pct}":                Missing,
		"{codex.5h.bar:4}":              "┄┄┄┄", // bars keep their width when absent, unlike an empty ░ gauge (#271)
		"{codex.5h.bar}":                "┄┄┄┄┄┄┄┄",
		"{claude.plan}":                 Missing,
		"{claude.credits}":              "23.5", // trailing zeros trimmed
		"{codex.credits}":               Missing,
		"{claude.nope}":                 Missing,
		"{nope.model}":                  Missing,
	}
	for tmpl, want := range cases {
		if got := Template(tmpl, s, now, plain); got != want {
			t.Errorf("Template(%q) = %q, want %q", tmpl, got, want)
		}
	}
}

// A value is absent, too, when the part of the document that holds it is there
// without it: a session without its context or its tokens, a cost that isn't
// known, a window without its use or its reset time (#591).
func TestTemplateMissingValueInAPresentPart(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	used := 23.5
	s := schema.Status{Tools: []schema.Tool{{
		Tool: schema.ToolClaudeCode, Available: true,
		Session:      &schema.Session{},
		Limits:       []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &used}, {Window: schema.WindowWeekly}},
		Fallback:     &schema.Fallback{},
		Daily:        &schema.Daily{Tokens: 1},
		SessionToday: &schema.Daily{},
	}}}
	for tmpl, want := range map[string]string{
		"{claude.model}":              Missing,
		"{claude.ctx}":                Missing,
		"{claude.cwd}":                Missing,
		"{claude.tokens}":             Missing,
		"{claude.cost}":               Missing,
		"{claude.cost.session.today}": Missing,
		"{claude.cost.all}":           Missing,
		"{claude.5h.pct}":             "76%", // the use alone is known
		"{claude.5h.resets}":          Missing,
		"{claude.wk.pct}":             Missing,
	} {
		if got := Template(tmpl, s, now, plain); got != want {
			t.Errorf("Template(%q) = %q, want %q", tmpl, got, want)
		}
	}
}

func TestTemplateComposite(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	got := Template("[{claude.model}] 5h {claude.5h.bar:8} {claude.5h.pct}", testStatus(), now, plain)
	want := "[Fable 5] 5h ██████░░ 76%" // 23.5% used → 76% left
	if got != want {
		t.Errorf("Template = %q, want %q", got, want)
	}
}

func TestTemplateSanitizesModelAndPlan(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	s := testStatus()
	model := "Fable | bash=/tmp/pwn\nForged\x1b"
	plan := "pro | href=https://example.invalid\n--fake"
	s.Tools[0].Model.DisplayName = &model
	s.Tools[0].Plan = &plan

	got := Template("{claude.model} / {claude.plan}", s, now, plain)
	want := "Fable  bash=/tmp/pwnForged / pro  href=https://example.invalid--fake"
	if got != want {
		t.Errorf("Template = %q, want %q", got, want)
	}
}

func TestTemplateStaleMarker(t *testing.T) {
	s := testStatus()
	s.Tools[0].Stale = true
	got := Template("{claude.stale}ctx", s, time.Now(), plain)
	if !strings.HasPrefix(got, "⚠ ") {
		t.Errorf("Template = %q, want stale marker prefix", got)
	}

	now := time.Now()
	collected := now.Add(-90 * time.Minute).Format(time.RFC3339)
	s.Tools[0].CollectedAt = &collected
	if got := Template("{claude.stale}", s, now, plain); got != "⚠1h " {
		t.Errorf("Template stale with age = %q, want \"⚠1h \"", got)
	}
	if got := Template("{claude.age}", s, now, plain); got != "1h" {
		t.Errorf("Template age = %q, want \"1h\"", got)
	}
	s.Tools[1].CollectedAt = nil
	if got := Template("{codex.age}", s, now, plain); got != Missing {
		t.Errorf("Template age (nil collected_at) = %q, want %q", got, Missing)
	}
}

func TestDefaultTemplateRenders(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	got := Template(DefaultTemplate, testStatus(), now, plain)
	if strings.Contains(got, "{") {
		t.Errorf("DefaultTemplate left unexpanded placeholders: %q", got)
	}
}

// {effort} must slot in cleanly: a marker with trailing space when present,
// and nothing (no "--", no double space) when the model reports no effort.
func TestTemplateEffort(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	tmpl := "{claude.model} {claude.effort}ctx {claude.ctx}"

	s := testStatus() // limitsTool() sets effort "xhigh"
	if got, want := Template(tmpl, s, now, plain), "Fable 5 ⚡xhi ctx 8%"; got != want {
		t.Errorf("effort present: Template = %q, want %q", got, want)
	}

	s.Tools[0].Model.Effort = nil
	if got, want := Template(tmpl, s, now, plain), "Fable 5 ctx 8%"; got != want {
		t.Errorf("effort absent: Template = %q, want %q", got, want)
	}
}

// A window whose reset time has passed renders as absent in every field: its
// use belongs to an ended window (#374). The running weekly window is kept.
func TestTemplateResetPassedWindowAbsent(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-13T02:00:00+09:00") // limitsTool()'s 5h reset
	s := testStatus()
	for tmpl, want := range map[string]string{
		"{claude.5h.pct}":    Missing,
		"{claude.5h}":        Missing,
		"{claude.5h.bar:4}":  BarMissing(4),
		"{claude.5h.dial}":   DialMissing,
		"{claude.5h.moon}":   DialMissing,
		"{claude.5h.resets}": Missing,
		"{claude.wk.pct}":    "59%",
	} {
		if got := Template(tmpl, s, now, plain); got != want {
			t.Errorf("%s = %q, want %q", tmpl, got, want)
		}
	}
}

// An old reading is dimmed and carries one ⚠ per window: after its first
// percentage in the template, or after its first gauge when the template
// shows no percentage for the window (#374).
func TestTemplateMarksOldWindow(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	fresh := now.Add(-time.Minute).Format(time.RFC3339)
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	used := 59.0
	s := testStatus()
	s.Tools[0].Limits[0].ObservedAt = &fresh
	s.Tools[0].Limits[1].ObservedAt = &old // weekly, on a fresh row
	s.Tools[0].Limits[1].UsedPct = &used   // 41% left
	for tmpl, want := range map[string]string{
		"{claude.wk.pct}":                    "41%⚠",
		"{claude.wk}":                        "41%⚠",
		"{claude.wk.bar:4} {claude.wk.pct}":  "██░░ 41%⚠",
		"{claude.wk.bar:4} {claude.wk}":      "██░░ 41%⚠",
		"{claude.wk.pct} {claude.wk}":        "41%⚠ 41%",
		"{claude.wk.dial}{claude.wk.moon}":   "◑⚠🌓",
		"{claude.wk.moon} {claude.wk.bar:4}": "🌓⚠ ██░░",
		"{claude.wk.bar:4}":                  "██░░⚠",
		"{claude.5h.pct} {claude.5h.dial}":   "76% ◕",
		"{codex.wk.pct} {claude.wk.dial}":    "-- ◑⚠",
	} {
		if got := Template(tmpl, s, now, plain); got != want {
			t.Errorf("%s = %q, want %q", tmpl, got, want)
		}
	}
	// A reset time never carries the mark (it renders in the local zone, so
	// only the mark is checked).
	if got := Template("{claude.wk.resets} {claude.wk.dial}", s, now, plain); !strings.HasSuffix(got, " ◑⚠") || strings.Count(got, "⚠") != 1 {
		t.Errorf("resets + dial = %q, want the mark on the dial only", got)
	}
	color := Style{Color: true}
	if got, want := Template("{claude.wk.bar:4} {claude.wk.pct} {claude.5h.pct}", s, now, color),
		cDim+"██░░"+cReset+" "+cDim+"41%⚠"+cReset+" "+cGreen+"76%"+cReset; got != want {
		t.Errorf("color = %q, want %q (old window dimmed, fresh one colored)", got, want)
	}
}

// On a stale row every window is an old reading. A template that shows the
// row's {tool.stale} leaves its values as they were, so the marks don't
// repeat; one that doesn't marks the values itself. Another tool's
// {tool.stale} doesn't count (#374).
func TestTemplateStaleRowMarkedOnce(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	collected := now.Add(-2 * time.Hour).Format(time.RFC3339)
	s := testStatus()
	s.Tools[0].Stale = true
	s.Tools[0].CollectedAt = &collected
	for tmpl, want := range map[string]string{
		"{claude.stale}5h {claude.5h.pct}":                "⚠2h 5h 76%",
		"5h {claude.5h.pct} {claude.5h.dial}":             "5h 76%⚠ ◕",
		"{codex.stale}5h {claude.5h.pct}":                 "5h 76%⚠",
		"{claude.stale}{claude.5h.dial} {claude.wk.dial}": "⚠2h ◕ ◑",
		"{claude.5h.dial} {claude.wk.dial}":               "◕⚠ ◑⚠",
	} {
		if got := Template(tmpl, s, now, plain); got != want {
			t.Errorf("%s = %q, want %q", tmpl, got, want)
		}
	}
	if got, want := Template("{claude.stale}{claude.5h.pct}", s, now, Style{Color: true}), "⚠2h "+cGreen+"76%"+cReset; got != want {
		t.Errorf("color = %q, want %q (values beside {claude.stale} unchanged)", got, want)
	}
}

// {tool.limits} shows the windows the tool reports, whatever they are, each
// under its name, and says nothing about one it doesn't report (#587).
func TestTemplateLimits(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	both := limitsTool().Limits // 5h: 76% left ↻10:00, weekly: 59% left ↻06/14
	fiveHour, weekly := both[0], both[1]
	day := weekly
	day.Window = "24h"
	unknown := fiveHour
	unknown.UsedPct = nil
	passed := fiveHour
	passedAt := now.Add(-time.Minute).Format(time.RFC3339)
	passed.ResetsAt = &passedAt
	noReset := fiveHour
	noReset.ResetsAt = nil

	for _, c := range []struct {
		name   string
		limits []schema.Limit
		want   map[string]string
	}{
		{"both", both, map[string]string{
			"{claude.limits}":                                          "5h 76% wk 59%",
			"{claude.limits.pct}":                                      "5h 76% wk 59%",
			"{claude.limits.dial}":                                     "5h ◕ wk ◑",
			"{claude.limits.moon}":                                     "5h 🌔 wk 🌓",
			"{claude.limits.bar:4}":                                    "5h ███░ wk ██░░",
			"{claude.limits.bar}":                                      "5h ██████░░ wk █████░░░",
			"{claude.limits.resets}":                                   "5h ↻10:00 wk ↻06/14",
			"{claude.limits.bar.pct.resets:4}":                         "5h ███░ 76% ↻10:00 wk ██░░ 59% ↻06/14",
			"{claude.limits.resets.pct}":                               "5h ↻10:00 76% wk ↻06/14 59%",
			"{claude.limits.first}":                                    "5h 76%",
			"{claude.limits.first.dial.pct}":                           "5h ◕ 76%",
			"{claude.limits.rest}":                                     " · wk 59%",
			"{claude.limits.rest.dial}":                                " · wk ◑",
			"{claude.limits.first}{claude.limits.rest}":                "5h 76% · wk 59%",
			"{codex.limits}|{codex.limits.first}|{codex.limits.rest}|": "--|--||", // unavailable
		}},
		{"weekly only", []schema.Limit{weekly}, map[string]string{
			"{claude.limits}": "wk 59%",
			"{claude.limits.first.bar.pct.resets:4}{claude.limits.rest}": "wk ██░░ 59% ↻06/14",
		}},
		{"5h only", []schema.Limit{fiveHour}, map[string]string{
			"{claude.limits}": "5h 76%",
			"{claude.limits.first}{claude.limits.rest}|": "5h 76%|",
		}},
		{"another window", []schema.Limit{fiveHour, day, weekly}, map[string]string{
			"{claude.limits}":      "5h 76% 24h 59% wk 59%",
			"{claude.limits.rest}": " · 24h 59% · wk 59%",
		}},
		{"none", nil, map[string]string{
			"{claude.limits}":                                      "--",
			"{claude.limits.bar.pct.resets:4}":                     "--",
			"{claude.limits.first.dial}{claude.limits.rest.dial}|": "--|",
		}},
		{"use unknown", []schema.Limit{unknown, weekly}, map[string]string{
			"{claude.limits.bar.pct.resets:4}": "5h -- wk ██░░ 59% ↻06/14",
			"{claude.limits.first}":            "5h --",
		}},
		{"reset passed", []schema.Limit{passed, weekly}, map[string]string{
			"{claude.limits.dial}": "5h -- wk ◑",
			"{claude.limits.first.bar.pct.resets}{claude.limits.rest}": "5h -- · wk 59%",
		}},
		{"no reset time", []schema.Limit{noReset}, map[string]string{
			"{claude.limits.pct.resets}": "5h 76% --",
		}},
	} {
		s := testStatus()
		s.Tools[0].Limits = c.limits
		for tmpl, want := range c.want {
			if got := Template(tmpl, s, now, plain); got != want {
				t.Errorf("%s: %s = %q, want %q", c.name, tmpl, got, want)
			}
		}
	}

	// What isn't a field there reads as any unknown field does.
	for _, tmpl := range []string{
		"{claude.limits.x}", "{claude.limits.pct.x}", "{claude.limits.x.pct}", "{claude.limits.}", "{claude.limits.5h}",
		"{claude.limits.rest.x}", "{claude.limits.first.rest}", "{claude.limits.pct.first}", "{claude.limit}",
	} {
		if got := Template(tmpl, testStatus(), now, plain); got != Missing {
			t.Errorf("%s = %q, want %q", tmpl, got, Missing)
		}
	}
}

// A window reads the same through {tool.limits} as through its own
// placeholders: the display setting, the colors, the dimmed old reading and
// its ⚠ (#587).
func TestTemplateLimitsMatchWindowPlaceholders(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	for _, used := range []float64{0, 23.5, 59, 85, 100} {
		for _, status := range []struct {
			name string
			edit func(*schema.Tool)
		}{
			{"fresh", func(*schema.Tool) {}},
			{"old window", func(t *schema.Tool) { t.Limits[1].ObservedAt = &old }},
			{"stale row", func(t *schema.Tool) { t.Stale = true; t.CollectedAt = &old }},
		} {
			s := testStatus()
			s.Tools[0].Limits[0].UsedPct = &used
			status.edit(&s.Tools[0])
			for _, st := range []Style{plain, {Color: true}, {Color: true, Limits: LimitUsed}} {
				for limits, windows := range map[string]string{
					"{claude.limits}":                                   "5h {claude.5h.pct} wk {claude.wk.pct}",
					"{claude.limits.dial.moon}":                         "5h {claude.5h.dial} {claude.5h.moon} wk {claude.wk.dial} {claude.wk.moon}",
					"{claude.limits.bar.pct.resets:6}":                  "5h {claude.5h.bar:6} {claude.5h.pct} {claude.5h.resets} wk {claude.wk.bar:6} {claude.wk.pct} {claude.wk.resets}",
					"{claude.stale}{claude.limits}":                     "{claude.stale}5h {claude.5h.pct} wk {claude.wk.pct}",
					"{claude.limits.first.bar.pct}{claude.limits.rest}": "5h {claude.5h.bar} {claude.5h.pct} · wk {claude.wk.pct}",
				} {
					if got, want := Template(limits, s, now, st), Template(windows, s, now, st); got != want {
						t.Errorf("%s, %v%% used: %s = %q, want %q as %s", status.name, used, limits, got, want, windows)
					}
				}
			}
		}
	}
}

// An old window carries one ⚠ however the template shows it: through
// {tool.limits}, its own placeholders, or both (#587).
func TestTemplateLimitsMarkOldWindowOnce(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	s := testStatus()
	s.Tools[0].Limits[1].ObservedAt = &old // weekly, 59% left
	for tmpl, want := range map[string]string{
		"{claude.limits}":                                     "5h 76% wk 59%⚠",
		"{claude.limits.dial.pct}":                            "5h ◕ 76% wk ◑ 59%⚠",
		"{claude.limits.pct.dial}":                            "5h 76% ◕ wk 59%⚠ ◑",
		"{claude.limits.dial.moon}":                           "5h ◕ 🌔 wk ◑⚠ 🌓",
		"{claude.limits.pct.pct}":                             "5h 76% 76% wk 59%⚠ 59%",
		"{claude.limits} {claude.limits}":                     "5h 76% wk 59%⚠ 5h 76% wk 59%",
		"{claude.limits.dial} {claude.wk.pct}":                "5h ◕ wk ◑ 59%⚠",
		"{claude.wk.dial} {claude.limits}":                    "◑ 5h 76% wk 59%⚠",
		"{claude.wk.pct} {claude.limits}":                     "59%⚠ 5h 76% wk 59%",
		"{claude.limits.first} {claude.wk.dial}":              "5h 76% ◑⚠",
		"{claude.limits.first}{claude.limits.rest.dial}":      "5h 76% · wk ◑⚠",
		"{claude.limits.x} {claude.limits.pct.x} {claude.wk}": "-- -- 59%⚠", // shows nothing, so carries nothing
		"{claude.wk.x.pct} {claude.wk}":                       "-- 59%⚠",
		"{codex.limits} {claude.limits.rest}":                 "--  · wk 59%⚠",
	} {
		if got := Template(tmpl, s, now, plain); got != want {
			t.Errorf("%s = %q, want %q", tmpl, got, want)
		}
	}
	// Codex can report two windows of one length. Each has its own mark, the
	// one without a value none, and {codex.wk} is the first of them.
	left, stale := 41.2, limitsTool()
	stale.Tool, stale.Stale = schema.ToolCodex, true
	weekly := stale.Limits[1]
	valueless := weekly
	valueless.UsedPct = nil
	other := weekly
	other.UsedPct = &left
	*other.UsedPct = 70
	for _, c := range []struct {
		limits     []schema.Limit
		tmpl, want string
	}{
		{[]schema.Limit{valueless, weekly}, "{codex.limits.first}{codex.limits.rest}", "wk -- · wk 59%⚠"},
		{[]schema.Limit{valueless, weekly}, "{codex.limits}", "wk -- wk 59%⚠"},
		{[]schema.Limit{valueless, weekly}, "{codex.wk} {codex.limits.rest.dial}", "--  · wk ◑⚠"},
		{[]schema.Limit{weekly, other}, "{codex.limits.dial.pct}", "wk ◑ 59%⚠ wk ◔ 30%⚠"},
		{[]schema.Limit{weekly, other}, "{codex.wk} {codex.limits}", "59%⚠ wk 59% wk 30%⚠"},
		{[]schema.Limit{weekly, other}, "{codex.limits} {codex.wk}", "wk 59%⚠ wk 30%⚠ 59%"},
	} {
		stale.Limits = c.limits
		if got := Template(c.tmpl, schema.Status{Tools: []schema.Tool{stale}}, now, plain); got != c.want {
			t.Errorf("two weekly windows: %s = %q, want %q", c.tmpl, got, c.want)
		}
	}
	// A reset time never carries the mark, alone or first.
	if got := Template("{claude.limits.rest.resets}", s, now, plain); strings.Contains(got, "⚠") {
		t.Errorf("resets = %q, want no mark", got)
	}
	if got := Template("{claude.limits.rest.resets.dial}", s, now, plain); !strings.HasSuffix(got, " ◑⚠") || strings.Count(got, "⚠") != 1 {
		t.Errorf("resets + dial = %q, want the mark on the dial only", got)
	}
}

// Every preset that shows Codex marks an old Codex reading — through
// {codex.stale} or on the values — and the default bar marks it once (#374).
func TestPresetsMarkOldCodex(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	collected := now.Add(-6 * time.Hour).Format(time.RFC3339)
	codex := limitsTool()
	codex.Tool = schema.ToolCodex
	codex.Stale = true
	codex.CollectedAt = &collected
	for i := range codex.Limits {
		codex.Limits[i].ObservedAt = &collected
	}
	s := schema.Status{Tools: []schema.Tool{limitsTool(), codex}}
	for _, p := range Presets {
		if !strings.Contains(p.Template, "{codex.") {
			continue
		}
		got := Template(p.Template, s, now, plain)
		part := got[strings.LastIndex(got, "codex"):]
		if !strings.Contains(part, "⚠") {
			t.Errorf("preset %s: codex part %q has no old-reading mark", p.Name, part)
		}
		if p.Name == "bar" && strings.Count(part, "⚠") != 1 {
			t.Errorf("preset bar: codex part %q marks the old reading more than once", part)
		}
		if strings.Contains(got[:strings.LastIndex(got, "codex")], "⚠") {
			t.Errorf("preset %s: fresh claude part of %q is marked", p.Name, got)
		}
	}
}
