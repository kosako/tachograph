package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// fixtureSessionTokens is the claudeRoot fixture's main transcript total:
// (100+5000+30000+400) + (2+673+39451+481).
const fixtureSessionTokens = int64(76107)

// claudeRootWithSubagent copies the fixture session into a temp Claude root
// and adds a subagent transcript under the session's directory carrying
// `subTokens` input tokens at 12:02Z on the fixture day (#262).
func claudeRootWithSubagent(t *testing.T, subTokens int64) (root, mainPath string) {
	t.Helper()
	root = t.TempDir()
	const id = "abc12345-1234-5678-9abc-def012345678"
	proj := filepath.Join(root, "projects", "-Users-example-dev-project")
	b, err := os.ReadFile(filepath.Join(claudeRoot, "projects", "-Users-example-dev-project", id+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, id, "subagents"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainPath = filepath.Join(proj, id+".jsonl")
	if err := os.WriteFile(mainPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	sub := `{"type":"assistant","sessionId":"` + id + `","timestamp":"2026-06-12T12:02:00.000Z","message":{"id":"msg_sub","model":"claude-fable-5","role":"assistant","usage":{"input_tokens":` +
		strconv.FormatInt(subTokens, 10) + `,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}},"requestId":"req_sub"}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, id, "subagents", "agent-a.jsonl"), []byte(sub), 0o644); err != nil {
		t.Fatal(err)
	}
	// The main transcript stays the newest so the transcript route picks it.
	later := time.Date(2026, 6, 12, 12, 3, 0, 0, time.UTC)
	if err := os.Chtimes(mainPath, later, later); err != nil {
		t.Fatal(err)
	}
	return root, mainPath
}

// session.tokens and fallback.session_tokens cover the whole session tree —
// the main transcript plus its subagent transcripts — the same scope as
// session_today (#262).
func TestStatusWidensSessionTokensToTree(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	clearClaudeBackendEnvCore(t)
	root, _ := claudeRootWithSubagent(t, 100000)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T12:05:00Z")

	got := Status(Options{ClaudeRoot: root, CodexRoot: codexRoot, Now: now, NoCache: true}).Tools[0]
	want := fixtureSessionTokens + 100000
	if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != want {
		t.Fatalf("session.tokens = %+v, want total %d (main + subagent)", got.Session, want)
	}
	if got.Fallback == nil || got.Fallback.SessionTokens == nil || *got.Fallback.SessionTokens != want {
		t.Errorf("fallback.session_tokens = %+v, want %d", got.Fallback, want)
	}
	if got.SessionToday == nil || got.SessionToday.Tokens != want {
		t.Errorf("session_today = %+v, want %d (all of it is today)", got.SessionToday, want)
	}
	if got.SessionToday.Tokens > got.Session.Tokens.Total {
		t.Errorf("session_today (%d) exceeds session.tokens (%d)", got.SessionToday.Tokens, got.Session.Tokens.Total)
	}
	// The meaning change above shipped as major version 3; minor bumps
	// (additions such as 3.1's projection, #295) keep it.
	if !strings.HasPrefix(schema.Version, "3.") {
		t.Errorf("schema.Version = %q, want 3.x (session.tokens changed meaning in 3.0)", schema.Version)
	}
}

func clearClaudeBackendEnvCore(t *testing.T) {
	t.Helper()
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "ANTHROPIC_API_KEY"} {
		t.Setenv(k, "")
	}
}

// Codex review (#262): when the tree total is unknown (here a nested
// transcript can't be read), session.tokens and fallback.session_tokens are
// null — not the collector's main-transcript figure, a different measure.
func TestAddSessionTreeUnknownTreeNullsTokens(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs unix permissions enforced for the current user")
	}
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	_, mainPath := claudeRootWithSubagent(t, 100000)
	child := filepath.Join(strings.TrimSuffix(mainPath, ".jsonl"), "subagents", "agent-a.jsonl")
	if err := os.Chmod(child, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(child, 0o644) })

	mainOnly := int64(76107)
	tool := schema.Tool{
		Tool:      schema.ToolClaudeCode,
		Available: true,
		Session:   &schema.Session{TranscriptPath: &mainPath, Tokens: &schema.Tokens{Total: mainOnly}},
		Fallback:  &schema.Fallback{SessionTokens: &mainOnly},
	}
	now, _ := time.Parse(time.RFC3339, "2026-06-12T12:05:00Z")
	AddSessionTree(&tool, now, nil)
	if tool.Session.Tokens != nil || tool.Fallback.SessionTokens != nil {
		t.Errorf("tokens = %+v / %v, want null when the tree total is unknown", tool.Session.Tokens, tool.Fallback.SessionTokens)
	}
	if tool.SessionToday == nil {
		t.Error("session_today should still be attached (its own contract)")
	}
}

// The current session's portion of today is never above today's total, though
// Claude Code goes on writing while a status is put together: the portion is
// counted first (#602). The other order fails here only when a line lands
// between the two passes, which some round all but certainly gets.
func TestStatusSessionTodayWithinDailyWhileWritten(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	clearClaudeBackendEnvCore(t)
	now := time.Now()
	root := t.TempDir()
	writeClaudeMessage(t, root, now, 1)
	f, err := os.OpenFile(filepath.Join(root, "projects", "p", now.Format("2006-01-02")+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := `{"type":"assistant","timestamp":"` + now.Format(time.RFC3339) + `","message":{"model":"claude-fable-5","usage":{"input_tokens":1}}}` + "\n"

	for range 40 {
		written := make(chan error, 1)
		go func() { // a bounded number of lines, so a slow machine doesn't get ever longer logs
			for range 50 {
				if _, err := f.WriteString(line); err != nil {
					written <- err
					return
				}
				time.Sleep(20 * time.Microsecond)
			}
			written <- nil
		}()
		got := Status(Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}).Tools[0]
		if err := <-written; err != nil {
			t.Fatal(err)
		}
		if got.SessionToday == nil || got.Daily == nil {
			t.Fatalf("session_today = %+v, daily = %+v, want both", got.SessionToday, got.Daily)
		}
		if got.SessionToday.Tokens > got.Daily.Tokens {
			t.Fatalf("session_today = %d tokens, above the day's %d", got.SessionToday.Tokens, got.Daily.Tokens)
		}
	}
}
