package render

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// DefaultTemplate is the statusline rendering used when the user has no
// statusline.tmpl. Kept to one line and modest width. It shows the windows the
// tools report (limits), so that one a tool doesn't have now leaves no "--"
// and one that comes back shows up again (#587).
const DefaultTemplate = "{claude.model} {claude.effort}{claude.stale}ctx {claude.ctx} · {claude.limits.first.bar.pct.resets:6}{claude.limits.rest} · codex {codex.stale}{codex.limits}"

// Missing is rendered for placeholders whose value is absent.
const Missing = "--"

// maxWidth caps placeholder width modifiers: bars are statusline furniture,
// and a typo like {tool.5h.bar:100000} must not flood the terminal with
// hundreds of kilobytes (#194 L-05).
const maxWidth = 120

// FirstTemplateLine returns the first usable line of a statusline.tmpl file:
// the first line that is non-empty after trimming and does not start with '#'.
// This lets the shipped example file carry several commented presets so users
// pick one by uncommenting it. Returns "" when there's no usable line.
func FirstTemplateLine(s string) string {
	// A byte order mark, as some editors put first, isn't part of the first
	// line: it hid the line's '#' (#605).
	s = strings.TrimPrefix(s, "\ufeff")
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		return t
	}
	return ""
}

var placeholderRe = regexp.MustCompile(`\{([a-z0-9.]+)(?::([0-9]+))?\}`)

// Template expands the simple {tool.field[:width]} placeholder syntax
// (docs in README) against a status document.
//
//	{claude.model} {claude.ctx} {claude.tokens} {claude.cost} {claude.plan}
//	{claude.cwd} {claude.stale} {claude.5h.pct} {claude.5h.bar:8}
//	{claude.5h.resets} {claude.wk...} — same fields under codex.*
//	{claude.limits} {claude.limits.bar.pct.resets:6}
//	{claude.limits.first...} {claude.limits.rest...}
//
// 5h and wk are one window each, absent or not; limits is the windows the
// tool reports, whatever they are, each under its name (see limitPath).
//
// tokens/cost take an optional scope: bare or .session = current session,
// .session.today = current session's today-only portion (Claude only),
// .all = today's all-session total (rendered with a /d marker).
func Template(tmpl string, s schema.Status, now time.Time, st Style) string {
	text, _ := expand(tmpl, s, now, st)
	return text
}

// UnknownPlaceholders lists the placeholders of tmpl that no value of a status
// would fill, as they are written and each once: they read "--" for good, as one
// without a value does for now (#605). What doesn't have a placeholder's form
// ({Claude.model}) isn't one, and stays in the line as it is.
func UnknownPlaceholders(tmpl string) []string {
	_, unknown := expand(tmpl, schema.Status{Tools: []schema.Tool{
		{Tool: schema.ToolClaudeCode}, {Tool: schema.ToolCodex},
	}}, time.Time{}, Style{})
	return unknown
}

// expand is Template, and the placeholders it doesn't know in s's tools.
func expand(tmpl string, s schema.Status, now time.Time, st Style) (text string, unknown []string) {
	tools := map[string]*schema.Tool{}
	for i := range s.Tools {
		switch s.Tools[i].Tool {
		case schema.ToolClaudeCode:
			tools["claude"] = &s.Tools[i]
		case schema.ToolCodex:
			tools["codex"] = &s.Tools[i]
		}
	}
	marks := shownMarksOf(tmpl, tools)
	index := -1 // of the placeholder being expanded, in shownMarksOf's order
	text = placeholderRe.ReplaceAllStringFunc(tmpl, func(m string) string {
		index++
		sub := placeholderRe.FindStringSubmatch(m)
		key, widthStr := sub[1], sub[2]
		width := 0
		if widthStr != "" {
			width, _ = strconv.Atoi(widthStr)
			if width > maxWidth {
				width = maxWidth
			}
		}
		parts := strings.Split(key, ".")
		value, known := Missing, false
		if tool, ok := tools[parts[0]]; ok && len(parts) > 1 {
			value, known = resolve(tool, parts[1:], width, now, st, marks[parts[0]], index)
		}
		if !known && !slices.Contains(unknown, m) {
			unknown = append(unknown, m)
		}
		return value
	})
	return text, unknown
}

// shownMarks is what a template shows for one tool that decides where an old
// window's ⚠ goes (see limitValue): whether it shows the row's own stale mark
// ({tool.stale}), and per window (its index in the tool's Limits: two can have
// the same length, and so the same name) the value that carries the window's
// one ⚠.
type shownMarks struct {
	row     bool
	carrier map[int]carrier
}

