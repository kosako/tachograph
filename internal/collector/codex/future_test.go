package codex

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A rollout holding readings from the future was written while the clock ran
// ahead. Whatever else there is counts instead, in the same file or another,
// and only for want of it is the reading from the future shown, as a stale one
// (#601).
func TestCollectReadingsFromTheFuture(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z") }
	const ahead = 48 * time.Hour
	type file struct {
		mtime time.Duration
		lines []string
	}
	ctx := func(d time.Duration) string { return ctxLine(ts(d), "gpt-x", "/x") }
	limits := func(d time.Duration, used float64) string {
		return bucketTcLine(ts(d), "codex", int64(used), 10080, used)
	}
	usage := func(d time.Duration, total int64) string { return bucketTcLine(ts(d), "premium", total, 0, 0) }
	pad := strings.Repeat(ctxLine("2026-09-28T12:00:00.000Z", "gpt-x", strings.Repeat("x", 1000))+"\n", tailBytes/1000+1)
	for _, c := range []struct {
		name  string
		files []file // newest name last
		clock time.Duration
		total int64
		used  float64 // of the weekly window; -1 when none is to show
		stale bool
	}{
		{
			name:  "another rollout",
			files: []file{{-time.Minute, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90)}}, {ahead, []string{ctx(ahead), limits(ahead, 40)}}},
			total: 90, used: 90,
		},
		{
			name:  "another rollout, stale itself",
			files: []file{{-6 * time.Hour, []string{ctx(-6 * time.Hour), limits(-6*time.Hour, 90)}}, {ahead, []string{ctx(ahead), limits(ahead, 40)}}},
			total: 90, used: 90, stale: true,
		},
		{
			name: "another rollout, read first",
			files: []file{{time.Minute, []string{ctx(ahead), limits(ahead, 40)}}, // resumed since, without a reading
				{2 * time.Minute, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90)}}},
			total: 90, used: 90,
		},
		{
			name:  "before them in the file",
			files: []file{{ahead, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90), limits(ahead, 40)}}},
			total: 90, used: 90,
		},
		{
			name: "before them in a file older than the latest",
			files: []file{{ahead + time.Hour, []string{ctx(ahead), limits(ahead+time.Hour, 40)}},
				{ahead, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90), limits(ahead, 30)}}},
			total: 90, used: 90,
		},
		{
			name:  "after them in the file",
			files: []file{{0, []string{ctx(ahead), limits(ahead, 40), limits(-time.Minute, 90)}}},
			total: 90, used: 90,
		},
		{
			name:  "before them in the file, out of its tail", // not looked for
			files: []file{{ahead, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90), pad + limits(ahead, 40)}}},
			total: 40, used: 40, stale: true,
		},
		{
			name:  "nothing else",
			files: []file{{ahead, []string{ctx(ahead), limits(ahead, 40)}}},
			total: 40, used: 40, stale: true,
		},
		{
			name:  "nothing else, the limits before the usage",
			files: []file{{ahead, []string{ctx(ahead), limits(ahead, 40), usage(ahead+time.Minute, 45)}}},
			total: 45, used: 40, stale: true,
		},
		{
			name:  "nothing else in two rollouts",
			files: []file{{ahead + time.Hour, []string{ctx(ahead), limits(ahead, 40)}}, {ahead, []string{ctx(ahead), limits(ahead+time.Minute, 50)}}},
			total: 50, used: 50, stale: true,
		},
		{
			name:  "limits only, with a session that is not",
			files: []file{{0, []string{ctx(ahead), limits(ahead, 40), usage(-time.Minute, 90)}}},
			total: 90, used: -1,
		},
		{
			name: "limits only, and older ones in another rollout",
			files: []file{{-time.Hour, []string{ctx(-time.Hour), limits(-time.Hour, 70)}},
				{0, []string{ctx(ahead), limits(ahead, 40), usage(-time.Minute, 90)}}},
			total: 90, used: 70,
		},
		{
			name:  "written since the run started",
			files: []file{{-time.Minute, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90)}}, {time.Minute, []string{ctx(time.Minute), limits(time.Minute, 95)}}},
			clock: time.Minute, total: 95, used: 95,
		},
		{
			name:  "within the clock slack",
			files: []file{{-time.Minute, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90)}}, {2 * time.Second, []string{ctx(0), limits(2*time.Second, 95)}}},
			total: 95, used: 95,
		},
		{
			name:  "past the clock slack",
			files: []file{{-time.Minute, []string{ctx(-2 * time.Minute), limits(-time.Minute, 90)}}, {3 * time.Second, []string{ctx(0), limits(3*time.Second, 95)}}},
			total: 90, used: 90,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			for i, f := range c.files {
				writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-00000000000"+strconv.Itoa(i)+".jsonl",
					strings.Join(f.lines, "\n"), now.Add(f.mtime))
			}
			got := Collect(Options{Root: root, Now: now, Clock: func() time.Time { return now.Add(c.clock) }})
			if !got.Available || got.Error != nil || got.Session == nil || got.Session.Tokens == nil {
				t.Fatalf("Collect = %+v, want a session", got)
			}
			if got.Session.Tokens.Total != c.total {
				t.Errorf("Tokens.Total = %d, want %d", got.Session.Tokens.Total, c.total)
			}
			if got.Stale != c.stale {
				t.Errorf("Stale = %v, want %v", got.Stale, c.stale)
			}
			if c.used < 0 {
				if len(got.Limits) != 0 || got.Plan != nil {
					t.Errorf("Limits = %+v, Plan = %v, want neither", got.Limits, got.Plan)
				}
				return
			}
			if len(got.Limits) != 1 || got.Limits[0].UsedPct == nil || *got.Limits[0].UsedPct != c.used {
				t.Errorf("Limits = %+v, want the weekly window at %v%%", got.Limits, c.used)
			}
		})
	}
}

