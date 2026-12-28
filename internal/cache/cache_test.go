package cache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// snapRoot stands in for the config root snapshots are observed from, and
// testRoots for the roots a status document is assembled from (#321).
const snapRoot = "/profiles/a"

var testRoots = map[string]string{schema.ToolClaudeCode: snapRoot, schema.ToolCodex: "/profiles/codex"}

func setCacheDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TACHO_CACHE_DIR", dir)
	return dir
}

// stampStatus sets the status.json in dir as modified at at. A test that
// reads at a now it took before writing needs it: on a busy machine the write
// can land more than schema.ClockSlack after that now, and ReadStatus refuses
// such a file as one from the future (#415, #539, #559).
func stampStatus(t *testing.T, dir string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(filepath.Join(dir, "status.json"), at, at); err != nil {
		t.Fatal(err)
	}
}

func TestStatusRoundTripAndTTL(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now()

	if _, ok := ReadStatus(StatusTTL, now, nil, testRoots); ok {
		t.Fatal("ReadStatus hit on empty cache")
	}
	s := &schema.Status{SchemaVersion: schema.Version, GeneratedAt: now.Format(time.RFC3339)}
	if err := WriteStatus(s, testRoots); err != nil {
		t.Fatal(err)
	}
	stampStatus(t, dir, now)
	got, ok := ReadStatus(StatusTTL, now, nil, testRoots)
	if !ok || got.GeneratedAt != s.GeneratedAt {
		t.Fatalf("ReadStatus = %+v, %v", got, ok)
	}

	// Age the file past the TTL.
	old := now.Add(-StatusTTL - time.Second)
	path := filepath.Join(dir, "status.json")
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadStatus(StatusTTL, now, nil, testRoots); ok {
		t.Error("ReadStatus hit on expired cache")
	}
}

// A document whose local day began at another instant than now's isn't
// served, however fresh its file: its daily totals are that day's (#552).
// WriteStatus records the day start from generated_at by the writer's zone;
// a document without one (generated_at missing or not a time) isn't served
// either, and InspectStatus says why. The day starts are compared as
// instants, so the same start written at another offset still serves.
func TestReadStatusOnAnotherDay(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Date(2026, 7, 4, 0, 0, 5, 0, time.Local)
	today := time.Date(2026, 7, 4, 0, 0, 0, 0, time.Local)
	write := func(generated string) func() {
		return func() {
			if err := WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: generated}, testRoots); err != nil {
				t.Fatal(err)
			}
		}
	}
	raw := func(dayStart string) func() {
		return func() {
			b, _ := json.Marshal(map[string]any{
				"schema_version": schema.Version, "generated_at": now.Format(time.RFC3339), "day_start": dayStart, "day": "2026-07-04",
				"roots": map[string]string{schema.ToolClaudeCode: snapRoot, schema.ToolCodex: "/profiles/codex"},
			})
			if err := os.WriteFile(filepath.Join(dir, "status.json"), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name  string
		write func()
		hit   bool
	}{
		{"generated 23:59:50 the day before", write(now.Add(-15 * time.Second).Format(time.RFC3339)), false},
		{"generated 00:00:00 today", write(today.Format(time.RFC3339)), true},
		{"generated_at not a time", write("not a time"), false},
		{"no generated_at", write(""), false},
		{"today's start written in UTC", raw(today.UTC().Format(time.RFC3339)), true},
		{"a day that began an hour later", raw(today.Add(time.Hour).Format(time.RFC3339)), false},
		{"today's start with another date", func() {
			raw(today.Format(time.RFC3339))()
			b, _ := os.ReadFile(filepath.Join(dir, "status.json"))
			if err := os.WriteFile(filepath.Join(dir, "status.json"), []byte(strings.Replace(string(b), `"day":"2026-07-04"`, `"day":"2026-07-03"`, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		c.write()
		stampStatus(t, dir, now)
		if _, ok := ReadStatus(StatusTTL, now, nil, testRoots); ok != c.hit {
			t.Errorf("%s: hit = %v, want %v", c.name, ok, c.hit)
		}
		if r := InspectStatus(StatusTTL, now, nil, testRoots); c.hit != (r.State == StatusFileFresh) || !c.hit && r.State != StatusFileOtherDay {
			t.Errorf("%s: InspectStatus = %+v", c.name, r)
		}
	}
}

// The day start is the writer's: across a change of offset within one zone's
// day (America/New_York, 2026-03-08, summer time beginning at 02:00) the
// document stays today's, and a document written in another zone whose day
// began at another hour (America/Puerto_Rico, at -04:00 all year) isn't
// served, though its date and offset read the same as New York's. Neither is
// one written across the date line, whose day began at the same instant as
// today but under another date (Pacific/Honolulu's 3rd, Pacific/Kiritimati's
// 4th, #552).
func TestReadStatusDayStartIsTheWriters(t *testing.T) {
	newYork := loadLocation(t, "America/New_York")
	puertoRico := loadLocation(t, "America/Puerto_Rico")
	dir := setCacheDir(t)
	write := func(at time.Time) {
		t.Helper()
		if err := WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: at.Format(time.RFC3339)}, testRoots); err != nil {
			t.Fatal(err)
		}
		stampStatus(t, dir, at)
	}

	setLocal(t, newYork)
	before := time.Date(2026, 3, 8, 1, 59, 55, 0, newYork) // -05:00
	write(before)
	if _, ok := ReadStatus(StatusTTL, before.Add(10*time.Second), nil, testRoots); !ok { // 03:00:05 -04:00
		t.Error("New York across the switch to summer time: miss, want the same day's document served")
	}

	setLocal(t, puertoRico)
	at := time.Date(2026, 3, 8, 7, 0, 5, 0, time.UTC) // 03:00:05 in both zones
	write(at)
	setLocal(t, newYork)
	if _, ok := ReadStatus(StatusTTL, at.Add(10*time.Second), nil, testRoots); ok {
		t.Error("a Puerto Rico document read in New York: hit, want a miss (its day began an hour earlier)")
	}

	honolulu := loadLocation(t, "Pacific/Honolulu")
	kiritimati := loadLocation(t, "Pacific/Kiritimati")
	setLocal(t, honolulu)
	noon := time.Date(2026, 7, 3, 12, 0, 0, 0, honolulu) // the 3rd began at 10:00 UTC, as Kiritimati's 4th
	write(noon)
	setLocal(t, kiritimati)
	if _, ok := ReadStatus(StatusTTL, noon.Add(10*time.Second), nil, testRoots); ok {
		t.Error("a Honolulu document read in Kiritimati: hit, want a miss (another date)")
	}
}

// setLocal switches the local time zone for the rest of the test.
func setLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
}

// loadLocation loads a zone from the tz database, skipping the test where
// there is none.
func loadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("no tz database entry for %s here: %v", name, err)
	}
	return loc
}

// A status.json modified in the future — the clock set back since it was
// written — isn't served, however old its document is; one a moment ahead of
// the clock, as the file system may stamp it, still is (#415).
func TestReadStatusModifiedInFuture(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now()
	s := &schema.Status{SchemaVersion: schema.Version, GeneratedAt: now.Format(time.RFC3339)}
	if err := WriteStatus(s, testRoots); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "status.json")
	for _, c := range []struct {
		ahead time.Duration
		hit   bool
	}{
		{time.Second, true},
		{schema.ClockSlack, true},
		{schema.ClockSlack + time.Second, false},
		{15 * time.Minute, false},
	} {
		mod := now.Add(c.ahead)
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
		if _, ok := ReadStatus(StatusTTL, now, nil, testRoots); ok != c.hit {
			t.Errorf("modified %v after now: hit = %v, want %v", c.ahead, ok, c.hit)
		}
	}
}

