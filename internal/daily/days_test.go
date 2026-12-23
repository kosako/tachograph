package daily

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/pricing"
)

// daysClock pins a deterministic local clock for the multi-day tests: now is
// 02:00 on 2026-07-04, so "today" starts at that local midnight.
func daysClock() (now, today time.Time) {
	today = time.Date(2026, 7, 4, 0, 0, 0, 0, time.Local)
	return today.Add(2 * time.Hour), today
}

func dayKeyBack(today time.Time, back int) string {
	return DayKey(today.AddDate(0, 0, -back))
}

// One transcript touched today holds messages from three days; a second one
// last written two days ago holds a message from that day. Each message lands
// on its own day, the window's mtime filter keeps the older file when its day
// is inside the window, and today's figure is exactly ClaudeTotals.
func TestClaudeDaysSplitsMessagesByDay(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	proj := filepath.Join(root, "projects", "p")
	writeFile(t, filepath.Join(proj, "live.jsonl"),
		claudeMsg(today.AddDate(0, 0, -2).Add(10*time.Hour), 100, 0, 0, 10)+"\n"+
			claudeMsg(today.AddDate(0, 0, -1).Add(10*time.Hour), 200, 0, 0, 20)+"\n"+
			claudeMsg(today.Add(1*time.Hour), 300, 0, 0, 30)+"\n", now)
	old := today.AddDate(0, 0, -2).Add(11 * time.Hour)
	writeFile(t, filepath.Join(proj, "old.jsonl"), claudeMsg(old, 1000, 0, 0, 0)+"\n", old)

	got, err := ClaudeDays(root, today.AddDate(0, 0, -3), today.AddDate(0, 0, 1), noPrices)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{dayKeyBack(today, 2): 1110, dayKeyBack(today, 1): 220, dayKeyBack(today, 0): 330}
	for day, tokens := range want {
		if got[day].Tokens != tokens {
			t.Errorf("ClaudeDays[%s].Tokens = %d, want %d", day, got[day].Tokens, tokens)
		}
	}
	if _, ok := got[dayKeyBack(today, 3)]; ok {
		t.Errorf("ClaudeDays has an entry for a day without usage: %+v", got)
	}
	if len(got) != 3 {
		t.Errorf("ClaudeDays = %+v, want exactly 3 days", got)
	}

	// A window opening after old.jsonl's last write skips that file.
	got, err = ClaudeDays(root, today.AddDate(0, 0, -1), today.AddDate(0, 0, 1), noPrices)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got[dayKeyBack(today, 2)]; ok || len(got) != 2 {
		t.Errorf("ClaudeDays(2-day window) = %+v, want only the last two days", got)
	}

	tot := mustClaudeTotals(t, root, now, noPrices)
	if tot.Tokens != 330 {
		t.Errorf("ClaudeTotals.Tokens = %d, want 330 (today's row of ClaudeDays)", tot.Tokens)
	}
}

// A transcript last written before the window isn't read: it can't hold the
// window's messages. So an old one that can't be read doesn't leave the total
// unknown, and the lines of an old one aren't gone through — shown here with a
// line no such file would have, one inside the window (#590). One last written
// at the window's first instant can hold a message of that instant, and is.
func TestClaudeDaysSkipsTranscriptsLastWrittenBeforeWindow(t *testing.T) {
	now, today := daysClock()
	newRoot := func(t *testing.T) (root, old string) {
		root = t.TempDir()
		proj := filepath.Join(root, "projects", "p")
		writeFile(t, filepath.Join(proj, "live.jsonl"), claudeMsg(today.Add(time.Hour), 300, 0, 0, 30)+"\n", now)
		old = filepath.Join(proj, "old.jsonl")
		writeFile(t, old, claudeMsg(today.Add(time.Hour), 1000, 0, 0, 0)+"\n", today.Add(-time.Minute))
		writeFile(t, filepath.Join(proj, "midnight.jsonl"), claudeMsg(today, 5, 0, 0, 0)+"\n", today)
		return root, old
	}
	check := func(t *testing.T, root string) {
		t.Helper()
		got, err := ClaudeDays(root, today, DayStartFrom(today, 1), noPrices)
		if err != nil {
			t.Fatalf("ClaudeDays: %v", err)
		}
		if got[DayKey(today)].Tokens != 335 {
			t.Errorf("Tokens = %d, want 335 without the old transcript", got[DayKey(today)].Tokens)
		}
	}
	t.Run("readable", func(t *testing.T) {
		root, _ := newRoot(t)
		check(t, root)
	})
	t.Run("unreadable", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("file modes don't keep this user from reading")
		}
		root, old := newRoot(t)
		if err := os.Chmod(old, 0); err != nil {
			t.Fatal(err)
		}
		check(t, root)
	})
}