// The model and the directory are the latest turn's, but for a turn from the
// future that began after a usage that isn't from it: that one is shown only
// when the rollout holds no other (#700).
func TestCollectTurnOfTheReading(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	const ahead = 48 * time.Hour
	ts := func(d time.Duration) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z") }
	before := ctxLine(ts(-2*time.Minute), "gpt-before", "/before")
	after := ctxLine(ts(ahead), "gpt-ahead", "/ahead")
	undated := ctxLine("", "gpt-undated", "/undated")
	usage := func(d time.Duration, total int64) string { return tcLine(ts(d), total) }
	output := strings.TrimSuffix(strings.Repeat(`{"timestamp":"`+ts(-time.Minute)+`","type":"response_item","payload":{"text":"`+strings.Repeat("x", 1000)+`"}}`+"\n", tailBytes/1000+1), "\n")
	for _, c := range []struct {
		name  string
		lines []string
		model string
		total int64
	}{
		{"a later turn from the future, with its usage", []string{before, usage(-time.Minute, 90), after, usage(ahead, 40)}, "before", 90},
		{"a later turn from the future, without", []string{before, usage(-time.Minute, 90), after}, "before", 90},
		{"two later turns from the future", []string{before, usage(-time.Minute, 90), ctxLine(ts(ahead-time.Hour), "gpt-x", "/x"), usage(ahead-time.Hour, 30), after}, "before", 90},
		{"the usage's own turn from the future", []string{before, usage(-2*time.Minute, 80), after, usage(-time.Minute, 90)}, "ahead", 90},
		{"all from the future", []string{ctxLine(ts(ahead-time.Hour), "gpt-x", "/x"), usage(ahead-time.Hour, 30), after, usage(ahead, 40)}, "ahead", 40},
		{"the usage from the future, an earlier turn not", []string{before, after, usage(ahead, 40)}, "ahead", 40},
		{"no turn but a later one from the future", []string{usage(-time.Minute, 90), after}, "ahead", 90},
		{"a later turn not from the future", []string{after, usage(-2*time.Minute, 90), ctxLine(ts(-time.Minute), "gpt-before", "/before")}, "before", 90},
		{"a later turn without a time", []string{before, usage(-time.Minute, 90), undated}, "undated", 90}, // not known to be from the future
		{"the usage's turn out of the tail", []string{before, output, usage(-time.Minute, 90), after}, "before", 90},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000000.jsonl", strings.Join(c.lines, "\n"), now)
			got := Collect(Options{Root: root, Now: now})
			if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != c.total {
				t.Fatalf("Session = %+v, want %d tokens", got.Session, c.total)
			}
			if got.Model == nil || got.Model.ID != "gpt-"+c.model {
				t.Errorf("Model = %+v, want gpt-%s", got.Model, c.model)
			}
			if got.Session.CWD == nil || *got.Session.CWD != "/"+c.model {
				t.Errorf("CWD = %v, want /%s", got.Session.CWD, c.model)
			}
		})
	}
}