// TestWriteStatusConcurrent exercises the tmp-file + atomic-rename contract:
// many writers racing on one path never corrupt it or fail, a reader racing
// them never sees a partial file, the survivor is exactly one writer's
// payload, and no temp files are left behind. On Windows the writers get in
// each other's and the reader's way, which the rename retry is there for
// (#371).
func TestWriteStatusConcurrent(t *testing.T) {
	dir := setCacheDir(t)

	const writers = 20
	// Each payload is told apart by its generated_at, a time of today, so the
	// survivor is served (#552).
	base := time.Date(2026, 7, 3, 12, 0, 0, 0, time.Local) // a fixed noon: midnight can't fall between the writes and the read
	payload := func(i int) string { return base.Add(time.Duration(i) * time.Microsecond).Format(time.RFC3339Nano) }
	seed := payload(-1)
	want := make(map[string]bool, writers)
	for i := 0; i < writers; i++ {
		want[payload(i)] = true
	}

	// The file exists before the race, so every read can succeed: an error is
	// then only a read caught mid-rename, never a file not written yet.
	if err := WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: seed}, testRoots); err != nil {
		t.Fatal(err)
	}

	// A reader racing the writers must only ever observe a complete file:
	// rename is all-or-nothing, so ReadFile gets either an error or whole JSON,
	// and whole means the seed's or one writer's document. The test can't pass
	// with the reader never having read such a file (#559): if none of its
	// reads during the race completed, it reads once more after the writers
	// are done, when nothing can be mid-rename. The writers aren't held back
	// for it: racing one another, and the reader, on the one path is what they
	// are here for.
	whole := func(b []byte) bool {
		var s schema.Status
		return json.Unmarshal(b, &s) == nil && s.SchemaVersion == schema.Version &&
			(s.GeneratedAt == seed || want[s.GeneratedAt])
	}
	stop := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		path := filepath.Join(dir, "status.json")
		complete := 0
		for {
			select {
			case <-stop:
				if complete == 0 {
					switch b, err := os.ReadFile(path); {
					case err != nil:
						t.Errorf("reader never completed a read of status.json: %v", err)
					case !whole(b):
						t.Errorf("reader never completed a read of status.json: the last one held %q", b)
					}
				}
				return
			default:
			}
			// An error is fine: a read caught mid-rename.
			if b, err := os.ReadFile(path); err == nil {
				if !whole(b) {
					t.Error("reader observed a partial/corrupt status.json")
					return
				}
				complete++
			}
			// A short pause between reads. A reader that has the file open
			// nearly all the time, as no tacho reader does, keeps a Windows
			// rename failing until a writer on a busy machine runs out of
			// its retry budget (#539).
			time.Sleep(time.Millisecond)
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := &schema.Status{SchemaVersion: schema.Version, GeneratedAt: payload(i)}
			if err := WriteStatus(s, testRoots); err != nil {
				t.Errorf("WriteStatus: %v", err)
			}
		}(i)
	}
	wg.Wait()
	close(stop)
	<-readerDone

	// Read at the payloads' noon, with the file stamped then: on a busy
	// machine the writes can take longer than schema.ClockSlack, and ReadStatus
	// refuses a file modified that far after the now it is given (#539).
	stampStatus(t, dir, base)
	got, ok := ReadStatus(StatusTTL, base, nil, testRoots)
	if !ok {
		t.Fatal("ReadStatus miss after concurrent writes")
	}
	if !want[got.GeneratedAt] {
		t.Errorf("final status.json = %q, not one of the written payloads", got.GeneratedAt)
	}

	if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.tmp-*")); len(leftovers) != 0 {
		t.Errorf("leftover temp files after writes: %v", leftovers)
	}
}

