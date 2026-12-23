// Package daily aggregates usage per local calendar day across all of a
// tool's sessions. It walks the same on-disk logs the collectors read,
// delegating where the logs live and their format to the collector packages
// and keeping only the date filtering and aggregation here. The per-day figures store
// nothing: every call recomputes them from the logs, so a day only ever
// reflects what is still on disk (#242). The one exception is
// ClaudeSessionTree, whose caller may hand it a TreeFileCache (#262) holding
// the parsed usage of nested transcripts last written before today, keyed
// by path, size, and mtime, so an unchanged file is not read again.
package daily

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/kosako/tachograph/internal/agentpath"
	"github.com/kosako/tachograph/internal/collector/claude"
	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/jsonl"
	"github.com/kosako/tachograph/internal/pricing"
	"github.com/kosako/tachograph/internal/schema"
)

// Totals is today's aggregate for one tool. Tokens is the billing volume —
// input (cache writes and cache reads included) plus output, the same measure
// as session.tokens.total — so it shares a denominator with Cost (#234).
type Totals struct {
	Tokens      int64 // Input + Output as the provider reports it
	Input       int64 // incl. cache writes and cache reads
	CachedInput int64 // cache reads within Input
	Output      int64
	Cost        float64
}

func (t *Totals) add(o Totals) {
	t.Tokens += o.Tokens
	t.Input += o.Input
	t.CachedInput += o.CachedInput
	t.Output += o.Output
	t.Cost += o.Cost
}

// Schema packs Totals into the wire type. Cost is set only when positive: a
// day whose estimate is 0 (no priced model, or rates of 0) reads as "tokens
// known, cost unknown" rather than "$0.00", as docs/schema.md specifies.
func (t Totals) Schema() *schema.Daily {
	d := &schema.Daily{Tokens: t.Tokens, Input: t.Input, CachedInput: t.CachedInput, Output: t.Output}
	if t.Cost > 0 {
		c := t.Cost
		d.CostUSD = &c
	}
	return d
}

// DayStart returns the first instant of t's local calendar day, never later
// than t. Day windows passed to ClaudeDays / CodexDays are built from it and
// DayStartFrom, so a window boundary is always where a local day begins.
func DayStart(t time.Time) time.Time {
	return DayStartFrom(t, 0)
}

// DayStartFrom returns the first instant of the local day days after t's
// (before it when days is negative), counting only days that exist: a date a
// DST switch skips entirely (Pacific/Apia, 2011-12-30) is no day. Step
// through days with it rather than with AddDate, which time.Date
// re-normalizes: a day whose midnight a DST switch skips (America/Santiago)
// would land on the day before (#346).
func DayStartFrom(t time.Time, days int) time.Time {
	start := dayStart(t.Local())
	for ; days > 0; days-- {
		y, m, d := start.Date()
		start = dateStart(y, m, d+1, start.Location())
	}
	for ; days < 0; days++ {
		start = dayStart(start.Add(-time.Nanosecond)) // the day the instant before belongs to
	}
	return start
}

// dayStart is the first instant of l's calendar date in l's location.
func dayStart(l time.Time) time.Time {
	y, m, d := l.Date()
	return dateStart(y, m, d, l.Location())
}

