// Package cache keeps tacho's state in the cache dir: the short-lived status
// cache shared by all renderers, the Claude snapshot, derived caches (daily
// history, session trees), the notification record, and the locks around
// them. Writes go through atomicfile (tmp-file + rename) so concurrent readers
// never see partial JSON.
package cache

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/kosako/tachograph/internal/atomicfile"
	"github.com/kosako/tachograph/internal/daily"
	"github.com/kosako/tachograph/internal/schema"
)

// StatusTTL is how long an assembled status document stays fresh.
const StatusTTL = 30 * time.Second

// statusClockSlack is how far after the time a status.json is read at it may
// have been modified (or a snapshot, or one of its windows, observed, #438)
// and still be served: the file system can have stamped it from a clock a tick
// ahead. Any further, the clock has been set back since the write, and the
// file's age can't be told (#415).
const statusClockSlack = 2 * time.Second

// readAt is the time a file is read at, which decides whether it is from the
// future: the readers of status.json and the snapshot take it from clock, once
// they have the file. Everything else — ages, maxAge, the day — goes by now,
// the time the run took as it started. A file another run wrote while this one
// was at work is after that now too, and past the slack would be thrown away
// with the newer reading in it (#595). A nil clock stands at now.
func readAt(clock func() time.Time, now time.Time) time.Time {
	if clock == nil {
		return now
	}
	return clock()
}

// SnapshotMaxAge is how long a statusline snapshot is still used. It carries
// rate limits and context the transcript route can't see. Once it goes stale
// by age (see schema.StaleAfter), its rate limits are still served as
// last-known values (marked stale), while its context and other session
// values are cleared: they describe a session it can no longer vouch for
// (#235). Served is not shown, though: within this retention a window's
// last-known value shows only until its reset time passes, and every view
// reads "--" after that (schema.ResetPassed, #374). Deliberately long:
// last-known limits beat no data.
const SnapshotMaxAge = 30 * 24 * time.Hour

type snapshotFile struct {
	SchemaVersion string `json:"schema_version"`
	// Root is the agent's config root the snapshot was observed from
	// (CLAUDE_CONFIG_DIR or its default). A reader working against another
	// root — a second profile on the same machine — must not take this
	// snapshot's session or limits for its own (#321).
	Root string `json:"root,omitempty"`
	// LimitsCollectedAt is when Limits were originally observed from a live
	// statusline payload. Re-saves that merely carry limits forward keep the
	// original time, so preserved limits age out from their real observation
	// instead of being re-stamped fresh on every rewrite (#186).
	LimitsCollectedAt *string `json:"limits_collected_at,omitempty"`
	schema.Tool
}