func TestStatusRejectsOtherSchemaVersion(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Date(2026, 7, 3, 12, 0, 0, 0, time.Local) // a document of now's day: only its schema is wrong
	if err := WriteStatus(&schema.Status{SchemaVersion: "9.9", GeneratedAt: now.Format(time.RFC3339)}, testRoots); err != nil {
		t.Fatal(err)
	}
	stampStatus(t, dir, now)
	if _, ok := ReadStatus(StatusTTL, now, nil, testRoots); ok {
		t.Error("ReadStatus accepted a different schema_version")
	}
	if r := InspectStatus(StatusTTL, now, nil, testRoots); r.State != StatusFileOldSchema {
		t.Errorf("InspectStatus = %+v, want %s", r, StatusFileOldSchema)
	}
}

func TestSnapshot(t *testing.T) {
	setCacheDir(t)
	now := time.Now()

	collected := now.Add(-2 * time.Minute).Format(time.RFC3339)
	tool := schema.Unavailable(schema.ToolClaudeCode)
	tool.Available = true
	tool.CollectedAt = &collected
	if err := WriteSnapshot(tool, time.Time{}, snapRoot); err != nil {
		t.Fatal(err)
	}

	got, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
	if !ok || !got.Available {
		t.Fatalf("ReadSnapshot = %+v, %v", got, ok)
	}
	if got.Stale {
		t.Error("Stale = true for 2-minute-old snapshot")
	}

	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now.Add(SnapshotMaxAge+time.Minute), nil, snapRoot); ok {
		t.Error("ReadSnapshot returned a snapshot older than maxAge")
	}

	// Returned within maxAge but past the stale threshold → Stale recomputed
	// to true. Age here is ~92min (> 60min threshold) but under the 2h maxAge.
	got, ok = ReadSnapshot(schema.ToolClaudeCode, 2*time.Hour, now.Add(90*time.Minute), nil, snapRoot)
	if !ok || !got.Stale {
		t.Errorf("ReadSnapshot stale recompute: got %+v, %v", got, ok)
	}
}

// The snapshot keeps when its session was active, to the nanosecond, though
// the row's JSON doesn't tell it (#596).
func TestSnapshotKeepsSessionActiveAt(t *testing.T) {
	setCacheDir(t)
	now := time.Now()
	collected := now.Format(time.RFC3339)
	tool := schema.Unavailable(schema.ToolClaudeCode)
	tool.Available, tool.CollectedAt = true, &collected
	for _, active := range []time.Time{now.Add(-3*time.Hour + time.Nanosecond), {}} {
		tool.SessionActiveAt = active
		if err := WriteSnapshot(tool, time.Time{}, snapRoot); err != nil {
			t.Fatal(err)
		}
		got, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
		if !ok || !got.SessionActiveAt.Equal(active) {
			t.Errorf("SessionActiveAt = %v, %v, want %v", got.SessionActiveAt, ok, active)
		}
	}
	tool.SessionActiveAt = now
	row, err := json.Marshal(tool)
	if err != nil || strings.Contains(strings.ToLower(string(row)), "active") {
		t.Errorf("row's JSON = %s, %v, want no session_active_at", row, err)
	}
}

// ReadSnapshotLimits ages limits from their original observation, not the
// snapshot's CollectedAt, so re-saved snapshots can't extend them (#186).
func TestReadSnapshotLimits(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)

	pct := 42.0
	collected := now.Add(-2 * time.Minute).Format(time.RFC3339)
	tool := schema.Tool{
		Tool:        schema.ToolClaudeCode,
		Available:   true,
		Backend:     schema.BackendSubscription,
		CollectedAt: &collected,
		Limits:      []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &pct}},
	}
	observed := now.Add(-29 * 24 * time.Hour)
	if err := WriteSnapshot(tool, observed, snapRoot); err != nil {
		t.Fatal(err)
	}

	limits, backend, got, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
	if !ok || len(limits) != 1 || backend != schema.BackendSubscription {
		t.Fatalf("ReadSnapshotLimits = %+v, %q, %v", limits, backend, ok)
	}
	if !got.Equal(observed) {
		t.Errorf("observed = %v, want %v", got, observed)
	}

	// The snapshot file is 2 minutes old, but the limits observation is 29
	// days old: 2 more days puts it past SnapshotMaxAge.
	if _, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now.Add(2*24*time.Hour), nil, snapRoot); ok {
		t.Error("limits past maxAge from their observation were returned")
	}
}

