// Package core assembles collector output into the unified status document.
package core

import (
	"maps"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/kosako/tachograph/internal/agentpath"
	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/collector/claude"
	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/daily"
	"github.com/kosako/tachograph/internal/pricing"
	"github.com/kosako/tachograph/internal/schema"
)

type Options struct {
	ClaudeRoot string // for tests; default ~/.claude
	CodexRoot  string // for tests; default ~/.codex
	Now        time.Time
	// Clock tells the time as the run goes on. What is after Now may still be
	// before it: written by another run while this one was at work, not under a
	// clock since set back (#595). A command passes the one
	// it took Now from; without one the time stands at Now.
	Clock   func() time.Time
	NoCache bool
	// SkipDailyTotals lets Status skip reading every log written today
	// for a view that doesn't show daily totals (#603). A fresh cache hit
	// still includes them unless NoCache bypasses it.
	SkipDailyTotals bool
}

// Status returns the unified document, served from the TTL cache when fresh
// and assembled from the same config roots (#321).
func Status(opts Options) schema.Status {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if s, ok := cachedStatus(opts); ok {
		return s
	}
	s, _ := assemble(opts, false)
	if !opts.NoCache && !opts.SkipDailyTotals { // other readers need a complete document
		_ = cache.WriteStatus(&s, Roots(opts)) // serving the live result matters more than caching it
	}
	return s
}

// ModelRow is a model used today and the row of the price table its use is
// priced by, by its key; "" when none matches the model, whose use is then in
// the day's tokens but not in its cost.
type ModelRow struct{ Model, Row string }

// StatusWithModels is a Status assembled from the logs, whatever the cache
// holds, with the models each tool's logs tell of use of today, sorted by id: also
// of one whose daily isn't in the document, for want of a session to go with it.
// A tool whose logs can't be totalled has no entry (#585).
func StatusWithModels(opts Options) (schema.Status, map[string][]ModelRow) {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	return assemble(opts, true)
}

// cachedStatus is the TTL cache's document, when opts lets it be read and it
// may be served at opts.Now for opts' config roots.
func cachedStatus(opts Options) (schema.Status, bool) {
	if opts.NoCache {
		return schema.Status{}, false
	}
	s, ok := cache.ReadStatus(cache.StatusTTL, opts.Now, opts.Clock, Roots(opts))
	if !ok {
		return schema.Status{}, false
	}
	return *s, true
}

// Roots are the config roots a Status for opts reads, by tool — the same
// resolution the collectors use (CLAUDE_CONFIG_DIR / CODEX_HOME, else the
// defaults under the home directory). The TTL cache, the Claude snapshot,
// and the daily history are keyed by them, so another profile's data is
// never served as this one's (#321, #337). A root that can't be resolved is
// left out.
func Roots(opts Options) map[string]string {
	roots := map[string]string{}
	if r, ok := agentpath.ClaudeRoot(opts.ClaudeRoot); ok {
		roots[schema.ToolClaudeCode] = r
	}
	if r, ok := agentpath.CodexRoot(opts.CodexRoot); ok {
		roots[schema.ToolCodex] = r
	}
	return roots
}

// assemble reads the logs. Today's total of a tool that has no row to put it in
// (addDaily) is left out unless models asks for its models all the same: with
// only subagent transcripts left, say, it would read every one of today's for
// nothing.
func assemble(opts Options, models bool) (schema.Status, map[string][]ModelRow) {
	prices := pricing.Load()
	claudeT := claudeTool(opts)
	codexT := codexTool(opts, prices)
	// The session's portion of today is counted before the day's total: a line
	// written between the two passes is then missing from the part, not from
	// the whole, so session_today doesn't come out above daily (#602).
	AddSessionTree(&claudeT, opts.Now, prices)
	rows := map[string][]ModelRow{}
	for _, d := range []struct {
		t     *schema.Tool
		root  string
		today func(string, time.Time, pricing.Table) (daily.Totals, daily.Models, error)
	}{
		{&claudeT, opts.ClaudeRoot, daily.ClaudeTotals},
		{&codexT, opts.CodexRoot, daily.CodexTotals},
	} {
		if !models && (opts.SkipDailyTotals || !d.t.Available || d.t.Error != nil) {
			continue // no daily requested or no row to attach it to (addDaily)
		}
		tot, used, err := d.today(d.root, opts.Now, prices)
		if err != nil {
			continue // unknown: daily stays null instead of reading as zero usage
		}
		addDaily(d.t, tot)
		rows[d.t.Tool] = modelRows(used, prices)
	}
	AddProjections(&claudeT, opts.Now)
	return newStatus(opts, claudeT, codexT), rows
}

