//go:build darwin || linux

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A transcript that is a pipe gives what it holds once: opening it again would
// wait for another writer. A payload that tells of a response the pipe doesn't
// have on record is still dated from that one read (#596).
func TestFromStatuslineReadsPipedTranscriptOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip(err)
	}
	go func() {
		_ = os.WriteFile(path, []byte(`{"type":"assistant","timestamp":"2026-06-12T18:00:00Z","message":{"model":"claude-x","usage":{"input_tokens":1}}}
{"type":"user","timestamp":"2026-06-12T20:59:00Z"}
`), 0o600)
	}()
	got := make(chan time.Time, 1)
	go func() {
		got <- Collect(Options{Root: t.TempDir(), Now: time.Date(2026, 6, 12, 21, 0, 0, 0, time.UTC), Getenv: noEnv, StatuslineInput: []byte(
			`{"model":{"id":"claude-x"},"transcript_path":"` + path + `","context_window":{"current_usage":{"input_tokens":2}}}`)}).SessionActiveAt
	}()
	select {
	case at := <-got:
		if want := time.Date(2026, 6, 12, 20, 59, 0, 0, time.UTC); !at.Equal(want) {
			t.Errorf("SessionActiveAt = %v, want %v", at, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for the pipe")
	}
}
