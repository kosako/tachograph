package daily

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/pricing"
	"github.com/kosako/tachograph/internal/zst/zsttest"
)

// storedRollout is a rollout of a tree that is compressed or archived in the
// tests below: the days ago its session started and it was last written, the
// end of its name, and its text.
type storedRollout struct {
	started, written int
	id, text         string
}

func (r storedRollout) name(now time.Time) string {
	return "rollout-" + now.AddDate(0, 0, -r.started).Format("2006-01-02") + "T01-00-00-" + r.id + ".jsonl"
}

func (r storedRollout) path(root string, now time.Time) string {
	return filepath.Join(codexDayDir(root, now, r.started), r.name(now))
}

func (r storedRollout) mod(now time.Time) time.Time {
	return now.AddDate(0, 0, -r.written)
}

// compress replaces the plain rollout at path with a compressed one, as Codex
// does: the name with .zst after it, the mtime kept.
func compress(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path+".zst", string(zsttest.Frame(b)), info.ModTime())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// archive moves the rollout at path as archiving its thread does.
func archive(t *testing.T, root, path string) {
	t.Helper()
	dir := filepath.Join(root, "archived_sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(dir, filepath.Base(path))); err != nil {
		t.Fatal(err)
	}
}

func pinTimeNow(t *testing.T, now time.Time) {
	t.Helper()
	t.Cleanup(func() { timeNow = time.Now })
	timeNow = func() time.Time { return now }
}