// carrier is the value that carries a window's ⚠: the window's first
// percentage in the template, else its first gauge (bar, dial, moon).
type carrier struct {
	at  position
	pct bool
}

// position is where a template shows a value of a window: the placeholder, by
// its index among the template's, and the field, by its index among the ones
// the placeholder shows of each window.
type position struct{ placeholder, field int }

// shownMarksOf reads tmpl's placeholders into shownMarks per tool name,
// resolving each path as resolve does.
func shownMarksOf(tmpl string, tools map[string]*schema.Tool) map[string]shownMarks {
	marks := map[string]shownMarks{}
	for i, sub := range placeholderRe.FindAllStringSubmatch(tmpl, -1) {
		parts := strings.Split(sub[1], ".")
		tool, ok := tools[parts[0]]
		if !ok || len(parts) < 2 {
			continue
		}
		m := marks[parts[0]]
		if parts[1] == "stale" {
			m.row = true
		}
		windows, fields, _ := limitPath(tool, parts[1:])
		for _, w := range windows {
			for j, field := range fields {
				m.add(w, field, position{placeholder: i, field: j})
			}
		}
		marks[parts[0]] = m
	}
	return marks
}

// add notes that the template shows field of window at a position after the
// ones added before.
func (m *shownMarks) add(window int, field string, at position) {
	pct := field == "pct"
	if !pct && field != "bar" && field != "dial" && field != "moon" {
		return
	}
	if c, ok := m.carrier[window]; ok && (c.pct || !pct) {
		return
	}
	if m.carrier == nil {
		m.carrier = map[int]carrier{}
	}
	m.carrier[window] = carrier{at: at, pct: pct}
}

// resolve renders the value path names. known is false for a path that names
// none, which is for path alone to say: a value t doesn't have is known.
func resolve(t *schema.Tool, path []string, width int, now time.Time, st Style, marks shownMarks, index int) (value string, known bool) {
	switch path[0] {
	case "stale":
		if m := staleMark(*t, now); m != "" {
			return m + " ", true
		}
		return "", true
	case "age":
		if t.CollectedAt == nil {
			return Missing, true
		}
		return Age(*t.CollectedAt, now), true
	case "model":
		if !t.Available || t.Model == nil {
			return Missing, true
		}
		return ModelShort(t.Model), true
	case "effort":
		// An optional model attribute: render "⚡<short> " (trailing space,
		// like {stale}) when present, empty otherwise — so it slots in front of
		// the next token without leaving a gap when the model has no effort.
		if !t.Available || t.Model == nil || t.Model.Effort == nil || *t.Model.Effort == "" {
			return "", true
		}
		return "⚡" + DisplayText(effortShort(*t.Model.Effort)) + " ", true
	case "ctx":
		if t.Session == nil || t.Session.ContextUsedPct == nil {
			return Missing, true
		}
		return st.paintPct(*t.Session.ContextUsedPct, fmt.Sprintf("%.0f%%", *t.Session.ContextUsedPct)), true
	case "tokens":
		return resolveTokens(t, path[1:])
	case "cost":
		return resolveCost(t, path[1:])
	case "plan":
		if t.Plan == nil {
			return Missing, true
		}
		return DisplayText(*t.Plan), true
	case "credits":
		if t.Credits == nil {
			return Missing, true
		}
		return formatCredits(*t.Credits), true
	case "cwd":
		if t.Session == nil || t.Session.CWD == nil {
			return Missing, true
		}
		// The statusline goes straight to a terminal: strip control
		// characters from log-sourced text (#194 L-05).
		return DisplayText(filepath.Base(*t.Session.CWD)), true
	case "5h", "wk":
		return resolveLimit(t, path, width, now, st, marks, index)
	case "limits":
		return resolveLimits(t, path, width, now, st, marks, index)
	}
	return Missing, false
}

// scopeName names the scope resolveTokens / resolveCost read: the current
// session or today's all-session total. The bare {tool.tokens} /
// {tool.cost} and the explicit .session form both mean the current session
// (back-compat); .all means today's total across every session, rendered
// with a "/d" marker so it reads as a daily figure. .session.today means the
// current session's today-only portion when the collector can derive it.
func scopeName(scope []string) string {
	switch {
	case len(scope) == 0, len(scope) == 1 && scope[0] == "session":
		return "session"
	case len(scope) == 1 && scope[0] == "all":
		return "all"
	case len(scope) == 2 && scope[0] == "session" && scope[1] == "today":
		return "session.today"
	}
	return ""
}

