package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// A cache dir that can't be written to leaves both files missing without a word
// from the runs that write them, so doctor doesn't stop at asking for another
// run (#604).
func TestReportCacheUnwritableDir(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits don't keep the dir from being written to")
	}
	isolateRun(t)
	dir := os.Getenv("TACHO_CACHE_DIR")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if code, _, stderr := runCaptured(t, nil); code != 0 || stderr != "" {
		t.Fatalf("tacho = %d, stderr %q; want 0 and nothing", code, stderr)
	}
	out := capture(t, &os.Stdout, func() { reportCache(time.Now(), time.Now) })
	for _, want := range []string{
		"  status.json:     missing — run `tacho` or `tacho status --json` once; if it stays missing, check that the cache dir can be written to",
		"  Claude snapshot: missing — run Claude Code with `tacho statusline` configured; if it stays missing, check that the cache dir can be written to",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("reportCache =\n%s\nwant %q", out, want)
		}
	}
}

// A file dated within the slack ahead has just been written; the slack is the
// one the cache's readers use (#604).
func TestDoctorAge(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		ago  time.Duration
		want string
	}{
		{-schema.ClockSlack - time.Nanosecond, "in the future"},
		{-schema.ClockSlack, "0s ago"},
		{-time.Nanosecond, "0s ago"},
		{0, "0s ago"},
		{59 * time.Second, "59s ago"},
		{time.Minute, "1m ago"},
		{time.Hour, "1h ago"},
		{49 * time.Hour, "2d ago"},
	} {
		if got := doctorAge(now.Add(-c.ago), now); got != c.want {
			t.Errorf("doctorAge(%v before now) = %q, want %q", c.ago, got, c.want)
		}
	}
	if got := doctorAge(time.Time{}, now); got != "unknown" {
		t.Errorf("doctorAge(no time) = %q, want unknown", got)
	}
}

// A log written while its tree is being listed isn't from the future, however
// long that takes: its age is counted from when the listing is done (#604).
func TestReportJSONLTreeWrittenWhileListed(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	listing := func(string) (time.Time, int, error) {
		now = now.Add(time.Minute)
		return now.Add(-5 * time.Second), 1, nil
	}
	out := capture(t, &os.Stdout, func() {
		reportJSONLTree("Logs", "dir", listing, func() time.Time { return now }, "the hint")
	})
	if want := "present (1 .jsonl, newest 5s ago)"; !strings.Contains(out, want) {
		t.Errorf("reportJSONLTree = %q, want %q", out, want)
	}
}

// With no tacho on the PATH, doctor names the dir `go install` writes to only
// when it holds one: adding it to the PATH wouldn't help otherwise (#604).
func TestRunDoctorGoBin(t *testing.T) {
	name := "tacho"
	if runtime.GOOS == "windows" {
		name = "tacho.exe"
	}
	puts := map[string]func(path string) error{
		"nothing": func(string) error { return nil },
		"a dir":   func(path string) error { return os.Mkdir(path, 0o755) },
		"a tacho": func(path string) error { return os.WriteFile(path, nil, 0o755) },
		"another": func(path string) error { return os.WriteFile(path+".exe", nil, 0o755) },
	}
	if runtime.GOOS != "windows" { // no execute bits there
		puts["one that can't be run"] = func(path string) error { return os.WriteFile(path, nil, 0o644) }
	}
	for what, put := range puts {
		isolateSwiftBar(t)
		isolateRun(t)
		gobin := t.TempDir()
		t.Setenv("PATH", t.TempDir())
		t.Setenv("GOBIN", gobin)
		if err := put(filepath.Join(gobin, name)); err != nil {
			t.Fatal(err)
		}
		out := capture(t, &os.Stdout, func() { runDoctor(nil) })
		line := "  go bin:    " + gobin + "  (add to PATH, or this is where `go install` put it)\n"
		if got, want := strings.Contains(out, "go bin:"), what == "a tacho"; got != want || got && !strings.Contains(out, line) {
			t.Errorf("with %s in it, doctor's binary section names the go bin: %v, want %v\n%s", what, got, want, out)
		}
	}
}

// A Claude row of a subscription whose limits the views show as unknown, if at
// all, says where they come from, and doesn't say the statusLine isn't set up: it
// can be and have brought none yet (#604). The other rows have none to wait for,
// or have one.
func TestReportToolStatusWithoutLimits(t *testing.T) {
	const note = "\n           no current rate limits — Claude Code gives them only to its statusLine command (its setup is checked below), after a response, on a subscription plan\n"
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *string {
		s := now.Add(d).Format(time.RFC3339)
		return &s
	}
	limit := func(used float64, resetsAt *string) schema.Limit {
		return schema.Limit{UsedPct: &used, ResetsAt: resetsAt}
	}
	claude := func(limits ...schema.Limit) schema.Tool {
		return schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, Limits: limits}
	}
	stale := claude()
	stale.Stale, stale.CollectedAt = true, at(-3*time.Hour)
	reset, unread := limit(10, at(-time.Minute)), schema.Limit{ResetsAt: at(time.Hour)}
	for _, c := range []struct {
		name string
		tool schema.Tool
		want bool
	}{
		{"none", claude(), true},
		{"none, stale", stale, true},
		{"every one reset since", claude(reset, limit(20, at(0))), true},
		{"every use unknown", claude(unread, unread), true},
		{"one reset, the other's use unknown", claude(reset, unread), true},
		{"one of them current", claude(reset, limit(20, at(time.Hour))), false},
		{"one whose reset time isn't known", claude(limit(10, nil), unread), false},
		{"API key", schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendAPI}, false},
		{"Bedrock", schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendBedrock}, false},
		{"Vertex", schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendVertex}, false},
		{"not found", schema.Tool{Tool: schema.ToolClaudeCode, Backend: schema.BackendSubscription}, false},
		{"an error", schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, Error: &schema.Error{Code: "no_usage"}}, false},
		{"Codex", schema.Tool{Tool: schema.ToolCodex, Available: true, Backend: schema.BackendSubscription}, false},
	} {
		out := capture(t, &os.Stdout, func() { reportToolStatus(c.tool, now) })
		if got := strings.Contains(out, "rate limits"); got != c.want || got && !strings.HasSuffix(out, note) {
			t.Errorf("%s: reportToolStatus = %q, want the note: %v", c.name, out, c.want)
		}
	}
}