// Dir returns the cache directory, honoring TACHO_CACHE_DIR for tests
// and non-standard setups.
func Dir() (string, error) {
	if d := os.Getenv("TACHO_CACHE_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "tachograph"), nil
}

// statusFile is the TTL cache's on-disk form: the status document plus the
// config roots (by tool) it was assembled from, so a run against other roots
// — another profile on the same machine — doesn't take it for its own (#321).
type statusFile struct {
	Roots map[string]string `json:"roots,omitempty"`
	// DayStart and Day are the local day of the document's daily totals,
	// recorded at the write: when it began (RFC 3339) and its date, as the
	// totals key a day (daily.DayKey, #552).
	DayStart string `json:"day_start,omitempty"`
	Day      string `json:"day,omitempty"`
	schema.Status
}

// StatusState is what ReadStatus makes of status.json, as InspectStatus
// reports it.
type StatusState string

const (
	StatusFileMissing    StatusState = "missing"    // no status.json
	StatusFileUnreadable StatusState = "unreadable" // the file can't be read
	StatusFileExpired    StatusState = "expired"    // modified more than the TTL ago
	StatusFileFuture     StatusState = "future"     // modified after the time it is read at: the clock was set back (#415)
	StatusFileInvalid    StatusState = "invalid"    // not valid JSON
	StatusFileOldSchema  StatusState = "old_schema" // written under another schema version
	StatusFileOtherRoot  StatusState = "other_root" // assembled from other config roots (#321)
	StatusFileOtherDay   StatusState = "other_day"  // its local day isn't now's: another start or date, or none recorded (#552)
	StatusFileFresh      StatusState = "fresh"      // served
)

// StatusReport describes status.json as ReadStatus sees it.
type StatusReport struct {
	State StatusState
	// Err is why the file could not be read (StatusFileUnreadable).
	Err error
	// ModTime is the file's modification time, and ReadAt the time it was read
	// at (StatusFileFuture is about the two), set from StatusFileExpired on.
	ModTime time.Time
	ReadAt  time.Time
	// SchemaVersion is the schema the file was written under, set from
	// StatusFileOldSchema on.
	SchemaVersion string
	// Roots are the config roots (by tool) the file was assembled from, as
	// stored (empty when it records none), set from StatusFileOtherRoot on.
	Roots map[string]string
	// DayStart and Day are the document's local day, as stored (empty when
	// it records none), set from StatusFileOtherDay on.
	DayStart string
	Day      string
}

// InspectStatus reports what ReadStatus makes of status.json for ttl, now,
// clock, and roots. Both go through the same checks, so doctor says why the cache
// is not used exactly when the reader doesn't use it (#446, as #379 for the
// snapshot).
func InspectStatus(ttl time.Duration, now time.Time, clock func() time.Time, roots map[string]string) StatusReport {
	_, r := inspectStatus(ttl, now, clock, roots)
	return r
}

// inspectStatus reads status.json and judges it; the file is returned only
// when it is served. The age is checked before the content, so an expired
// file isn't read.
func inspectStatus(ttl time.Duration, now time.Time, clock func() time.Time, roots map[string]string) (*statusFile, StatusReport) {
	dir, err := Dir()
	if err != nil {
		return nil, StatusReport{State: StatusFileUnreadable, Err: err}
	}
	path := filepath.Join(dir, "status.json")
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, StatusReport{State: StatusFileMissing}
	}
	if err != nil {
		return nil, StatusReport{State: StatusFileUnreadable, Err: err}
	}
	r := StatusReport{ModTime: st.ModTime(), ReadAt: readAt(clock, now)}
	switch {
	case AfterClockSlack(st.ModTime(), r.ReadAt):
		// It would otherwise pass however old its document is, until the clock
		// caught up with it (#415).
		r.State = StatusFileFuture
		return nil, r
	case now.Sub(st.ModTime()) > ttl:
		r.State = StatusFileExpired
		return nil, r
	}
	b, err := os.ReadFile(path)
	if err != nil {
		r.State, r.Err = StatusFileUnreadable, err
		return nil, r
	}
	var f statusFile
	if json.Unmarshal(b, &f) != nil {
		r.State = StatusFileInvalid
		return nil, r
	}
	r.SchemaVersion = f.SchemaVersion
	if f.SchemaVersion != schema.Version {
		r.State = StatusFileOldSchema
		return nil, r
	}
	r.Roots = f.Roots
	if !sameRoots(f.Roots, roots) {
		r.State = StatusFileOtherRoot
		return nil, r
	}
	// The document's daily totals cover its local day from the start the
	// write recorded. Served once today has begun at another instant — after
	// midnight, or in a time zone whose day begins at another hour, though
	// the date and the offset may read the same — it would show another
	// day's totals as today's, and the history would count them twice (#552).
	// The date must match too: across the date line two days can begin at
	// the same instant (Pacific/Honolulu's 3rd and Pacific/Kiritimati's 4th),
	// and a total keyed by date (a Codex rollout counted on its folder's day)
	// would be another day's. A document that records no day can't be placed
	// on one, so it isn't served either.
	r.DayStart, r.Day = f.DayStart, f.Day
	if start, err := time.Parse(time.RFC3339, f.DayStart); err != nil || !start.Equal(daily.DayStart(now)) || f.Day != daily.DayKey(now) {
		r.State = StatusFileOtherDay
		return nil, r
	}
	r.State = StatusFileFresh
	return &f, r
}

// ReadStatus returns the cached status if its file is fresh — modified at most
// ttl ago, and not in the future (see readAt) — and it was assembled from the
// same config roots.
func ReadStatus(ttl time.Duration, now time.Time, clock func() time.Time, roots map[string]string) (*schema.Status, bool) {
	f, _ := inspectStatus(ttl, now, clock, roots)
	if f == nil {
		return nil, false
	}
	return &f.Status, true
}

