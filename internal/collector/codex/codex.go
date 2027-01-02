// Package codex collects status from Codex CLI session logs
// (~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl), non-invasively.
package codex

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/kosako/tachograph/internal/agentpath"
	"github.com/kosako/tachograph/internal/schema"
)

// tailBytes is how much of the session file is read from the end before
// falling back to a full scan. token_count / turn_context are emitted every
// turn, so the tail almost always contains both.
const tailBytes = 512 * 1024

type Options struct {
	Root string    // Codex home, defaults to CODEX_HOME or ~/.codex
	Now  time.Time // defaults to time.Now()
	// Clock tells the time a log is read at (schema.FromFuture); one standing
	// at Now by default.
	Clock func() time.Time
}

func Collect(opts Options) schema.Tool {
	root, ok := agentpath.CodexRoot(opts.Root)
	if !ok {
		return errTool("home_dir", "cannot locate the home directory")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return now }
	}

	res := pickSession(SessionsDir(root), clock)
	if res.tc == nil && errors.Is(res.readErr, fs.ErrNotExist) {
		// One archived between being listed and read isn't listed any more.
		res = pickSession(SessionsDir(root), clock)
	}
	if res.tc == nil {
		if res.readErr != nil {
			return errTool("read_error", res.readErr.Error())
		}
		if res.sawFile {
			return errTool("no_token_count", "no token_count event in recent Codex sessions")
		}
		if res.listErr != nil && !errors.Is(res.listErr, fs.ErrNotExist) {
			// Nothing listed because the listing failed, not because Codex
			// left no sessions: unknown, not absent (#437). A directory
			// removed while listing is gone, not unreadable.
			return errTool("read_error", res.listErr.Error())
		}
		t := schema.Unavailable(schema.ToolCodex)
		// Every rollout compressed or archived: Codex is here, and today's
		// totals can count one archived today, but there is no session to
		// show nor limits (#583).
		stored, err := ListAllRollouts(root, false)
		t.Available = slices.ContainsFunc(stored, func(f RolloutFile) bool {
			_, err := f.Stat()
			return !errors.Is(err, ErrNoRollout)
		})
		if !t.Available && err != nil && !errors.Is(err, fs.ErrNotExist) {
			return errTool("read_error", err.Error())
		}
		return t
	}
	return build(res.path, res.latest, now)
}

// reading is a token_count and when it was written.
type reading struct {
	*TokenCount
	at time.Time
	// future is set on one from the future (schema.FromFuture). It counts only
	// for want of another: the row is then stale, however recent it looks (#601).
	future bool
}

// current reports whether there is an r and it is not from the future.
func (r *reading) current() bool { return r != nil && !r.future }

// supersedes reports whether r is to be taken in place of cur, a reading from
// another rollout. Either can be nil: not found.
func (r *reading) supersedes(cur *reading) bool {
	switch {
	case r == nil:
		return false
	case cur == nil:
		return true
	case r.future != cur.future:
		return cur.future
	}
	return r.at.After(cur.at)
}

// latest is the most recent of each kind of event the row is built from, in
// one rollout or across them. A nil one wasn't found.
type latest struct {
	tc   *reading // usable: the session's
	turn *TurnContext
	// later is the latest turn when that is from the future and tc, which isn't,
	// was written before it: tc is of an earlier turn, and later stands in only
	// when that one isn't found (#700).
	later *TurnContext
	// account is the account's limits (AccountLimits), whose plan and credits
	// are shown, and windows the account's limits that hold a window. They are
	// one token_count but for the moments when Codex writes one with a plan and
	// no windows, seconds after one with them: its silence about the windows
	// doesn't take back the last reading (#599).
	account, windows *reading
}

// take keeps r as each of the kinds it can be that l has none of yet.
func (l *latest) take(r *reading) {
	if l.tc == nil && r.Usable() {
		l.tc = r
	}
	if l.account == nil && r.AccountLimits() {
		l.account = r
	}
	if l.windows == nil && r.accountWindows() {
		l.windows = r
	}
}

// pick is the freshest usable session found while walking the date tree,
// plus the freshest token_counts carrying the account's rate limits, which
// can sit in an older rollout than the session (#258).
type pick struct {
	latest
	path    string
	sawFile bool  // any .jsonl was seen (to distinguish no_token_count vs unavailable)
	readErr error // last read error, surfaced only when no usable session was found
	listErr error // first listing error, surfaced only when nothing was listed
}