func TestReadSnapshotLimitsCollectedInFuture(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	pct := 42.0
	observed := now.Add(-time.Hour)
	for _, tc := range []struct {
		name      string
		collected time.Time
		want      bool
	}{
		{"past the clock slack", now.Add(schema.ClockSlack + time.Second), false},
		{"within the clock slack", now.Add(time.Second), true},
		{"old snapshot with recent limits", now.Add(-SnapshotMaxAge - time.Hour), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			collected := tc.collected.Format(time.RFC3339)
			tool := schema.Tool{
				Tool:        schema.ToolClaudeCode,
				Backend:     schema.BackendSubscription,
				CollectedAt: &collected,
				Limits:      []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &pct}},
			}
			if err := WriteSnapshot(tool, observed, snapRoot); err != nil {
				t.Fatal(err)
			}
			limits, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
			if ok != tc.want || (tc.want && len(limits) != 1) {
				t.Errorf("ReadSnapshotLimits = %+v, %v; want ok %v", limits, ok, tc.want)
			}
		})
	}
}

func TestReadSnapshotLimitsWithoutReadableCollectedAt(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	observed := now.Add(-time.Hour)
	pct := 42.0
	invalid := "not-a-time"
	for _, tc := range []struct {
		name        string
		collectedAt *string
	}{
		{"missing", nil},
		{"unreadable", &invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := schema.Tool{
				Tool:        schema.ToolClaudeCode,
				Backend:     schema.BackendSubscription,
				CollectedAt: tc.collectedAt,
				Limits:      []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &pct}},
			}
			if err := WriteSnapshot(tool, observed, snapRoot); err != nil {
				t.Fatal(err)
			}
			limits, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
			if !ok || len(limits) != 1 {
				t.Errorf("ReadSnapshotLimits = %+v, %v; want limits from the valid observation", limits, ok)
			}
		})
	}
}

// After the clock was set back, a snapshot collected in the future isn't
// served, and a window whose own observed_at is in the future is left out of
// both readers: carried forward, it would win every merge against the live
// payload's newer value (#438). Windows observed before now stay.
func TestSnapshotFromTheFutureIsNotUsed(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	write := func(collected time.Time, observed ...time.Time) {
		t.Helper()
		c := collected.Format(time.RFC3339)
		tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, CollectedAt: &c}
		windows := []string{schema.WindowFiveHour, schema.WindowWeekly}
		for i, o := range observed {
			pct := float64(10 * (i + 1))
			at := o.Format(time.RFC3339)
			tool.Limits = append(tool.Limits, schema.Limit{Window: windows[i], UsedPct: &pct, ObservedAt: &at})
		}
		if err := WriteSnapshot(tool, collected, snapRoot); err != nil {
			t.Fatal(err)
		}
	}

	write(now.Add(10 * time.Minute))
	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot); ok {
		t.Error("ReadSnapshot served a snapshot collected 10 minutes in the future")
	}

	write(now.Add(-time.Minute), now.Add(10*time.Minute), now.Add(-time.Minute))
	snap, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
	if !ok || len(snap.Limits) != 1 || snap.Limits[0].Window != schema.WindowWeekly {
		t.Errorf("ReadSnapshot limits = %+v, want only the window observed before now", snap)
	}
	limits, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
	if !ok || len(limits) != 1 || limits[0].Window != schema.WindowWeekly {
		t.Errorf("ReadSnapshotLimits = %+v, %v; want only the window observed before now", limits, ok)
	}

	// Limits observed (as a whole) in the future are dropped as a whole.
	write(now.Add(10*time.Minute), now.Add(10*time.Minute))
	if limits, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot); ok {
		t.Errorf("ReadSnapshotLimits = %+v, want none from a snapshot observed in the future", limits)
	}
}

