package daily

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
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
		// A thread taken back to an earlier turn goes on in a rollout with an id
		// of its own, from the total it had.
		{9, 9, id(10), codexSessionAt([2]any{at(9), 1000})},
		{1, 1, id(10) + "_" + id(11), codexSessionAt([2]any{at(1), 1700})},
	}
	type day struct{ a, b, noModel int64 } // tokens of gpt-5.5, of gpt-b, and of no model
	want := map[int]day{                   // by days ago
		20: {a: 1000}, 14: {a: 1000}, 12: {a: 100}, 10: {a: 200},
		9: {a: 5000 + 7 + 400 + 1000, noModel: 40},
		8: {a: 400 + 600, b: 500},
		3: {a: 30}, 2: {noModel: 2}, 1: {a: 1000 + 700}, 0: {a: 500 + 11},
	}
	prices := pricing.Table{"gpt-5.5": {In: 2, Out: 8, CacheRead: 0.5}, "gpt-b": {In: 20, Out: 80, CacheRead: 5}}

	cold := func(r storedRollout) bool { return r.written > 7 }
	named := func(r storedRollout) bool { return r.id != "no-id" } // Codex archives no other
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
		"archived": func(root, path string, r storedRollout) {
			if named(r) {
				archive(t, root, path)
			}
		},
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
			if named(r) {
				archive(t, root, path)
			}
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

// What a thread used today, and at which model, is the same however long the
// window: it goes on from what its earlier rollouts had come to and the model
// they had, whether the window holds them or not, and compressed or not.
func TestCodexDaysSameHoweverLongTheWindow(t *testing.T) {
	const id = "019e5933-2289-7e72-88fd-cccccccccccc"
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back, hour int) time.Time { return today.AddDate(0, 0, -back).Add(time.Duration(hour) * time.Hour) }
	model := func(name string) []any { return []any{"ctx", name} }
	total := func(back, hour int, n int64) []any { return []any{"tc", at(back, hour).Format(time.RFC3339), n} }
	noTime := func(n int64) []any { return []any{"tc", "x", n} }
	type rollout struct {
		back, hour int
		lines      [][]any
	}
	for _, c := range []struct {
		what     string
		rollouts []rollout
		tokens   int64
		cost     float64 // gpt-a at 1 a million, gpt-b at 10
	}{
		{"resumed after one without timestamps", []rollout{
			{10, 20, [][]any{model("gpt-a"), noTime(100_000)}},
			{0, 1, [][]any{total(0, 1, 150_000)}},
		}, 50_000, 0.05},
		{"another model since the one without timestamps", []rollout{
			{10, 20, [][]any{model("gpt-a"), noTime(100_000)}},
			{1, 20, [][]any{model("gpt-b"), total(1, 20, 100_000)}},
			{0, 1, [][]any{total(0, 1, 150_000)}},
		}, 50_000, 0.5},
		// Without timestamps it is of the time its name tells.
		{"resumed the day of the one without timestamps", []rollout{
			{10, 20, [][]any{model("gpt-a"), noTime(100_000)}},
			{10, 22, [][]any{model("gpt-b"), total(10, 22, 150_000)}},
			{1, 20, [][]any{total(1, 20, 150_000)}},
			{0, 1, [][]any{total(0, 1, 200_000)}},
		}, 50_000, 0.5},
		{"a smaller total last", []rollout{
			{10, 20, [][]any{model("gpt-b"), total(10, 20, 150_000)}},
			{10, 22, [][]any{model("gpt-a"), total(10, 22, 100_000)}},
			{1, 20, [][]any{total(1, 20, 150_000)}},
			{0, 1, [][]any{total(0, 1, 200_000)}},
		}, 50_000, 0.05},
		{"no model since", []rollout{
			{10, 20, [][]any{model("gpt-a"), total(10, 20, 100_000), model("gpt-b"), total(10, 21, 120_000)}},
			{9, 20, [][]any{total(9, 20, 130_000)}},
			{3, 20, [][]any{total(3, 20, 130_000)}},
			{0, 1, [][]any{total(0, 1, 180_000)}},
		}, 50_000, 0.5},
	} {
		for _, compressed := range []bool{false, true} {
			root := t.TempDir()
			for _, r := range c.rollouts {
				path := storedRollout{started: r.back, id: id}.path(root, now)
				path = strings.Replace(path, "T01-", fmt.Sprintf("T%02d-", r.hour), 1)
				writeFile(t, path, codexModelSwitchSession(r.lines...), at(r.back, r.hour))
				if compressed && r.back > 7 {
					compress(t, path)
				}
			}
			for _, days := range []int{1, 2, 7, 8, 15} {
				got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), pricing.Table{"gpt-a": {In: 1}, "gpt-b": {In: 10}})
				if used := got[dayKeyBack(today, 0)]; err != nil || used.Tokens != c.tokens || used.Cost != c.cost {
					t.Errorf("%s, compressed %v, %d days: %d tokens at $%v, %v, want %d at $%v", c.what, compressed, days, used.Tokens, used.Cost, err, c.tokens, c.cost)
				}
			}
		}
	}
}

