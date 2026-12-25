package core

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// writeLog writes a log of lines last written at mtime.
func writeLog(t *testing.T, path string, mtime time.Time, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// StatusWithModels tells every model today's tokens were used with, a
// subagent's, an advisor's, and the ones a Codex session switched between
// included, each with the key of the row it is priced by: its own, its
// family's, one from pricing.json, or none. Models of other days and those
// without tokens aren't among them, and the document is Status's (#585).
func TestStatusWithModels(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	config := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", config)
	clearClaudeBackendEnv(t)
	writeLog(t, filepath.Join(config, "pricing.json"), time.Now(), `{"house-model":{"input":1,"output":2},"openai.gpt-5":{"input":3}}`)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	at := func(ago time.Duration) string { return now.Add(-ago).UTC().Format(time.RFC3339) }

	claudeRoot, codexRoot := t.TempDir(), t.TempDir()
	n := 0
	message := func(ago time.Duration, model, usage string) string {
		n++
		return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"requestId":"r%d","message":{"id":"m%d","model":%q,"role":"assistant","usage":{%s}}}`, at(ago), n, n, model, usage)
	}
	const used, unused = `"input_tokens":100,"output_tokens":10`, `"input_tokens":0,"output_tokens":0`
	project := filepath.Join(claudeRoot, "projects", "p")
	writeLog(t, filepath.Join(project, "s.jsonl"), now,
		message(26*time.Hour, "claude-of-yesterday", used),
		message(3*time.Hour, "claude-opus-5-6", used),
		message(2*time.Hour, "claude-opus-5-6", used),
		message(2*time.Hour, "<synthetic>", unused),
		message(2*time.Hour, "us.anthropic.claude-haiku-5-5-20261001-v1:0", used),
		message(1*time.Hour, "claude-opus-5-7", used+`,"iterations":[{"type":"message",`+used+`},{"type":"advisor_message","model":"advisor-next",`+used+`}]`),
		message(1*time.Hour, "house-model-2", `"cache_read_input_tokens":5`),
	)
	writeLog(t, filepath.Join(project, "s", "subagents", "agent-a.jsonl"), now, message(time.Hour, "claude-sonnet-5-6", used))

	turn := func(model string) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":"turn_context","payload":{"model":%q}}`, at(5*time.Hour), model)
	}
	total := func(ago time.Duration, tokens int) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"total_tokens":%d}}}}`, at(ago), tokens, tokens)
	}
	rollout := func(day time.Time, id string, lines ...string) {
		name := "rollout-" + day.Format("2006-01-02T15-04-05") + "-019e5933-2289-7e72-88fd-" + strings.Repeat(id, 12) + ".jsonl"
		writeLog(t, filepath.Join(codexRoot, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"), name), now, lines...)
	}
	rollout(now.AddDate(0, 0, -1), "a",
		turn("gpt-of-yesterday"), total(26*time.Hour, 100),
		turn("gpt-6.4-astra"), total(4*time.Hour, 200),
		turn("gpt-5.5"), total(3*time.Hour, 300),
		turn("gpt-unused"), total(2*time.Hour, 300),
		turn("openai.gpt-5.5"), fmt.Sprintf(`{"timestamp":%q,"type":"token_usage_record","payload":{"response_id":"r","usage":{"input_tokens":7,"output_tokens":1,"total_tokens":8}}}`, at(time.Hour)),
	)
	rollout(now, "b", total(time.Hour, 50))

	opts := Options{ClaudeRoot: claudeRoot, CodexRoot: codexRoot, Now: now, NoCache: true}
	s, got := StatusWithModels(opts)
	want := map[string][]ModelRow{
		schema.ToolClaudeCode: {
			{"advisor-next", ""},
			{"claude-opus-5-6", "claude-opus-5-6"},
			{"claude-opus-5-7", "claude-opus"},
			{"claude-sonnet-5-6", "claude-sonnet-5-6"},
			{"house-model-2", "house-model"},
			{"us.anthropic.claude-haiku-5-5-20261001-v1:0", "claude-haiku-5-5"},
		},
		schema.ToolCodex: {
			{"", ""},
			{"gpt-5.5", "gpt-5.5"},
			{"gpt-6.4-astra", ""},
			{"openai.gpt-5.5", "openai.gpt-5"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("models = %v\nwant     %v", got, want)
	}
	if plain := Status(opts); !reflect.DeepEqual(s, plain) {
		t.Errorf("document = %+v\nwant Status's %+v", s, plain)
	}
}

// The models are told whenever the day can be scanned, also where the tool's
// own row can't be made from the logs: with only a subagent's transcript left,
// or without a token_count to read the limits from (#585).
func TestStatusWithModelsWithoutASession(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	clearClaudeBackendEnv(t)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	at := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	claudeRoot, codexRoot := t.TempDir(), t.TempDir()
	writeLog(t, filepath.Join(claudeRoot, "projects", "p", "s", "subagents", "agent-a.jsonl"), now,
		fmt.Sprintf(`{"type":"assistant","timestamp":%q,"requestId":"r","message":{"id":"m","model":"claude-sonnet-5-6","role":"assistant","usage":{"input_tokens":100,"output_tokens":10}}}`, at))
	writeLog(t, filepath.Join(codexRoot, "sessions", "2026", "12", "24", "rollout-2026-12-24T11-00-00-019e5933-2289-7e72-88fd-cdcdcdcdcdcd.jsonl"), now,
		fmt.Sprintf(`{"timestamp":%q,"type":"token_usage_record","payload":{"response_id":"r","model":"gpt-5.5","usage":{"input_tokens":7,"output_tokens":1,"total_tokens":8}}}`, at))
	opts := Options{ClaudeRoot: claudeRoot, CodexRoot: codexRoot, Now: now}
	s, got := StatusWithModels(opts)
	for _, tool := range s.Tools {
		if tool.Available && tool.Error == nil || tool.Daily != nil {
			t.Fatalf("%s = %+v, want no session of it, nor a daily", tool.Tool, tool)
		}
	}
	want := map[string][]ModelRow{
		schema.ToolClaudeCode: {{"claude-sonnet-5-6", "claude-sonnet-5-6"}},
		schema.ToolCodex:      {{"gpt-5.5", "gpt-5.5"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("models = %v, want %v", got, want)
	}
	// Status has nowhere to put these totals, so it doesn't go through the logs
	// for them (#609).
	if _, got := assemble(opts, false); len(got) != 0 {
		t.Errorf("without asking for the models: %v, want nothing totalled", got)
	}
}

// A tool whose day has no usage has no models. One that is there but whose day
// can't be scanned has no entry: a log that can't be read may hold any (#585).
func TestStatusWithModelsNoneAndUnknown(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	clearClaudeBackendEnv(t)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	claudeRoot, codexRoot := t.TempDir(), t.TempDir()
	writeClaudeMessage(t, claudeRoot, now.AddDate(0, 0, -2), 100)
	day := func(d time.Time) string {
		return filepath.Join(codexRoot, "sessions", d.Format("2006"), d.Format("01"), d.Format("02"))
	}
	before := now.AddDate(0, 0, -2)
	writeLog(t, filepath.Join(day(before), "rollout-2026-12-22T12-00-00-019e5933-2289-7e72-88fd-cdcdcdcdcdcd.jsonl"), before,
		fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":5,"total_tokens":5}}}}`, before.UTC().Format(time.RFC3339)))
	opts := Options{ClaudeRoot: claudeRoot, CodexRoot: codexRoot, Now: now}

	_, got := StatusWithModels(opts)
	if want := map[string][]ModelRow{schema.ToolClaudeCode: {}, schema.ToolCodex: {}}; !reflect.DeepEqual(got, want) {
		t.Errorf("models = %#v, want %#v (no usage today)", got, want)
	}

	// The two scans fail as in TestStatusKeepsClaudeDailyNullWhenDayScanFails
	// and its Codex counterpart, while the sessions still show.
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges, and a plain file where a directory goes reads as missing")
	}
	nested := filepath.Join(claudeRoot, "projects", "p", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(claudeRoot, "gone"), filepath.Join(nested, "broken.jsonl")); err != nil {
		t.Fatal(err)
	}
	writeLog(t, day(now), now, "not a directory")
	s, got := StatusWithModels(opts)
	for _, tool := range s.Tools {
		if !tool.Available || tool.Error != nil || tool.Daily != nil {
			t.Fatalf("%s = %+v, want it available, without an error, and its daily unknown", tool.Tool, tool)
		}
	}
	if len(got) != 0 {
		t.Errorf("models = %#v, want no entry for a tool whose day can't be scanned", got)
	}
}
