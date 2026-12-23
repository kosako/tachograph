package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/render"
)

// needsEnv sets up both tools with a value for every placeholder: a Claude
// session with a subagent, responses today and the day before, and a Codex
// rollout with both windows. It returns the statusline payload and its time.
func needsEnv(t *testing.T) (input []byte, now time.Time) {
	t.Helper()
	root := subscriptionStatuslineEnv(t)
	now = time.Date(2026, 6, 12, 12, 0, 0, 0, time.Local)
	at := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339Nano) }

	response := func(id string, ago time.Duration, in int) string {
		b, _ := json.Marshal(map[string]any{
			"type": "assistant", "timestamp": at(-ago), "requestId": "req_" + id,
			"message": map[string]any{"id": id, "model": "claude-opus-5-6", "usage": map[string]any{"input_tokens": in, "output_tokens": 10}},
		})
		return string(b) + "\n"
	}
	write := func(path, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}
	transcript := filepath.Join(root, "projects", "p", "s.jsonl")
	write(transcript, response("m1", 24*time.Hour, 5_000_000)+response("m2", time.Minute, 200_000))
	write(filepath.Join(root, "projects", "p", "s", "subagents", "agent-a.jsonl"), response("m3", 2*time.Minute, 30_000))
	write(filepath.Join(root, "projects", "p", "other.jsonl"), response("m4", 3*time.Minute, 7_000_000))

	codexLine := func(typ string, payload map[string]any) string {
		b, _ := json.Marshal(map[string]any{"timestamp": at(-time.Minute), "type": typ, "payload": payload})
		return string(b) + "\n"
	}
	write(filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "06", "12", "rollout-2026-06-12T11-00-00-019e5933-2289-7e72-88fd-000000000001.jsonl"),
		codexLine("turn_context", map[string]any{"cwd": "/x/codex-dir", "model": "gpt-5.6-sol"})+
			codexLine("event_msg", map[string]any{
				"type": "token_count",
				"info": map[string]any{
					"total_token_usage":    map[string]any{"input_tokens": 400_000, "cached_input_tokens": 0, "output_tokens": 1000, "total_tokens": 401_000},
					"last_token_usage":     map[string]any{"input_tokens": 50_000, "cached_input_tokens": 0, "output_tokens": 0, "total_tokens": 50_000},
					"model_context_window": 200_000,
				},
				"rate_limits": map[string]any{
					"limit_id": "codex", "plan_type": "plus",
					"primary":   map[string]any{"used_percent": 12, "window_minutes": 300, "resets_at": now.Add(time.Hour).Unix()},
					"secondary": map[string]any{"used_percent": 34, "window_minutes": 10080, "resets_at": now.Add(48 * time.Hour).Unix()},
				},
			}))

	input, err := json.Marshal(map[string]any{
		"session_id": "s", "transcript_path": transcript, "cwd": "/x/claude-dir",
		"model":          map[string]any{"id": "claude-opus-5-6", "display_name": "Opus 5.6"},
		"effort":         map[string]any{"level": "high"},
		"cost":           map[string]any{"total_cost_usd": 1.25, "total_duration_ms": 3_600_000},
		"context_window": map[string]any{"context_window_size": 200_000, "used_percentage": 21},
		"rate_limits": map[string]any{
			"five_hour": map[string]any{"used_percentage": 56, "resets_at": now.Add(2 * time.Hour).Unix()},
			"seven_day": map[string]any{"used_percentage": 78, "resets_at": now.Add(72 * time.Hour).Unix()},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return input, now
}

// allNeeds asks Statusline for every value, as it always computed them.
var allNeeds = core.StatuslineNeeds{SessionTree: true}

// Leaving out what the template doesn't show changes nothing in the line: for
// every preset, every tokens / cost placeholder on its own, and all of them
// in one template, it is the one rendered from the complete document (#581).
func TestRunStatuslineLeavesOutOnlyWhatIsNotShown(t *testing.T) {
	input, now := needsEnv(t)
	full := core.Statusline(core.Options{Now: now}, input, allNeeds)

	templates := map[string]string{}
	for _, p := range render.Presets {
		templates["preset "+p.Name] = p.Template
	}
	var usage []string
	for _, tool := range []string{"claude", "codex"} {
		for _, f := range []string{"tokens", "tokens.session", "tokens.session.today", "tokens.all", "cost", "cost.session", "cost.session.today", "cost.all"} {
			p := "{" + tool + "." + f + "}"
			templates[p] = p
			usage = append(usage, p)
			// Codex has no figure for the current session's today.
			if got := render.Template(p, full, now, render.Style{}); got == render.Missing && !(tool == "codex" && strings.HasSuffix(f, "today")) {
				t.Errorf("%s has no value in the complete document, so leaving it out wouldn't show", p)
			}
		}
	}
	templates["all of them"] = strings.Join(usage, " ")

	for name, tmpl := range templates {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TACHO_CACHE_DIR", t.TempDir())
			var out bytes.Buffer
			if code := runStatuslineWithIO([]string{"--template", tmpl, "--no-color"}, bytes.NewReader(input), &out, now); code != 0 {
				t.Fatalf("runStatuslineWithIO exit = %d", code)
			}
			if got, want := strings.TrimSuffix(out.String(), "\n"), render.Template(tmpl, full, now, render.Style{}); got != want {
				t.Errorf("statusline = %q, want the complete document's %q", got, want)
			}
		})
	}
}

// The snapshot a statusline saves without the session's figures serves the
// other renderers the same document as one saved with them: Status counts
// them from the transcripts itself (#581).
func TestStatusSameFromSnapshotWithoutSessionTree(t *testing.T) {
	input, now := needsEnv(t)
	for _, c := range []struct {
		name  string
		after time.Duration
		fresh bool
	}{
		{"fresh snapshot", time.Minute, true},
		{"stale snapshot", 2 * time.Hour, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			status := func(needs core.StatuslineNeeds) string {
				t.Setenv("TACHO_CACHE_DIR", t.TempDir())
				core.Statusline(core.Options{Now: now}, input, needs)
				s := core.Status(core.Options{Now: now.Add(c.after), NoCache: true})
				if shown := s.Tools[0].Session != nil && s.Tools[0].Session.Tokens != nil; shown != c.fresh {
					t.Fatalf("session tokens shown = %v, want %v", shown, c.fresh)
				}
				b, err := json.MarshalIndent(s, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if got, want := status(core.StatuslineNeeds{}), status(allNeeds); got != want {
				t.Errorf("status after a statusline that skipped the session's figures:\n%s\nwant the same as after one that counted them:\n%s", got, want)
			}
		})
	}
}