func resolveTokens(t *schema.Tool, scope []string) (value string, known bool) {
	switch scopeName(scope) {
	case "session":
		if t.Session == nil || t.Session.Tokens == nil {
			return Missing, true
		}
		return FormatTokens(t.Session.Tokens.Total), true
	case "session.today":
		if t.SessionToday == nil {
			return Missing, true
		}
		return FormatTokens(t.SessionToday.Tokens), true
	case "all":
		if t.Daily == nil {
			return Missing, true
		}
		return FormatTokens(t.Daily.Tokens) + "/d", true
	}
	return Missing, false
}

func resolveCost(t *schema.Tool, scope []string) (value string, known bool) {
	switch scopeName(scope) {
	case "session":
		if t.Fallback == nil || t.Fallback.EstimatedCostUSD == nil {
			return Missing, true
		}
		return fmt.Sprintf("$%.2f", *t.Fallback.EstimatedCostUSD), true
	case "session.today":
		if t.SessionToday == nil || t.SessionToday.CostUSD == nil {
			return Missing, true
		}
		return fmt.Sprintf("$%.2f", *t.SessionToday.CostUSD), true
	case "all":
		// Same reading as the daily table: a day with no usage yet is an
		// exact $0.00/d (matching {tool.tokens.all}'s 0/d), unknown stays --.
		if d := t.Daily; d != nil && (d.CostUSD != nil || d.Tokens == 0) {
			return DailyCost(d) + "/d", true
		}
		return Missing, true
	}
	return Missing, false
}

// ShowsSessionTree reports whether tmpl shows a value counted from the Claude
// session's transcripts: {claude.tokens}, {claude.tokens.session.today} or
// {claude.cost.session.today}. {claude.cost} is Claude Code's own figure, and
// Codex's session values come with its row.
func ShowsSessionTree(tmpl string) bool {
	return showsUsage(tmpl, func(tool, field, scope string) bool {
		return tool == "claude" && (scope == "session.today" || scope == "session" && field == "tokens")
	})
}

// ShowsDailyTotals reports whether tmpl shows either tool's total over today's
// sessions: {tool.tokens.all} or {tool.cost.all}.
func ShowsDailyTotals(tmpl string) bool {
	return showsUsage(tmpl, func(tool, _, scope string) bool {
		return (tool == "claude" || tool == "codex") && scope == "all"
	})
}

// showsUsage reports whether match holds for one of tmpl's tokens / cost
// placeholders, given its tool name, its field, and its scope as resolveTokens
// and resolveCost read it ("" when they don't know it).
func showsUsage(tmpl string, match func(tool, field, scope string) bool) bool {
	for _, sub := range placeholderRe.FindAllStringSubmatch(tmpl, -1) {
		parts := strings.Split(sub[1], ".")
		if len(parts) < 2 || parts[1] != "tokens" && parts[1] != "cost" {
			continue
		}
		if match(parts[0], parts[1], scopeName(parts[2:])) {
			return true
		}
	}
	return false
}

