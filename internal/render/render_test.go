package render

import (
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

var plain = Style{}

func TestPressureFor(t *testing.T) {
	cases := []struct {
		pct  float64
		want PressureLevel
	}{
		{49.9, PressureOK},
		{WarnPct, PressureWarn},
		{79.9, PressureWarn},
		{DangerPct, PressureDanger},
	}
	for _, c := range cases {
		if got := PressureFor(c.pct); got != c.want {
			t.Errorf("PressureFor(%v) = %v, want %v", c.pct, got, c.want)
		}
	}
}

func TestRemainingPct(t *testing.T) {
	cases := map[float64]float64{0: 100, 59: 41, 100: 0, 130: 0, -5: 100}
	for used, want := range cases {
		if got := RemainingPct(used); got != want {
			t.Errorf("RemainingPct(%v) = %v, want %v", used, got, want)
		}
	}
}

// LimitPct shows headroom by default (an unset display reads as remaining)
// and the clamped use under LimitUsed (#228).
func TestLimitPct(t *testing.T) {
	cases := []struct {
		used float64
		d    LimitDisplay
		want float64
	}{
		{59, LimitRemaining, 41},
		{59, "", 41},
		{59, LimitUsed, 59},
		{130, LimitUsed, 100},
		{-5, LimitUsed, 0},
	}
	for _, c := range cases {
		if got := LimitPct(c.used, c.d); got != c.want {
			t.Errorf("LimitPct(%v, %q) = %v, want %v", c.used, c.d, got, c.want)
		}
	}
}

func TestValidLimitDisplay(t *testing.T) {
	if !ValidLimitDisplay("remaining") || !ValidLimitDisplay("used") {
		t.Error("remaining / used must be valid")
	}
	if ValidLimitDisplay("") || ValidLimitDisplay("headroom") {
		t.Error("only remaining / used are valid")
	}
}

func TestBar(t *testing.T) {
	cases := []struct {
		pct  float64
		want string
	}{
		{0, "░░░░░░░░"},
		{5, "░░░░░░░░"},
		{25, "██░░░░░░"},
		{50, "████░░░░"},
		{100, "████████"},
		{130, "████████"},
		{-5, "░░░░░░░░"},
	}
	for _, c := range cases {
		if got := Bar(c.pct, 8); got != c.want {
			t.Errorf("Bar(%v) = %q, want %q", c.pct, got, c.want)
		}
	}
}

func TestDial(t *testing.T) {
	cases := map[float64]string{0: "○", 5: "○", 24: "◔", 50: "◑", 75: "◕", 90: "●", 100: "●"}
	for pct, want := range cases {
		if got := Dial(pct); got != want {
			t.Errorf("Dial(%v) = %q, want %q", pct, got, want)
		}
	}
}

func TestMoon(t *testing.T) {
	cases := map[float64]string{0: "🌑", 24: "🌒", 50: "🌓", 75: "🌔", 95: "🌕"}
	for pct, want := range cases {
		if got := Moon(pct); got != want {
			t.Errorf("Moon(%v) = %q, want %q", pct, got, want)
		}
	}
}

func TestFormatTokens(t *testing.T) {
	cases := map[int64]string{42: "42", 989120: "989k", 12504028: "12.5M", 3000000: "3M"}
	for n, want := range cases {
		if got := FormatTokens(n); got != want {
			t.Errorf("FormatTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

// setLocal switches the local timezone for the rest of the test.
func setLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
}

// resetZone is the local timezone the tests of rendered reset times pin. It
// isn't the fixtures' +09:00, so a reset time rendered without converting it
// to local time reads differently whatever the machine's TZ: 02:00+09:00 is
// 10:00 the day before here, and 10:30+09:00 on 06/15 is 06/14.
var resetZone = time.FixedZone("UTC-7", -7*60*60)

func TestResetShort(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	if got, want := ResetShort("2026-06-13T02:00:58+09:00", now), "↻10:00"; got != want {
		t.Errorf("ResetShort(soon) = %q, want %q", got, want)
	}
	if got, want := ResetShort("2026-06-15T10:30:00+09:00", now), "↻06/14"; got != want {
		t.Errorf("ResetShort(far) = %q, want %q", got, want)
	}
	if got := ResetShort("garbage", now); got != "↻--" {
		t.Errorf("ResetShort(garbage) = %q", got)
	}
	if got, want := ResetShort("2026-06-08T10:30:00+09:00", now), "↻06/07"; got != want {
		t.Errorf("ResetShort(past) = %q, want date form %q for expired resets", got, want)
	}
}

func limitsTool() schema.Tool {
	pct5, pctW := 23.5, 41.2
	m5, mW := 300, 10080
	r5, rW := "2026-06-13T02:00:00+09:00", "2026-06-15T10:30:00+09:00"
	ctx := 8.0
	name := "Fable 5"
	effort := "xhigh"
	return schema.Tool{
		Tool:      schema.ToolClaudeCode,
		Available: true,
		Backend:   schema.BackendSubscription,
		Model:     &schema.Model{ID: "claude-fable-5", DisplayName: &name, Effort: &effort},
		Session:   &schema.Session{ContextUsedPct: &ctx},
		Limits: []schema.Limit{
			{Window: "5h", WindowMinutes: &m5, UsedPct: &pct5, ResetsAt: &r5},
			{Window: "weekly", WindowMinutes: &mW, UsedPct: &pctW, ResetsAt: &rW},
		},
	}
}

func TestToolLineStripsSeparatorsAndBidiControls(t *testing.T) {
	const controls = "\u2028\u2029\u202e\u2066"
	tool := limitsTool()
	name := "Fab" + controls + "le 5"
	tool.Model.DisplayName = &name
	got := ToolLine(tool, time.Now(), plain)
	if strings.ContainsAny(got, controls) || !strings.Contains(got, "Fable 5") {
		t.Errorf("ToolLine = %q, want sanitized model name", got)
	}
}

func TestToolLineWithLimits(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	got := ToolLine(limitsTool(), now, plain)
	// Limits read as headroom: 23.5% used → 76% left, 41.2% used → 59% left.
	// The resets render in resetZone: 02:00+09:00 → 10:00, 06/15 → 06/14.
	for _, want := range []string{"claude", "Fable 5", "ctx 8%", "5h", "76%", "↻10:00", "wk", "59%", "↻06/14"} {
		if !strings.Contains(got, want) {
			t.Errorf("ToolLine = %q, missing %q", got, want)
		}
	}
}

// With the used display the same tool reads as its use (#228): 23.5% → 24%,
// 41.2% → 41%, bars filling with use, colors unchanged.
func TestToolLineWithLimitsUsedDisplay(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	got := ToolLine(limitsTool(), now, Style{Limits: LimitUsed})
	for _, want := range []string{"5h ██░░░░░░ 24%", "wk ███░░░░░ 41%"} {
		if !strings.Contains(got, want) {
			t.Errorf("ToolLine(used) = %q, missing %q", got, want)
		}
	}
	for _, headroom := range []string{"76%", "59%"} {
		if strings.Contains(got, headroom) {
			t.Errorf("ToolLine(used) = %q, still shows headroom %q", got, headroom)
		}
	}
}

// A stale line drops its per-part colors, not the display setting: the used
// figures must survive the stale dimming (#229 review R1).
func TestToolLineStaleKeepsUsedDisplay(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	tool := limitsTool()
	tool.Stale = true
	for _, st := range []Style{{Limits: LimitUsed}, {Color: true, Limits: LimitUsed}} {
		got := ToolLine(tool, now, st)
		for _, want := range []string{"5h ██░░░░░░ 24%", "wk ███░░░░░ 41%"} {
			if !strings.Contains(got, want) {
				t.Errorf("ToolLine(stale, %+v) = %q, missing %q", st, got, want)
			}
		}
	}
}

func TestToolLineFallback(t *testing.T) {
	tokens := int64(3962991)
	cost := 1.5
	tool := schema.Tool{
		Tool:      schema.ToolCodex,
		Available: true,
		Backend:   schema.BackendBedrock,
		Model:     &schema.Model{ID: "gpt-5.5"},
		Fallback:  &schema.Fallback{SessionTokens: &tokens, EstimatedCostUSD: &cost},
	}
	got := ToolLine(tool, time.Now(), plain)
	for _, want := range []string{"codex", "tokens 4M", "$1.50"} {
		if !strings.Contains(got, want) {
			t.Errorf("ToolLine = %q, missing %q", got, want)
		}
	}
}

// The statusline route can carry a cost with null session tokens (unreadable
// transcript, #185); the cost must still render on limit-less backends.
func TestToolLineFallbackCostWithoutTokens(t *testing.T) {
	cost := 1.5
	tool := schema.Tool{
		Tool:      schema.ToolClaudeCode,
		Available: true,
		Backend:   schema.BackendBedrock,
		Model:     &schema.Model{ID: "claude-fable-5"},
		Fallback:  &schema.Fallback{EstimatedCostUSD: &cost},
	}
	got := ToolLine(tool, time.Now(), plain)
	if !strings.Contains(got, "$1.50") {
		t.Errorf("ToolLine = %q, missing cost without session tokens", got)
	}
	if strings.Contains(got, "tokens") {
		t.Errorf("ToolLine = %q, has a tokens part with nil SessionTokens", got)
	}
}

func TestToolLineUnavailableAndStale(t *testing.T) {
	got := ToolLine(schema.Unavailable(schema.ToolCodex), time.Now(), plain)
	if !strings.Contains(got, "(not found)") {
		t.Errorf("ToolLine = %q", got)
	}

	tool := limitsTool()
	tool.Stale = true
	if got := ToolLine(tool, time.Now(), plain); !strings.Contains(got, "⚠") {
		t.Errorf("stale marker missing: %q", got)
	}

	now := time.Now()
	collected := now.Add(-2 * time.Hour).Format(time.RFC3339)
	tool.CollectedAt = &collected
	if got := ToolLine(tool, now, plain); !strings.Contains(got, "⚠2h") {
		t.Errorf("stale age missing: %q", got)
	}
	colored := ToolLine(tool, now, Style{Color: true})
	if !strings.HasPrefix(colored, "\x1b[2m") || !strings.HasSuffix(colored, "\x1b[0m") {
		t.Errorf("stale line should be dimmed as a whole: %q", colored)
	}
	if strings.Contains(strings.TrimSuffix(colored[4:], "\x1b[0m"), "\x1b[") {
		t.Errorf("stale line should not contain inner color codes: %q", colored)
	}
}

func TestAge(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	cases := map[string]string{
		"2026-06-12T20:59:30+09:00": "30s",
		"2026-06-12T20:15:00+09:00": "45m",
		"2026-06-12T16:00:00+09:00": "5h",
		"2026-06-04T21:00:00+09:00": "8d",
		"garbage":                   "",
		"2026-06-12T22:00:00+09:00": "", // future
	}
	for iso, want := range cases {
		if got := Age(iso, now); got != want {
			t.Errorf("Age(%q) = %q, want %q", iso, got, want)
		}
	}
}

func TestStatusLines(t *testing.T) {
	s := schema.Status{Tools: []schema.Tool{limitsTool(), schema.Unavailable(schema.ToolCodex)}}
	got := StatusLines(s, time.Now(), plain)
	if len(strings.Split(got, "\n")) != 2 {
		t.Errorf("StatusLines = %q, want 2 lines", got)
	}
}

func TestStatusLinesModelWidth(t *testing.T) {
	tool := func(name, id string) schema.Tool {
		return schema.Tool{Tool: name, Available: true, Model: &schema.Model{ID: id}}
	}
	claude := tool(schema.ToolClaudeCode, "claude-opus")
	codex := tool(schema.ToolCodex, "gpt-5")
	longClaude := tool(schema.ToolClaudeCode, "claude-opus")
	display := "Opus 5.6 (1M context)"
	longClaude.Model.DisplayName = &display
	longCodex := tool(schema.ToolCodex, "gpt-5-codex-extended")
	failed := tool(schema.ToolClaudeCode, "claude-haiku-4-5-20251001")
	failed.Error = &schema.Error{Code: "read"}
	stale := codex
	stale.Stale = true
	pct := 8.0
	claude.Session = &schema.Session{ContextUsedPct: &pct}

	cases := []struct {
		name          string
		claude, codex schema.Tool
		style         Style
		want          string
	}{
		{"long Claude display name", longClaude, codex, plain,
			"claude Opus 5.6 (1M context)       ctx --%\n" +
				"codex  gpt-5                       ctx --%"},
		{"long Codex ID", claude, longCodex, plain,
			"claude opus                       ctx 8%\n" +
				"codex  gpt-5-codex-extended       ctx --%"},
		{"missing Codex", longClaude, schema.Unavailable(schema.ToolCodex), plain,
			"claude Opus 5.6 (1M context)       ctx --%\n" +
				"codex  --                         (not found)"},
		{"long name on error", failed, codex, plain,
			"claude haiku-4-5-20251001      (error: read)\n" +
				"codex  gpt-5                    ctx --%"},
		{"longer name opposite error", failed, longCodex, plain,
			"claude haiku-4-5-20251001        (error: read)\n" +
				"codex  gpt-5-codex-extended       ctx --%"},
		{"14 runes", claude, tool(schema.ToolCodex, "1234567890123é"), plain,
			"claude opus                 ctx 8%\n" +
				"codex  1234567890123é       ctx --%"},
		{"15 runes", claude, tool(schema.ToolCodex, "12345678901234é"), plain,
			"claude opus                  ctx 8%\n" +
				"codex  12345678901234é       ctx --%"},
		{"short names", claude, stale, plain,
			"claude opus                 ctx 8%\n" +
				"codex  gpt-5          ⚠     ctx --%"},
		{"short names with color", claude, stale, Style{Color: true},
			"claude opus                 ctx \x1b[32m8%\x1b[0m\n" +
				"\x1b[2mcodex  gpt-5          ⚠     ctx --%\x1b[0m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := schema.Status{Tools: []schema.Tool{c.claude, c.codex}}
			if got := StatusLines(s, time.Time{}, c.style); got != c.want {
				t.Errorf("StatusLines = %q, want %q", got, c.want)
			}
		})
	}
}

// A window whose reset time has passed reads "--%": its use belongs to an
// ended window (#374). The running weekly window is unaffected.
func TestToolLineResetPassedWindowUnknown(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-13T02:00:00+09:00") // limitsTool()'s 5h reset
	got := ToolLine(limitsTool(), now, plain)
	if !strings.Contains(got, "5h --%") || strings.Contains(got, "76%") || strings.Contains(got, "↻10:00") {
		t.Errorf("ToolLine = %q, want the 5h window as \"5h --%%\"", got)
	}
	if !strings.Contains(got, "wk █████░░░ 59% ↻06/14") {
		t.Errorf("ToolLine = %q, want the running weekly window kept", got)
	}
	if got := ToolLine(limitsTool(), now.Add(-time.Second), plain); !strings.Contains(got, "5h ██████░░ 76% ↻10:00") {
		t.Errorf("ToolLine a second before the reset = %q, want the 5h window shown", got)
	}
}

// A window observed longer ago than the tool's stale threshold is dimmed and
// marked with its age, as in the SwiftBar dropdown, while the line's other
// parts keep their colors; on a stale line the head's mark covers it (#374).
func TestToolLineMarksOldWindow(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	fresh := now.Add(-time.Minute).Format(time.RFC3339)
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	tool := limitsTool()
	tool.Limits[0].ObservedAt = &fresh
	tool.Limits[1].ObservedAt = &old

	got := ToolLine(tool, now, plain)
	if !strings.Contains(got, "wk █████░░░ 59% ↻06/14 ⚠3h") || strings.Count(got, "⚠") != 1 {
		t.Errorf("ToolLine = %q, want only the weekly window marked \"⚠3h\"", got)
	}
	colored := ToolLine(tool, now, Style{Color: true})
	if want := cDim + "wk █████░░░ 59% ↻06/14 ⚠3h" + cReset; !strings.Contains(colored, want) {
		t.Errorf("ToolLine (color) = %q, want the old window dimmed as a whole: %q", colored, want)
	}
	if !strings.Contains(colored, cGreen+"76%"+cReset) {
		t.Errorf("ToolLine (color) = %q, want the fresh 5h window still colored", colored)
	}

	tool.Stale = true
	tool.CollectedAt = &old
	if got := ToolLine(tool, now, plain); strings.Count(got, "⚠") != 1 || !strings.Contains(got, "⚠3h") || strings.Contains(got, "↻06/14 ⚠") {
		t.Errorf("ToolLine (stale) = %q, want the head's mark only", got)
	}
}