// WriteStatus caches s as assembled from roots (by tool, see ReadStatus),
// with the start of the local day its daily totals cover: the day of its
// generated_at, by this run's time zone, as core counted them (#552).
func WriteStatus(s *schema.Status, roots map[string]string) error {
	f := statusFile{Roots: storedRoots(roots), Status: *s}
	if gen, err := time.Parse(time.RFC3339, s.GeneratedAt); err == nil {
		f.DayStart, f.Day = daily.DayStart(gen).Format(time.RFC3339), daily.DayKey(gen)
	}
	return writeJSON("status.json", f)
}

// WriteSnapshot persists a single tool's collected state outside the TTL
// cache. Used by `tacho statusline` to piggyback Claude Code's push so
// other renderers can show rate limits without a statusline stdin.
// limitsObserved is when t.Limits were originally observed: the oldest of
// their windows' observations, a window carried from a previous snapshot
// keeping its own. With no limits (or a zero time) the field stays unset.
// root is the config root the payload was observed from (#321).
func WriteSnapshot(t schema.Tool, limitsObserved time.Time, root string) error {
	f := snapshotFile{SchemaVersion: schema.Version, Tool: t}
	f.Root, _ = NormalizeRoot(root) // unresolvable roots are stored as none
	if len(t.Limits) > 0 && !limitsObserved.IsZero() {
		s := limitsObserved.Local().Format(time.RFC3339)
		f.LimitsCollectedAt = &s
	}
	return writeJSON("snapshot-"+t.Tool+".json", f)
}

// SnapshotState is what ReadSnapshot makes of a tool's snapshot file: served
// (fresh or stale) or, if not, why not. doctor reports it rather than judging
// the file by its modification time, which can't tell a snapshot written for
// another config dir or schema from one the readers use (#379).
type SnapshotState string

const (
	SnapshotMissing    SnapshotState = "missing"    // no snapshot file
	SnapshotUnreadable SnapshotState = "unreadable" // the file can't be read
	SnapshotInvalid    SnapshotState = "invalid"    // not valid JSON, or no valid collected_at
	SnapshotOldSchema  SnapshotState = "old_schema" // written under another schema version
	SnapshotOtherRoot  SnapshotState = "other_root" // observed from another config root (#321)
	SnapshotExpired    SnapshotState = "expired"    // collected more than maxAge ago
	SnapshotFuture     SnapshotState = "future"     // collected after the time it is read at: the clock was set back (#438)
	SnapshotStale      SnapshotState = "stale"      // served, marked stale
	SnapshotFresh      SnapshotState = "fresh"      // served as is
)

// SnapshotReport describes a tool's snapshot as ReadSnapshot sees it.
type SnapshotReport struct {
	State SnapshotState
	// Err is why the file could not be read (SnapshotUnreadable).
	Err error
	// SchemaVersion is the schema the snapshot was written under, set from
	// SnapshotOldSchema on.
	SchemaVersion string
	// Root is the config root the snapshot was observed from ("" when it
	// records none), set from SnapshotOtherRoot on.
	Root string
	// CollectedAt is when the snapshot was collected, set from
	// SnapshotExpired on.
	CollectedAt time.Time
	// ReadAt is the time it was read at, which all in it is judged by for being
	// from the future (readAt).
	ReadAt time.Time
}

// InspectSnapshot reports what ReadSnapshot makes of tool's snapshot for
// root at now and clock. Both go through the same checks, so doctor says why a
// snapshot is not used exactly when the readers don't use it (#379).
func InspectSnapshot(tool string, maxAge time.Duration, now time.Time, clock func() time.Time, root string) SnapshotReport {
	_, r := inspectSnapshot(tool, maxAge, now, clock, root)
	return r
}

// inspectSnapshot reads tool's snapshot and judges it for root at now. The
// snapshot is returned only when it is served: fresh, or stale by age
// (schema.StaleAfter) but within maxAge.
func inspectSnapshot(tool string, maxAge time.Duration, now time.Time, clock func() time.Time, root string) (*snapshotFile, SnapshotReport) {
	snap, r := readSnapshotFile(tool)
	r.ReadAt = readAt(clock, now)
	if snap == nil {
		return nil, r
	}
	r.Root = snap.Root
	if !sameRoot(snap.Root, root) {
		r.State = SnapshotOtherRoot
		return nil, r
	}
	if snap.CollectedAt == nil {
		r.State = SnapshotInvalid
		return nil, r
	}
	ts, err := time.Parse(time.RFC3339, *snap.CollectedAt)
	if err != nil {
		r.State = SnapshotInvalid
		return nil, r
	}
	r.CollectedAt = ts
	age := now.Sub(ts)
	switch {
	case AfterClockSlack(ts, r.ReadAt):
		// The clock was set back since the write, so the snapshot's age can't
		// be told and it would pass as fresh until the clock caught up (#438,
		// as #415 for status.json).
		r.State = SnapshotFuture
		return nil, r
	case age > maxAge:
		r.State = SnapshotExpired
		return nil, r
	case age > schema.StaleAfter(tool):
		r.State = SnapshotStale
	default:
		r.State = SnapshotFresh
	}
	return snap, r
}