// A response copied forward into a second transcript (resume) is counted
// once even when the copies sit on different days' files.
func TestClaudeDaysDedupAcrossFiles(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	proj := filepath.Join(root, "projects", "p")
	ts := today.AddDate(0, 0, -1).Add(10 * time.Hour)
	writeFile(t, filepath.Join(proj, "a.jsonl"), claudeMsgID(ts, "msg_1", "req_1", 100, 0, 0, 10)+"\n", ts)
	writeFile(t, filepath.Join(proj, "b.jsonl"), claudeMsgID(ts, "msg_1", "req_1", 100, 0, 0, 10)+"\n", now)

	got, err := ClaudeDays(root, today.AddDate(0, 0, -1), today.AddDate(0, 0, 1), noPrices)
	if err != nil {
		t.Fatal(err)
	}
	if got[dayKeyBack(today, 1)].Tokens != 110 || len(got) != 1 {
		t.Errorf("ClaudeDays = %+v, want yesterday 110 only", got)
	}
}

// A response whose lines straddle midnight counts once on each day it
// appears, whatever window asks: today's row of a window that also holds
// yesterday equals the single-day ClaudeTotals and session_today, and
// yesterday's row equals a yesterday-only window (#435). A copy of the same
// response in a second transcript still counts once per day.
func TestClaudeDaysDedupPerDayAcrossMidnight(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	yesterday := today.AddDate(0, 0, -1)
	before := claudeMsgID(today.Add(-time.Second), "msg_mid", "req_mid", 10, 20, 100, 5)
	after := claudeMsgID(today.Add(time.Second), "msg_mid", "req_mid", 10, 20, 100, 5)
	proj := filepath.Join(root, "projects", "p")
	mainPath := filepath.Join(proj, "main.jsonl")
	writeFile(t, mainPath, before+"\n"+after+"\n", now)
	writeFile(t, filepath.Join(proj, "resumed.jsonl"), before+"\n"+after+"\n", now)

	windows := []struct {
		name     string
		from, to time.Time
		want     map[string]int64
	}{
		{"today only", today, today.AddDate(0, 0, 1), map[string]int64{DayKey(today): 135}},
		{"yesterday only", yesterday, today, map[string]int64{DayKey(yesterday): 135}},
		{"both days", yesterday, today.AddDate(0, 0, 1), map[string]int64{DayKey(yesterday): 135, DayKey(today): 135}},
	}
	for _, w := range windows {
		got, err := ClaudeDays(root, w.from, w.to, noPrices)
		if err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if len(got) != len(w.want) {
			t.Errorf("%s: ClaudeDays = %+v, want %d days", w.name, got, len(w.want))
		}
		for day, tokens := range w.want {
			if got[day].Tokens != tokens {
				t.Errorf("%s: ClaudeDays[%s].Tokens = %d, want %d", w.name, day, got[day].Tokens, tokens)
			}
		}
	}

	if tot := mustClaudeTotals(t, root, now, noPrices); tot.Tokens != 135 {
		t.Errorf("ClaudeTotals.Tokens = %d, want 135 (today's row of every window)", tot.Tokens)
	}
	if _, today, _ := ClaudeSessionTree(mainPath, now, noPrices, nil); today.Tokens != 135 {
		t.Errorf("session_today = %d, want 135 (today's row of every window)", today.Tokens)
	}
}