// pickSession returns the rollout with the freshest token_count by event
// timestamp across every day directory. Every Codex surface (interactive
// TUI, codex exec, desktop app, IDE extension) writes a rollout into its
// START-day directory and keeps appending there however long the session
// runs (#133, #188), so recency comes from file mtime, not the directory
// date. Candidates are visited newest-mtime-first; once a token_count is
// found, files whose mtime predates it are skipped without reading —
// appends move mtime forward, so a file's events are never newer than its
// mtime and such a file cannot win. The skip re-stats at decision time
// because these are live sessions: an append landing after enumeration
// moves the file's current mtime past the cutoff and it is read after all.
// The freshest token_count — not the newest file by mtime — is still what
// decides (rate limits are account-global, so any session's latest
// token_count is valid); a rollout without a token_count yet (just-started
// session) is skipped so it can't hide older valid data. The account's rate
// limits are tracked the same way but separately: the freshest session may
// hold only non-account buckets (#258), or the account's without windows
// (#599), so the walk continues until a file can improve neither the session
// nor the windows. Limits are only taken from within Codex's stale threshold
// (schema.StaleAfter) before the session's token_count — older ones would make
// a fresh session render stale — so the walk never looks back past that
// window, and sessions that never carry limits (API-key use), or never
// windows, don't make every rollout get read.
//
// A token_count from the future is taken only for want of another, and until
// there is one no file is skipped: its date says nothing about theirs (#601).
func pickSession(dir string, clock func() time.Time) pick {
	files, listErr := rolloutsByMtime(dir)
	acc := pick{sawFile: len(files) > 0, listErr: listErr}
	for _, f := range files {
		var limCutoff time.Time // windows from before it are of no use
		if acc.tc != nil {
			info, err := os.Stat(f.Path)
			if err != nil {
				acc.readErr = err
				continue
			}
			limCutoff = limitsFloor(acc.tc.at)
			if acc.windows != nil && acc.windows.future == acc.tc.future && acc.windows.at.After(limCutoff) {
				limCutoff = acc.windows.at
			}
			if !acc.tc.future && info.ModTime().Before(acc.tc.at) && info.ModTime().Before(limCutoff) {
				continue
			}
		}
		found, err := sessionEvents(f.Path, clock, acc.tc, limCutoff)
		if err != nil {
			acc.readErr = err
			continue
		}
		if found.tc.supersedes(acc.tc) {
			acc.tc, acc.turn, acc.path = found.tc, found.turn, f.Path
		}
		if found.account.supersedes(acc.account) {
			acc.account = found.account
		}
		if found.windows.supersedes(acc.windows) {
			acc.windows = found.windows
		}
	}
	// Judged against the final session: a fresher session found later in the
	// walk can push earlier-accepted limits out of the window. Limits from the
	// future go only with a session from it, for the same reason: they would
	// make a fresh one render stale.
	unfit := func(limits *reading) bool {
		return limits != nil && (limits.at.Before(limitsFloor(acc.tc.at)) || limits.future && !acc.tc.future)
	}
	if unfit(acc.account) {
		acc.account = nil
	}
	if unfit(acc.windows) {
		acc.windows = nil
	}
	return acc
}

// limitsFloor is the oldest account-limits timestamp still used alongside a
// session whose token_count is at sessionTS.
func limitsFloor(sessionTS time.Time) time.Time {
	return sessionTS.Add(-schema.StaleAfter(schema.ToolCodex))
}

// rolloutsByMtime lists every rollout (ListRollouts), newest mtime first.
// Equal mtimes tie-break by path (descending) so selection is deterministic
// rather than dependent on directory read order. A directory that can't be
// listed is a gap, not a failure: the pick is made from what was listed, and
// the listing's first error is returned only for the caller to report when
// nothing was listed at all (#437). An entry whose stat fails stays listed
// with a zero mtime (sorting last): the mtime only orders the visit, and the
// caller's stat/read surfaces the error so a listed-but-unreadable rollout
// reads as read_error, not as absent.
func rolloutsByMtime(dir string) ([]RolloutFile, error) {
	out, err := ListRollouts(dir) // failures leave gaps; see above
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mod.Equal(out[j].Mod) {
			return out[i].Path > out[j].Path
		}
		return out[i].Mod.After(out[j].Mod)
	})
	return out, err
}