// ReadSnapshot returns a tool snapshot no older than maxAge, with its
// stale flag recomputed against now. Rate limits age out separately, from
// their original observation time: a snapshot that preserved old limits
// shortly before its writer went quiet would otherwise keep showing them
// past the ceiling for up to another maxAge (#186). Only a snapshot observed
// from root is served (#321).
func ReadSnapshot(tool string, maxAge time.Duration, now time.Time, clock func() time.Time, root string) (*schema.Tool, bool) {
	snap, r := inspectSnapshot(tool, maxAge, now, clock, root)
	if snap == nil {
		return nil, false
	}
	t := snap.Tool
	t.Stale = r.State == SnapshotStale
	if len(t.Limits) > 0 {
		observed, ok := snap.limitsObservedAt()
		if !ok || AfterClockSlack(observed, r.ReadAt) || now.Sub(observed) > maxAge {
			t.Limits = nil
		} else {
			t.Limits = dropFutureLimits(t.Limits, r.ReadAt)
		}
	}
	return &t, true
}

// ReadSnapshotLimits returns the snapshot's rate limits together with the
// backend they were observed under and their original observation time, for
// callers merging them into a live payload's.
// maxAge is measured from that observation, so limits that are only being
// carried forward still age out (#186). Only a snapshot observed from root
// is consulted (#321). A snapshot collected beyond the clock slack in the
// future (see readAt) cannot carry limits forward (#508).
func ReadSnapshotLimits(tool string, maxAge time.Duration, now time.Time, clock func() time.Time, root string) ([]schema.Limit, string, time.Time, bool) {
	snap, _ := readSnapshotFile(tool)
	if snap == nil || !sameRoot(snap.Root, root) || len(snap.Limits) == 0 {
		return nil, "", time.Time{}, false
	}
	at := readAt(clock, now)
	if snap.CollectedAt != nil {
		if collected, err := time.Parse(time.RFC3339, *snap.CollectedAt); err == nil && AfterClockSlack(collected, at) {
			return nil, "", time.Time{}, false
		}
	}
	observed, ok := snap.limitsObservedAt()
	if !ok || AfterClockSlack(observed, at) || now.Sub(observed) > maxAge {
		return nil, "", time.Time{}, false
	}
	limits := dropFutureLimits(snap.Limits, at)
	if len(limits) == 0 {
		return nil, "", time.Time{}, false
	}
	return limits, snap.Backend, observed, true
}

// AfterClockSlack reports whether a timestamp is too far after now to trust,
// the clock having been set back since (#438): beyond the slack a file just
// written may carry. now is the time the timestamp is read at. The
// notification record uses it too (#553).
func AfterClockSlack(at, now time.Time) bool {
	return now.Sub(at) < -statusClockSlack
}