// dateStart is the first instant in loc whose local date is the calendar
// date (day 32 being the next month's first, as time.Date normalizes) or
// later. That is usually the date's midnight, but a DST switch can skip
// midnight — time.Date then lands on the day before (America/Santiago) — or
// the whole date (Pacific/Apia, 2011-12-30), or come back to the day before
// just after midnight (America/St_Johns, 2008-11-02), so local dates don't
// even run in order. Within one zone period (a constant offset) they do, so
// the periods are walked from a point before the date in every zone, and in
// the first one that reaches the date, the date begins at its midnight under
// that offset, or at the period's start if that midnight came earlier.
func dateStart(year int, month time.Month, day int, loc *time.Location) time.Time {
	midnight := time.Date(year, month, day, 0, 0, 0, 0, time.UTC) // the date's midnight at offset 0
	t := midnight.Add(-26 * time.Hour)                            // UTC offsets stay well within ±26h
	for {
		l := t.In(loc)
		_, offset := l.Zone()
		_, end := l.ZoneBounds()
		if !end.IsZero() && !end.After(t) {
			// Past a zone's last listed transition Go follows its TZ rule and
			// ends that rule's periods 365 days into each UTC year, short of a
			// leap year's end, so end can come at or before t. The offset holds
			// until the next UTC year there.
			end = time.Date(t.UTC().Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		first := midnight.Add(-time.Duration(offset) * time.Second)
		if first.Before(t) {
			first = t
		}
		if end.IsZero() || first.Before(end) {
			return first.In(loc)
		}
		t = end
	}
}

// DayKey is the key ClaudeDays / CodexDays use for t's local calendar day.
func DayKey(t time.Time) string {
	return t.Local().Format("2006-01-02")
}

// ClaudeSessionToday totals today's tokens and estimated cost for one
// Claude session transcript plus its nested subagent/workflow transcripts
// (the {tool.*.session.today} scope): today's portion of ClaudeSessionTree.
func ClaudeSessionToday(transcriptPath string, now time.Time, prices pricing.Table) Totals {
	_, today, _ := ClaudeSessionTree(transcriptPath, now, prices, nil)
	return today
}

// TreeFileCache remembers, for session-tree transcripts last written before
// today, what ClaudeSessionTree needs from them — each response's dedup key
// and tokens — so a long session's finished subagents aren't re-read on every
// statusline call (#262). Entries are opaque bytes keyed by path and
// invalidated by size or mtime.
type TreeFileCache interface {
	Get(path string, size int64, mtime time.Time) ([]byte, bool)
	Put(path string, size int64, mtime time.Time, data []byte)
}

// ClaudeSessionTree totals one Claude session across its whole tree — the
// main transcript plus the subagent / workflow transcripts nested under the
// same-named directory — returning the session's cumulative tokens
// (session.tokens, #262) and today's portion (session_today) with the same
// per-message accounting as ClaudeTotals. Every file is read at most once.
//
// The two figures keep their own dedup: the cumulative one spans the whole
// tree (a response copied into several files counts once, whichever day it is
// read), today's one is session_today's — the day window is checked before
// dedup, over the main transcript and today's files, exactly as before.
// A nested transcript last written before today holds no line of today, so
// only its responses' keys and tokens are needed; with fc non-nil they come
// from the cache while the file is unchanged.
//
// ok is false when the main transcript can't be read or has no usage, or when
// any nested transcript or directory under the session can't be read: the
// cumulative figure is then unknown, never a partial sum. Today's portion
// keeps session_today's contract (no unknown-vs-zero distinction, unlike
// daily's #187): whatever the readable files hold.
func ClaudeSessionTree(transcriptPath string, now time.Time, prices pricing.Table, fc TreeFileCache) (cumulative schema.Tokens, today Totals, ok bool) {
	if transcriptPath == "" {
		return schema.Tokens{}, Totals{}, false
	}
	from := DayStart(now)
	to := DayStartFrom(from, 1)
	seenAll := map[uint64]bool{}
	type response struct{ id, requestID string } // as in claude.UsageSet
	seenToday := map[response]bool{}
	var cum Totals
	addCum := func(key uint64, hasKey bool, t Totals) {
		if hasKey {
			if seenAll[key] {
				return
			}
			seenAll[key] = true
		}
		cum.add(t)
	}
	live := func(path string) (hasUsage bool, err error) {
		// Today's responses are counted once the whole file has been read: a
		// file whose reading fails partway adds nothing to today's portion.
		// The cumulative figure is dropped then, so it needs no such care.
		var todays []Totals // of the responses first seen in this file, in its order
		inFile := map[response]bool{}
		err = eachUsageLine(path, func(line claude.TranscriptLine) {
			hasUsage = true
			t := claudeLineTotals(line, prices)
			key, hasKey := usageKeyHash(line)
			addCum(key, hasKey, t)
			if _, in := dayIn(line.Timestamp, from, to); !in {
				return
			}
			if id, req, ok := line.UsageKey(); ok {
				r := response{id, req}
				if seenToday[r] || inFile[r] {
					return
				}
				inFile[r] = true
			}
			todays = append(todays, t)
		})
		if err != nil {
			return false, err
		}
		for r := range inFile {
			seenToday[r] = true
		}
		for _, t := range todays {
			today.add(t)
		}
		return hasUsage, nil
	}
	mainUsage, mainErr := live(transcriptPath)
	sessionDir := claude.SessionDir(transcriptPath)
	treeErr := false // a nested file or directory couldn't be read
	_ = filepath.WalkDir(sessionDir, func(path string, f os.DirEntry, err error) error {
		if err != nil {
			// A session without nested transcripts has no directory at all.
			if !(path == sessionDir && errors.Is(err, fs.ErrNotExist)) {
				treeErr = true
			}
			return nil
		}
		if !claude.IsTranscript(f) {
			return nil
		}
		info, err := claude.TranscriptInfo(path, f)
		if err != nil {
			treeErr = true
			return nil
		}
		if !info.ModTime().Before(from) {
			if _, err := live(path); err != nil {
				treeErr = true
			}
			return nil
		}
		var recs fileUsage
		cached := false
		if fc != nil {
			if b, hit := fc.Get(path, info.Size(), info.ModTime()); hit {
				recs, cached = decodeFileUsage(b)
			}
		}
		if !cached {
			var err error
			if recs, err = readFileUsage(path); err != nil {
				treeErr = true
				return nil
			}
			if fc != nil {
				fc.Put(path, info.Size(), info.ModTime(), recs.encode())
			}
		}
		for _, r := range recs.keyed {
			addCum(r.key, true, r.totals())
		}
		cum.add(recs.unkeyed.totals())
		return nil
	})
	if mainErr != nil || !mainUsage || treeErr {
		return schema.Tokens{}, today, false
	}
	return schema.Tokens{Input: cum.Input, CachedInput: cum.CachedInput, Output: cum.Output, Total: cum.Tokens}, today, true
}

// usageKeyHash is a 64-bit hash of a usage line's dedup key
// (claude.TranscriptLine.UsageKey); hasKey is false for lines without one,
// which are never deduplicated. The hash is what the session-tree cache
// stores, so its layout (id, NUL, request id) is part of the cache's key.
func usageKeyHash(line claude.TranscriptLine) (key uint64, hasKey bool) {
	id, req, ok := line.UsageKey()
	if !ok {
		return 0, false
	}
	h := fnv.New64a()
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write([]byte(req))
	return h.Sum64(), true
}

// fileUsage is one transcript's responses as the cumulative figure needs
// them: each keyed response once (tokens only), plus the unkeyed lines summed.
type fileUsage struct {
	keyed   []usageRecord
	unkeyed usageRecord
}

type usageRecord struct {
	key                 uint64
	input, cached, outp int64
}

func (r usageRecord) totals() Totals {
	return Totals{Input: r.input, CachedInput: r.cached, Output: r.outp, Tokens: r.input + r.outp}
}

// readFileUsage parses one transcript into its fileUsage.
func readFileUsage(path string) (fileUsage, error) {
	var u fileUsage
	seen := map[uint64]bool{}
	err := eachUsageLine(path, func(line claude.TranscriptLine) {
		t := claudeLineTotals(line, nil)
		key, hasKey := usageKeyHash(line)
		if !hasKey {
			u.unkeyed.input += t.Input
			u.unkeyed.cached += t.CachedInput
			u.unkeyed.outp += t.Output
			return
		}
		if seen[key] {
			return
		}
		seen[key] = true
		u.keyed = append(u.keyed, usageRecord{key: key, input: t.Input, cached: t.CachedInput, outp: t.Output})
	})
	if err != nil {
		return fileUsage{}, err
	}
	return u, nil
}

// eachUsageLine is claude.EachUsageLine over the transcript at path.
func eachUsageLine(path string, fn func(claude.TranscriptLine)) error {
	f, err := openLog(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return claude.EachUsageLine(f, fn)
}

// openLog and openRollout open a transcript and a rollout for reading; tests
// replace them to fail partway through one. statRollout looks at a rollout's
// mtime; tests replace it to count those looked at.
var (
	openLog     = func(path string) (io.ReadCloser, error) { return os.Open(path) }
	openRollout = codex.RolloutFile.Open
	statRollout = codex.RolloutFile.Stat
)

// timeNow is time.Now; tests replace it to count a past window as Codex's logs
// stood then.
var timeNow = time.Now

// fileUsageFormat versions the cached encoding and what its totals count; a
// mismatch reads as a miss. 2 counts the advisor's calls (#577).
const fileUsageFormat = 2

// encode packs a fileUsage as varints: format, unkeyed totals, record count,
// then each record's key and totals.
func (u fileUsage) encode() []byte {
	b := binary.AppendUvarint(nil, fileUsageFormat)
	put := func(r usageRecord) {
		b = binary.AppendUvarint(b, uint64(r.input))
		b = binary.AppendUvarint(b, uint64(r.cached))
		b = binary.AppendUvarint(b, uint64(r.outp))
	}
	put(u.unkeyed)
	b = binary.AppendUvarint(b, uint64(len(u.keyed)))
	for _, r := range u.keyed {
		b = binary.AppendUvarint(b, r.key)
		put(r)
	}
	return b
}

// decodeFileUsage reverses encode; ok is false for anything malformed or of
// another format.
func decodeFileUsage(b []byte) (fileUsage, bool) {
	next := func() (uint64, bool) {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return 0, false
		}
		b = b[n:]
		return v, true
	}
	rec := func(key uint64) (usageRecord, bool) {
		in, ok1 := next()
		ca, ok2 := next()
		out, ok3 := next()
		return usageRecord{key: key, input: int64(in), cached: int64(ca), outp: int64(out)}, ok1 && ok2 && ok3
	}
	if f, ok := next(); !ok || f != fileUsageFormat {
		return fileUsage{}, false
	}
	var u fileUsage
	var ok bool
	if u.unkeyed, ok = rec(0); !ok {
		return fileUsage{}, false
	}
	n, ok := next()
	if !ok || n > uint64(len(b)) {
		return fileUsage{}, false
	}
	u.keyed = make([]usageRecord, 0, n)
	for i := uint64(0); i < n; i++ {
		key, ok := next()
		if !ok {
			return fileUsage{}, false
		}
		r, ok := rec(key)
		if !ok {
			return fileUsage{}, false
		}
		u.keyed = append(u.keyed, r)
	}
	return u, len(b) == 0
}

// ClaudeTotals sums today's tokens and estimated cost across every Claude
// transcript message under <root>/projects: the single-day case of
// ClaudeDays, so today's figure is the same whichever entry point asks.
func ClaudeTotals(root string, now time.Time, prices pricing.Table) (Totals, error) {
	from := DayStart(now)
	days, err := ClaudeDays(root, from, DayStartFrom(from, 1), prices)
	if err != nil {
		return Totals{}, err
	}
	return days[DayKey(now)], nil
}

// ClaudeDays sums tokens and estimated cost per local calendar day across
// every Claude transcript message under <root>/projects, for the days in
// [from, to) (local midnights, see DayStart). Days without usage are absent
// from the result. root defaults to CLAUDE_CONFIG_DIR or ~/.claude.
func ClaudeDays(root string, from, to time.Time, prices pricing.Table) (map[string]Totals, error) {
	var ok bool
	root, ok = agentpath.ClaudeRoot(root)
	if !ok {
		return nil, errors.New("claude root could not be resolved")
	}
	out := map[string]Totals{}
	// One dedup set per day spans every file, so a response duplicated across
	// files (resume/compaction copies prior turns forward) is counted once on
	// its day. The sets are per day, not one for the window: a response whose
	// lines straddle midnight counts on each day it appears, as the single-day
	// ClaudeTotals and session_today count it, so a day's figure doesn't
	// depend on which other days the window holds (#435).
	seen := map[string]claude.UsageSet{}

	// No projects directory yet is a real zero, not unknown. A listed entry
	// that can't be descended into or stat'ed leaves the totals unknown, so
	// it is an error and callers keep daily null, not 0.
	err := claude.WalkTranscripts(claude.ProjectsDir(root), func(path string, f fs.DirEntry) error {
		info, err := claude.TranscriptInfo(path, f)
		if err != nil {
			return err // can't check the mtime filter: totals are unknown
		}
		if info.ModTime().Before(from) {
			return nil // a file last written before the window can't hold its messages
		}
		return claudeFileDays(path, from, to, prices, seen, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// claudeFileDays sums one transcript's entries within [from, to) into days,
// keyed by local calendar day, recording counted responses in that day's set
// of seen so the caller can dedup across files. A read failure is an error: a
// transcript that was listed but can't be read means the totals are unknown,
// not smaller.
func claudeFileDays(path string, from, to time.Time, prices pricing.Table, seen map[string]claude.UsageSet, days map[string]Totals) error {
	return eachUsageLine(path, func(line claude.TranscriptLine) {
		day, ok := dayIn(line.Timestamp, from, to)
		if !ok {
			return
		}
		if seen[day] == nil {
			seen[day] = claude.UsageSet{}
		}
		if seen[day].Dup(line) {
			return
		}
		acc := days[day]
		acc.add(claudeLineTotals(line, prices))
		days[day] = acc
	})
}

// claudeLineTotals is one transcript usage line's tokens and estimated cost,
// its advisor calls included, each at its own model's rate (#577).
func claudeLineTotals(line claude.TranscriptLine, prices pricing.Table) Totals {
	var t Totals
	line.Message.EachCall(func(model string, u *claude.Usage) {
		t.add(claudeCallTotals(model, u, prices))
	})
	return t
}

// claudeCallTotals is the tokens and estimated cost of the usage u billed to
// model.
func claudeCallTotals(model string, u *claude.Usage, prices pricing.Table) Totals {
	cacheWrite5m, cacheWrite1h, cacheWriteUnknown, cacheWriteTotal := u.CacheWrites()
	// Same convention as session.tokens: input is everything sent,
	// cache reads included, so tokens and cost share a denominator.
	in := u.InputTokens + cacheWriteTotal + u.CacheReadInputTokens
	t := Totals{
		Input:       in,
		CachedInput: u.CacheReadInputTokens,
		Output:      u.OutputTokens,
		Tokens:      in + u.OutputTokens,
	}
	if r, ok := prices.ForSpeed(model, u.Speed); ok {
		t.Cost = r.CostByTTL(u.InputTokens, cacheWrite5m, cacheWrite1h, cacheWriteUnknown, u.CacheReadInputTokens, u.OutputTokens)
	}
	return t
}

// CodexTotals sums today's tokens and estimated cost across Codex sessions:
// the single-day case of CodexDays, so today's figure is the same whichever
// entry point asks.
func CodexTotals(root string, now time.Time, prices pricing.Table) (Totals, error) {
	from := DayStart(now)
	days, err := CodexDays(root, from, DayStartFrom(from, 1), prices)
	if err != nil {
		return Totals{}, err
	}
	return days[DayKey(now)], nil
}

// CodexDays sums tokens and estimated cost per local calendar day across
// Codex sessions, for the days in [from, to) (local midnights, see
// DayStart). Days without usage are absent from the result. root defaults to
// CODEX_HOME or ~/.codex. total_token_usage is cumulative per session, so
// each session contributes its growth within each day: the last cumulative
// snapshot of the day minus the last snapshot before it (zero for sessions
// started that day). Rollouts live in their session's START-day directory
// however long the session runs (#133, #188), so candidates come from file
// mtime, not the directory date: only a file modified since the window
// opened can hold growth inside it. Compressed and archived rollouts count as
// they did before (#583).
func CodexDays(root string, from, to time.Time, prices pricing.Table) (map[string]Totals, error) {
	var ok bool
	root, ok = agentpath.CodexRoot(root)
	if !ok {
		return nil, errors.New("codex root could not be resolved")
	}
	sessions := codex.SessionsDir(root)

	// Each day directory in the window must be listable when it exists: it
	// holds that day's sessions by default, so "can't list" means the totals
	// are unknown, not zero (#180) — the tree walk below skips non-directory
	// entries silently. The map also places timestamp-less rollouts on their
	// own directory's day.
	dayDirs := map[string]time.Time{}
	window := map[string]bool{} // day keys inside [from, to)
	for d := from; d.Before(to); d = DayStartFrom(d, 1) {
		dir := codex.DayDir(sessions, d)
		if _, err := codex.ListDir(dir); err != nil {
			return nil, err
		}
		dayDirs[dir] = d
		window[DayKey(d)] = true
	}

	// A listing or stat failure leaves a day's contents unknown, so it is an
	// error (callers keep daily null, not 0) rather than a silent gap (#187).
	// No sessions directory yet is a real zero, not unknown.
	//
	// A window that opened less than codex.CompressedAfter ago holds no
	// compressed rollout's last write, so their mtimes, of thousands of files,
	// aren't read for it: they are only the delta bases below. (A week in which
	// the clocks go back is an hour longer, and can hold one.) One of a session
	// that started inside the window can't be, and is looked at all the same;
	// should Codex come to compress sooner, those days wouldn't read as unused.
	statCompressed := timeNow().Sub(from) >= codex.CompressedAfter
	files, err := codex.ListAllRollouts(root, statCompressed)
	if err != nil {
		return nil, err
	}

	// Dedup by session id (the UUID in the rollout filename) so a session
	// that resumed into a second file isn't counted twice. Files without a
	// parseable id can't be deduped and are summed as-is (keyed by path).
	bySession := map[string]*codexRollout{}
	// addRollout folds one window-modified rollout into its session. Without
	// any parsable timestamp the cumulative can't be split across days, so it
	// is attributed to the file's own day directory, as a snapshot at the end
	// of that day: before the window, it is only a delta base.
	addRollout := func(f codex.RolloutFile, ro codexRollout) {
		if ro.last == nil {
			return
		}
		if !ro.tsParsed {
			day, ok := dayOfDir(f.Day)
			if !ok {
				return
			}
			snap := []codexTC{{ts: DayStartFrom(day, 1).Add(-time.Nanosecond), usage: *ro.last, model: ro.model, src: f.Name()}}
			if day.Before(from) {
				ro.befores = snap // merging resolves the base among them
			} else {
				ro.events = snap
			}
		}
		key, ok := codex.SessionID(filepath.Base(f.Path))
		if !ok {
			key = f.Name()
		}
		mergeCodexRollout(bySession, key, ro)
	}
	var old, bases, compressed []codex.RolloutFile
	for _, f := range files {
		if _, inWindow := dayDirs[f.Day]; f.Compressed() && !statCompressed && !inWindow {
			compressed = append(compressed, f)
			continue
		}
		if f.Mod.Before(from) {
			old = append(old, f)
			continue
		}
		ro, err := codexRolloutUsage(f, from)
		if err != nil {
			return nil, err // unknown totals; callers keep daily null, not 0
		}
		addRollout(f, ro)
	}
	// Codex puts a compressed rollout back to write to it again. The ones not
	// asked for their mtime are listed again instead: one that is a plain file
	// by now is looked at again like the other old ones.
	if len(compressed) > 0 {
		again, err := codex.ListAllRollouts(root, false)
		if err != nil {
			return nil, err
		}
		plain := map[string]codex.RolloutFile{} // by Name
		for _, f := range again {
			if !f.Compressed() {
				plain[f.Name()] = f
			}
		}
		for _, f := range compressed {
			if back, ok := plain[f.Name()]; ok {
				old = append(old, back)
			} else {
				bases = append(bases, f)
			}
		}
	}
	// The classification mtime is from enumeration and these are live
	// sessions: re-stat each old file and count those appended since the
	// window opened as candidates after all (their content, not their mtime,
	// decides the day split). This runs before base-linking so a promoted
	// session's own delta base isn't skipped by ordering.
	for _, f := range old {
		info, err := statRollout(f)
		if err != nil && f.Mod.IsZero() {
			return nil, err // its first look: not known to be old
		}
		if err != nil {
			// Can't confirm an append: keep the enumeration-time "old"
			// classification instead of erroring, so long-dead junk (e.g. a
			// dangling symlink in an ancient day directory) doesn't null the
			// daily forever. If the file matters — it shares a session id
			// with a candidate rollout — the linking pass reads it and
			// surfaces the failure.
			bases = append(bases, f)
			continue
		}
		if info.IsDir() {
			continue // no rollout, only named like a compressed one
		}
		if info.ModTime().Before(from) {
			bases = append(bases, f)
			continue
		}
		ro, err := codexRolloutUsage(f, from)
		if err != nil {
			return nil, err // unknown totals; callers keep daily null, not 0
		}
		addRollout(f, ro)
	}
	// A session resumed inside the window carries its cumulative forward
	// from an earlier file last written before the window opened; that file
	// holds the delta base (the last pre-window snapshot). Only files sharing
	// a session id used in the window can contribute, so only those are read:
	// a rollout written since the window opened may hold nothing of it.
	for _, f := range bases {
		id, ok := codex.SessionID(filepath.Base(f.Path))
		if !ok || bySession[id] == nil || !bySession[id].usedBefore(to) {
			continue
		}
		if info, err := statRollout(f); err == nil && info.IsDir() {
			continue // as above: the compressed ones come here without a look
		}
		ro, err := codexRolloutUsage(f, from)
		if err != nil {
			return nil, err // unknown totals; callers keep daily null, not 0
		}
		addRollout(f, ro)
	}

	out := map[string]Totals{}
	for _, ro := range bySession {
		for day, dayRo := range splitCodexRolloutByDay(*ro) {
			if !window[day] {
				continue // snapshots past the window's end
			}
			acc := out[day]
			acc.add(codexRolloutTotals(dayRo, prices))
			out[day] = acc
		}
	}
	return out, nil
}

// usedBefore reports whether the session has a snapshot of the window ending at
// to: without one it has no usage to take a delta base for.
func (ro *codexRollout) usedBefore(to time.Time) bool {
	return slices.ContainsFunc(ro.events, func(e codexTC) bool { return e.ts.Before(to) })
}

// dayOfDir is the day whose rollouts the day directory dir (codex.DayDir)
// holds.
func dayOfDir(dir string) (time.Time, bool) {
	month := filepath.Dir(dir)
	date := filepath.Base(filepath.Dir(month)) + "-" + filepath.Base(month) + "-" + filepath.Base(dir)
	noon, err := time.ParseInLocation("2006-01-02 15", date+" 12", time.Local)
	return DayStart(noon), err == nil
}

// splitCodexRolloutByDay slices one session's merged snapshots into a
// rollout per local calendar day, so each day prices exactly like the
// single-day computation: a day's delta base is the largest cumulative seen
// before it (the pre-window base, then earlier days' snapshots), its last is
// the largest snapshot within the day, and its events are the day's
// snapshots. Snapshots are walked in emission order so a base carries the
// model current at that point (#191); of equal totals the later wins, so a
// model switch without growth carries into the next day (#436). Days
// without a snapshot are absent.
func splitCodexRolloutByDay(ro codexRollout) map[string]codexRollout {
	events := append([]codexTC(nil), ro.events...)
	sortCodexTC(events)
	out := map[string]codexRollout{}
	base, baseModel := ro.before, ro.beforeModel
	model := ro.modelBefore // running last-seen turn_context model
	for i := 0; i < len(events); {
		day := DayKey(events[i].ts)
		j := i
		for j < len(events) && DayKey(events[j].ts) == day {
			j++
		}
		var last *codex.TokenUsage
		var lastModel string
		for _, e := range events[i:j] {
			if e.model != "" {
				model = e.model
			}
			if last == nil || e.usage.TotalTokens >= last.TotalTokens {
				u := e.usage
				last, lastModel = &u, model
			}
		}
		out[day] = codexRollout{model: model, before: base, beforeModel: baseModel, last: last, tsParsed: true, events: events[i:j]}
		if base == nil || last.TotalTokens >= base.TotalTokens {
			base, baseModel = last, lastModel
		}
		i = j
	}
	return out
}

// mergeCodexRollout folds one rollout into its session's entry. Cumulative
// usage only grows within a session (resumed files carry the total forward),
// so the largest snapshot on each side of midnight is that side's latest. The
// pre-midnight side is resolved over every file's last pre-midnight snapshot
// at once (resolveCodexBefore), so the merge order doesn't decide it.
func mergeCodexRollout(bySession map[string]*codexRollout, id string, ro codexRollout) {
	prev, ok := bySession[id]
	if !ok {
		bySession[id] = &ro
		return
	}
	prev.befores = append(prev.befores, ro.befores...)
	resolveCodexBefore(prev)
	if ro.last.TotalTokens > prev.last.TotalTokens {
		prev.last, prev.model = ro.last, ro.model
	}
	// Order across files doesn't matter here: codexEventCost sorts by
	// timestamp (cumulative total as the tie-break for equal times), which
	// restores emission order within a session.
	prev.events = append(prev.events, ro.events...)
}

// resolveCodexBefore picks a session's delta base from its files' last
// pre-midnight snapshots by the rule splitCodexRolloutByDay applies within a
// day: walked in emission order (sortCodexTC), the model carried from the
// last turn_context seen so a resumed file's model-less snapshot inherits it,
// and of equal totals the later wins — a model switch without growth carries
// past midnight (#436). The model seen last goes on to the days after, which a
// smaller total can have left on another one than the base's.
func resolveCodexBefore(ro *codexRollout) {
	befores := append([]codexTC(nil), ro.befores...)
	sortCodexTC(befores)
	var before *codex.TokenUsage
	var beforeModel, model string
	for _, b := range befores {
		if b.model != "" {
			model = b.model
		}
		if before == nil || b.usage.TotalTokens >= before.TotalTokens {
			u := b.usage
			before, beforeModel = &u, model
		}
	}
	ro.before, ro.beforeModel, ro.modelBefore = before, beforeModel, model
}

// codexRolloutTotals turns one session's (or standalone rollout's) merged
// snapshots into today's totals. Cost is priced per token_count event when
// event timestamps were available, so a mid-session model switch charges
// each portion at the model that produced it (#191); timestamp-less rollouts
// fall back to pricing the whole delta at the last-seen model.
func codexRolloutTotals(ro codexRollout, prices pricing.Table) Totals {
	out := codexDeltaTotals(ro.model, ro.before, ro.last, prices)
	if len(ro.events) > 0 {
		out.Cost = codexEventCost(ro.events, ro.before, ro.beforeModel, prices)
	}
	return out
}

// codexDeltaTotals prices the growth from before (nil = session started
// today) to last. Tokens is the growth of the cumulative total as Codex
// reports it (cached input included), matching session.tokens.total.
func codexDeltaTotals(model string, before, last *codex.TokenUsage, prices pricing.Table) Totals {
	var b codex.TokenUsage
	if before != nil {
		b = *before
	}
	in := clamp0(last.InputTokens - b.InputTokens)
	cached := clamp0(last.CachedInputTokens - b.CachedInputTokens)
	outTok := clamp0(last.OutputTokens - b.OutputTokens)
	out := Totals{
		Tokens:      clamp0(last.TotalTokens - b.TotalTokens),
		Input:       in,
		CachedInput: cached,
		Output:      outTok,
	}
	if r, ok := prices.For(model); ok {
		out.Cost = r.CodexCost(in, cached, outTok)
	}
	return out
}

// codexEventCost prices each today snapshot's growth at the model that was
// current when it was emitted, so a mid-session model switch doesn't reprice
// earlier turns at the newer model's rate (#191). base is the session's last
// cumulative before midnight (nil for sessions started today) and baseModel
// the model current at that point, inherited by events preceding their
// file's first turn_context (a freshly resumed file can emit a token_count
// first). Events may span resumed files; sorting by timestamp (total as the
// tie-break for equal times) restores the emission order across files.
//
// Deltas are accumulated per model with their sign and clamped once per
// model, so a single-model day prices exactly like the endpoint computation
// in codexDeltaTotals even when a cumulative component dips mid-day.
func codexEventCost(events []codexTC, base *codex.TokenUsage, baseModel string, prices pricing.Table) float64 {
	sortCodexTC(events)
	var prev codex.TokenUsage
	if base != nil {
		prev = *base
	}
	type sums struct{ in, cached, out int64 }
	byModel := map[string]*sums{}
	var order []string // deterministic summation order (first appearance)
	model := baseModel
	for _, e := range events {
		if e.model != "" {
			model = e.model
		}
		s := byModel[model]
		if s == nil {
			s = &sums{}
			byModel[model] = s
			order = append(order, model)
		}
		s.in += e.usage.InputTokens - prev.InputTokens
		s.cached += e.usage.CachedInputTokens - prev.CachedInputTokens
		s.out += e.usage.OutputTokens - prev.OutputTokens
		prev = e.usage
	}
	var cost float64
	for _, m := range order {
		r, ok := prices.For(m)
		if !ok {
			continue
		}
		s := byModel[m]
		in, cached, outTok := clamp0(s.in), clamp0(s.cached), clamp0(s.out)
		cost += r.CodexCost(in, cached, outTok)
	}
	return cost
}

// sortCodexTC restores emission order across resumed files: by timestamp,
// with the cumulative total as the tie-break for equal times. Snapshots equal
// in both go in their files' path order (a file's own keep their order), not
// the order the files were merged in, which depends on the window: so every
// window breaks such a tie alike (#436).
func sortCodexTC(events []codexTC) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if !a.ts.Equal(b.ts) {
			return a.ts.Before(b.ts)
		}
		if a.usage.TotalTokens != b.usage.TotalTokens {
			return a.usage.TotalTokens < b.usage.TotalTokens
		}
		return a.src < b.src
	})
}

func clamp0(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

// codexTC is one today token_count snapshot with its emission time, the
// model that was current when it was emitted, and the rollout file it was
// read from (sortCodexTC's last tie-break).
type codexTC struct {
	ts    time.Time
	usage codex.TokenUsage
	model string
	src   string
}

// codexRollout is what one rollout file contributes to today's totals: the
// last cumulative snapshot strictly before local midnight (nil when the file
// has none), the last snapshot overall, the session's model, and every
// today snapshot with its then-current model (for per-event pricing, #191).
type codexRollout struct {
	model       string
	before      *codex.TokenUsage
	beforeModel string    // model current at the before snapshot
	modelBefore string    // model seen last before local midnight, in the files merged (one alone gives each snapshot its own)
	befores     []codexTC // each merged file's before snapshot, for resolveCodexBefore
	last        *codex.TokenUsage
	tsParsed    bool // at least one token_count carried a parsable timestamp
	events      []codexTC
}

// codexRolloutUsage extracts one rollout's cumulative usage snapshots around
// dayStart. Events are appended in order, so a forward scan keeps the latest
// snapshot on each side of midnight and the latest turn_context model. A read
// failure is an error: a rollout that was listed but can't be read means the
// day's total is unknown, not smaller.
func codexRolloutUsage(file codex.RolloutFile, dayStart time.Time) (codexRollout, error) {
	f, err := openRollout(file)
	if err != nil {
		return codexRollout{}, err
	}
	defer f.Close()
	path := file.Name()
	var ro codexRollout
	var beforeTS time.Time
	err = jsonl.EachLine(f, func(raw []byte) {
		// Cheap substring prefilter; the full envelope decode runs only for
		// candidate lines.
		switch {
		case bytes.Contains(raw, []byte("turn_context")):
			ev, ok := codex.ParseEvent(raw)
			if !ok {
				return
			}
			if turn := ev.TurnContext(); turn != nil {
				ro.model = turn.Model
			}
		case bytes.Contains(raw, []byte("token_count")):
			ev, ok := codex.ParseEvent(raw)
			if !ok {
				return
			}
			tc := ev.TokenCount()
			if tc == nil || tc.Info == nil || tc.Info.TotalTokenUsage == nil {
				return
			}
			ro.last = tc.Info.TotalTokenUsage
			if ts, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err == nil {
				ro.tsParsed = true
				if ts.Before(dayStart) {
					ro.before, ro.beforeModel, beforeTS = ro.last, ro.model, ts
				} else {
					// ro.model is the running last-seen turn_context, i.e.
					// the model this snapshot's growth was produced under.
					ro.events = append(ro.events, codexTC{ts: ts, usage: *ro.last, model: ro.model, src: path})
				}
			}
		}
	})
	if err != nil {
		return codexRollout{}, err
	}
	if ro.before != nil {
		ro.befores = []codexTC{{ts: beforeTS, usage: *ro.before, model: ro.beforeModel, src: path}}
	}
	return ro, nil
}

// dayIn reports whether an RFC 3339 timestamp falls inside [from, to) and,
// if so, which local calendar day it belongs to. An unparsable timestamp is
// outside every window.
func dayIn(ts string, from, to time.Time) (string, bool) {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil || t.Before(from) || !t.Before(to) {
		return "", false
	}
	return DayKey(t), true
}