// A day's figure is the same however its rollouts are kept — plain, compressed
// a week after their last write, archived, or both — and however many days are
// asked for along with it (#583).
func TestCodexDaysSameHoweverRolloutsAreStored(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	noTime := func(total int) string {
		return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"total_tokens":%d}}}}`, total, total)
	}
	id := func(n int) string { return fmt.Sprintf("019e5933-2289-7e72-88fd-%012d", n) }
	rollouts := []storedRollout{
		{20, 20, id(1), codexSessionAt([2]any{at(20), 1000})},
		// Days within one rollout.
		{12, 8, id(2), codexSessionAt([2]any{at(12), 100}, [2]any{at(10), 300}, [2]any{at(8), 700})},
		// Sessions resumed into a second rollout: one while the first is long
		// compressed, one with both compressed.
		{9, 9, id(3), codexSessionAt([2]any{at(9), 5000})},
		{1, 0, id(3), codexSessionAt([2]any{at(1), 6000}, [2]any{at(0), 6500})},
		{14, 14, id(4), codexSessionAt([2]any{at(14), 1000})},
		{8, 8, id(4), codexSessionAt([2]any{at(8), 1600})},
		{3, 3, id(5), codexSessionAt([2]any{at(3), 30})},
		{0, 0, id(6), codexSessionAt([2]any{at(0), 11})},
		// Without timestamps the day directory places it; without an id the
		// name tells it from others.
		{9, 9, id(7), noTime(40)},
		{2, 2, id(8), noTime(2)},
		{9, 9, "no-id", codexSessionAt([2]any{at(9), 7})},
		// The same time and total in two rollouts, of two models: the first
		// by name is the one that spent it.
		{9, 9, id(9), codexSessionAt([2]any{at(9), 400})},
		{8, 8, id(9), strings.Replace(codexSessionAt([2]any{at(9), 400}, [2]any{at(8), 900}), "gpt-5.5", "gpt-b", 1)},
	}
	type day struct{ a, b, noModel int64 } // tokens of gpt-5.5, of gpt-b, and of no model
	want := map[int]day{                   // by days ago
		20: {a: 1000}, 14: {a: 1000}, 12: {a: 100}, 10: {a: 200},
		9: {a: 5000 + 7 + 400, noModel: 40},
		8: {a: 400 + 600, b: 500},
		3: {a: 30}, 2: {noModel: 2}, 1: {a: 1000}, 0: {a: 500 + 11},
	}
	prices := pricing.Table{"gpt-5.5": {In: 2, Out: 8, CacheRead: 0.5}, "gpt-b": {In: 20, Out: 80, CacheRead: 5}}

	cold := func(r storedRollout) bool { return r.written > 7 }
	for name, store := range map[string]func(root, path string, r storedRollout){
		"plain": func(string, string, storedRollout) {},
		"compressed": func(root, path string, r storedRollout) {
			if cold(r) {
				compress(t, path)
			}
		},
		// While Codex compresses one or puts it back, both are there. The
		// plain one is read: the other is damaged here to tell.
		"both": func(root, path string, r storedRollout) {
			if cold(r) {
				writeFile(t, path+".zst", "damaged", r.mod(now))
			}
		},
		"archived": func(root, path string, r storedRollout) { archive(t, root, path) },
		"the later ones archived": func(root, path string, r storedRollout) {
			if r.started <= 8 {
				archive(t, root, path)
			}
		},
		"archived and compressed": func(root, path string, r storedRollout) {
			if cold(r) {
				compress(t, path)
				path += ".zst"
			}
			archive(t, root, path)
		},
	} {
		root := t.TempDir()
		for _, r := range rollouts {
			writeFile(t, r.path(root, now), r.text, r.mod(now))
			store(root, r.path(root, now), r)
		}
		for _, n := range []int{1, 2, 4, 6, 7, 8, 9, 10, 11, 15, 30} {
			got, err := CodexDays(root, DayStartFrom(today, -(n-1)), DayStartFrom(today, 1), prices)
			if err != nil {
				t.Errorf("%s, %d days: %v", name, n, err)
				continue
			}
			for back := range 30 {
				var w day
				if back < n {
					w = want[back]
				}
				tokens, cost := w.a+w.b+w.noModel, float64(w.a*2+w.b*20)/1e6
				if d := got[dayKeyBack(today, back)]; d.Tokens != tokens || math.Abs(d.Cost-cost) > 1e-12 {
					t.Errorf("%s, %d days: %d days ago = %d tokens, $%v, want %d, $%v", name, n, back, d.Tokens, d.Cost, tokens, cost)
				}
			}
		}
	}
}

// Should Codex compress a rollout sooner than it does now, a session of the
// days asked for still counts.
func TestCodexDaysCountsRolloutsCompressedEarly(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	pinTimeNow(t, now)
	r := storedRollout{2, 2, "019e5933-2289-7e72-88fd-cccccccccccc", codexSessionAt([2]any{today.AddDate(0, 0, -2).Add(time.Hour).Format(time.RFC3339), 100})}
	writeFile(t, r.path(root, now), r.text, r.mod(now))
	compress(t, r.path(root, now))
	days, err := CodexDays(root, DayStartFrom(today, -6), DayStartFrom(today, 1), noPrices)
	if got := days[dayKeyBack(today, 2)].Tokens; err != nil || got != 100 {
		t.Errorf("2 days ago = %d, %v, want 100", got, err)
	}
}

// A rollout without parsable timestamps is of its start day however short the
// window: a thread resumed since counts from what it had come to.
func TestCodexDaysTimestamplessRolloutIsTheResumedOnesBase(t *testing.T) {
	const id = "019e5933-2289-7e72-88fd-cccccccccccc"
	now, today := daysClock()
	pinTimeNow(t, now)
	for _, stored := range []bool{false, true} {
		root := t.TempDir()
		for _, r := range []storedRollout{
			{10, 10, id, codexSession(100)},
			{0, 0, id, codexSessionAt([2]any{today.Add(time.Hour).Format(time.RFC3339), 150})},
		} {
			writeFile(t, r.path(root, now), r.text, r.mod(now))
			if stored && r.started > 0 {
				compress(t, r.path(root, now))
			}
		}
		for _, days := range []int{1, 7, 8, 15} {
			got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), noPrices)
			if err != nil || got[dayKeyBack(today, 0)].Tokens != 50 {
				t.Errorf("compressed %v, %d days: %v, %v, want 50 today", stored, days, got, err)
			}
		}
	}
}

// Seven days in which the clocks go back are an hour longer than it takes Codex
// to compress a rollout: one last written in the first of them is counted.
func TestCodexDaysCountsCompressedInWeekClocksGoBack(t *testing.T) {
	setLocal(t, loadLocation(t, "America/New_York"))
	now := time.Date(2026, 11, 1, 23, 30, 0, 0, time.Local)
	pinTimeNow(t, now)
	first := DayStartFrom(now, -6)
	r := storedRollout{started: 7, id: "019e5933-2289-7e72-88fd-cccccccccccc", text: codexSessionAt([2]any{first.Add(10 * time.Minute).Format(time.RFC3339), 100})}
	root := t.TempDir()
	path := r.path(root, now)
	writeFile(t, path, r.text, first.Add(10*time.Minute))
	compress(t, path)
	days, err := CodexDays(root, first, DayStartFrom(now, 1), noPrices)
	if got := days["2026-10-26"].Tokens; err != nil || got != 100 {
		t.Errorf("the first day = %d, %v, want 100", got, err)
	}
}

// A compressed rollout that is damaged or cut short leaves the days it could
// count in unknown, as an unreadable plain one does — and only those: a window
// it can't count in isn't kept from its figures.
func TestCodexDaysDamagedCompressedRolloutIsUnknown(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	const id = "019e5933-2289-7e72-88fd-cccccccccccc"
	old := storedRollout{10, 10, id, codexSessionAt([2]any{at(10), 100})}
	frame := zsttest.Frame([]byte(old.text))
	for name, b := range map[string][]byte{
		"empty":         {},
		"cut short":     frame[:len(frame)-1],
		"not Zstandard": []byte(old.text),
	} {
		for _, c := range []struct {
			what    string
			resumed string // the id of a rollout written today
			days    int
			unknown bool
		}{
			{"in the window", "", 15, true},
			{"before the window", "", 7, false},
			{"before the window, its session resumed", id, 7, true},
			{"before the window, another session", "019e5933-2289-7e72-88fd-dddddddddddd", 7, false},
		} {
			root := t.TempDir()
			writeFile(t, old.path(root, now)+".zst", string(b), old.mod(now))
			if c.resumed != "" {
				r := storedRollout{0, 0, c.resumed, codexSessionAt([2]any{at(0), 150})}
				writeFile(t, r.path(root, now), r.text, r.mod(now))
			}
			got, err := CodexDays(root, DayStartFrom(today, -(c.days-1)), DayStartFrom(today, 1), noPrices)
			if (err != nil) != c.unknown {
				t.Errorf("%s, %s: %v, %v, want an error: %v", name, c.what, got, err, c.unknown)
			}
		}
	}
}

// A compressed rollout of a day in the window whose mtime can't be read isn't
// taken for an old one: the figures are unknown, however short the window.
func TestCodexDaysErrorWhenCompressedCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on windows")
	}
	now, today := daysClock()
	pinTimeNow(t, now)
	for _, days := range []int{1, 7, 15} {
		root := t.TempDir()
		r := storedRollout{started: 0, id: "019e5933-2289-7e72-88fd-cccccccccccc"}
		if err := os.MkdirAll(filepath.Dir(r.path(root, now)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "gone"), r.path(root, now)+".zst"); err != nil {
			t.Fatal(err)
		}
		if got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), noPrices); err == nil {
			t.Errorf("%d days: %v, want an error", days, got)
		}
	}
}

// A rollout last written before the window that is gone by the time it is
// looked at again leaves the figures known: it held nothing of the window.
func TestCodexDaysOldRolloutDeletedWhileReading(t *testing.T) {
	now, today := daysClock()
	root := t.TempDir()
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	live := storedRollout{0, 0, "019e5933-2289-7e72-88fd-cccccccccccc", codexSessionAt([2]any{at(0), 100})}
	old := storedRollout{10, 10, "019e5933-2289-7e72-88fd-dddddddddddd", codexSessionAt([2]any{at(10), 300})}
	for _, r := range []storedRollout{live, old} {
		writeFile(t, r.path(root, now), r.text, r.mod(now))
	}
	prev := openRollout
	t.Cleanup(func() { openRollout = prev })
	openRollout = func(f codex.RolloutFile) (io.ReadCloser, error) {
		if err := os.Remove(old.path(root, now)); err != nil {
			t.Error(err)
		}
		return prev(f)
	}
	if got := mustCodexTotals(t, root, now, noPrices).Tokens; got != 100 {
		t.Errorf("today = %d, want 100", got)
	}
}

// Codex compresses, puts back and archives rollouts whenever it likes. One
// that is no longer where it was listed is read where it is now, and one that
// was put back to go on writing counts what was written.
func TestCodexDaysFollowsRolloutsMovedWhileReading(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	id := func(c string) string { return "019e5933-2289-7e72-88fd-" + strings.Repeat(c, 12) }
	first := storedRollout{0, 0, id("a"), codexSessionAt([2]any{at(0), 1})}
	live := storedRollout{0, 0, id("b"), codexSessionAt([2]any{at(0), 20})}
	compressed := storedRollout{10, 10, id("c"), codexSessionAt([2]any{at(10), 300})}
	resumed := storedRollout{10, 0, id("c"), codexSessionAt([2]any{at(10), 300}, [2]any{at(0), 4300})}

	prev := openRollout
	t.Cleanup(func() { openRollout = prev })
	for _, c := range []struct {
		days int
		old  int64 // 10 days ago
	}{
		{15, 300},
		{8, 0}, // the compressed one was last written before the window
	} {
		root := t.TempDir()
		for _, r := range []storedRollout{first, live, compressed} {
			writeFile(t, r.path(root, now), r.text, r.mod(now))
		}
		compress(t, compressed.path(root, now))
		moved := false
		openRollout = func(f codex.RolloutFile) (io.ReadCloser, error) {
			if !moved { // everything is listed, nothing read yet
				moved = true
				archive(t, root, live.path(root, now))
				writeFile(t, resumed.path(root, now), resumed.text, resumed.mod(now))
				if err := os.Remove(compressed.path(root, now) + ".zst"); err != nil {
					t.Error(err)
				}
			}
			return prev(f)
		}
		days, err := CodexDays(root, DayStartFrom(today, -(c.days-1)), DayStartFrom(today, 1), noPrices)
		if err != nil {
			t.Errorf("%d days: %v", c.days, err)
			continue
		}
		if got, old := days[DayKey(now)].Tokens, days[dayKeyBack(today, 10)].Tokens; got != 1+20+4000 || old != c.old {
			t.Errorf("%d days: today = %d, 10 days ago = %d, want %d and %d", c.days, got, old, 1+20+4000, c.old)
		}
	}
}

// The archive directory is listed like the day directories: missing it is no
// archived rollouts, and being unable to list it makes the totals unknown.
func TestCodexTotalsErrorWhenArchiveUnlistable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a plain file where the directory goes reads as missing on Windows, so it can't stand in for an unreadable directory there")
	}
	root := t.TempDir()
	now, today := daysClock()
	r := storedRollout{0, 0, "019e5933-2289-7e72-88fd-cccccccccccc", codexSessionAt([2]any{today.Add(time.Hour).Format(time.RFC3339), 100})}
	writeFile(t, r.path(root, now), r.text, r.mod(now))
	if got := mustCodexTotals(t, root, now, noPrices).Tokens; got != 100 {
		t.Errorf("without an archive: %d, want 100", got)
	}
	writeFile(t, filepath.Join(root, "archived_sessions"), "not a directory", now)
	if got, err := CodexTotals(root, now, noPrices); err == nil {
		t.Errorf("with a file in its place: %+v, want an error", got)
	}
}
