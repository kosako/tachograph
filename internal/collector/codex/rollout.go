// Rollout discovery and event parsing shared by this collector and
// internal/daily. The on-disk rollout layout and format are an external
// contract owned by Codex CLI, so where rollouts live, their event envelope,
// payload shapes, and session-id rule live here in one place.

package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kosako/tachograph/internal/agentpath"
	"github.com/kosako/tachograph/internal/zst"
)

// SessionsDir is the directory holding the rollouts under the Codex home:
// sessions/YYYY/MM/DD/<rollout>.jsonl, each rollout in the directory of the
// day its session started, however long the session runs (#133, #188).
func SessionsDir(root string) string {
	return filepath.Join(root, "sessions")
}

// DayDir is the directory under sessions (SessionsDir) holding the rollouts
// of the sessions started on d's date: the same path ListRollouts reports as
// a RolloutFile's Day.
func DayDir(sessions string, d time.Time) string {
	return filepath.Join(sessions, d.Format("2006"), d.Format("01"), d.Format("02"))
}

// ArchivedDir is the directory under the Codex home to which archiving a
// thread moves its rollouts, without the day directories.
func ArchivedDir(root string) string {
	return filepath.Join(root, "archived_sessions")
}

// RolloutFile is one rollout found by ListRollouts or ListAllRollouts: its
// path, the YYYY/MM/DD directory holding it, and its mtime (zero when it
// couldn't be read). An archived rollout's Day is the directory that held it
// before, which its name tells.
type RolloutFile struct {
	Path string
	Day  string
	Mod  time.Time
}

// compressedExt is what Codex adds to a rollout's name when it compresses it
// (with Zstandard, in place, keeping its mtime). To write to one again it puts
// the plain file back first.
const compressedExt = ".zst"

// CompressedAfter is how long after a rollout's last write Codex compresses
// it, so a compressed one's mtime is at least that long ago.
const CompressedAfter = 7 * 24 * time.Hour

// Compressed reports whether the rollout was listed as a compressed one.
func (f RolloutFile) Compressed() bool {
	return filepath.Ext(f.Path) == compressedExt
}

// Name is the rollout's name whether or not it is compressed or archived: the
// path it has as a plain file in its day directory.
func (f RolloutFile) Name() string {
	return filepath.Join(f.Day, filepath.Base(strings.TrimSuffix(f.Path, compressedExt)))
}

// places are the paths at which the rollout can be: Codex can compress or
// archive it, or undo either, at any time. The plain file goes before the
// compressed one wherever they are, as in ListAllRollouts. A file whose name
// doesn't tell its day is never archived (archivedFrom).
func (f RolloutFile) places() []string {
	name := f.Name()
	sessions := filepath.Join(f.Day, "..", "..", "..")
	if archivedFrom(sessions, filepath.Base(name)) != f.Day {
		return []string{name, name + compressedExt}
	}
	archived := filepath.Join(ArchivedDir(filepath.Dir(sessions)), filepath.Base(name))
	return []string{name, archived, name + compressedExt, archived + compressedExt}
}

// startLayout is how a rollout's name tells when it was started, in local time:
// rollout-<start time>-<thread id>.jsonl.
const startLayout = "2006-01-02T15-04-05"

// Started is when the rollout was started, as its name tells.
func (f RolloutFile) Started() (time.Time, bool) {
	name, ok := strings.CutPrefix(filepath.Base(f.Path), "rollout-")
	if !ok || len(name) < len(startLayout) {
		return time.Time{}, false
	}
	at, err := time.ParseInLocation(startLayout, name[:len(startLayout)], time.Local)
	return at, err == nil
}

// archivedFrom is the day directory under sessions that held the archived
// rollout name, which its name tells: rollout-<start time>-<thread id>.jsonl,
// or with _<rollout id> after the thread's. It is "" for another name: Codex
// archives no such file.
func archivedFrom(sessions, name string) string {
	name = strings.TrimSuffix(strings.TrimSuffix(name, compressedExt), ".jsonl")
	name, ok := strings.CutPrefix(name, "rollout-")
	if !ok || len(name) <= len(startLayout) || name[len(startLayout)] != '-' {
		return ""
	}
	start, err := time.Parse(startLayout, name[:len(startLayout)])
	thread, rollout, two := strings.Cut(name[len(startLayout)+1:], "_")
	if err != nil || !isUUID(thread) || two && !isUUID(rollout) {
		return ""
	}
	return DayDir(sessions, start)
}