func modelRows(models daily.Models, prices pricing.Table) []ModelRow {
	rows := []ModelRow{}
	for _, model := range slices.Sorted(maps.Keys(models)) {
		key, _ := prices.Key(model)
		rows = append(rows, ModelRow{Model: model, Row: key})
	}
	return rows
}

// newStatus is the document of the two tools' rows, generated at opts.Now.
func newStatus(opts Options, claudeT, codexT schema.Tool) schema.Status {
	return schema.Status{
		SchemaVersion: schema.Version,
		GeneratedAt:   opts.Now.Local().Format(time.RFC3339),
		Tools:         []schema.Tool{claudeT, codexT},
	}
}

// codexTool is the Codex row, complete but for today's totals (Daily), which
// take reading every log of the day.
func codexTool(opts Options, prices pricing.Table) schema.Tool {
	t := codex.Collect(codex.Options{Root: opts.CodexRoot, Now: opts.Now, Clock: opts.Clock})
	addCodexSessionCost(&t, prices)
	AddProjections(&t, opts.Now)
	return t
}

// addDaily attaches today's aggregate to an available tool. Cost is set only
// when non-zero (a priced model was seen).
func addDaily(t *schema.Tool, tot daily.Totals) {
	if !t.Available || t.Error != nil {
		return
	}
	t.Daily = tot.Schema()
}

// addCodexSessionCost estimates the session cost as current model x whole
// cumulative usage. token_count only carries cumulative totals, so a
// mid-session model switch is approximated at the current model's rate —
// daily.cost_usd is the per-event precise figure (#191).
func addCodexSessionCost(t *schema.Tool, prices pricing.Table) {
	if t.Tool != schema.ToolCodex || !t.Available || t.Error != nil ||
		t.Model == nil || t.Session == nil || t.Session.Tokens == nil {
		return
	}
	if t.Fallback != nil && t.Fallback.EstimatedCostUSD != nil {
		return
	}
	r, ok := prices.For(t.Model.ID)
	if !ok {
		return
	}
	u := t.Session.Tokens
	cost := r.CodexCost(u.Input, u.CachedInput, u.Output)
	if t.Fallback == nil {
		t.Fallback = &schema.Fallback{}
	}
	t.Fallback.EstimatedCostUSD = &cost
}

// AddSessionTree counts the current Claude session's tokens over its whole
// transcript tree — the main transcript plus the subagent / workflow
// transcripts nested under it — and attaches today's portion. session.tokens
// and fallback.session_tokens then share the scope of session_today, daily,
// and the cost Claude Code reports (#262); one pass over the tree serves
// both. It is the only place they are counted: the collector leaves them null
// (#375). Claude only — Codex's cumulative token_count can't be sliced to a
// single day. No-op when there's no transcript path. When the tree total is
// unknown (the main transcript or a nested one can't be read, or the main one
// has no usage yet) session.tokens and fallback.session_tokens become null,
// not a figure an earlier count left (a snapshot's): unknown is never served
// as a stale or wrong-semantics value (#185).
func AddSessionTree(t *schema.Tool, now time.Time, prices pricing.Table) {
	if !t.Available || t.Error != nil || t.Session == nil || t.Session.TranscriptPath == nil {
		return
	}
	path := *t.Session.TranscriptPath
	fc := cache.OpenSessionTree(claude.SessionDir(path))
	cum, today, ok := daily.ClaudeSessionTree(path, now, prices, fc)
	_ = fc.Save(now)
	if ok {
		t.Session.Tokens = &cum
		if t.Fallback == nil {
			t.Fallback = &schema.Fallback{}
		}
		total := cum.Total
		t.Fallback.SessionTokens = &total
	} else {
		t.Session.Tokens = nil
		if t.Fallback != nil {
			t.Fallback.SessionTokens = nil
		}
	}
	t.SessionToday = today.Schema()
}

