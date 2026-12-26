package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
)

// futureRoots is a Claude and a Codex root whose only log was written at at.
func futureRoots(t *testing.T, at, resets time.Time) (claudeRoot, codexRoot string) {
	t.Helper()
	claudeRoot, codexRoot = t.TempDir(), t.TempDir()
	stamp := at.UTC().Format("2006-01-02T15:04:05.000Z")
	write := func(path, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(claudeRoot, "projects", "p", "s.jsonl"),
		`{"timestamp":"`+stamp+`","sessionId":"s","message":{"id":"m","model":"claude-x","usage":{"input_tokens":10,"output_tokens":5}}}`)
	write(filepath.Join(codexRoot, "sessions", "2026", "06", "12", "rollout-2026-06-12T12-00-00-019e5933-2289-7e72-88fd-c494201693fa.jsonl"),
		`{"timestamp":"`+stamp+`","type":"turn_context","payload":{"cwd":"/x","model":"gpt-x"}}`+"\n"+
			`{"timestamp":"`+stamp+`","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":5,"total_tokens":5}},"rate_limits":{"limit_id":"codex","primary":{"used_percent":40,"window_minutes":10080,"resets_at":`+
			strconv.FormatInt(resets.Unix(), 10)+`},"plan_type":"plus"}}}`)
	return claudeRoot, codexRoot
}

// Logs that are all from the future are shown as stale ones: the rows are
// there, marked without an age, Claude's without its session's values, and
// nothing is projected from the limits. The same logs read after the clock has
// reached their time, as when they are written while the run goes on, are not
// from the future (#601).
func TestStatusWithLogsFromTheFuture(t *testing.T) {
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	clearClaudeBackendEnv(t)
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	at := now.Add(time.Minute)
	claudeRoot, codexRoot := futureRoots(t, at, now.Add(72*time.Hour))
	status := func(clock func() time.Time) (claude, codex schema.Tool) {
		t.Setenv("TACHO_CACHE_DIR", t.TempDir())
		s := Status(Options{ClaudeRoot: claudeRoot, CodexRoot: codexRoot, Now: now, Clock: clock, NoCache: true})
		return s.Tools[0], s.Tools[1]
	}
	reason := func(l schema.Limit) string {
		if l.Projection.UnavailableReason == nil {
			return ""
		}
		return *l.Projection.UnavailableReason
	}

	for name, clock := range map[string]func() time.Time{"no clock": nil, "a clock at now": func() time.Time { return now }} {
		claude, codex := status(clock)
		for _, tool := range []schema.Tool{claude, codex} {
			if !tool.Available || tool.Error != nil || !tool.Stale || tool.Model == nil {
				t.Errorf("%s: %s = %+v, want a stale row", name, tool.Tool, tool)
			}
			if line := render.ToolLine(tool, now, render.Style{}); !strings.Contains(line, " ⚠  ") {
				t.Errorf("%s: %q, want the stale mark, without an age", name, line)
			}
		}
		if claude.Session != nil || claude.Fallback != nil {
			t.Errorf("%s: claude session = %+v, fallback = %+v, want them dropped as on any stale row", name, claude.Session, claude.Fallback)
		}
		if len(codex.Limits) != 1 || *codex.Limits[0].UsedPct != 40 || reason(codex.Limits[0]) != schema.ProjectionStale {
			t.Errorf("%s: codex limits = %+v, want the weekly window with a stale projection", name, codex.Limits)
		}
	}

	claude, codex := status(func() time.Time { return at })
	if claude.Stale || claude.Session == nil || codex.Stale || len(codex.Limits) != 1 || reason(codex.Limits[0]) == schema.ProjectionStale {
		t.Errorf("written while the run went on: claude = %+v, codex = %+v, want neither stale", claude, codex)
	}

	// Judged as the log is read: observed_at, in whole seconds, is within the
	// slack of that time, and the more so of a later one.
	claudeRoot, codexRoot = futureRoots(t, now.Add(schema.ClockSlack+500*time.Millisecond), now.Add(72*time.Hour))
	_, codex = status(func() time.Time { return now.Add(100 * time.Millisecond) })
	if !codex.Stale || len(codex.Limits) != 1 || reason(codex.Limits[0]) != schema.ProjectionStale {
		t.Errorf("a fraction past the slack: codex = %+v, want it stale, its projection too", codex)
	}
}

// Without a payload the statusline shows the transcripts' row, and Status's
// rule for it: a stale one says nothing of a session (#235, #601).
func TestStatuslineWithoutAPayload(t *testing.T) {
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name      string
		at, clock time.Duration // after now
		stale     bool
	}{
		{"from the future", time.Minute, 0, true},
		{"written while the run went on", time.Minute, time.Minute, false},
		{"old", -2 * time.Hour, 0, true},
		{"fresh", -time.Minute, 0, false},
	} {
		statuslineEnv(t)
		claudeRoot, codexRoot := futureRoots(t, now.Add(c.at), now.Add(72*time.Hour))
		opts := Options{ClaudeRoot: claudeRoot, CodexRoot: codexRoot, Now: now, Clock: func() time.Time { return now.Add(c.clock) }}
		got := Statusline(opts, nil, StatuslineNeeds{SessionTree: true}).Tools[0]
		if got.Stale != c.stale || got.Model == nil || (got.Session == nil) != c.stale || (got.Fallback == nil) != c.stale {
			t.Errorf("%s: claude = %+v, want a row, stale and without a session: %v", c.name, got, c.stale)
		}
	}
}

// A transcript from the future doesn't take a stale snapshot's place: the
// snapshot's reading is old, but its time is known (#601). One written while
// the run goes on does.
func TestStaleSnapshotStaysBesideTranscriptFromTheFuture(t *testing.T) {
	clearClaudeBackendEnv(t)
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	collected := now.Add(-2 * time.Hour)
	stamp := collected.Format(time.RFC3339)
	snap := schema.Tool{
		Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription,
		CollectedAt: &stamp, Model: &schema.Model{ID: "claude-snapshot"},
	}
	for _, c := range []struct {
		name      string
		at, clock time.Duration // after now
		model     string
	}{
		{"from the future", time.Minute, 0, "claude-snapshot"},
		{"from the future, the clock set back since the run started", -time.Minute, -5 * time.Minute, "claude-snapshot"},
		{"from the future, the clock set back further than a row goes stale in", -90 * time.Minute, -95 * time.Minute, "claude-snapshot"},
		{"written while the run went on", time.Minute, time.Minute, "claude-x"},
		{"old, but later", -90 * time.Minute, 0, "claude-x"},
	} {
		claudeRoot, _ := futureRoots(t, now.Add(c.at), now)
		t.Setenv("TACHO_CACHE_DIR", t.TempDir())
		if err := cache.WriteSnapshot(snap, collected, claudeRoot); err != nil {
			t.Fatal(err)
		}
		got := Status(Options{ClaudeRoot: claudeRoot, CodexRoot: t.TempDir(), Now: now, Clock: func() time.Time { return now.Add(c.clock) }, NoCache: true}).Tools[0]
		if got.Model == nil || got.Model.ID != c.model {
			t.Errorf("%s: model = %+v, want %s", c.name, got.Model, c.model)
		}
	}
}