// ErrNoRollout is the error for a directory named like a rollout.
var ErrNoRollout = errors.New("a directory, not a rollout")

// lookAt is os.Stat of a path at which a rollout can be. Nothing there is
// fs.ErrNotExist, and a directory is ErrNoRollout: neither can stand for a
// rollout. Anything else that can't be read as a file, like a link that leads
// nowhere or to a directory, can, so it is a failure of its own. A pipe is one
// too, which os.Open would wait on.
func lookAt(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err == nil && info.IsDir() {
		return nil, &fs.PathError{Op: "stat", Path: path, Err: ErrNoRollout}
	}
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		if info, err = os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			err = &fs.PathError{Op: "stat", Path: path, Err: errors.New("a link that leads nowhere")}
		}
	}
	if err == nil && info.Mode()&(fs.ModeDir|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice) != 0 {
		err = &fs.PathError{Op: "stat", Path: path, Err: errors.New("not a file")}
	}
	return info, err
}

// openAt is os.Open of a path at which a rollout can be (lookAt).
func openAt(path string) (*os.File, error) {
	if _, err := lookAt(path); err != nil {
		return nil, err
	}
	return os.Open(path)
}

// lookAt is lookAt of one of the rollout's places. A day directory the listing
// doesn't go into holds no rollout: what is in there is a copy someone keeps,
// say, and a file in its place isn't one that can't be read (#640).
//
// The listing has just been to the day directory of a rollout it found there,
// so only an archived one's is looked at, and only when something is in the way.
func (f RolloutFile) lookAt(path string) (fs.FileInfo, error) {
	info, err := lookAt(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNoRollout) {
		return info, err
	}
	if filepath.Dir(path) == f.Day && filepath.Dir(f.Path) != f.Day && passedOver(f.Day) {
		return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
	}
	return info, err
}

// passedOver reports whether walkDays leaves out the day directory: it, its
// month, or its year is there without being a directory, like a link to one.
// What can't be told isn't left out.
func passedOver(day string) bool {
	month := filepath.Dir(day)
	for _, dir := range []string{filepath.Dir(month), month, day} {
		info, err := os.Lstat(dir)
		if err != nil {
			return false
		}
		if !info.IsDir() {
			return true
		}
	}
	return false
}

// Stat is os.Stat of the rollout, wherever it is by now.
func (f RolloutFile) Stat() (info os.FileInfo, err error) {
	_, err = f.find(func(path string) (err error) {
		info, err = f.lookAt(path)
		return err
	})
	return info, err
}