// sessionEvents reads one rollout's latest events, reading the tail first and
// falling back to a full scan when the tail misses the token_count or
// turn_context. turn_context is emitted at turn start and token_count at the
// end, so a single turn longer than the tail can leave turn_context out of
// reach (model/cwd would silently go null) — the full scan recovers it.
//
// Missing windows alone don't trigger the full scan: sessions without limits
// (API-key use) would otherwise be read in full on every call, and
// pickSession looks for limits in other rollouts too. But when the tail holds
// other rate limits (the session writes limits) — another bucket's, or the
// account's without a window (#599) — the account's windows can sit just
// before the tail — the tail may even start inside their line (#437). The tail
// is then widened backwards, doubling, until they are found, the file's start
// is reached, or the tail already reaches back past limitsFloor (older limits
// would be dropped anyway). The widened reads end where the first one did, so
// lines appended meanwhile can't push the token_count already found out of
// them; should a re-read still miss it (the file was replaced), what follows
// decides as above.
//
// session is the token_count the caller has already and this rollout has to
// better, and cutoff the time before which it has no use for limits; nil and
// zero when there is neither. The full scan is for the session on display. A
// rollout that can't better that one is read for its windows alone: what its
// tail misses is looked for by widening too, until the windows are found or the
// reading is back past cutoff (#599).
//
// A rollout whose tail is from the future (lastEvents) is read no further for what
// isn't. That would be from before the clock ran ahead, an older observation, and
// looking for it would read such a rollout whole, on every run, until the clock
// caught up with it. It is read on, by the rules above, only as long as nothing
// but the future has a session to show, and what isn't from it is taken when that
// comes by it. A tail that is not is read on as though neither its readings from
// the future nor such a session were there (#601).
func sessionEvents(path string, clock func() time.Time, session *reading, cutoff time.Time) (latest, error) {
	size := int64(tailBytes)
	lines, whole, end, err := tailLines(path, -1, size)
	if err != nil {
		return latest{}, err
	}
	found, ahead := lastEvents(lines, clock())
	scan := func() bool {
		if found.tc == nil {
			return session == nil || session.future && !ahead
		}
		return found.turn == nil && found.tc.supersedes(session)
	}
	// A tail that misses either event says nothing of the limits before it, even
	// once the event has been found further back. A turn from the future is one
	// all the same here: the tail reaches back past it to the token_count (#700).
	partial := found.tc == nil || found.turn == nil && found.later == nil
	widen := func() bool {
		missing, floor := found.windows == nil, cutoff
		if session.current() || found.tc.current() { // no use for windows from the future
			if ahead {
				return false
			}
			missing = missing || found.windows.future
			if !session.current() {
				floor = time.Time{}
			}
		}
		if found.tc != nil {
			if own := limitsFloor(found.tc.at); own.After(floor) {
				floor = own
			}
		}
		return missing && !reachesBefore(lines, floor) &&
			(partial || found.account != nil || otherBucketLimits(lines))
	}
	for !whole && !scan() && widen() {
		size *= 2
		if rereadHook != nil {
			rereadHook(size)
		}
		if lines, whole, _, err = tailLines(path, end, size); err != nil {
			return latest{}, err
		}
		found, ahead = lastEvents(lines, clock())
	}
	if !whole && scan() {
		if rereadHook != nil {
			rereadHook(-1)
		}
		if lines, err = allLines(path); err != nil {
			return latest{}, err
		}
		found, _ = lastEvents(lines, clock())
	}
	if found.turn == nil {
		found.turn = found.later
	}
	return found, nil
}

// rereadHook, when set by a test, runs before each read of a rollout after its
// tail's: a widened one, of size bytes, or the full scan (-1).
var rereadHook func(size int64)

// otherBucketLimits reports whether lines hold a token_count with rate limits
// that aren't the account's (a premium or per-model bucket, #258): a sign the
// session writes limits, so the account's may be further back.
func otherBucketLimits(lines [][]byte) bool {
	for _, l := range lines {
		if !bytes.Contains(l, []byte(`"limit_id"`)) {
			continue
		}
		if ev, ok := ParseEvent(l); ok {
			if c := ev.TokenCount(); c != nil && c.RateLimits != nil && !c.AccountLimits() {
				return true
			}
		}
	}
	return false
}