// A single Codex session that ran across three days contributes each day's
// growth to that day: the delta base of a day is the last snapshot before
// it. A snapshot past the window's end is left out without disturbing the
// earlier days.
func TestCodexDaysSplitsSessionGrowthByDay(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	d2 := today.AddDate(0, 0, -2)
	d1 := today.AddDate(0, 0, -1)
	writeFile(t, filepath.Join(codexDayDir(root, now, 2), "rollout-2026-07-02T10-00-00-019e5933-2289-7e72-88fd-111111111111.jsonl"),
		codexSessionAt(
			[2]any{d2.Add(10 * time.Hour).Format(time.RFC3339), 1000},
			[2]any{d2.Add(11 * time.Hour).Format(time.RFC3339), 1500},
			[2]any{d1.Add(9 * time.Hour).Format(time.RFC3339), 1800},
			[2]any{today.Add(1 * time.Hour).Format(time.RFC3339), 2000},
		), now)

	got, err := CodexDays(root, d2, today.AddDate(0, 0, 1), pricing.Table{"gpt-5.5": {In: 1}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{DayKey(d2): 1500, DayKey(d1): 300, DayKey(today): 200}
	for day, tokens := range want {
		if got[day].Tokens != tokens {
			t.Errorf("CodexDays[%s].Tokens = %d, want %d", day, got[day].Tokens, tokens)
		}
		if cost := float64(tokens) * 1 / 1e6; got[day].Cost != cost {
			t.Errorf("CodexDays[%s].Cost = %v, want %v", day, got[day].Cost, cost)
		}
	}
	if len(got) != 3 {
		t.Errorf("CodexDays = %+v, want exactly 3 days", got)
	}

	// Window ending yesterday: today's snapshot is outside it, yesterday's
	// delta is unchanged.
	got, err = CodexDays(root, d2, today, noPrices)
	if err != nil {
		t.Fatal(err)
	}
	if got[DayKey(d1)].Tokens != 300 || len(got) != 2 {
		t.Errorf("CodexDays(ending today) = %+v, want d2=1500 / d1=300 only", got)
	}

	if tot := mustCodexTotals(t, root, now, noPrices); tot.Tokens != 200 {
		t.Errorf("CodexTotals.Tokens = %d, want 200 (today's row of CodexDays)", tot.Tokens)
	}
}

// Each token_count's growth in cached input adds up over a day of several, and
// the first of a day grows from the day before's last. The rollout holds no
// per-response records, so its cumulative totals are all there is to go by
// (#590).
func TestCodexDaysCachedInputAddsUpWithinDay(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	session := `{"type":"turn_context","payload":{"model":"gpt-5.5"}}` + "\n"
	for _, e := range []struct {
		ts              time.Time
		in, cached, out int64
	}{
		{today.Add(-2 * time.Hour), 1000, 400, 100},
		{today.Add(-1 * time.Hour), 3000, 2000, 300},
		{today.Add(30 * time.Minute), 4000, 2600, 400},
		{today.Add(1 * time.Hour), 7000, 5000, 700},
	} {
		session += fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d,"total_tokens":%d}}}}`+"\n",
			e.ts.Format(time.RFC3339), e.in, e.cached, e.out, e.in+e.out)
	}
	writeFile(t, filepath.Join(codexDayDir(root, now, 1), "rollout-2026-07-03T22-00-00-019e5933-2289-7e72-88fd-cccccccccccc.jsonl"), session, now)

	got, err := CodexDays(root, DayStartFrom(today, -1), DayStartFrom(today, 1), pricing.Table{"gpt-5.5": {In: 2, Out: 8, CacheRead: 0.5}})
	if err != nil {
		t.Fatal(err)
	}
	for day, want := range map[string]Totals{
		dayKeyBack(today, 1): {Tokens: 3300, Input: 3000, CachedInput: 2000, Output: 300, Cost: (1000*2.0 + 2000*0.5 + 300*8.0) / 1e6},
		dayKeyBack(today, 0): {Tokens: 4400, Input: 4000, CachedInput: 3000, Output: 400, Cost: (1000*2.0 + 3000*0.5 + 400*8.0) / 1e6},
	} {
		if got[day] != want {
			t.Errorf("CodexDays[%s] = %+v, want %+v", day, got[day], want)
		}
	}
}

// A session resumed inside the window carries its cumulative forward from a
// file last written before the window opened; that file supplies the delta
// base for the first day the session appears in, and later days chain from
// the resumed file's own snapshots.
func TestCodexDaysResumeChainsBaseAcrossDays(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	d1 := today.AddDate(0, 0, -1)
	id := "019e5933-2289-7e72-88fd-222222222222"
	final := today.AddDate(0, 0, -3).Add(20 * time.Hour)
	writeFile(t, filepath.Join(codexDayDir(root, now, 3), "rollout-2026-07-01T20-00-00-"+id+".jsonl"),
		codexSessionAt([2]any{final.Format(time.RFC3339), 100000}), final)
	writeFile(t, filepath.Join(codexDayDir(root, now, 1), "rollout-2026-07-03T09-00-00-"+id+".jsonl"),
		codexSessionAt(
			[2]any{d1.Add(9 * time.Hour).Format(time.RFC3339), 120000},
			[2]any{today.Add(1 * time.Hour).Format(time.RFC3339), 150000},
		), now)

	got, err := CodexDays(root, today.AddDate(0, 0, -2), today.AddDate(0, 0, 1), noPrices)
	if err != nil {
		t.Fatal(err)
	}
	if got[DayKey(d1)].Tokens != 20000 || got[DayKey(today)].Tokens != 30000 || len(got) != 2 {
		t.Errorf("CodexDays = %+v, want yesterday 20000 (120000-100000 from the old file) / today 30000", got)
	}
}

// When the session resumed shortly before the window opened, both files hold
// a snapshot before it: the old file's last one and the resumed file's own,
// which carries the cumulative further. The window's first day takes the
// larger as its base, and the next day chains from that day's last (#376).
func TestCodexDaysResumeBeforeWindowUsesLargerBase(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	d1 := today.AddDate(0, 0, -1)
	id := "019e5933-2289-7e72-88fd-bcbcbcbcbcbc"
	final := d1.Add(-4 * time.Hour) // the old file's last write: 20:00 the day before the window
	writeFile(t, filepath.Join(codexDayDir(root, now, 2), "rollout-2026-07-02T18-00-00-"+id+".jsonl"),
		codexSessionAt([2]any{final.Format(time.RFC3339), 100000}), final)
	// Resumed at 23:20 into a second file that crosses into the window.
	writeFile(t, filepath.Join(codexDayDir(root, now, 2), "rollout-2026-07-02T23-20-00-"+id+".jsonl"),
		codexSessionAt(
			[2]any{d1.Add(-30 * time.Minute).Format(time.RFC3339), 130000},
			[2]any{d1.Add(1 * time.Hour).Format(time.RFC3339), 150000},
			[2]any{today.Add(1 * time.Hour).Format(time.RFC3339), 160000},
		), now)

	got, err := CodexDays(root, d1, today.AddDate(0, 0, 1), noPrices)
	if err != nil {
		t.Fatal(err)
	}
	if got[DayKey(d1)].Tokens != 20000 || got[DayKey(today)].Tokens != 10000 || len(got) != 2 {
		t.Errorf("CodexDays = %+v, want yesterday 20000 (150000-130000, the larger base) / today 10000", got)
	}
}

// A rollout without parsable timestamps is attributed whole to its own day
// directory when that day is inside the window, and dropped otherwise.
func TestCodexDaysTimestampLessRolloutUsesDirectoryDay(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	writeFile(t, filepath.Join(codexDayDir(root, now, 1), "s1.jsonl"), codexSession(700), now)
	writeFile(t, filepath.Join(codexDayDir(root, now, 5), "s2.jsonl"), codexSession(9999), now)

	got, err := CodexDays(root, today.AddDate(0, 0, -2), today.AddDate(0, 0, 1), noPrices)
	if err != nil {
		t.Fatal(err)
	}
	if got[dayKeyBack(today, 1)].Tokens != 700 || len(got) != 1 {
		t.Errorf("CodexDays = %+v, want yesterday 700 only", got)
	}
}

// An unreadable day directory inside the window makes the whole result
// unknown (#180), even when it isn't today's.
func TestCodexDaysErrorWhenWindowDayDirUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a plain file where the directory goes reads as missing on Windows, so it can't stand in for an unreadable directory there")
	}
	root := t.TempDir()
	now, today := daysClock()
	writeFile(t, filepath.Join(codexDayDir(root, now, 0), "s1.jsonl"), codexSession(100), now)
	// A regular file where yesterday's directory should be: listing it fails.
	writeFile(t, codexDayDir(root, now, 1), "not a directory", now)

	if _, err := CodexDays(root, today.AddDate(0, 0, -1), today.AddDate(0, 0, 1), noPrices); err == nil {
		t.Error("CodexDays = nil error, want an error for the unlistable day directory")
	}
}

// An unreadable directory outside the window makes the result unknown too
// (#187): a resumed session's rollout stays in its start day's directory
// however old, so what can't be listed may hold today's growth. Only the
// rollout listing reports it — the window's day checks never look there —
// whether a day's directory or a month's is unreadable.
func TestCodexTotalsErrorWhenOldDirUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that permission bits make unreadable")
	}
	for _, level := range []string{"day", "month"} {
		t.Run(level, func(t *testing.T) {
			root := t.TempDir()
			now, _ := daysClock()
			writeFile(t, filepath.Join(codexDayDir(root, now, 0), "s1.jsonl"), codexSession(100), now)
			dir := codexDayDir(root, now, 40) // in an earlier month than today
			writeFile(t, filepath.Join(dir, "s2.jsonl"), codexSession(9999), now.AddDate(0, 0, -40))
			if got := mustCodexTotals(t, root, now, noPrices); got.Tokens != 100 {
				t.Fatalf("readable: Tokens = %d, want 100 (today's rollout only)", got.Tokens)
			}
			if level == "month" {
				dir = filepath.Dir(dir)
			}
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

			if _, err := CodexTotals(root, now, noPrices); err == nil {
				t.Errorf("CodexTotals = nil error, want an error for the unlistable %s directory", level)
			}
		})
	}
}