// claudeTool prefers a fresh statusline snapshot (which carries rate limits)
// over the transcript route (which cannot see them). Once the snapshot is
// stale, the transcript route is asked too: Claude used outside the
// statusline (IDE, desktop, `claude -p`) keeps writing transcripts, so when a
// transcript is fresher its session, model, and collected_at win, and the
// snapshot's still-running rate-limit windows are carried over (#263).
//
// Outside the statusline "session" can only mean the most recently observed
// session, and that reading holds only while it is fresh. Whichever route
// serves a stale row, its session-scoped values (session, fallback,
// session_today) are dropped as unknown instead of being served next to a
// daily total that is recomputed on every call (#235). The account-level rate
// limits and model keep the snapshot's 30-day retention.
//
// The snapshot counts only when it was observed from this run's config root:
// another root is another profile, whose session and limits are not this
// one's (#321).
func claudeTool(opts Options) schema.Tool {
	root := Roots(opts)[schema.ToolClaudeCode]
	snap, ok := cache.ReadSnapshot(schema.ToolClaudeCode, cache.SnapshotMaxAge, opts.Now, opts.Clock, root)
	if ok && !snap.Stale {
		return *snap
	}
	tr := claude.Collect(claude.Options{Root: opts.ClaudeRoot, Now: opts.Now, Clock: opts.Clock})
	if ok && !fresher(tr, *snap) {
		dropSessionScope(snap)
		return *snap
	}
	if ok {
		carryLimits(&tr, *snap, opts.Now)
	}
	if tr.Stale {
		dropSessionScope(&tr)
	}
	return tr
}

// fresher reports whether the transcript route observed Claude more recently
// than the snapshot did. collected_at keeps whole seconds, so a transcript
// response a fraction of a second after the snapshot reads as the same
// second; a fresh transcript then wins the tie, since it is fresh where the
// stale snapshot is not and so was observed after it (#437). A transcript whose
// responses are all from the future is not: it was observed nobody knows when (#601).
func fresher(tr, snap schema.Tool) bool {
	if !tr.Available || tr.Error != nil || tr.CollectedAt == nil || snap.CollectedAt == nil {
		return false
	}
	a, errA := time.Parse(time.RFC3339, *tr.CollectedAt)
	b, errB := time.Parse(time.RFC3339, *snap.CollectedAt)
	if errA != nil || errB != nil || tr.FromFuture {
		return false
	}
	return a.After(b) || (a.Equal(b) && !tr.Stale)
}

// carryLimits moves the snapshot's rate limits onto the transcript route's
// tool, which cannot see them. Only between subscription sources (like the
// statusline's mergeSnapshotLimits), and only the windows RunningLimits
// keeps.
func carryLimits(tr *schema.Tool, snap schema.Tool, now time.Time) {
	if tr.Backend != schema.BackendSubscription || snap.Backend != schema.BackendSubscription {
		return
	}
	tr.Limits = RunningLimits(snap.Limits, now)
}

// RunningLimits is the subset of limits known to still be running at now:
// the windows whose reset time lies ahead. A window past its reset says
// nothing about the current one, and one without a reset time can't be shown
// to be current, so neither is carried into a fresh row — by the transcript
// route (#263) or by a statusline payload that arrived without rate limits
// (#318).
func RunningLimits(limits []schema.Limit, now time.Time) []schema.Limit {
	var kept []schema.Limit
	for _, l := range limits {
		if l.ResetsAt == nil {
			continue
		}
		if r, err := time.Parse(time.RFC3339, *l.ResetsAt); err != nil || !r.After(now) {
			continue
		}
		kept = append(kept, l)
	}
	return kept
}

// MergeLimits combines a statusline payload's windows with the ones carried
// from the snapshot (already cut to RunningLimits), one window at a time. A
// window only carried is kept, and one both have is taken from whichever was
// observed later: an idle session redrawing its statusline pushes a reading
// as old as its last API response, which must not roll back a newer one
// another session saved (#330). The payload's reading wins a tie, and
// whenever either observation time can't be read. The result keeps the
// schema's ascending window_minutes order whatever side each window came from.
func MergeLimits(live, carried []schema.Limit) []schema.Limit {
	var merged []schema.Limit
	inLive := map[string]bool{}
	for _, l := range live {
		inLive[l.Window] = true
		for _, c := range carried {
			if c.Window == l.Window && observedAfter(c, l) {
				l = c
				break
			}
		}
		merged = append(merged, l)
	}
	for _, c := range carried {
		if !inLive[c.Window] {
			merged = append(merged, c)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return windowLength(merged[i]) < windowLength(merged[j])
	})
	return merged
}

// windowLength is a limit's window_minutes for ordering; a window of unknown
// length sorts last.
func windowLength(l schema.Limit) int {
	if l.WindowMinutes == nil {
		return math.MaxInt
	}
	return *l.WindowMinutes
}