// reachesBefore reports whether lines' oldest timestamped event is before t,
// so lastEvents has already looked back past t.
func reachesBefore(lines [][]byte, t time.Time) bool {
	for _, l := range lines {
		if ev, ok := ParseEvent(l); ok {
			if ts, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err == nil {
				return ts.Before(t)
			}
		}
	}
	return false
}

func errTool(code, msg string) schema.Tool {
	t := schema.Unavailable(schema.ToolCodex)
	t.Available = true
	t.Error = &schema.Error{Code: code, Message: msg}
	return t
}

// tailLines reads the size bytes of path that end at end (the file's current
// size when end is negative, which it returns as end) as lines, dropping the
// first (partial) one unless the read reached the file's start, which whole
// reports.
func tailLines(path string, end, size int64) (lines [][]byte, whole bool, readEnd int64, err error) {
	f, err := openAt(path)
	if err != nil {
		return nil, false, 0, err
	}
	defer f.Close()
	if end < 0 {
		st, err := f.Stat()
		if err != nil {
			return nil, false, 0, err
		}
		end = st.Size()
	}
	off := end - size
	if off < 0 {
		off = 0
	}
	buf := make([]byte, end-off)
	if _, err := f.ReadAt(buf, off); err != nil {
		return nil, false, 0, err
	}
	lines = bytes.Split(buf, []byte("\n"))
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // first line is partial
	}
	return lines, off == 0, end, nil
}

func allLines(path string) ([][]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return bytes.Split(b, []byte("\n")), nil
}

// lastEvents scans backwards for the latest events. An empty token_count (a
// usage-limit-refused request, #205) is skipped so it can't hide the session's
// — or an older session's — last valid data; a non-account bucket's
// token_count (#258) can supply session usage but never the limits. Once the
// token_count and turn_context are found, the search for limits stops at
// limitsFloor: older limits would be discarded anyway, and a session without
// limits (API-key use) must not be parsed back to its start. A token_count
// from the future at read, the time lines were read at, stands in only for a
// kind they hold no other of (#601). A turn from the future that began after the
// session's token_count, when that isn't from it, goes to later, not turn (#700).
//
// future reports whether lines themselves are from the future: the session's
// token_count found is or, without one, every line that is dated.
func lastEvents(lines [][]byte, read time.Time) (found latest, future bool) {
	var ahead latest
	var past bool // a line that isn't from the future
	for i := len(lines) - 1; i >= 0; i-- {
		ev, evOK := ParseEvent(lines[i])
		if !evOK {
			continue
		}
		if found.tc == nil && !past {
			if ts, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err == nil {
				future = schema.FromFuture(ts, read)
				past = !future
			}
		}
		if found.tc != nil && found.turn != nil {
			if ts, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err == nil && ts.Before(limitsFloor(found.tc.at)) {
				break
			}
		}
		if c := ev.TokenCount(); c != nil {
			// Only a token_count whose timestamp parses can serve as the
			// snapshot or the limits: pickSession orders candidates by that
			// timestamp and drops one it can't parse, so settling on such an
			// event here would hide the file's earlier, well-formed ones (#320).
			if ts, err := time.Parse(time.RFC3339Nano, c.timestamp); err == nil {
				if r := (&reading{c, ts, schema.FromFuture(ts, read)}); r.future {
					ahead.take(r)
				} else {
					found.take(r)
				}
			}
		}
		if found.turn == nil {
			if turn := ev.TurnContext(); turn != nil {
				ts, _ := time.Parse(time.RFC3339Nano, ev.Timestamp) // zero, not from the future, when it doesn't parse
				if found.tc != nil || !schema.FromFuture(ts, read) {
					found.turn = turn
				} else if found.later == nil {
					found.later = turn
				}
			}
		}
		if found.tc != nil && found.windows != nil && found.turn != nil {
			break // and the account's, no older than its windows
		}
	}
	if found.tc == nil && found.later != nil {
		found.turn = found.later // the token_count to show is from the future too
	}
	for _, r := range []*reading{ahead.tc, ahead.account, ahead.windows} {
		if r != nil {
			found.take(r)
		}
	}
	if found.tc != nil {
		future = found.tc.future
	}
	return found, future
}