// Open opens the rollout, wherever it is by now, to read its lines: a
// compressed one is decompressed on the way.
func (f RolloutFile) Open() (io.ReadCloser, error) {
	var file *os.File
	path, err := f.find(func(path string) (err error) {
		if _, err = f.lookAt(path); err == nil {
			file, err = os.Open(path)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if filepath.Ext(path) != compressedExt {
		return file, nil
	}
	info, err := file.Stat()
	if err == nil {
		var r io.Reader
		if r, err = zst.NewReader(file, info.Size()); err == nil {
			return struct {
				io.Reader
				io.Closer
			}{r, file}, nil
		}
	}
	file.Close()
	return nil, err
}

// find calls try, which looks at the path with f.lookAt, with each of the
// rollout's places until there is something at one that can stand for it, and
// returns that path. The error is the one for the path the rollout was listed
// at when it is at none.
func (f RolloutFile) find(try func(path string) error) (string, error) {
	var gone error
	for _, path := range f.places() {
		err := try(path)
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrNoRollout) {
			return path, err
		}
		if gone == nil || path == f.Path {
			gone = err
		}
	}
	return "", gone
}

// ListRollouts lists every rollout under sessions/YYYY/MM/DD — each
// non-directory .jsonl entry of a day directory — in directory-name order.
// Other entries at any level are skipped, the compressed rollouts among them:
// the current session and the limits are never in one (ListAllRollouts lists
// those too). A missing sessions directory means no rollouts yet, not a
// failure.
//
// A failure doesn't stop the walk: a directory that can't be listed is
// skipped whole, and an entry whose mtime can't be read stays listed with a
// zero mtime. err is the first such failure — the first one other than an
// entry removed while listing (fs.ErrNotExist) when there is one, so a later
// unreadable directory isn't hidden behind a vanished one (#437) — and what it
// means is the caller's call: the collector still picks from what was listed,
// while daily takes any gap as unknown totals (#187).
func ListRollouts(sessions string) (files []RolloutFile, err error) {
	var failed firstError
	walkDays(sessions, failed.add, func(day string, entries []fs.DirEntry) {
		for _, e := range entries {
			if filepath.Ext(e.Name()) != ".jsonl" {
				continue
			}
			var mod time.Time
			if info, err := e.Info(); err != nil {
				failed.add(err)
			} else if info.IsDir() {
				continue
			} else {
				mod = info.ModTime()
			}
			files = append(files, RolloutFile{filepath.Join(day, e.Name()), day, mod})
		}
	})
	return files, failed.err
}

// ListAllRollouts lists every rollout under the Codex home root once: the
// plain ones ListRollouts lists, the compressed, and the archived of either
// kind. Of a rollout that is there twice, as it is while Codex compresses it
// or puts it back, the plain file is listed. Failures are ListRollouts', save
// that a rollout moved while listing is followed to where it went.
//
// Compressed rollouts pile up for as long as Codex is used, so they are looked
// at only if statCompressed is set. Otherwise their mtime is zero, and one can
// be a directory with such a name, which the caller is to leave out.
func ListAllRollouts(root string, statCompressed bool) (files []RolloutFile, err error) {
	var failed firstError
	index := map[string]int{} // into files, by Name
	add := func(dir string, e fs.DirEntry, day string) {
		if filepath.Ext(strings.TrimSuffix(e.Name(), compressedExt)) != ".jsonl" {
			return
		}
		f := RolloutFile{Path: filepath.Join(dir, e.Name()), Day: day}
		name := f.Name()
		i, listed := index[name]
		if listed && (f.Compressed() || !files[i].Compressed()) {
			return
		}
		if statCompressed || !f.Compressed() {
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				info, err = f.Stat()
			}
			if err != nil {
				failed.add(err)
			} else if info.IsDir() {
				return
			} else {
				f.Mod = info.ModTime()
			}
		}
		if listed {
			files[i] = f
			return
		}
		index[name] = len(files)
		files = append(files, f)
	}
	sessions := SessionsDir(root)
	listArchived := func() []fs.DirEntry {
		entries, err := ListDir(ArchivedDir(root))
		if err != nil {
			failed.add(err)
		}
		return entries
	}
	// Before the sessions and after: a rollout taken out of the archive while
	// they are listed is found the first time, and one archived the second.
	before := listArchived()
	walkDays(sessions, failed.add, func(day string, entries []fs.DirEntry) {
		for _, e := range entries {
			add(day, e, day)
		}
	})
	for _, e := range append(listArchived(), before...) {
		if day := archivedFrom(sessions, e.Name()); day != "" {
			add(ArchivedDir(root), e, day)
		}
	}
	return files, failed.err
}

// ListDir lists a directory of rollouts: a day's or the archive.
func ListDir(dir string) ([]fs.DirEntry, error) {
	return listDir(dir, readRollouts)
}

// listDir lists with read a directory Codex makes when it first needs it. Its
// not being there is an empty one, not a failure; its being there without being
// a directory that can be listed is one, also where read takes that for its
// absence: a dangling link does, at dir or above it, and on Windows a file.
func listDir(dir string, read func(string) ([]fs.DirEntry, error)) ([]fs.DirEntry, error) {
	entries, err := read(dir)
	if !errors.Is(err, fs.ErrNotExist) {
		return entries, err
	}
	if agentpath.Absent(dir) {
		return nil, nil
	}
	// Made since then, or no directory.
	entries, err = read(dir)
	if errors.Is(err, fs.ErrNotExist) {
		err = &fs.PathError{Op: "list", Path: dir, Err: errors.New("not a directory, or behind a link that leads nowhere")}
	}
	return entries, err
}

// firstError keeps the first failure of a listing: the first one other than a
// removed entry (fs.ErrNotExist) when there is one.
type firstError struct{ err error }

func (f *firstError) add(err error) {
	if f.err == nil || (errors.Is(f.err, fs.ErrNotExist) && !errors.Is(err, fs.ErrNotExist)) {
		f.err = err
	}
}

// walkDays calls fn with every day directory under sessions and its entries.
// What can't be listed goes to fail.
//
// sessions, like the archive, can be a link to where the rollouts are. Below
// it links aren't followed, as Codex's own walk doesn't, and are no failure: a
// year linked away, or whose link leads nowhere by now, is left out like
// anything else that isn't Codex's layout, and the rest counts.
func walkDays(sessions string, fail func(error), fn func(day string, entries []fs.DirEntry)) {
	years, err := listDir(sessions, readDir)
	if err != nil {
		fail(err)
		return
	}
	for _, y := range years {
		if !y.IsDir() {
			continue
		}
		for _, month := range subdirs(filepath.Join(sessions, y.Name()), fail) {
			for _, day := range subdirs(month, fail) {
				entries, err := readRollouts(day)
				if err != nil {
					fail(err)
					continue
				}
				fn(day, entries)
			}
		}
	}
}

// readDir lists the directories above the rollouts, and readRollouts those
// that hold them; tests replace them to fail chosen directories in a chosen
// way.
var (
	readDir      = os.ReadDir
	readRollouts = readNames
)

// readNames is os.ReadDir without a look at the entries, of which it takes one
// on a file system that doesn't tell what they are along with their names.
// Windows tells all there is to know, and that is kept.
func readNames(dir string) ([]fs.DirEntry, error) {
	if runtime.GOOS == "windows" {
		return os.ReadDir(dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() { // os.Open waits on a pipe
		return nil, &fs.PathError{Op: "readdir", Path: dir, Err: errors.New("not a directory")}
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	slices.Sort(names)
	entries := make([]fs.DirEntry, len(names))
	for i, name := range names {
		entries[i] = nameEntry{dir, name}
	}
	return entries, err
}

// nameEntry is an entry of which only the name is known: the rest is looked up
// each time it is asked for.
type nameEntry struct{ dir, name string }

func (e nameEntry) Name() string               { return e.name }
func (e nameEntry) Info() (fs.FileInfo, error) { return os.Lstat(filepath.Join(e.dir, e.name)) }
func (e nameEntry) IsDir() bool                { return e.Type().IsDir() }

func (e nameEntry) Type() fs.FileMode {
	info, err := e.Info()
	if err != nil {
		return fs.ModeIrregular
	}
	return info.Mode().Type()
}

// subdirs lists dir's immediate subdirectories in name order. A directory
// that can't be listed goes to fail and yields none — not the part ReadDir
// read before failing.
func subdirs(dir string, fail func(error)) []string {
	entries, err := readDir(dir)
	if err != nil {
		fail(err)
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// Event is one rollout line's envelope.
type Event struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// ParseEvent decodes one rollout line. ok is false for blank or non-JSON
// lines.
func ParseEvent(line []byte) (Event, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return Event{}, false
	}
	var ev Event
	if json.Unmarshal(line, &ev) != nil {
		return Event{}, false
	}
	return ev, true
}

// TokenCount decodes the payload of an event_msg/token_count event; nil for
// any other event.
func (e Event) TokenCount() *TokenCount {
	if e.Type != "event_msg" {
		return nil
	}
	var p TokenCount
	if json.Unmarshal(e.Payload, &p) != nil || p.Type != "token_count" {
		return nil
	}
	p.timestamp = e.Timestamp
	return &p
}

// TurnContext decodes the payload of a turn_context event; nil for any other
// event.
func (e Event) TurnContext() *TurnContext {
	if e.Type != "turn_context" {
		return nil
	}
	var p TurnContext
	if json.Unmarshal(e.Payload, &p) != nil {
		return nil
	}
	return &p
}

// UsageRecord decodes the payload of a token_usage_record; nil for any other
// event, and for one without usage.
func (e Event) UsageRecord() *UsageRecord {
	if e.Type != "token_usage_record" {
		return nil
	}
	var p UsageRecord
	if json.Unmarshal(e.Payload, &p) != nil || p.Usage == nil {
		return nil
	}
	return &p
}

// SessionMeta decodes the payload of a session_meta event; nil for any other
// event.
func (e Event) SessionMeta() *SessionMeta {
	if e.Type != "session_meta" {
		return nil
	}
	var p SessionMeta
	if json.Unmarshal(e.Payload, &p) != nil {
		return nil
	}
	return &p
}

// Turn decodes the payload of an event_msg that starts or ends a turn; nil for
// any other event.
func (e Event) Turn() *Turn {
	if e.Type != "event_msg" {
		return nil
	}
	var p Turn
	if json.Unmarshal(e.Payload, &p) != nil || p.Type != "task_started" && p.Type != "task_complete" && p.Type != "turn_aborted" {
		return nil
	}
	return &p
}

// TurnID is a turn's id; empty if it isn't text, which leaves the rest of its
// event readable.
type TurnID string

func (id *TurnID) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) != nil {
		s = ""
	}
	*id = TurnID(s)
	return nil
}

// Turn is the payload of a task_started, task_complete, or turn_aborted event.
// Its times, in Unix seconds, are the turn's own, unlike the envelope's: in a
// rollout with another thread's lines, that is when they were copied.
type Turn struct {
	Type        string `json:"type"`
	TurnID      TurnID `json:"turn_id"`
	StartedAt   *int64 `json:"started_at"`
	CompletedAt *int64 `json:"completed_at"`
}

// Started is when the turn started, for the event that tells its start.
func (t *Turn) Started() (at time.Time, ok bool) {
	if t.Type != "task_started" || t.StartedAt == nil {
		return time.Time{}, false
	}
	return time.Unix(*t.StartedAt, 0), true
}

// Ended is when the turn ended, for an event that tells its end.
func (t *Turn) Ended() (at time.Time, ok bool) {
	if t.Type == "task_started" || t.CompletedAt == nil {
		return time.Time{}, false
	}
	return time.Unix(*t.CompletedAt, 0), true
}

// UsageRecord is a token_usage_record's payload: one response's own usage,
// which Codex 0.153 and later write for every response. ThreadID is the thread
// that asked for it: a rollout can hold copies of another thread's. Model is
// missing from the records of some versions. The thread_token_usage beside it
// starts from the history the thread goes on from, like total_token_usage.
type UsageRecord struct {
	ThreadID   string      `json:"thread_id"`
	ResponseID string      `json:"response_id"`
	Model      string      `json:"model"`
	Usage      *TokenUsage `json:"usage"`
}

// SessionMeta is a session_meta's payload, a rollout's first line: when the
// thread was made and where its history comes from.
type SessionMeta struct {
	Timestamp      string           `json:"timestamp"`
	ForkedFromID   string           `json:"forked_from_id"`
	ParentThreadID string           `json:"parent_thread_id"`
	HistoryBase    *json.RawMessage `json:"history_base"`
}

// Continues reports whether the rollout can go on from the history of another
// (a fork's, a subagent's, or a reverted thread's), whose cumulative usage its
// own then starts from.
func (m *SessionMeta) Continues() bool {
	return m != nil && (m.ForkedFromID != "" || m.ParentThreadID != "" || m.HistoryBase != nil)
}

// TokenCount is a token_count event's payload: cumulative usage plus the
// account-global rate limits as of that turn.
type TokenCount struct {
	timestamp string // envelope timestamp, stamped by Event.TokenCount
	Type      string `json:"type"`
	Info      *struct {
		TotalTokenUsage    *TokenUsage `json:"total_token_usage"`
		LastTokenUsage     *TokenUsage `json:"last_token_usage"`
		ModelContextWindow *int64      `json:"model_context_window"`
	} `json:"info"`
	RateLimits *struct {
		// LimitID names the limit bucket the token_count reports. Codex
		// writes one token_count per bucket: "codex" is the account's own
		// windows; others ("premium", model-specific ones like
		// "codex_bengalfox") can follow it in the same turn. Empty on
		// token_counts from Codex versions that predate buckets (#258).
		LimitID   string    `json:"limit_id"`
		Primary   *rlWindow `json:"primary"`
		Secondary *rlWindow `json:"secondary"`
		Credits   any       `json:"credits"`
		PlanType  *string   `json:"plan_type"`
	} `json:"rate_limits"`
}

// TokenUsage is one token-usage figure of a token_count event. Whether it is
// cumulative depends on the field holding it: TotalTokenUsage is the running
// per-session total, LastTokenUsage the latest request's.
type TokenUsage struct {
	InputTokens       int64 `json:"input_tokens"`
	CachedInputTokens int64 `json:"cached_input_tokens"`
	OutputTokens      int64 `json:"output_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
}

type rlWindow struct {
	UsedPercent   *float64 `json:"used_percent"`   // nullable: absent means unknown, not 0 (#322)
	WindowMinutes *int     `json:"window_minutes"` // nullable, likewise (#600)
	ResetsAt      int64    `json:"resets_at"`      // epoch seconds
}

// Usable reports whether the token_count carries anything a renderer can
// show: usage info, a rate-limit window, a plan, or a credits balance.
// Codex also writes an empty token_count (info null, no windows)
// when a request is refused for a hit usage limit; selecting it as current
// would mask the last valid session's limits at exactly the moment they
// matter most (#205).
func (tc *TokenCount) Usable() bool {
	if i := tc.Info; i != nil &&
		(i.TotalTokenUsage != nil || i.LastTokenUsage != nil || i.ModelContextWindow != nil) {
		return true
	}
	return tc.AccountLimits()
}

// AccountLimits reports whether the token_count carries the account's rate
// limits: a window, a plan, or a credits balance from the "codex" bucket (or
// a pre-bucket token_count without limit_id). Other buckets are not the
// account's windows — taking limits from a "premium" token_count (no
// windows) blanked them, and a model-specific bucket would stand in for the
// account's weekly window (#258).
func (tc *TokenCount) AccountLimits() bool {
	rl := tc.RateLimits
	if rl == nil || (rl.LimitID != "" && rl.LimitID != "codex") {
		return false
	}
	if rl.Primary != nil || rl.Secondary != nil || rl.PlanType != nil {
		return true
	}
	_, ok := creditsBalance(rl.Credits)
	return ok
}

// accountWindows reports whether the token_count carries a window of the
// account's rate limits, which AccountLimits doesn't promise.
func (tc *TokenCount) accountWindows() bool {
	return tc.AccountLimits() && (tc.RateLimits.Primary != nil || tc.RateLimits.Secondary != nil)
}

// creditsBalance returns the balance a rate_limits.credits value carries.
// Current Codex writes an object — {"has_credits", "unlimited", "balance"},
// with the balance as a decimal string — while older versions wrote a plain
// number, which is still read. ok is false when there is no finite balance
// to show: a plan without credits, unlimited credits, a missing or
// non-boolean has_credits / unlimited, or a missing or unparsable balance
// (#267). The has_credits:false object on the empty
// token_count of a refused run (#205) therefore keeps it unusable.
func creditsBalance(v any) (balance float64, ok bool) {
	switch c := v.(type) {
	case float64:
		return c, true
	case map[string]any:
		// Both flags must be explicit booleans: a missing or mistyped
		// unlimited must not read as "limited" and surface a balance.
		has, hasOK := c["has_credits"].(bool)
		unlimited, unlimitedOK := c["unlimited"].(bool)
		s, isStr := c["balance"].(string)
		if !hasOK || !has || !unlimitedOK || unlimited || !isStr {
			return 0, false
		}
		// ParseFloat accepts "NaN" / "Inf", which encoding/json can't emit.
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

// TurnContext is a turn_context event's payload (emitted at turn start).
type TurnContext struct {
	CWD    string `json:"cwd"`
	Model  string `json:"model"`
	TurnID TurnID `json:"turn_id"`
}

// SessionID returns the session UUID embedded in a rollout filename
// (rollout-<ISO-ts>-<uuid>.jsonl, with .zst after it once compressed); ok is
// false when the name carries none. Callers dedup resumed sessions with it: a
// session that resumed into a second rollout keeps the same UUID. A thread
// taken back to an earlier turn goes on in a rollout of its own, whose name has
// that rollout's id after the thread's: <uuid>_<uuid>.
func SessionID(path string) (id string, ok bool) {
	name, ok := strings.CutSuffix(strings.TrimSuffix(path, compressedExt), ".jsonl")
	if !ok {
		return "", false
	}
	id, ok = trailingUUID(name)
	if !ok {
		return "", false
	}
	if thread, ok := trailingUUID(strings.TrimSuffix(name, "_"+id)); ok {
		return thread, true
	}
	return id, true
}

// trailingUUID returns the UUID name ends with.
func trailingUUID(name string) (id string, ok bool) {
	if len(name) < uuidLen {
		return "", false
	}
	id = name[len(name)-uuidLen:]
	return id, isUUID(id)
}

// isUUID reports whether s is a UUID as Codex writes it. By hand and not with
// a regexp: a short window's totals ask for the id of every compressed rollout
// there is.
func isUUID(s string) bool {
	if len(s) != uuidLen {
		return false
	}
	for i, c := range []byte(s) {
		ok := '0' <= c && c <= '9' || 'a' <= c && c <= 'f'
		if i == 8 || i == 13 || i == 18 || i == 23 {
			ok = c == '-'
		}
		if !ok {
			return false
		}
	}
	return true
}

const uuidLen = 36 // 8-4-4-4-12