// Rollouts from the future are read no further than others are: all of them
// would be read whole otherwise, on every run, until the clock caught up (#601).
func TestCollectFutureReadingsBoundTheReading(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	const ahead = 48 * time.Hour
	ts := func(d time.Duration) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z") }
	turn := func(d time.Duration) string { return ctxLine(ts(d), "gpt-x", "/x") + "\n" }
	limits := func(d time.Duration, used float64) string {
		return bucketTcLine(ts(d), "codex", int64(used), 10080, used) + "\n"
	}
	usage := func(d time.Duration, total int64) string {
		return bucketTcLine(ts(d), "premium", total, 0, 0) + "\n"
	}
	// output is more than a tail of it, from d.
	output := func(d time.Duration) string {
		filler := `{"timestamp":"` + ts(d) + `","type":"response_item","payload":{"text":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
		return strings.Repeat(filler, tailBytes*3/2/len(filler))
	}
	// long is a line more than a tail long, so that a tail holds none.
	long := func(d time.Duration) string {
		return `{"timestamp":"` + ts(d) + `","type":"response_item","payload":{"text":"` + strings.Repeat("x", 2*tailBytes) + `"}}` + "\n"
	}
	latest := turn(ahead) + limits(ahead, 40)
	const all = -1
	for _, c := range []struct {
		name     string
		rollouts []string // visited in this order
		mtime    time.Duration
		reads    []int64 // after the tails'
		total    int64
		used     float64 // of the weekly window; -1 when none is to show
	}{
		{"readings from before, out of the tail", []string{turn(-time.Hour) + limits(-time.Hour, 90) + output(ahead) + latest}, ahead, nil, 40, 40},
		{"readings from before, come by in looking for the turn", []string{turn(-time.Hour) + limits(-time.Hour, 90) + turn(ahead) + output(ahead) + limits(ahead, 40)}, ahead, []int64{all}, 90, 90},
		{"readings from before, a line of theirs come by in looking for windows", []string{turn(ahead) + usage(ahead, 45), turn(-2*time.Hour) + limits(-time.Hour, 90) + output(-time.Minute) + output(ahead-time.Hour)}, ahead, []int64{2 * tailBytes, all}, 90, 90},
		{"an older one's, no token_count in the tail", []string{latest, turn(ahead-2*time.Hour) + output(ahead-time.Hour)}, ahead, nil, 40, 40},
		{"an older one's, the turn out of the tail", []string{latest, turn(ahead-2*time.Hour) + output(ahead-time.Hour) + limits(ahead-time.Minute, 30)}, ahead, nil, 40, 40},
		{"none found, windows too old to use", []string{turn(ahead) + usage(ahead, 45), turn(ahead-7*time.Hour) + output(ahead-6*time.Hour) + usage(ahead-time.Minute, 30)}, ahead, nil, 45, -1},
		{"windows older than those found", []string{turn(ahead) + limits(ahead-time.Hour, 40) + usage(ahead, 45), limits(ahead-3*time.Hour, 20) + output(ahead-2*time.Hour) + usage(ahead-time.Minute, 30)}, ahead, nil, 45, 40},
		{"windows out of the tail", []string{turn(ahead) + usage(ahead, 45), turn(ahead-time.Hour) + limits(ahead-time.Hour, 30) + output(ahead-time.Minute)}, ahead, []int64{2 * tailBytes}, 45, 30},
		{"one last written today, its turn out of the tail", []string{latest, turn(ahead-2*time.Hour) + output(ahead-time.Hour) + limits(ahead-time.Minute, 30)}, -time.Minute, nil, 40, 40},
		{"windows out of the tail of a better one", []string{latest, turn(-2*time.Hour) + limits(-time.Hour, 90) + output(-time.Hour) + turn(-time.Minute) + usage(-time.Minute, 95)}, ahead, []int64{2 * tailBytes}, 95, 90},
		{"windows out of the tail of a better one, last written today", []string{latest, turn(-2*time.Hour) + limits(-time.Hour, 90) + output(-time.Hour) + turn(-time.Minute) + usage(-time.Minute, 95)}, -time.Minute, []int64{2 * tailBytes}, 95, 90},
		{"windows too old for a better one", []string{latest, limits(-7*time.Hour, 90) + output(-6*time.Hour) + turn(-time.Minute) + usage(-time.Minute, 95)}, ahead, nil, 95, -1},
		{"windows out of the tail, those in it from the future", []string{turn(-2*time.Hour) + limits(-time.Hour, 90) + output(-time.Hour) + turn(-time.Minute) + limits(ahead, 40) + usage(-time.Minute, 95)}, 0, []int64{2 * tailBytes}, 95, 90},
		{"none before those from the future", []string{turn(-7*time.Hour) + output(-6*time.Hour) + turn(-time.Minute) + limits(ahead, 40) + usage(-time.Minute, 95)}, 0, nil, 95, -1},
		{"windows of another, those in its tail from the future", []string{turn(-time.Minute) + usage(-time.Minute, 95), limits(-time.Hour, 90) + output(-time.Hour) + limits(ahead, 40)}, 0, nil, 95, -1}, // not looked for
		{"no limits at all", []string{output(ahead-time.Minute) + turn(ahead) + tcLine(ts(ahead), 45)}, 0, nil, 45, -1},
		{"after one that is not from the future", []string{turn(-time.Minute) + limits(-time.Minute, 90), turn(ahead-2*time.Hour) + output(ahead-time.Hour) + limits(ahead, 40)}, ahead, nil, 90, 90},
		{"one that is not, the turn out of the tail", []string{latest, turn(-2*time.Hour) + output(-time.Hour) + limits(-time.Minute, 90)}, ahead, []int64{all}, 90, 90},
		{"usage after one that is not from the future, no windows in the tail", []string{turn(-time.Minute) + limits(-time.Minute, 90) + latest, turn(ahead-3*time.Hour) + output(ahead-2*time.Hour) + usage(ahead-time.Hour, 30)}, ahead, nil, 90, 90},
		{"output alone after one that is not from the future and has no windows", []string{turn(-time.Minute) + usage(-time.Minute, 95), limits(ahead-3*time.Hour, 30) + output(ahead-2*time.Hour)}, ahead, nil, 95, -1},
		{"one that is not, written to when the clock ran ahead", []string{latest, turn(-2*time.Hour) + limits(-time.Hour, 90) + output(-time.Minute)}, ahead, []int64{all}, 90, 90},
		{"one that is not, a line from the future in the tail", []string{latest, turn(-2*time.Hour) + limits(-time.Hour, 90) + output(-time.Minute) + turn(ahead)}, ahead, []int64{all}, 90, 90},
		{"one that is not, back to lines from the future in the tail", []string{latest, turn(-2*time.Hour) + limits(-time.Hour, 90) + output(ahead) + turn(-time.Minute)}, ahead, []int64{all}, 90, 90},
		{"one that is not, no line in the tail", []string{latest, turn(-2*time.Hour) + limits(-time.Hour, 90) + long(-time.Minute)}, ahead, []int64{all}, 90, 90},
		{"usage from the future, a line that is not after it", []string{turn(-time.Minute) + usage(-time.Minute, 95), limits(-time.Hour, 90) + output(ahead-2*time.Hour) + usage(ahead-time.Hour, 30) + turn(-time.Minute)}, 0, nil, 95, -1},
		{"a later turn from the future, the usage's out of the tail", []string{turn(-2*time.Hour) + output(-time.Hour) + limits(-time.Minute, 90) + turn(ahead)}, 0, []int64{all}, 90, 90},
		{"a later turn from the future, of an older one without limits", []string{turn(-time.Minute) + tcLine(ts(-time.Minute), 95) + "\n", turn(-4*time.Minute) + output(-3*time.Minute) + tcLine(ts(-2*time.Minute), 30) + "\n" + turn(ahead)}, ahead, nil, 95, -1},
		{"no turn but a later one from the future, in a file read whole", []string{usage(-time.Minute, 90) + turn(ahead)}, 0, nil, 90, -1},
		{"one last written today", []string{latest, turn(-time.Hour) + limits(-time.Hour, 90) + output(-time.Minute)}, -time.Minute, []int64{all}, 90, 90},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			for i, lines := range c.rollouts {
				mtime := now.Add(ahead + time.Minute)
				if i > 0 {
					mtime = now.Add(c.mtime)
				}
				writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-00000000000"+strconv.Itoa(i)+".jsonl", lines, mtime)
			}
			var reads []int64
			rereadHook = func(size int64) { reads = append(reads, size) }
			t.Cleanup(func() { rereadHook = nil })

			got := Collect(Options{Root: root, Now: now})
			if !slices.Equal(reads, c.reads) {
				t.Errorf("read past the tails: %v, want %v", reads, c.reads)
			}
			if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != c.total {
				t.Errorf("Session = %+v, want %d tokens", got.Session, c.total)
			}
			used := -1.0
			if len(got.Limits) == 1 && got.Limits[0].UsedPct != nil {
				used = *got.Limits[0].UsedPct
			}
			if used != c.used {
				t.Errorf("Limits = %+v, want the weekly window at %v%%", got.Limits, c.used)
			}
		})
	}
}

// Without a Clock, the time a log is read at stands at Now.
func TestCollectWithoutAClock(t *testing.T) {
	root, day := bucketDay(t)
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	name := "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000001.jsonl"
	writeRollout(t, day, name, ctxLine("2026-09-26T12:01:00.000Z", "gpt-x", "/x")+"\n"+tcLine("2026-09-26T12:01:00.000Z", 5), now)
	if got := Collect(Options{Root: root, Now: now}); !got.Stale {
		t.Errorf("a minute after Now: Stale = false, want true (%s)", filepath.Join(day, name))
	}
}

// A tail is judged by one time, the clock's once it has been read. Judged again
// after the clock has been set back, the output here, a second old, would be from
// the future and the tail with it, and the usage before it not looked for (#601).
func TestSessionEventsJudgesATailByOneTime(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z") }
	filler := `{"timestamp":"` + ts(-time.Second) + `","type":"response_item","payload":{"text":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
	_, day := bucketDay(t)
	name := "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000000.jsonl"
	writeRollout(t, day, name, ctxLine(ts(-10*time.Minute), "gpt-x", "/x")+"\n"+tcLine(ts(-10*time.Minute), 90)+"\n"+strings.Repeat(filler, tailBytes*3/2/len(filler)), now)
	calls := 0
	clock := func() time.Time {
		if calls++; calls > 1 {
			return now.Add(-5 * time.Second)
		}
		return now
	}
	ahead := now.Add(48 * time.Hour)
	found, err := sessionEvents(filepath.Join(day, name), clock, &reading{at: ahead, future: true}, limitsFloor(ahead))
	if err != nil {
		t.Fatal(err)
	}
	if !found.tc.current() {
		t.Errorf("token_count = %+v, want the one from ten minutes ago", found.tc)
	}
}