// However many compressed rollouts have piled up, a week's or a day's totals
// don't look at one again.
func TestCodexDaysAsksNoOldCompressedMtime(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	root := t.TempDir()
	for i := range 20 {
		r := storedRollout{10, 10, fmt.Sprintf("019e5933-2289-7e72-88fd-%012d", i), codexSessionAt([2]any{at(10), 100})}
		writeFile(t, r.path(root, now), r.text, r.mod(now))
		compress(t, r.path(root, now))
	}
	// Two looked at: written before the window, and compressed inside it.
	plain := storedRollout{10, 10, "019e5933-2289-7e72-88fd-aaaaaaaaaaaa", codexSessionAt([2]any{at(10), 100})}
	early := storedRollout{0, 0, "019e5933-2289-7e72-88fd-bbbbbbbbbbbb", codexSessionAt([2]any{at(0), 100})}
	for _, r := range []storedRollout{plain, early} {
		writeFile(t, r.path(root, now), r.text, r.mod(now))
	}
	compress(t, early.path(root, now))
	prev := statRollout
	t.Cleanup(func() { statRollout = prev })
	for _, days := range []int{1, 7} {
		var asked []string
		statRollout = func(f codex.RolloutFile) (os.FileInfo, error) {
			asked = append(asked, filepath.Base(f.Path))
			return prev(f)
		}
		got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), noPrices)
		if err != nil || got[dayKeyBack(today, 0)].Tokens != 100 || len(asked) != 2 {
			t.Errorf("%d days: %v, %v, asked for the mtime of %v, want 100 today and two asked for", days, got, err, asked)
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
	const id, other = "019e5933-2289-7e72-88fd-cccccccccccc", "019e5933-2289-7e72-88fd-dddddddddddd"
	old := storedRollout{10, 10, id, codexSessionAt([2]any{at(10), 100})}
	yesterday := storedRollout{1, 1, other, codexSessionAt([2]any{at(1), 7})}
	frame := zsttest.Frame([]byte(old.text))
	for name, b := range map[string][]byte{
		"empty":         {},
		"cut short":     frame[:len(frame)-1],
		"not Zstandard": []byte(old.text),
	} {
		for _, c := range []struct {
			what     string
			again    *storedRollout // the session's later rollout
			from, to int            // the window's first and last day, by days ago
			unknown  bool
		}{
			{"in the window", nil, 14, 0, true},
			{"before the window", nil, 6, 0, false},
			{"before the window, its session resumed", &storedRollout{0, 0, id, codexSessionAt([2]any{at(0), 150})}, 6, 0, true},
			{"before the window, its session resumed on the last day", &storedRollout{1, 1, id, codexSessionAt([2]any{at(1), 150})}, 6, 1, true},
			{"before the window, a response of its session recorded in it", &storedRollout{0, 0, id, recordLine(at(0), id, "resp-1", "gpt-5.5", 1)}, 6, 0, true},
			{"before the window, its session resumed after it", &storedRollout{0, 0, id, codexSessionAt([2]any{at(0), 150})}, 6, 1, false},
			{"before the window, its session gone on with but not used", &storedRollout{0, 0, id, metaLine(at(0), id, `,"forked_from_id":"`+other+`"`)}, 6, 0, false},
			{"before the window, as all its session used", &storedRollout{9, 0, id, codexSessionAt([2]any{at(9), 150})}, 6, 0, false},
		} {
			root := t.TempDir()
			writeFile(t, old.path(root, now)+".zst", string(b), old.mod(now))
			writeFile(t, yesterday.path(root, now), yesterday.text, yesterday.mod(now))
			if c.again != nil {
				writeFile(t, c.again.path(root, now), c.again.text, c.again.mod(now))
			}
			got, err := CodexDays(root, DayStartFrom(today, -c.from), DayStartFrom(today, 1-c.to), noPrices)
			if (err != nil) != c.unknown || err == nil && got[dayKeyBack(today, 1)].Tokens != 7 {
				t.Errorf("%s, %s: %v, %v, want an error: %v, or 7 yesterday", name, c.what, got, err, c.unknown)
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
// was put back to go on writing counts what was written: whichever way it was
// kept and is kept now, and however long the window.
func TestCodexDaysFollowsRolloutsMovedWhileReading(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	id := func(c string) string { return "019e5933-2289-7e72-88fd-" + strings.Repeat(c, 12) }
	first := storedRollout{0, 0, id("a"), codexSessionAt([2]any{at(0), 1})}
	live := storedRollout{0, 0, id("b"), codexSessionAt([2]any{at(0), 20})}
	// A thread of 10 days ago, resumed today in its rollout or in another one.
	cold := storedRollout{10, 10, id("c"), codexSessionAt([2]any{at(10), 300})}
	resumed := storedRollout{10, 0, id("c"), codexSessionAt([2]any{at(10), 300}, [2]any{at(0), 4300})}
	another := storedRollout{0, 0, id("c"), codexSessionAt([2]any{at(0), 4300})}

	put := func(root string, r storedRollout, archived, compressed bool) {
		path := r.path(root, now)
		if archived {
			path = filepath.Join(root, "archived_sessions", r.name(now))
		}
		writeFile(t, path, r.text, r.mod(now))
		if compressed {
			compress(t, path)
		}
	}
	remove := func(root string) {
		for _, dir := range []string{filepath.Dir(cold.path(root, now)), filepath.Join(root, "archived_sessions")} {
			for _, ext := range []string{"", ".zst"} {
				if err := os.Remove(filepath.Join(dir, cold.name(now)+ext)); err != nil && !os.IsNotExist(err) {
					t.Error(err)
				}
			}
		}
	}
	prev := openRollout
	t.Cleanup(func() { openRollout = prev })
	// Codex compresses none until a week after its last write, so one written to
	// today is a plain file, in the archive or not.
	kept := []string{"plain", "compressed", "archived", "archived and compressed"}
	written := []string{"plain and written to", "archived and written to"}
	for from, was := range kept {
		for to, is := range append(kept, written...) {
			for _, days := range []int{1, 7, 8, 15} {
				root := t.TempDir()
				put(root, first, false, false)
				put(root, live, false, false)
				put(root, cold, from >= 2, from%2 == 1)
				inPlace := to >= len(kept)
				if !inPlace {
					put(root, another, false, false)
				}
				moved := false
				openRollout = func(f codex.RolloutFile) (io.ReadCloser, error) {
					if !moved { // everything is listed, nothing read yet
						moved = true
						archive(t, root, live.path(root, now))
						remove(root)
						if inPlace {
							put(root, resumed, is == written[1], false)
						} else {
							put(root, cold, to >= 2, to%2 == 1)
						}
					}
					return prev(f)
				}
				var old int64
				if days > 10 {
					old = 300
				}
				got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), noPrices)
				if now, then := got[DayKey(now)].Tokens, got[dayKeyBack(today, 10)].Tokens; err != nil || now != 1+20+4000 || then != old {
					t.Errorf("%s, then %s, %d days: today = %d, 10 days ago = %d, %v, want %d and %d", was, is, days, now, then, err, 1+20+4000, old)
				}
			}
		}
	}
}

// Not being able to tell whether a compressed rollout was put back leaves the
// figures unknown.
func TestCodexDaysErrorWhenDayCannotBeListedAgain(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that permission bits make unreadable")
	}
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	root := t.TempDir()
	live := storedRollout{0, 0, "019e5933-2289-7e72-88fd-cccccccccccc", codexSessionAt([2]any{at(0), 100})}
	cold := storedRollout{10, 10, "019e5933-2289-7e72-88fd-dddddddddddd", codexSessionAt([2]any{at(10), 300})}
	for _, r := range []storedRollout{live, cold} {
		writeFile(t, r.path(root, now), r.text, r.mod(now))
	}
	compress(t, cold.path(root, now))
	day := filepath.Dir(cold.path(root, now))
	prev := openRollout
	t.Cleanup(func() { openRollout = prev; os.Chmod(day, 0o755) })
	openRollout = func(f codex.RolloutFile) (io.ReadCloser, error) {
		if err := os.Chmod(day, 0); err != nil {
			t.Error(err)
		}
		return prev(f)
	}
	if got, _, err := CodexTotals(root, now, noPrices); err == nil {
		t.Errorf("%+v, want an error", got)
	}
}

// A rollout there twice when listed, whose plain file is archived before it is
// read, is read from that one still: what is left beside it can be cut short.
func TestCodexDaysReadsThePlainOneOfTwoMoved(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	root := t.TempDir()
	r := storedRollout{10, 10, "019e5933-2289-7e72-88fd-cccccccccccc", codexSessionAt([2]any{today.AddDate(0, 0, -10).Add(time.Hour).Format(time.RFC3339), 300})}
	writeFile(t, r.path(root, now), r.text, r.mod(now))
	writeFile(t, r.path(root, now)+".zst", "cut short", r.mod(now))
	prev := openRollout
	t.Cleanup(func() { openRollout = prev })
	openRollout = func(f codex.RolloutFile) (io.ReadCloser, error) {
		archive(t, root, r.path(root, now))
		return prev(f)
	}
	got, err := CodexDays(root, DayStartFrom(today, -14), DayStartFrom(today, 1), noPrices)
	if err != nil || got[dayKeyBack(today, 10)].Tokens != 300 {
		t.Errorf("CodexDays = %v, %v, want 300 ten days ago", got, err)
	}
}

// A directory named like a compressed rollout isn't one, whether or not the
// window has the compressed ones looked at.
func TestCodexDaysSkipsADirectoryNamedLikeARollout(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	const id, other = "019e5933-2289-7e72-88fd-cccccccccccc", "019e5933-2289-7e72-88fd-dddddddddddd"
	r := storedRollout{0, 0, id, codexSessionAt([2]any{today.Add(time.Hour).Format(time.RFC3339), 100})}
	for _, c := range []struct {
		dir  storedRollout
		what string
	}{
		{storedRollout{0, 0, other, ""}, "another thread's, of today"},
		{storedRollout{10, 10, other, ""}, "another thread's, of 10 days ago"},
		{storedRollout{10, 10, id, ""}, "the thread's own, of 10 days ago"},
	} {
		for _, archived := range []bool{false, true} {
			root := t.TempDir()
			writeFile(t, r.path(root, now), r.text, r.mod(now))
			path := c.dir.path(root, now)
			if archived {
				path = filepath.Join(root, "archived_sessions", c.dir.name(now))
			}
			if err := os.MkdirAll(path+".zst", 0o755); err != nil {
				t.Fatal(err)
			}
			for _, days := range []int{1, 7, 8, 15} {
				got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), noPrices)
				if err != nil || got[DayKey(now)].Tokens != 100 {
					t.Errorf("%s, archived %v, %d days: %v, %v, want 100 today", c.what, archived, days, got, err)
				}
			}
		}
	}
}

