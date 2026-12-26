package claude

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A response from the future was written while the clock ran ahead. Any other
// that can be dated counts instead, in the same transcript or another, and only
// for want of one is it shown, as a stale one (#601).
func TestTranscriptResponsesFromTheFuture(t *testing.T) {
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	const ahead = 48 * time.Hour
	response := func(ts, model string) string {
		return `{"timestamp":"` + ts + `","sessionId":"s","message":{"model":"` + model + `","usage":{"input_tokens":10,"output_tokens":5}}}`
	}
	at := func(d time.Duration, model string) string {
		return response(now.Add(d).Format("2006-01-02T15:04:05.000Z"), model)
	}
	pad := strings.Repeat(`{"type":"user","content":"`+strings.Repeat("x", 1000)+`"}`+"\n", transcriptTailBytes/1000+1)
	type file struct {
		mtime time.Duration
		lines []string
	}
	for _, c := range []struct {
		name  string
		files []file
		clock time.Duration
		want  string // the model of the response picked
		stale bool
	}{
		{name: "another transcript", files: []file{{ahead, []string{at(ahead, "ahead")}}, {-time.Minute, []string{at(-time.Minute, "today")}}}, want: "today"},
		{name: "another transcript, stale itself", files: []file{{ahead, []string{at(ahead, "ahead")}}, {-2 * time.Hour, []string{at(-2*time.Hour, "old")}}}, want: "old", stale: true},
		{name: "another transcript, read first", files: []file{{time.Minute, []string{at(-time.Minute, "today")}}, {0, []string{at(ahead, "ahead")}}}, want: "today"},
		{name: "before it in the transcript", files: []file{{ahead, []string{at(-time.Minute, "today"), at(ahead, "ahead")}}}, want: "today"},
		{name: "after it in the transcript", files: []file{{0, []string{at(ahead, "ahead"), at(-time.Minute, "today")}}}, want: "today"},
		{name: "before it, out of the transcript's tail", files: []file{{ahead, []string{at(-time.Minute, "today"), pad + at(ahead, "ahead")}}}, want: "ahead", stale: true}, // not looked for
		{name: "nothing else", files: []file{{ahead, []string{at(ahead, "ahead")}}}, want: "ahead", stale: true},
		{name: "nothing else, out of the tail", files: []file{{ahead, []string{at(ahead, "ahead"), pad}}}, want: "ahead", stale: true},
		{name: "nothing else in two transcripts", files: []file{{ahead + time.Hour, []string{at(ahead, "ahead")}}, {ahead, []string{at(ahead+time.Minute, "later")}}}, want: "later", stale: true},
		{name: "the latest of several in one", files: []file{{ahead, []string{at(ahead, "ahead"), at(ahead+time.Minute, "later")}}}, want: "later", stale: true},
		{name: "one without a date before it", files: []file{{ahead, []string{response("", "undated"), at(ahead, "ahead")}}}, want: "ahead", stale: true},
		{name: "one without a date elsewhere", files: []file{{ahead, []string{at(ahead, "ahead")}}, {0, []string{response("", "undated")}}, {-time.Minute, []string{at(-time.Minute, "today")}}}, want: "today"},
		{name: "one without a date after another", files: []file{{ahead, []string{at(ahead, "ahead")}}, {0, []string{at(-time.Minute, "today"), response("", "undated")}}}, want: "today"},
		{name: "one without a date after a later one", files: []file{{ahead + time.Hour, []string{at(ahead, "ahead")}}, {ahead, []string{at(ahead+time.Minute, "later"), response("", "undated")}}}, want: "later", stale: true},
		{name: "one without a date alone", files: []file{{ahead, []string{at(ahead, "ahead")}}, {0, []string{response("", "undated")}}}, want: "ahead", stale: true},
		{name: "one without a date after another, with none from the future", files: []file{{0, []string{at(-time.Minute, "today"), response("", "undated")}}}, want: "undated"},
		{name: "one without a date first", files: []file{{ahead, []string{response("", "undated")}}, {0, []string{at(ahead, "ahead")}}}, want: "undated"},
		{name: "written since the run started", files: []file{{time.Minute, []string{at(time.Minute, "since")}}, {-time.Minute, []string{at(-time.Minute, "today")}}}, clock: time.Minute, want: "since"},
		{name: "within the clock slack", files: []file{{0, []string{at(2*time.Second, "slack")}}, {-time.Minute, []string{at(-time.Minute, "today")}}}, want: "slack"},
		{name: "past the clock slack", files: []file{{0, []string{at(3*time.Second, "past")}}, {-time.Minute, []string{at(-time.Minute, "today")}}}, want: "today"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "projects", "-proj")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for i, f := range c.files {
				writeTranscript(t, dir, strconv.Itoa(i)+".jsonl", strings.Join(f.lines, "\n"), now.Add(f.mtime))
			}
			got := Collect(Options{Root: root, Now: now, Getenv: noEnv, Clock: func() time.Time { return now.Add(c.clock) }})
			if got.Error != nil || got.Model == nil {
				t.Fatalf("Collect = %+v, want a response", got)
			}
			if got.Model.ID != c.want || got.Stale != c.stale {
				t.Errorf("picked %s (stale: %v), want %s (stale: %v)", got.Model.ID, got.Stale, c.want, c.stale)
			}
		})
	}
	// Without a Clock, the time a transcript is read at stands at Now.
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, dir, "s.jsonl", at(time.Minute, "x"), now)
	if got := Collect(Options{Root: root, Now: now, Getenv: noEnv}); !got.Stale {
		t.Error("a minute after Now, without a Clock: Stale = false, want true")
	}
}
