package daily

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/kosako/tachograph/internal/collector/codex"
)

// longText is a value that makes its line far longer than what is read of a
// log at once.
var longText = strings.Repeat("x", 1<<20)

// The logs are read a part at a time (#580), and every line still counts once
// and whole: one much longer than a part, the last one without a newline, and
// the ones after a line that is no JSON or was cut short.
func TestClaudeTotalsReadsEveryLine(t *testing.T) {
	now, today := daysClock()
	at := func(m int) time.Time { return today.Add(time.Duration(m) * time.Minute) }
	long := func(line string) string {
		return strings.Replace(line, `"role":"assistant"`, `"role":"assistant","content":"`+longText+`"`, 1)
	}
	half := claudeMsgID(at(9), "msg_cut", "req_cut", 7, 7, 7, 7)
	lines := []string{
		claudeMsgID(at(1), "msg_a", "req_a", 1, 2, 3, 4),
		`{"type":"user","timestamp":"` + at(2).Format(time.RFC3339) + `","message":{"content":"` + longText + `"}}`,
		long(claudeMsgID(at(3), "msg_b", "req_b", 10, 20, 30, 40)),
		"",
		half[:len(half)/2],
		`"usage" but no JSON`,
		long(claudeMsgID(at(3), "msg_b", "req_b", 10, 20, 30, 40)), // the response's next content block
		claudeMsg(at(4), 100, 200, 300, 400),
	}
	const want = 10 + 100 + 1000
	for _, eol := range []string{"\n", "\r\n"} {
		root := t.TempDir()
		mainPath := filepath.Join(root, "projects", "p", "main.jsonl")
		writeFile(t, mainPath, strings.Join(lines, eol), now)
		if got := mustClaudeTotals(t, root, now, noPrices); got.Tokens != want || got.Input != 666 || got.CachedInput != 333 || got.Output != 444 {
			t.Errorf("newline %q: ClaudeTotals = %+v, want in 666 / cached 333 / out 444", eol, got)
		}
		if cum, sessionToday, ok := ClaudeSessionTree(mainPath, now, noPrices, nil); !ok || cum.Total != want || sessionToday.Tokens != want {
			t.Errorf("newline %q: ClaudeSessionTree = %+v / today %+v / %v, want %d for both", eol, cum, sessionToday, ok, want)
		}

		// The same lines in a subagent last written before today, which the
		// session tree reads apart.
		sub := filepath.Join(root, "projects", "p", "main", "subagents", "old.jsonl")
		writeFile(t, mainPath, claudeMsg(at(5), 5, 0, 0, 0), now)
		writeFile(t, sub, strings.Join(lines, eol), today.Add(-time.Hour))
		if cum, _, ok := ClaudeSessionTree(mainPath, now, noPrices, nil); !ok || cum.Total != want+5 {
			t.Errorf("newline %q: ClaudeSessionTree with an older subagent = %+v, %v, want %d", eol, cum, ok, want+5)
		}
	}
}