// ObservationTime is when l was observed; ok is false when its observed_at is
// missing or unreadable.
func ObservationTime(l schema.Limit) (time.Time, bool) {
	if l.ObservedAt == nil {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339, *l.ObservedAt)
	return ts, err == nil
}

// observedAfter reports whether a was observed strictly later than b.
func observedAfter(a, b schema.Limit) bool {
	ta, okA := ObservationTime(a)
	tb, okB := ObservationTime(b)
	return okA && okB && ta.After(tb)
}

// dropSessionScope clears the values that describe "the current session",
// which a stale row can no longer vouch for (#235).
func dropSessionScope(t *schema.Tool) {
	t.Session = nil
	t.Fallback = nil
	t.SessionToday = nil
}

// DailyHistory is each tool's usage per local calendar day over a window,
// oldest day first. Tools maps a tool name to one entry per day, aligned
// with Days: a day without usage is a zero Daily, and a nil entry means the
// tool's logs could not be read (unknown, not zero — the same contract as
// Status's daily, #187).
type DailyHistory struct {
	Days  []string // "2006-01-02", oldest first
	Tools map[string][]*schema.Daily
}

// History aggregates the days in [from, to) (local midnights, see
// daily.DayStart) for both tools with the same accounting as Status's daily,
// so today's row equals `tacho status` and yesterday's row is what today's
// was. The exception is a tool Status leaves Daily null for (not available,
// or collected with an error): its rows still come from the logs, and are
// unknown only when the logs can't be read.
// Nothing is cached: every call re-reads the logs (#242).
func History(opts Options, from, to time.Time) DailyHistory {
	prices := pricing.Load()
	h := DailyHistory{Tools: map[string][]*schema.Daily{}}
	for d := from; d.Before(to); d = daily.DayStartFrom(d, 1) {
		h.Days = append(h.Days, daily.DayKey(d))
	}
	for _, tool := range historyTools {
		totals, err := toolDays(tool, opts, from, to, prices)
		h.Tools[tool] = historyColumn(h.Days, totals, err)
	}
	return h
}

// historyTools are the tools History and RecentHistory aggregate, in the
// order Status lists them.
var historyTools = []string{schema.ToolClaudeCode, schema.ToolCodex}

// toolDays runs one tool's per-day aggregation over [from, to).
func toolDays(tool string, opts Options, from, to time.Time, prices pricing.Table) (map[string]daily.Totals, error) {
	if tool == schema.ToolCodex {
		return daily.CodexDays(opts.CodexRoot, from, to, prices)
	}
	return daily.ClaudeDays(opts.ClaudeRoot, from, to, prices)
}

// historyColumn lays one tool's per-day totals out along days. A scan error
// leaves every entry nil: the whole column is unknown, since a single
// unreadable file can hold any of the days.
func historyColumn(days []string, totals map[string]daily.Totals, err error) []*schema.Daily {
	col := make([]*schema.Daily, len(days))
	if err != nil {
		return col
	}
	for i, d := range days {
		col[i] = totals[d].Schema()
	}
	return col
}

// closedDayGrace is how long after local midnight a day is still treated as
// open: a line stamped just before midnight can be flushed a moment after
// it, and a day is only cached once it can no longer change.
const closedDayGrace = 10 * time.Minute

// unknownRetry is how long a closed day whose logs could not be read stays
// cached as unknown before it is recomputed, so a broken log directory costs
// one scan per hour rather than one per tick, while a transient failure
// (a transcript deleted between listing and reading) still heals.
const unknownRetry = time.Hour