// What another run wrote after this one's now, but before the clock's time at
// the read, is not from the future and is served; its age still goes by now
// (#595). The clock is asked once the file has been read: one asked before
// could miss what was written in between.
func TestReadersJudgeTheFutureByTheClockAtTheRead(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	written := now.Add(2 * schema.ClockSlack)
	at, pct := written.Format(time.RFC3339), 42.0
	tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, CollectedAt: &at,
		Limits: []schema.Limit{{Window: schema.WindowWeekly, UsedPct: &pct, ObservedAt: &at}}}
	status := filepath.Join(dir, "status.json")
	write := func() {
		t.Helper()
		if err := WriteSnapshot(tool, written, snapRoot); err != nil {
			t.Fatal(err)
		}
		if err := WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: now.Format(time.RFC3339)}, testRoots); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(status, written, written); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		clock func() time.Time
		hit   bool
	}{
		{"no clock", nil, false},
		{"written before the clock's time", func() time.Time { return written.Add(time.Second) }, true},
		{"within the slack after it", func() time.Time { return written.Add(-schema.ClockSlack) }, true},
		{"past the slack after it", func() time.Time { return written.Add(-schema.ClockSlack - time.Second) }, false},
		{"from before the clock was set back", func() time.Time { return now.Add(-time.Hour) }, false},
		{"asked after the read", func() time.Time {
			// Whoever reads the files only now finds none to serve.
			_ = os.Remove(filepath.Join(dir, "snapshot-"+tool.Tool+".json"))
			far := now.Add(time.Hour)
			_ = os.Chtimes(status, far, far)
			return written
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			write()
			if snap, ok := ReadSnapshot(tool.Tool, SnapshotMaxAge, now, c.clock, snapRoot); ok != c.hit || ok && (snap.Stale || len(snap.Limits) != 1) {
				t.Errorf("ReadSnapshot = %+v, %v, want served: %v", snap, ok, c.hit)
			}
			write()
			if limits, _, _, ok := ReadSnapshotLimits(tool.Tool, SnapshotMaxAge, now, c.clock, snapRoot); ok != c.hit {
				t.Errorf("ReadSnapshotLimits = %+v, %v, want them: %v", limits, ok, c.hit)
			}
			write()
			if _, ok := ReadStatus(StatusTTL, now, c.clock, testRoots); ok != c.hit {
				t.Errorf("ReadStatus served it: %v, want %v", ok, c.hit)
			}
		})
	}

	// Ages go by now however late the clock is.
	write()
	late := func() time.Time { return now.Add(2 * SnapshotMaxAge) }
	if snap, ok := ReadSnapshot(tool.Tool, SnapshotMaxAge, now, late, snapRoot); !ok || snap.Stale || len(snap.Limits) != 1 {
		t.Errorf("ReadSnapshot = %+v, %v, want it fresh at now", snap, ok)
	}
	if _, _, _, ok := ReadSnapshotLimits(tool.Tool, SnapshotMaxAge, now, late, snapRoot); !ok {
		t.Error("ReadSnapshotLimits has none, want those fresh at now")
	}
	if _, ok := ReadStatus(StatusTTL, now, late, testRoots); !ok {
		t.Error("ReadStatus missed a file fresh at now")
	}
}

// One read judges all of a snapshot by one time: a window from the future when
// the file was read isn't let through because the clock has gone on since.
func TestReadSnapshotAsksTheClockOnce(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	at, ahead, pct := now.Format(time.RFC3339), now.Add(2*schema.ClockSlack).Format(time.RFC3339), 42.0
	tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, CollectedAt: &at,
		Limits: []schema.Limit{{Window: schema.WindowWeekly, UsedPct: &pct, ObservedAt: &ahead}}}
	if err := WriteSnapshot(tool, now, snapRoot); err != nil {
		t.Fatal(err)
	}
	read := now
	clock := func() time.Time { defer func() { read = read.Add(time.Minute) }(); return read }
	if got, ok := ReadSnapshot(tool.Tool, SnapshotMaxAge, now, clock, snapRoot); !ok || got.Limits != nil {
		t.Errorf("ReadSnapshot = %+v, %v; want it without the window from the future", got, ok)
	}
	read = now
	if got, _, _, ok := ReadSnapshotLimits(tool.Tool, SnapshotMaxAge, now, clock, snapRoot); ok {
		t.Errorf("ReadSnapshotLimits = %+v, want none", got)
	}
}

// The display path must not show limits past their observation ceiling
// either: a fresh snapshot whose limits observation has expired keeps its
// other fields but drops the limits (#186).
func TestReadSnapshotDropsExpiredLimits(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)

	pct := 42.0
	collected := now.Add(-2 * time.Minute).Format(time.RFC3339)
	tool := schema.Tool{
		Tool:        schema.ToolClaudeCode,
		Available:   true,
		Backend:     schema.BackendSubscription,
		CollectedAt: &collected,
		Limits:      []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &pct}},
	}
	if err := WriteSnapshot(tool, now.Add(-SnapshotMaxAge-time.Hour), snapRoot); err != nil {
		t.Fatal(err)
	}

	got, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
	if !ok || !got.Available {
		t.Fatalf("ReadSnapshot = %+v, %v (a fresh snapshot must still be served)", got, ok)
	}
	if got.Limits != nil {
		t.Errorf("Limits = %+v, want nil past the observation ceiling", got.Limits)
	}
	if got.Backend != schema.BackendSubscription {
		t.Errorf("Backend = %q, want the other fields preserved", got.Backend)
	}
}

// Snapshots written before limits_collected_at existed (or with an unknown
// observation) fall back to CollectedAt as the observation time.
func TestReadSnapshotLimitsFallsBackToCollectedAt(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)

	pct := 42.0
	collectedTime := now.Add(-time.Hour)
	collected := collectedTime.Format(time.RFC3339)
	tool := schema.Tool{
		Tool:        schema.ToolClaudeCode,
		Available:   true,
		Backend:     schema.BackendSubscription,
		CollectedAt: &collected,
		Limits:      []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &pct}},
	}
	if err := WriteSnapshot(tool, time.Time{}, snapRoot); err != nil {
		t.Fatal(err)
	}

	_, _, got, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot)
	if !ok {
		t.Fatal("ReadSnapshotLimits = not ok, want CollectedAt fallback")
	}
	if got.Format(time.RFC3339) != collected {
		t.Errorf("observed = %v, want CollectedAt %s", got, collected)
	}
}