// formatCredits renders a credit balance compactly, trimming trailing
// zeros: 23.50 → "23.5", 1234.00 → "1234".
func formatCredits(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

// effortShort compacts a reasoning-effort level for the status line. Unknown
// (future) levels are passed through verbatim rather than dropped.
func effortShort(level string) string {
	switch level {
	case "medium":
		return "med"
	case "xhigh":
		return "xhi"
	default: // low, high, max already short
		return level
	}
}

// limitPath reads the path of a placeholder that shows limits: the windows it
// is about, as indexes into t.Limits (shortest first, as t lists them), and
// the fields it shows of each. ok is false for any other path.
//
//	5h, wk            the first window of that name, or none when t doesn't
//	                  report one; one field
//	limits            every window t reports
//	limits.first      only the shortest of them
//	limits.rest       the others
//
// The fields follow (pct bar dial moon resets), and pct is the one shown when
// there are none.
func limitPath(t *schema.Tool, path []string) (windows []int, fields []string, ok bool) {
	fields = path[1:]
	switch path[0] {
	case "5h", "wk":
		name := schema.WindowFiveHour
		if path[0] == "wk" {
			name = schema.WindowWeekly
		}
		if i := slices.IndexFunc(t.Limits, func(l schema.Limit) bool { return l.Window == name }); i >= 0 {
			windows = []int{i}
		}
		fields = fields[:min(len(fields), 1)]
	case "limits":
		for i := range t.Limits {
			windows = append(windows, i)
		}
		if len(fields) > 0 && (fields[0] == "first" || fields[0] == "rest") {
			n := min(len(windows), 1)
			if fields[0] == "first" {
				windows = windows[:n]
			} else {
				windows = windows[n:]
			}
			fields = fields[1:]
		}
	default:
		return nil, nil, false
	}
	for _, f := range fields {
		if !slices.Contains([]string{"pct", "bar", "dial", "moon", "resets"}, f) {
			return nil, nil, false
		}
	}
	if len(fields) == 0 {
		fields = []string{"pct"}
	}
	return windows, fields, true
}

// hasCurrentUse reports whether l says how much of the running window is
// used. A window whose reset time has passed by now doesn't: its use belongs
// to an ended window and says nothing about the current one (#374).
func hasCurrentUse(l schema.Limit, now time.Time) bool {
	return l.UsedPct != nil && !schema.ResetPassed(l, now)
}

// resolveLimit renders a field of t's 5h or weekly window, absent when t
// doesn't report the window or it has no current use.
func resolveLimit(t *schema.Tool, path []string, width int, now time.Time, st Style, marks shownMarks, index int) (value string, known bool) {
	windows, fields, ok := limitPath(t, path)
	if !ok {
		return Missing, false
	}
	if len(windows) == 0 || !hasCurrentUse(t.Limits[windows[0]], now) {
		switch fields[0] {
		case "bar":
			return BarMissing(width), true // keep alignment even when absent
		case "dial", "moon":
			return DialMissing, true
		}
		return Missing, true
	}
	return limitValue(t, windows[0], fields[0], width, now, st, marks, position{placeholder: index}), true
}

// resolveLimits renders the windows t reports, each as its name and the fields
// asked for ("5h ████░░ 62% ↻14:30"), so that a window the tool doesn't have
// now takes no room and one it gets back shows up by itself (#587). A window
// without current use keeps its name and reads "5h --". The windows are
// joined by a space. The ones of limits.rest are instead each preceded by
// " · ", what sets a template's parts apart, so that they follow whatever is
// before them, and nothing is left behind when there are none; the other
// forms then read "--".
func resolveLimits(t *schema.Tool, path []string, width int, now time.Time, st Style, marks shownMarks, index int) (value string, known bool) {
	windows, fields, ok := limitPath(t, path)
	if !ok {
		return Missing, false
	}
	rest := len(path) > 1 && path[1] == "rest"
	if len(windows) == 0 && !rest {
		return Missing, true
	}
	var b strings.Builder
	for i, w := range windows {
		if rest {
			b.WriteString(" · ")
		} else if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(windowShort(t.Limits[w].Window))
		if !hasCurrentUse(t.Limits[w], now) {
			b.WriteString(" " + Missing)
			continue
		}
		for j, field := range fields {
			b.WriteString(" " + limitValue(t, w, field, width, now, st, marks, position{placeholder: index, field: j}))
		}
	}
	return b.String(), true
}

// limitValue renders a field of t.Limits[window], which has current use, at a
// position in the template. An old reading — the window was observed longer
// ago than t's stale threshold, or t's row is stale — is dimmed instead of
// colored by pressure, and the window carries one ⚠: after its first
// percentage in the template, or after its first gauge when the template shows
// no percentage for it (see shownMarks). A stale row whose template shows
// {tool.stale} is left to that mark: its values keep their pressure colors
// and get no ⚠, as before, so the two don't repeat each other (#374).
func limitValue(t *schema.Tool, window int, field string, width int, now time.Time, st Style, marks shownMarks, at position) string {
	// Limits display headroom or use per st.Limits; colors always follow
	// used pressure.
	l := t.Limits[window]
	used := *l.UsedPct
	shown := LimitPct(used, st.Limits)
	paint := func(s string) string { return st.paintPct(used, s) }
	old := schema.ObservedStale(t.Tool, l, now)
	if t.Stale {
		old = !marks.row
	}
	mark := ""
	if old {
		paint = st.dim
		if c, ok := marks.carrier[window]; ok && c.at == at {
			mark = staleSymbol
		}
	}
	switch field {
	case "pct":
		return paint(fmt.Sprintf("%.0f%%", shown) + mark)
	case "bar":
		return paint(Bar(shown, width) + mark)
	case "dial":
		return paint(Dial(shown) + mark)
	case "moon":
		return Moon(shown) + mark // emoji ignore ANSI colors; no paint
	case "resets":
		if l.ResetsAt == nil {
			return Missing
		}
		return st.dim(ResetShort(*l.ResetsAt, now))
	}
	return Missing
}