// dropFutureLimits leaves out the windows whose own observed_at is after now
// beyond the clock slack: carried forward, such a window would win every
// merge against the live payload's newer value (#438). A window without a
// readable observed_at is kept, judged by the snapshot's time as before.
func dropFutureLimits(limits []schema.Limit, now time.Time) []schema.Limit {
	var out []schema.Limit
	for _, l := range limits {
		if l.ObservedAt != nil {
			if ts, err := time.Parse(time.RFC3339Nano, *l.ObservedAt); err == nil && AfterClockSlack(ts, now) {
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

// NormalizeRoot is the form config roots are stored and compared in: the
// absolute, cleaned path, resolved against the current directory at the time
// (a relative CLAUDE_CONFIG_DIR names a different directory from a different
// cwd). ok is false for an empty root and for one that can't be made
// absolute (the current directory is gone): such a root is neither stored
// nor matched, so it can't be mistaken for another reader's.
func NormalizeRoot(root string) (string, bool) {
	if root == "" {
		return "", false
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	return abs, true
}

// sameRoot reports whether two config roots name the same directory. A root
// that doesn't normalize never matches: a snapshot written before the root
// was recorded carries none, as does a run whose root couldn't be resolved,
// and neither may be taken for a given profile's (#321).
func sameRoot(a, b string) bool {
	na, okA := NormalizeRoot(a)
	nb, okB := NormalizeRoot(b)
	return okA && okB && na == nb
}

// storedRoots is the form a cache file records the config roots (by tool)
// it was built from, for sameRoots to compare against a reader's.
func storedRoots(roots map[string]string) map[string]string {
	stored := map[string]string{}
	for tool, root := range roots {
		stored[tool], _ = NormalizeRoot(root) // unresolvable roots are stored as none
	}
	return stored
}

// sameRoots reports whether two root sets (by tool) name the same
// directories for the same tools; an empty set matches nothing.
func sameRoots(a, b map[string]string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for tool, root := range a {
		if other, ok := b[tool]; !ok || !sameRoot(root, other) {
			return false
		}
	}
	return true
}

// limitsObservedAt resolves when the snapshot's limits were originally
// observed: limits_collected_at, or collected_at for snapshots written
// before the field existed.
func (s *snapshotFile) limitsObservedAt() (time.Time, bool) {
	str := s.CollectedAt
	if s.LimitsCollectedAt != nil {
		str = s.LimitsCollectedAt
	}
	if str == nil {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339, *str)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

// readSnapshotFile reads tool's snapshot. When there is none to judge, it
// returns nil and why: missing, unreadable, invalid, or old_schema.
func readSnapshotFile(tool string) (*snapshotFile, SnapshotReport) {
	dir, err := Dir()
	if err != nil {
		return nil, SnapshotReport{State: SnapshotUnreadable, Err: err}
	}
	b, err := os.ReadFile(filepath.Join(dir, "snapshot-"+tool+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, SnapshotReport{State: SnapshotMissing}
	}
	if err != nil {
		return nil, SnapshotReport{State: SnapshotUnreadable, Err: err}
	}
	var snap snapshotFile
	if json.Unmarshal(b, &snap) != nil {
		return nil, SnapshotReport{State: SnapshotInvalid}
	}
	if snap.SchemaVersion != schema.Version {
		return nil, SnapshotReport{State: SnapshotOldSchema, SchemaVersion: snap.SchemaVersion}
	}
	return &snap, SnapshotReport{SchemaVersion: snap.SchemaVersion}
}

// ReadJSON decodes the named cache file into v. False when the file is
// missing or not valid JSON for v.
func ReadJSON(name string, v any) bool {
	dir, err := Dir()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// WriteJSON writes v as the named cache file, tmp-file + rename so
// concurrent readers never see partial JSON.
func WriteJSON(name string, v any) error {
	return writeJSON(name, v)
}

func writeJSON(name string, v any) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, name), b, 0o600)
}

// DailyHistoryEntry is one tool's figure for one closed day in the rolling
// history cache: Daily, or nil when the tool's logs could not be read at
// CheckedAt (the caller retries after a while instead of every tick).
type DailyHistoryEntry struct {
	Daily     *schema.Daily `json:"daily"`
	CheckedAt string        `json:"checked_at"` // RFC 3339
}

// dailyHistoryFile is the rolling cache of closed days behind the SwiftBar
// history rows (#243). It is derived data: every entry can be recomputed
// from the logs, it never holds more than the window's closed days, and it
// is dropped whole when its key (binary identity, schema, pricing override)
// changes or a reader works against other config roots — another profile's
// days are never served as this one's (#337, as for the TTL cache in #321).
// Days map a closed day, under the caller's key for it, to each tool's entry.
type dailyHistoryFile struct {
	SchemaVersion string                                  `json:"schema_version"`
	Key           string                                  `json:"key"`
	Roots         map[string]string                       `json:"roots,omitempty"`
	Days          map[string]map[string]DailyHistoryEntry `json:"days"`
}

// ReadDailyHistory returns the cached closed days when the file exists and
// was written under the same key, schema version, and config roots (by
// tool); otherwise nothing.
func ReadDailyHistory(key string, roots map[string]string) (map[string]map[string]DailyHistoryEntry, bool) {
	dir, err := Dir()
	if err != nil {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(dir, "daily-history.json"))
	if err != nil {
		return nil, false
	}
	var f dailyHistoryFile
	if json.Unmarshal(b, &f) != nil || f.SchemaVersion != schema.Version || f.Key != key || !sameRoots(f.Roots, roots) || f.Days == nil {
		return nil, false
	}
	return f.Days, true
}

// WriteDailyHistory replaces the cached closed days under key, as computed
// from roots (by tool, see ReadDailyHistory).
func WriteDailyHistory(key string, roots map[string]string, days map[string]map[string]DailyHistoryEntry) error {
	return writeJSON("daily-history.json", dailyHistoryFile{SchemaVersion: schema.Version, Key: key, Roots: storedRoots(roots), Days: days})
}

// SessionTreeCache persists, for one Claude session tree, what
// daily.ClaudeSessionTree needs from its transcripts last written before
// today (an opaque blob per file, daily.TreeFileCache), so the statusline
// doesn't re-read a long session's finished subagents on every call (#262).
// One small file per session tree; entries are keyed by path and invalidated
// by size or mtime, and the whole file by the schema version.
type SessionTreeCache struct {
	name    string
	entries map[string]sessionTreeEntry
	dirty   bool            // Put changed entries: write on Save
	used    bool            // Get hit: keep the file from looking unused
	seen    map[string]bool // paths asked about this run; others are gone
}

type sessionTreeEntry struct {
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // unix nanoseconds
	Data  []byte `json:"data"`  // base64 in the file
}

type sessionTreeFile struct {
	SchemaVersion string                      `json:"schema_version"`
	Entries       map[string]sessionTreeEntry `json:"entries"`
}

// sessionTreeMaxAge is how long an unused session-tree cache file is kept.
const sessionTreeMaxAge = 30 * 24 * time.Hour

// OpenSessionTree loads the cache for the session tree rooted at sessionDir
// (the main transcript's path without ".jsonl"). A missing, unreadable, or
// older-schema file starts empty.
func OpenSessionTree(sessionDir string) *SessionTreeCache {
	sum := sha256.Sum256([]byte(sessionDir))
	c := &SessionTreeCache{
		name:    fmt.Sprintf("session-tree-%x.json", sum[:8]),
		entries: map[string]sessionTreeEntry{},
		seen:    map[string]bool{},
	}
	var f sessionTreeFile
	if ReadJSON(c.name, &f) && f.SchemaVersion == schema.Version && f.Entries != nil {
		c.entries = f.Entries
	}
	return c
}

// Get returns the cached blob for path while its size and mtime match.
func (c *SessionTreeCache) Get(path string, size int64, mtime time.Time) ([]byte, bool) {
	c.seen[path] = true
	e, ok := c.entries[path]
	if !ok || e.Size != size || e.MTime != mtime.UnixNano() {
		return nil, false
	}
	c.used = true
	return e.Data, true
}

// Put records path's blob for its current size and mtime.
func (c *SessionTreeCache) Put(path string, size int64, mtime time.Time, data []byte) {
	c.seen[path] = true
	c.entries[path] = sessionTreeEntry{Size: size, MTime: mtime.UnixNano(), Data: data}
	c.dirty = true
}

// Save writes the cache when Put changed it — or, when it was only read,
// rewrites it at most daily so an active tree's cache isn't taken for unused —
// and removes other session-tree cache files unused for sessionTreeMaxAge.
// Entries for paths not asked about this run (deleted transcripts, or ones
// now written today and read live) are dropped. The daily refresh goes
// through WriteJSON's replace, not a touch of the file's times, which would
// follow a link planted in its place (#448; the cache never writes through
// a link, #413).
func (c *SessionTreeCache) Save(now time.Time) error {
	dir, err := Dir()
	if err != nil {
		return nil
	}
	for p := range c.entries {
		if !c.seen[p] {
			delete(c.entries, p)
			c.dirty = true
		}
	}
	if !c.dirty {
		if !c.used {
			return nil
		}
		info, err := os.Lstat(filepath.Join(dir, c.name))
		if err != nil || now.Sub(info.ModTime()) <= 24*time.Hour {
			return nil
		}
	}
	if err := WriteJSON(c.name, sessionTreeFile{SchemaVersion: schema.Version, Entries: c.entries}); err != nil {
		return err
	}
	c.dirty = false
	old, _ := filepath.Glob(filepath.Join(dir, "session-tree-*.json"))
	for _, p := range old {
		if filepath.Base(p) == c.name {
			continue
		}
		if info, err := os.Stat(p); err == nil && now.Sub(info.ModTime()) > sessionTreeMaxAge {
			_ = os.Remove(p)
		}
	}
	return nil
}
