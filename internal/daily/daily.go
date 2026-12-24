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
	"encoding/binary"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/kosako/tachograph/internal/agentpath"
	"github.com/kosako/tachograph/internal/collector/claude"
	"github.com/kosako/tachograph/internal/collector/codex"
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

// Models is a set of models tokens were used with, by the id the logs tell. ""
// is one they don't: Codex's of a rollout without a turn_context. Nothing is
// added to a nil one.
type Models map[string]bool

func (m Models) add(model string, tokens int64) {
	if m != nil && tokens > 0 {
		m[model] = true
	}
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
// ClaudeDays, so today's figure is the same whichever entry point asks. models
// are the ones the tokens were used with, the advisor's included.
func ClaudeTotals(root string, now time.Time, prices pricing.Table) (tot Totals, models Models, err error) {
	from := DayStart(now)
	models = Models{}
	days, err := claudeDays(root, from, DayStartFrom(from, 1), prices, models)
	if err != nil {
		return Totals{}, nil, err
	}
	return days[DayKey(now)], models, nil
}

// ClaudeDays sums tokens and estimated cost per local calendar day across
// every Claude transcript message under <root>/projects, for the days in
// [from, to) (local midnights, see DayStart). Days without usage are absent
// from the result. root defaults to CLAUDE_CONFIG_DIR or ~/.claude.
func ClaudeDays(root string, from, to time.Time, prices pricing.Table) (map[string]Totals, error) {
	return claudeDays(root, from, to, prices, nil)
}

// claudeDays is ClaudeDays, adding the models used in the window to models.
func claudeDays(root string, from, to time.Time, prices pricing.Table, models Models) (map[string]Totals, error) {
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
		return claudeFileDays(path, from, to, prices, seen, out, models)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// claudeFileDays sums one transcript's entries within [from, to) into days,
// keyed by local calendar day, recording counted responses in that day's set
// of seen so the caller can dedup across files, and their models in models. A read failure is an error: a
// transcript that was listed but can't be read means the totals are unknown,
// not smaller.
func claudeFileDays(path string, from, to time.Time, prices pricing.Table, seen map[string]claude.UsageSet, days map[string]Totals, models Models) error {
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
		if models != nil {
			line.Message.EachCall(func(model string, u *claude.Usage) {
				models.add(model, claudeCallTotals(model, u, nil).Tokens)
			})
		}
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
// entry point asks. models are the ones the tokens were used with.
func CodexTotals(root string, now time.Time, prices pricing.Table) (tot Totals, models Models, err error) {
	from := DayStart(now)
	models = Models{}
	days, err := codexDays(root, from, DayStartFrom(from, 1), prices, models)
	if err != nil {
		return Totals{}, nil, err
	}
	return days[DayKey(now)], models, nil
}

// CodexDays sums tokens and estimated cost per local calendar day across
// Codex sessions, for the days in [from, to) (local midnights, see
// DayStart). Days without usage are absent from the result. root defaults to
// CODEX_HOME or ~/.codex. A thread contributes what each response used, on the
// day it was recorded, and from the time before Codex recorded that, the
// growth of its cumulative total_token_usage within the day (see
// codexRolloutUses). Rollouts live in their session's START-day directory
// however long the session runs (#133, #188), so candidates come from file
// mtime, not the directory date: only a file modified since the window
// opened can hold growth inside it. Compressed and archived rollouts count as
// they did before (#583).
func CodexDays(root string, from, to time.Time, prices pricing.Table) (map[string]Totals, error) {
	return codexDays(root, from, to, prices, nil)
}

// codexDays is CodexDays, adding the models used in the window to models.
func codexDays(root string, from, to time.Time, prices pricing.Table, models Models) (map[string]Totals, error) {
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

	// By thread id (the UUID in the rollout filename), so that one kept in
	// several rollouts, resumed or reverted, is counted once. Files without a
	// parseable id can't be told to belong together and count as-is.
	threadOf := func(f codex.RolloutFile) string {
		if id, ok := codex.SessionID(filepath.Base(f.Path)); ok {
			return id
		}
		return f.Name()
	}
	rollouts := map[string]int{}
	for _, f := range files {
		rollouts[threadOf(f)]++
	}

	// What a thread used is added up once all its rollouts are read. Nearly
	// every thread has just one: its lines aren't held any longer than that.
	out := map[string]Totals{}
	count := func(u codexUses) {
		for day, used := range u.byDay(window, prices, models) {
			acc := out[day]
			acc.add(used)
			out[day] = acc
		}
	}
	threads := map[string]codexUses{} // of those in several rollouts
	read := func(f codex.RolloutFile) error {
		u, err := codexRolloutUses(f)
		if err != nil {
			return err // unknown totals; callers keep daily null, not 0
		}
		if thread := threadOf(f); rollouts[thread] > 1 {
			threads[thread] = append(threads[thread], u...)
		} else {
			count(u)
		}
		return nil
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
		if err := read(f); err != nil {
			return nil, err
		}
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
		if errors.Is(err, codex.ErrNoRollout) {
			continue
		}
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
		if info.ModTime().Before(from) {
			bases = append(bases, f)
			continue
		}
		if err := read(f); err != nil {
			return nil, err
		}
	}
	// A thread resumed inside the window carries its cumulative forward from
	// an earlier file last written before the window opened, and one reverted
	// can repeat that file's responses: it holds what was already used. Only
	// files sharing an id used in the window matter, so only those are read: a
	// rollout written since the window opened may hold nothing of it.
	for _, f := range bases {
		if !threads[threadOf(f)].usedIn(from, to) {
			continue
		}
		if err := read(f); err != nil && !errors.Is(err, codex.ErrNoRollout) {
			return nil, err
		}
	}

	for _, u := range threads {
		count(u)
	}
	return out, nil
}

func plus(a, b codex.TokenUsage) codex.TokenUsage {
	return codex.TokenUsage{
		InputTokens:       a.InputTokens + b.InputTokens,
		CachedInputTokens: a.CachedInputTokens + b.CachedInputTokens,
		OutputTokens:      a.OutputTokens + b.OutputTokens,
		TotalTokens:       a.TotalTokens + b.TotalTokens,
	}
}

func minus(a, b codex.TokenUsage) codex.TokenUsage {
	return codex.TokenUsage{
		InputTokens:       a.InputTokens - b.InputTokens,
		CachedInputTokens: a.CachedInputTokens - b.CachedInputTokens,
		OutputTokens:      a.OutputTokens - b.OutputTokens,
		TotalTokens:       a.TotalTokens - b.TotalTokens,
	}
}

func clamp0(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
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