func TestReadSnapshotLimitsWithoutLimits(t *testing.T) {
	setCacheDir(t)
	now := time.Now()

	collected := now.Format(time.RFC3339)
	tool := schema.Unavailable(schema.ToolClaudeCode)
	tool.Available = true
	tool.CollectedAt = &collected
	if err := WriteSnapshot(tool, time.Time{}, snapRoot); err != nil {
		t.Fatal(err)
	}

	if _, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot); ok {
		t.Error("ReadSnapshotLimits returned ok for a snapshot without limits")
	}
}

func TestSnapshotRejectsOtherSchemaVersion(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now()
	collected := now.Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(dir, "snapshot-"+schema.ToolClaudeCode+".json"),
		[]byte(`{"schema_version":"9.9","root":"`+snapRoot+`","tool":"claude-code","available":true,"collected_at":"`+collected+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot); ok {
		t.Error("ReadSnapshot accepted a different schema_version")
	}
}

// A snapshot is tied to the config root it was observed from: a reader
// working against another root (a second Claude profile) gets neither the
// snapshot nor limits to carry from it (#321). Roots compare as paths.
func TestSnapshotRootMismatch(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	pct := 42.0
	collected := now.Add(-time.Minute).Format(time.RFC3339)
	tool := schema.Tool{
		Tool:        schema.ToolClaudeCode,
		Available:   true,
		Backend:     schema.BackendSubscription,
		CollectedAt: &collected,
		Limits:      []schema.Limit{{Window: schema.WindowFiveHour, UsedPct: &pct}},
	}
	if err := WriteSnapshot(tool, now.Add(-time.Minute), snapRoot); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, snapRoot+"/"); !ok {
		t.Error("ReadSnapshot = not ok for the same root spelled with a trailing slash")
	}
	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, "/profiles/b"); ok {
		t.Error("ReadSnapshot served a snapshot observed from another root")
	}
	if _, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, "/profiles/b"); ok {
		t.Error("ReadSnapshotLimits offered limits observed from another root")
	}
}

// Roots are stored absolute, resolved against the writer's directory: a
// reader in that directory matches under any spelling, a reader elsewhere
// matches only the writer's absolute path, never the same relative spelling
// (#321).
func TestSnapshotRootIsStoredAbsolute(t *testing.T) {
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	collected := now.Add(-time.Minute).Format(time.RFC3339)
	tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, CollectedAt: &collected}

	writerDir, otherDir := t.TempDir(), t.TempDir()
	t.Chdir(writerDir)
	if err := WriteSnapshot(tool, time.Time{}, "profiles/rel"); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd() // as the writer resolved it (symlinks included)
	absRoot := filepath.Join(cwd, "profiles", "rel")
	for _, same := range []string{"profiles/rel", "./profiles/rel/", absRoot} {
		if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, same); !ok {
			t.Errorf("ReadSnapshot = not ok for %q from the writer's directory", same)
		}
	}

	t.Chdir(otherDir)
	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, "profiles/rel"); ok {
		t.Error("ReadSnapshot matched the same relative spelling from another directory")
	}
	if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, absRoot); !ok {
		t.Error("ReadSnapshot = not ok for the writer's absolute root from another directory")
	}
}

// A root that can't be made absolute (the current directory is gone) is
// stored as none and matches nothing — not even the same spelling from the
// same broken directory — rather than falling back to a relative path that
// another reader would resolve against its own directory.
func TestSnapshotUnresolvableRootNeverMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the current directory can't be removed on Windows")
	}
	setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	collected := now.Add(-time.Minute).Format(time.RFC3339)
	tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, CollectedAt: &collected}

	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := filepath.Abs("profiles/rel"); err == nil {
		t.Skip("filepath.Abs still resolves a relative path from a removed directory here")
	}
	if err := WriteSnapshot(tool, time.Time{}, "profiles/rel"); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"profiles/rel", "/profiles/rel", ""} {
		if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, root); ok {
			t.Errorf("ReadSnapshot served a snapshot whose root couldn't be resolved to root %q", root)
		}
	}
}