// RecentHistory returns the last n local days ending today, for the SwiftBar
// dropdown (#243). Today's entries come from s (the live status) so the row
// matches the rest of the dropdown (see todayDaily); closed days come from a
// rolling cache in the cache dir that is filled, per tool, with the days it
// lacks — normally just yesterday, once a day — and pruned to the window, so
// tacho never holds more than n-1 days of history. build identifies the binary
// and keys the cache together with the schema version and the pricing override,
// so a new build or a price change recomputes instead of serving figures
// `tacho daily` would no longer produce. Likewise the cache is tied to the
// config roots the days were read from (Roots), and each day is cached under
// the instants it spans (daySpan): after switching profiles or timezones the
// closed days are recomputed, not served from another profile or another
// timezone's midnights (#337).
func RecentHistory(opts Options, s schema.Status, n int, build string) DailyHistory {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	today := daily.DayStart(opts.Now)
	start := daily.DayStartFrom(today, -(n - 1))
	yesterday := daily.DayKey(daily.DayStartFrom(today, -1))
	inGrace := opts.Now.Sub(today) < closedDayGrace // yesterday may still get late lines
	key := build + "|" + pricing.OverrideStamp()
	roots := Roots(opts)

	// Cached closed days inside the window; older entries fall off here.
	cached, _ := cache.ReadDailyHistory(key, roots)
	closed := map[string]map[string]cache.DailyHistoryEntry{}
	for d := start; d.Before(today); d = daily.DayStartFrom(d, 1) {
		if c := cached[daySpan(d)]; c != nil {
			closed[daily.DayKey(d)] = c
		}
	}

	// Per tool, recompute from the oldest closed day it lacks — or was last
	// found unknown for long enough ago — up to today, in one pass. A day
	// still inside the grace window is computed but not stored.
	var prices pricing.Table
	store := false
	for _, tool := range historyTools {
		var missing time.Time
		for d := start; d.Before(today); d = daily.DayStartFrom(d, 1) {
			e, ok := closed[daily.DayKey(d)][tool]
			if !ok || (e.Daily == nil && retryDue(e.CheckedAt, opts.Now)) {
				missing = d
				break
			}
		}
		if missing.IsZero() {
			continue
		}
		if prices == nil {
			prices = pricing.Load()
		}
		totals, err := toolDays(tool, opts, missing, today, prices)
		for d := missing; d.Before(today); d = daily.DayStartFrom(d, 1) {
			day := daily.DayKey(d)
			e := cache.DailyHistoryEntry{CheckedAt: opts.Now.Format(time.RFC3339)}
			if err == nil {
				e.Daily = totals[day].Schema()
			}
			if closed[day] == nil {
				closed[day] = map[string]cache.DailyHistoryEntry{}
			}
			closed[day][tool] = e
			store = store || !(inGrace && day == yesterday)
		}
	}
	if store {
		keep := map[string]map[string]cache.DailyHistoryEntry{}
		for d := start; d.Before(today); d = daily.DayStartFrom(d, 1) {
			day := daily.DayKey(d)
			if c := closed[day]; c != nil && !(inGrace && day == yesterday) {
				keep[daySpan(d)] = c
			}
		}
		_ = cache.WriteDailyHistory(key, roots, keep) // serving the live result matters more than caching it
	}

	out := DailyHistory{Tools: map[string][]*schema.Daily{}}
	for d := start; !d.After(today); d = daily.DayStartFrom(d, 1) {
		out.Days = append(out.Days, daily.DayKey(d))
	}
	for _, tool := range historyTools {
		col := make([]*schema.Daily, len(out.Days))
		for i, day := range out.Days[:len(out.Days)-1] {
			col[i] = closed[day][tool].Daily
		}
		col[len(col)-1] = todayDaily(opts, s, tool, today)
		out.Tools[tool] = col
	}
	return out
}

// daySpan is the history cache's key for the local day d falls on: the
// instants the day starts and ends, offsets included. The days are cut at
// local midnights (daily.DayKey), so a day cached under another timezone
// covers other instants and is recomputed rather than served under the same
// date (#337).
func daySpan(d time.Time) string {
	start := daily.DayStart(d)
	end := daily.DayStartFrom(start, 1)
	return start.Format(time.RFC3339) + "/" + end.Format(time.RFC3339)
}

// retryDue reports whether an unknown entry checked at checkedAt is old
// enough to recompute; an unparsable time is retried right away.
func retryDue(checkedAt string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, checkedAt)
	return err != nil || now.Sub(t) >= unknownRetry
}

// todayDaily is the tool's daily total for today. It is the status's, and nil
// when that is unknown: the tool couldn't be read, or its logs couldn't be
// totalled. A tool that isn't there (available: false, no error) has no total
// in the status, but it is no unknown either: the logs give its figure as they
// do for the closed days and `tacho daily`, 0 where there are none. Left
// unknown, it would keep the window's total across the tools at "--" for as
// long as only one of them is in use (#609).
func todayDaily(opts Options, s schema.Status, tool string, today time.Time) *schema.Daily {
	for _, t := range s.Tools {
		if t.Tool != tool || t.Error != nil {
			continue
		}
		if t.Available {
			return t.Daily
		}
		totals, err := toolDays(tool, opts, today, daily.DayStartFrom(today, 1), pricing.Load())
		return historyColumn([]string{daily.DayKey(today)}, totals, err)[0]
	}
	return nil
}