// A directory that holds rollouts and can't be listed leaves the totals
// unknown, whatever the others hold; one that isn't there holds none.
func TestCodexTotalsErrorWhenADirectoryIsUnlistable(t *testing.T) {
	now, today := daysClock()
	r := storedRollout{0, 0, "019e5933-2289-7e72-88fd-cccccccccccc", codexSessionAt([2]any{today.Add(time.Hour).Format(time.RFC3339), 100})}
	plain := func(root string) string { return r.path(root, now) }
	archived := func(root string) string {
		return filepath.Join(root, "archived_sessions", filepath.Base(r.path(root, now)))
	}
	for _, c := range []struct {
		name string
		dir  func(root string) string
		at   func(root string) string // the rollout, elsewhere
	}{
		{"sessions", func(root string) string { return filepath.Join(root, "sessions") }, archived},
		{"the day's", func(root string) string { return filepath.Dir(r.path(root, now)) }, archived},
		{"archived_sessions", func(root string) string { return filepath.Join(root, "archived_sessions") }, plain},
	} {
		root := t.TempDir()
		writeFile(t, c.at(root), r.text, r.mod(now))
		if got := mustCodexTotals(t, root, now, noPrices).Tokens; got != 100 {
			t.Errorf("without %s: %d, want 100", c.name, got)
		}
		for what, put := range map[string]func(path string) error{
			"a file":          func(path string) error { return os.WriteFile(path, nil, 0o644) },
			"a dangling link": func(path string) error { return os.Symlink(path+"-gone", path) },
			"a pipe":          mkfifo,
		} {
			if err := os.MkdirAll(filepath.Dir(c.dir(root)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := put(c.dir(root)); err != nil {
				cantPut(t, what, err)
				continue
			}
			if got, _, err := CodexTotals(root, now, noPrices); err == nil {
				t.Errorf("%s in place of %s: %+v, want an error", what, c.name, got)
			}
			if err := os.Remove(c.dir(root)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// cantPut lets a test go on without what: a link needs privileges on Windows,
// which has no pipes there at all.
func cantPut(t *testing.T, what string, err error) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Fatalf("%s: %v", what, err)
	}
	t.Logf("no %s: %v", what, err)
}

func mkfifo(path string) error {
	if runtime.GOOS == "windows" {
		return errors.ErrUnsupported
	}
	return exec.Command("mkfifo", path).Run()
}

// A thread resumed today carries on from its rollout of 10 days ago. Whatever
// else is at the places that one can be at, the day's use is what was added to
// it, or unknown when it can't be read, over any window.
func TestCodexDaysWhateverIsAtTheBase(t *testing.T) {
	now, today := daysClock()
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	const id = "019e5933-2289-7e72-88fd-cccccccccccc"
	base := storedRollout{10, 10, id, codexSessionAt([2]any{at(10), 100})}
	resumed := storedRollout{0, 0, id, codexSessionAt([2]any{at(0), 150})}
	for _, odd := range []struct {
		name string
		put  func(path string) error
		read bool // stands for the rollout, unreadable
	}{
		{"a directory", func(path string) error { return os.Mkdir(path, 0o755) }, false},
		{"a dangling link", func(path string) error { return os.Symlink(path+"-gone", path) }, true},
		{"a link to a directory", func(path string) error { return os.Symlink(filepath.Dir(path), path) }, true},
		{"a pipe", mkfifo, true},
	} {
		if err := odd.put(filepath.Join(t.TempDir(), "x")); err != nil {
			cantPut(t, odd.name, err)
			continue
		}
		for n := range 3 * 3 * 3 * 3 { // each place has nothing, the rollout, or the oddity
			root := t.TempDir()
			writeFile(t, resumed.path(root, now), resumed.text, resumed.mod(now))
			plain, archived := base.path(root, now), filepath.Join(root, "archived_sessions", base.name(now))
			for _, path := range []string{plain, archived} {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			want := int64(150) // the base is nowhere
			for i, path := range []string{plain, archived, plain + ".zst", archived + ".zst"} {
				switch n / []int{1, 3, 9, 27}[i] % 3 {
				case 1:
					text := base.text
					if filepath.Ext(path) == ".zst" {
						text = string(zsttest.Frame([]byte(text)))
					}
					writeFile(t, path, text, base.mod(now))
					if want == 150 {
						want = 50
					}
				case 2:
					if err := odd.put(path); err != nil {
						t.Fatal(err)
					}
					if want == 150 && odd.read {
						want = -1
					}
				}
			}
			// The base's mtime isn't read, is, and is inside the window.
			for _, days := range []int{1, 8, 15} {
				got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), noPrices)
				if want < 0 && err == nil || want >= 0 && (err != nil || got[DayKey(now)].Tokens != want) {
					t.Errorf("%s, case %d, %d days: %v, %v, want %d today (-1: an error)", odd.name, n, days, got, err, want)
				}
			}
		}
	}
}

// A thread archived today started 10 days ago, in a year, a month, and a day
// that aren't today's. Whatever stands in place of one of those directories,
// today's use is what the archived rollout tells, not what an older copy behind
// a link does. It is unknown only over a window that has the day in it, when
// what is there can't be listed (#640).
func TestCodexDaysArchivedRolloutBehindALink(t *testing.T) {
	today := time.Date(2026, 1, 5, 0, 0, 0, 0, time.Local)
	now := today.Add(2 * time.Hour)
	pinTimeNow(t, now)
	at := func(back int) string { return today.AddDate(0, 0, -back).Add(time.Hour).Format(time.RFC3339) }
	const id = "019e5933-2289-7e72-88fd-cccccccccccc"
	const older, before, after = 60, 100, 150 // what the thread had used: in the copy, up to today, and by now
	day := today.AddDate(0, 0, -10)           // 2025-12-26
	for _, kept := range []struct {
		name     string
		rollouts []storedRollout // the first is the archived one
	}{
		{"written today", []storedRollout{{10, 0, id, codexSessionAt([2]any{at(10), older}, [2]any{at(9), before}, [2]any{at(0), after})}}},
		{"resumed today", []storedRollout{
			{10, 9, id, codexSessionAt([2]any{at(10), older}, [2]any{at(9), before})},
			{0, 0, id, codexSessionAt([2]any{at(0), after})},
		}},
	} {
		archived := kept.rollouts[0]
		for _, level := range []string{"2006", "2006/01", "2006/01/02"} {
			for _, c := range []struct {
				what     string
				put      func(path, elsewhere string) error
				listable bool // and so no failure when it is in the window
			}{
				{"nothing", func(_, _ string) error { return nil }, true},
				{"a link to a directory", func(path, elsewhere string) error { return os.Symlink(elsewhere, path) }, true},
				{"a dangling link", func(path, elsewhere string) error { return os.Symlink(elsewhere+"-gone", path) }, false},
				{"a file", func(path, _ string) error { return os.WriteFile(path, nil, 0o644) }, false},
			} {
				for _, copied := range []string{"", ".jsonl", ".jsonl.zst"} {
					for _, compressed := range []bool{false, true} {
						if compressed && archived.written < 7 {
							continue // Codex compresses none so soon
						}
						root, elsewhere := t.TempDir(), t.TempDir()
						for _, r := range kept.rollouts {
							writeFile(t, r.path(root, now), r.text, r.mod(now))
						}
						path := archived.path(root, now)
						if compressed {
							compress(t, path)
							path += ".zst"
						}
						archive(t, root, path)
						if err := os.RemoveAll(filepath.Join(root, "sessions", "2025")); err != nil {
							t.Fatal(err)
						}
						blocked := filepath.Join(root, "sessions", filepath.FromSlash(day.Format(level)))
						if copied != "" {
							rest, err := filepath.Rel(blocked, archived.path(root, now))
							if err != nil {
								t.Fatal(err)
							}
							text := codexSessionAt([2]any{at(10), older})
							if copied == ".jsonl.zst" {
								rest, text = rest+".zst", string(zsttest.Frame([]byte(text)))
							}
							writeFile(t, filepath.Join(elsewhere, rest), text, day)
						}
						if err := os.MkdirAll(filepath.Dir(blocked), 0o755); err != nil {
							t.Fatal(err)
						}
						if err := c.put(blocked, elsewhere); err != nil {
							cantPut(t, c.what, err)
							continue
						}
						for _, days := range []int{1, 8, 15} {
							from := DayStartFrom(today, 1-days)
							want := int64(after - before)
							for d := from; d.Before(now) && !c.listable; d = DayStartFrom(d, 1) {
								if d.Format(level) == day.Format(level) {
									want = -1
								}
							}
							got, err := CodexDays(root, from, DayStartFrom(today, 1), noPrices)
							if want < 0 && err == nil || want >= 0 && (err != nil || got[DayKey(now)].Tokens != want) {
								t.Errorf("%s, %s at %s, a copy %q there, compressed %v, %d days: %v, %v, want %d today (-1: an error)",
									kept.name, c.what, day.Format(level), copied, compressed, days, got, err, want)
							}
						}
					}
				}
			}
		}
	}
}