func TestCodexTotalsReadsEveryLine(t *testing.T) {
	now, today := daysClock()
	at := func(m int) string { return today.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	session := codexSessionAt([2]any{at(-60), 1000}, [2]any{at(1), 3000}) + "\n" +
		`{"timestamp":"` + at(2) + `","type":"response_item","payload":{"text":"` + longText + `"}}` + "\n" +
		`{"timestamp":"` + at(3) + `","type":"event_msg","payload":{"type":"token_count","info":{"total_tok` + "\n" +
		"token_count but no JSON\n" +
		// The last line, long and without a newline, holds the day's latest total.
		`{"timestamp":"` + at(4) + `","type":"event_msg","payload":{"type":"token_count","note":"` + longText +
		`","info":{"total_token_usage":{"input_tokens":7000,"cached_input_tokens":0,"output_tokens":0,"total_tokens":7000}}}}`
	for _, text := range []string{session, strings.ReplaceAll(session, "\n", "\r\n")} {
		root := t.TempDir()
		writeFile(t, filepath.Join(codexDayDir(root, now, 1), "rollout-2026-07-03T22-00-00-019e5933-2289-7e72-88fd-cccccccccccc.jsonl"), text, now)
		if got := mustCodexTotals(t, root, now, noPrices).Tokens; got != 6000 {
			t.Errorf("CodexTotals.Tokens = %d, want 6000 (7000 less yesterday's 1000)", got)
		}
	}
}

// breakLog makes the log named name fail once its content has been read, as a
// disk or a network drive can partway through a file.
func breakLog(t *testing.T, name string) {
	t.Helper()
	breaking := func(path string, f io.ReadCloser, err error) (io.ReadCloser, error) {
		if err != nil || filepath.Base(path) != name {
			return f, err
		}
		return struct {
			io.Reader
			io.Closer
		}{io.MultiReader(f, iotest.ErrReader(errors.New("broken"))), f}, nil
	}
	prevLog, prevRollout := openLog, openRollout
	t.Cleanup(func() { openLog, openRollout = prevLog, prevRollout })
	openLog = func(path string) (io.ReadCloser, error) {
		f, err := prevLog(path)
		return breaking(path, f, err)
	}
	openRollout = func(file codex.RolloutFile) (io.ReadCloser, error) {
		f, err := prevRollout(file)
		return breaking(file.Path, f, err)
	}
}

// A log whose reading fails partway counts as one that can't be read, however
// much of it came through: the day's totals are unknown, not smaller.
func TestTotalsErrorWhenReadingFailsPartway(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	writeFile(t, filepath.Join(root, "projects", "p", "broken.jsonl"), claudeMsg(today.Add(time.Minute), 10, 0, 0, 0)+"\n", now)
	name := "rollout-2026-07-04T00-00-00-019e5933-2289-7e72-88fd-cccccccccccc.jsonl"
	writeFile(t, filepath.Join(codexDayDir(root, now, 0), name), codexSessionAt([2]any{today.Add(time.Minute).Format(time.RFC3339), 1000}), now)

	breakLog(t, "broken.jsonl")
	if got, _, err := ClaudeTotals(root, now, noPrices); err == nil {
		t.Errorf("ClaudeTotals = %+v, nil, want an error", got)
	}
	breakLog(t, name)
	if got, _, err := CodexTotals(root, now, noPrices); err == nil {
		t.Errorf("CodexTotals = %+v, nil, want an error", got)
	}
}

// Nor does such a log leave part of itself in a session's figures. Its tokens
// are unknown then, while today's portion holds what the other files do — a
// response the broken one was read up to included, when another has it too.
func TestClaudeSessionTreeDropsLogReadPartway(t *testing.T) {
	root := t.TempDir()
	now, today := daysClock()
	shared := claudeMsgID(today.Add(time.Minute), "msg_shared", "req_shared", 10, 20, 100, 5) // 135
	mainPath := filepath.Join(root, "projects", "p", "main.jsonl")
	writeFile(t, mainPath, claudeMsg(today.Add(time.Minute), 1, 2, 50, 3)+"\n", now) // 56
	subagents := filepath.Join(root, "projects", "p", "main", "subagents")
	writeFile(t, filepath.Join(subagents, "a-broken.jsonl"), shared+"\n"+claudeMsg(today.Add(2*time.Minute), 1000, 0, 0, 0)+"\n", now)
	writeFile(t, filepath.Join(subagents, "b.jsonl"), shared+"\n", now)

	breakLog(t, "a-broken.jsonl")
	if _, sessionToday, ok := ClaudeSessionTree(mainPath, now, noPrices, nil); ok || sessionToday.Tokens != 56+135 {
		t.Errorf("today = %d, ok = %v, want %d from the readable files and ok = false", sessionToday.Tokens, ok, 56+135)
	}

	// The older subagents are read apart, and what is read of one isn't kept.
	old := filepath.Join(subagents, "a-broken.jsonl")
	if err := os.Chtimes(old, today.Add(-time.Hour), today.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	fc := &memTreeCache{m: map[string]memTreeEntry{}}
	if _, _, ok := ClaudeSessionTree(mainPath, now, noPrices, fc); ok || fc.puts != 0 {
		t.Errorf("an older one: ok = %v with %d cached, want false and nothing cached", ok, fc.puts)
	}
}