// build assembles the tool from the session's events and the account's rate
// limits in from, path being the session's rollout. The row is as old as its
// older source, so collected_at and stale follow the older timestamp: the
// session's or the windows' (the plan's, when there are no windows). One from
// the future is of no known age, and the row stale for it (#601).
func build(path string, from latest, now time.Time) schema.Tool {
	tc, turn, account, windows := from.tc, from.turn, from.account, from.windows
	limits := windows
	if limits == nil {
		limits = account
	}
	t := schema.Tool{
		Tool:      schema.ToolCodex,
		Available: true,
		Backend:   schema.BackendUnknown,
	}

	at := tc.at
	if limits != nil && limits.at.Before(at) {
		at = limits.at
	}
	collected := at.Local().Format(time.RFC3339)
	t.CollectedAt = &collected
	t.FromFuture = tc.future
	t.Stale = tc.future || now.Sub(at) > schema.StaleAfter(schema.ToolCodex)

	sess := &schema.Session{}
	if id, ok := SessionID(path); ok {
		sess.ID = &id
	}
	if turn != nil {
		if turn.CWD != "" {
			sess.CWD = &turn.CWD
		}
		if turn.Model != "" {
			t.Model = &schema.Model{ID: turn.Model}
		}
	}
	if info := tc.Info; info != nil {
		sess.ContextWindow = info.ModelContextWindow
		if u := info.TotalTokenUsage; u != nil {
			sess.Tokens = &schema.Tokens{
				Input:       u.InputTokens,
				CachedInput: u.CachedInputTokens,
				Output:      u.OutputTokens,
				Total:       u.TotalTokens,
			}
			t.Fallback = &schema.Fallback{SessionTokens: &u.TotalTokens}
		}
		// The last request's total (context sent + tokens generated)
		// approximates the current context size.
		if u := info.LastTokenUsage; u != nil && info.ModelContextWindow != nil && *info.ModelContextWindow > 0 {
			pct := float64(u.TotalTokens) / float64(*info.ModelContextWindow) * 100
			sess.ContextUsedPct = &pct
		}
	}
	t.Session = sess

	if account != nil {
		rl := account.RateLimits
		t.Plan = rl.PlanType
		if rl.PlanType != nil {
			t.Backend = schema.BackendSubscription
		}
		if c, ok := creditsBalance(rl.Credits); ok {
			t.Credits = &c
		}
	}
	if windows != nil {
		rl := windows.RateLimits
		if rl.Primary != nil {
			t.Limits = append(t.Limits, toLimit(rl.Primary))
		}
		if rl.Secondary != nil {
			t.Limits = append(t.Limits, toLimit(rl.Secondary))
		}
		// primary / secondary is the server's assignment, not a size order
		// (the weekly window moved to primary when the 5h one was lifted in
		// 2026-07); schema.md promises ascending window_minutes (#268).
		// A window of unknown length goes last (#600).
		sort.SliceStable(t.Limits, func(i, j int) bool {
			a, b := t.Limits[i].WindowMinutes, t.Limits[j].WindowMinutes
			return a != nil && (b == nil || *a < *b)
		})
		// The windows were observed when their token_count was written, which
		// can be later than the usage snapshot collected_at follows (#295).
		observed := windows.at.Local().Format(time.RFC3339)
		for i := range t.Limits {
			t.Limits[i].ObservedAt = &observed
		}
	}
	return t
}

func toLimit(w *rlWindow) schema.Limit {
	l := schema.Limit{Window: schema.WindowUnknown}
	// A length that is absent or not positive is unknown: it stays null
	// rather than naming a window "0m" (#600).
	if w.WindowMinutes != nil && *w.WindowMinutes > 0 {
		mins := *w.WindowMinutes
		l.Window, l.WindowMinutes = windowName(mins), &mins
	}
	// A window without used_percent is one whose use is unknown; it stays
	// null rather than reading as 0% used / 100% left (#322).
	if w.UsedPercent != nil {
		pct := *w.UsedPercent
		l.UsedPct = &pct
	}
	// resets_at is nullable: an absent/zero epoch must stay null, not format
	// as 1970-01-01 (which would render as a reset far in the past).
	if w.ResetsAt > 0 {
		resets := time.Unix(w.ResetsAt, 0).Local().Format(time.RFC3339)
		l.ResetsAt = &resets
	}
	return l
}

// windowName names a window by its length in minutes, which is positive.
func windowName(mins int) string {
	switch mins {
	case 300:
		return schema.WindowFiveHour
	case 10080:
		return schema.WindowWeekly
	}
	if mins%60 == 0 {
		return fmt.Sprintf("%dh", mins/60)
	}
	return fmt.Sprintf("%dm", mins)
}