// A snapshot without a recorded root (written before #321) and a reader
// whose root couldn't be resolved never match — not even each other, and not
// a root spelled ".", which Clean would otherwise equate with "".
func TestSnapshotWithoutRootNeverMatches(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now().Truncate(time.Second)
	collected := now.Add(-time.Minute).Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(dir, "snapshot-"+schema.ToolClaudeCode+".json"),
		[]byte(`{"schema_version":"`+schema.Version+`","tool":"claude-code","available":true,"backend":"subscription","collected_at":"`+collected+`","limits":[{"window":"5h","used_pct":42}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{snapRoot, ".", ""} {
		if _, ok := ReadSnapshot(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, root); ok {
			t.Errorf("ReadSnapshot served a root-less snapshot to root %q", root)
		}
		if _, _, _, ok := ReadSnapshotLimits(schema.ToolClaudeCode, SnapshotMaxAge, now, nil, root); ok {
			t.Errorf("ReadSnapshotLimits offered a root-less snapshot's limits to root %q", root)
		}
	}
}

// The TTL cache is keyed by the roots the document was assembled from: a run
// against other roots (another profile) misses and assembles its own (#321).
func TestStatusCacheNotSharedAcrossRoots(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now()
	s := &schema.Status{SchemaVersion: schema.Version, GeneratedAt: now.Format(time.RFC3339)}
	if err := WriteStatus(s, testRoots); err != nil {
		t.Fatal(err)
	}
	stampStatus(t, dir, now)
	same := map[string]string{schema.ToolClaudeCode: snapRoot + "/", schema.ToolCodex: "/profiles/codex"}
	if _, ok := ReadStatus(StatusTTL, now, nil, same); !ok {
		t.Error("ReadStatus missed for the same roots")
	}
	other := map[string]string{schema.ToolClaudeCode: "/profiles/b", schema.ToolCodex: "/profiles/codex"}
	if _, ok := ReadStatus(StatusTTL, now, nil, other); ok {
		t.Error("ReadStatus served a document assembled from another Claude root")
	}
	if _, ok := ReadStatus(StatusTTL, now, nil, map[string]string{schema.ToolClaudeCode: snapRoot}); ok {
		t.Error("ReadStatus served a document to a run that resolved fewer roots")
	}
	if _, ok := ReadStatus(StatusTTL, now, nil, nil); ok {
		t.Error("ReadStatus served a document to a run with no resolved roots")
	}
}

// The TTL cache's roots are stored absolute too: the same relative roots hit
// from the writer's directory, miss from another, and the writer's absolute
// roots hit from anywhere (#321).
func TestStatusCacheRootsStoredAbsolute(t *testing.T) {
	dir := setCacheDir(t)
	now := time.Now()
	s := &schema.Status{SchemaVersion: schema.Version, GeneratedAt: now.Format(time.RFC3339)}
	rel := map[string]string{schema.ToolClaudeCode: "profiles/claude", schema.ToolCodex: "profiles/codex"}

	writerDir, otherDir := t.TempDir(), t.TempDir()
	t.Chdir(writerDir)
	if err := WriteStatus(s, rel); err != nil {
		t.Fatal(err)
	}
	stampStatus(t, dir, now)
	cwd, _ := os.Getwd()
	abs := map[string]string{
		schema.ToolClaudeCode: filepath.Join(cwd, "profiles", "claude"),
		schema.ToolCodex:      filepath.Join(cwd, "profiles", "codex"),
	}
	if _, ok := ReadStatus(StatusTTL, now, nil, rel); !ok {
		t.Error("ReadStatus missed for the same relative roots from the writer's directory")
	}

	t.Chdir(otherDir)
	if _, ok := ReadStatus(StatusTTL, now, nil, rel); ok {
		t.Error("ReadStatus hit for the same relative spelling from another directory")
	}
	if _, ok := ReadStatus(StatusTTL, now, nil, abs); !ok {
		t.Error("ReadStatus missed for the writer's absolute roots from another directory")
	}
}

// The daily-history cache round-trips under its key and is a miss for another
// key or schema version (a release or price change starts it over).
func TestDailyHistoryRoundTripAndKey(t *testing.T) {
	dir := setCacheDir(t)
	if _, ok := ReadDailyHistory("k1", testRoots); ok {
		t.Fatal("ReadDailyHistory hit on empty cache")
	}
	if err := WriteDailyHistory("k1", testRoots, testHistoryDays()); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadDailyHistory("k1", testRoots)
	claude, codex := got["2026-07-03"][schema.ToolClaudeCode], got["2026-07-03"][schema.ToolCodex]
	if !ok || claude.Daily == nil || claude.Daily.Tokens != 100 || *claude.Daily.CostUSD != 1.5 || claude.CheckedAt != testHistoryAt || codex.Daily != nil || codex.CheckedAt != testHistoryAt {
		t.Fatalf("ReadDailyHistory = %+v, %v", got, ok)
	}
	if _, ok := ReadDailyHistory("k2", testRoots); ok {
		t.Error("ReadDailyHistory hit for another key")
	}

	// Another schema version on disk is a miss.
	path := filepath.Join(dir, "daily-history.json")
	b, _ := os.ReadFile(path)
	b = []byte(strings.Replace(string(b), `"schema_version":"`+schema.Version+`"`, `"schema_version":"0.1"`, 1))
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadDailyHistory("k1", testRoots); ok {
		t.Error("ReadDailyHistory hit for another schema version")
	}
}

const testHistoryAt = "2026-07-04T09:00:00+09:00"

// testHistoryDays is one closed day with a known Claude figure and an
// unknown (unreadable when checked) Codex one.
func testHistoryDays() map[string]map[string]DailyHistoryEntry {
	cost := 1.5
	return map[string]map[string]DailyHistoryEntry{
		"2026-07-03": {
			schema.ToolClaudeCode: {Daily: &schema.Daily{Tokens: 100, CostUSD: &cost}, CheckedAt: testHistoryAt},
			schema.ToolCodex:      {CheckedAt: testHistoryAt},
		},
	}
}

// The daily-history cache is tied to the config roots its days were read
// from, like the TTL cache: a run against other roots (another profile)
// misses and recomputes its own days (#337).
func TestDailyHistoryNotSharedAcrossRoots(t *testing.T) {
	setCacheDir(t)
	if err := WriteDailyHistory("k1", testRoots, testHistoryDays()); err != nil {
		t.Fatal(err)
	}
	same := map[string]string{schema.ToolClaudeCode: snapRoot + "/", schema.ToolCodex: "/profiles/codex"}
	if _, ok := ReadDailyHistory("k1", same); !ok {
		t.Error("ReadDailyHistory missed for the same roots")
	}
	otherClaude := map[string]string{schema.ToolClaudeCode: "/profiles/b", schema.ToolCodex: "/profiles/codex"}
	if _, ok := ReadDailyHistory("k1", otherClaude); ok {
		t.Error("ReadDailyHistory served days read from another Claude root")
	}
	otherCodex := map[string]string{schema.ToolClaudeCode: snapRoot, schema.ToolCodex: "/profiles/codex-b"}
	if _, ok := ReadDailyHistory("k1", otherCodex); ok {
		t.Error("ReadDailyHistory served days read from another Codex root")
	}
	if _, ok := ReadDailyHistory("k1", map[string]string{schema.ToolClaudeCode: snapRoot}); ok {
		t.Error("ReadDailyHistory served days to a run that resolved fewer roots")
	}
	if _, ok := ReadDailyHistory("k1", nil); ok {
		t.Error("ReadDailyHistory served days to a run with no resolved roots")
	}
}

// The daily-history cache's roots are stored absolute: the same relative
// roots hit from the writer's directory, miss from another, and the writer's
// absolute roots hit from anywhere (#337, as for the TTL cache in #321).
func TestDailyHistoryRootsStoredAbsolute(t *testing.T) {
	setCacheDir(t)
	rel := map[string]string{schema.ToolClaudeCode: "profiles/claude", schema.ToolCodex: "profiles/codex"}

	writerDir, otherDir := t.TempDir(), t.TempDir()
	t.Chdir(writerDir)
	if err := WriteDailyHistory("k1", rel, testHistoryDays()); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd() // as the writer resolved it (symlinks included)
	abs := map[string]string{
		schema.ToolClaudeCode: filepath.Join(cwd, "profiles", "claude"),
		schema.ToolCodex:      filepath.Join(cwd, "profiles", "codex"),
	}
	if _, ok := ReadDailyHistory("k1", rel); !ok {
		t.Error("ReadDailyHistory missed for the same relative roots from the writer's directory")
	}

	t.Chdir(otherDir)
	if _, ok := ReadDailyHistory("k1", rel); ok {
		t.Error("ReadDailyHistory hit for the same relative spelling from another directory")
	}
	if _, ok := ReadDailyHistory("k1", abs); !ok {
		t.Error("ReadDailyHistory missed for the writer's absolute roots from another directory")
	}
}

// A daily history written before the roots were recorded (#337) is a miss
// for every reader, so an upgrade recomputes the closed days once instead of
// serving days of an unknown profile.
func TestDailyHistoryWithoutRootsNeverMatches(t *testing.T) {
	dir := setCacheDir(t)
	if err := os.WriteFile(filepath.Join(dir, "daily-history.json"),
		[]byte(`{"schema_version":"`+schema.Version+`","key":"k1","days":{"2026-07-03":{"claude-code":{"daily":{"tokens":100},"checked_at":"`+testHistoryAt+`"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, roots := range []map[string]string{testRoots, nil} {
		if _, ok := ReadDailyHistory("k1", roots); ok {
			t.Errorf("ReadDailyHistory served a root-less history to roots %v", roots)
		}
	}
}

// A root that can't be made absolute (the current directory is gone) is
// stored as none and matches nothing — not even the same spelling from the
// same broken directory — so the days it was written with are never served.
func TestDailyHistoryUnresolvableRootNeverMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the current directory can't be removed on Windows")
	}
	setCacheDir(t)
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := filepath.Abs("profiles/rel"); err == nil {
		t.Skip("filepath.Abs still resolves a relative path from a removed directory here")
	}
	roots := map[string]string{schema.ToolClaudeCode: "profiles/rel", schema.ToolCodex: "/profiles/codex"}
	if err := WriteDailyHistory("k1", roots, testHistoryDays()); err != nil {
		t.Fatal(err)
	}
	for _, claudeRoot := range []string{"profiles/rel", "/profiles/rel", ""} {
		r := map[string]string{schema.ToolClaudeCode: claudeRoot, schema.ToolCodex: "/profiles/codex"}
		if _, ok := ReadDailyHistory("k1", r); ok {
			t.Errorf("ReadDailyHistory served days whose Claude root couldn't be resolved to root %q", claudeRoot)
		}
	}
}
