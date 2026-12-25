package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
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
var allNeeds = core.StatuslineNeeds{SessionTree: true, DailyTotals: true}

// Leaving out what the template doesn't show changes nothing in the line: for
// every preset, every tokens / cost placeholder on its own, and every
// placeholder in one template, it is the one rendered from the complete
// document (#581, #582).
func TestRunStatuslineLeavesOutOnlyWhatIsNotShown(t *testing.T) {
	input, now := needsEnv(t)
	full := core.Statusline(core.Options{Now: now}, input, allNeeds)

	templates := map[string]string{}
	for _, p := range render.Presets {
		templates["preset "+p.Name] = p.Template
	}
	var all []string
	for _, tool := range []string{"claude", "codex"} {
		for _, f := range []string{"tokens", "tokens.session", "tokens.session.today", "tokens.all", "cost", "cost.session", "cost.session.today", "cost.all"} {
			p := "{" + tool + "." + f + "}"
			templates[p] = p
			all = append(all, p)
			// Codex has no figure for the current session's today.
			if got := render.Template(p, full, now, render.Style{}); got == render.Missing && !(tool == "codex" && strings.HasSuffix(f, "today")) {
				t.Errorf("%s has no value in the complete document, so leaving it out wouldn't show", p)
			}
		}
		for _, f := range []string{
			"stale", "age", "model", "effort", "ctx", "plan", "credits", "cwd",
			"5h", "5h.pct", "5h.bar", "5h.bar:8", "5h.dial", "5h.moon", "5h.resets",
			"wk", "wk.pct", "wk.bar", "wk.bar:8", "wk.dial", "wk.moon", "wk.resets",
		} {
			all = append(all, "{"+tool+"."+f+"}")
		}
	}
	templates["every placeholder"] = strings.Join(all, " ")

	for name, tmpl := range templates {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TACHO_CACHE_DIR", t.TempDir())
			var out bytes.Buffer
			if code := runStatuslineWithIO([]string{"--template", tmpl, "--no-color"}, bytes.NewReader(input), &out, stoppedAt(now)); code != 0 {
				t.Fatalf("runStatuslineWithIO exit = %d", code)
			}
			if got, want := strings.TrimSuffix(out.String(), "\n"), render.Template(tmpl, full, now, render.Style{}); got != want {
				t.Errorf("statusline = %q, want the complete document's %q", got, want)
			}
		})
	}
}

// The default template's statusline doesn't count the session's figures: the
// snapshot it saves has none of them (#581). A status.json, written only for
// today's totals (#582), is still complete.
func TestRunStatuslineSkipsSessionTree(t *testing.T) {
	input, now := needsEnv(t)
	figures := func(tool schema.Tool) []bool {
		return []bool{
			tool.Session != nil && tool.Session.Tokens != nil,
			tool.Fallback != nil && tool.Fallback.SessionTokens != nil,
			tool.SessionToday != nil,
		}
	}
	for _, c := range []struct {
		tmpl   string
		want   bool // whether the snapshot has them
		status bool // whether status.json is written
	}{
		{render.DefaultTemplate, false, false},
		{"{claude.tokens}", true, false},
		{"{claude.tokens.all}", false, true},
	} {
		t.Setenv("TACHO_CACHE_DIR", t.TempDir())
		var out bytes.Buffer
		if code := runStatuslineWithIO([]string{"--template", c.tmpl, "--no-color"}, bytes.NewReader(input), &out, stoppedAt(now)); code != 0 {
			t.Fatalf("runStatuslineWithIO exit = %d", code)
		}
		roots := core.Roots(core.Options{})
		snap, ok := cache.ReadSnapshot(schema.ToolClaudeCode, cache.SnapshotMaxAge, now, nil, roots[schema.ToolClaudeCode])
		if !ok {
			t.Fatalf("%s: the snapshot was not saved", c.tmpl)
		}
		if got, want := figures(*snap), []bool{c.want, c.want, c.want}; !slices.Equal(got, want) {
			t.Errorf("%s: snapshot has session.tokens, fallback.session_tokens, session_today = %v, want %v", c.tmpl, got, want)
		}
		if written := statusCacheFile(t) != ""; written != c.status {
			t.Fatalf("%s: status.json written = %v, want %v", c.tmpl, written, c.status)
		}
		if !c.status {
			continue
		}
		stampStatusCache(t, now)
		s, ok := cache.ReadStatus(cache.StatusTTL, now, nil, roots)
		if !ok {
			t.Fatalf("%s: status.json is not served", c.tmpl)
		}
		if got := figures(s.Tools[0]); slices.Contains(got, false) {
			t.Errorf("%s: status.json has session.tokens, fallback.session_tokens, session_today = %v, want all", c.tmpl, got)
		}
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

// statusCacheFile is status.json's content and modification time, "" when
// there is none.
func statusCacheFile(t *testing.T) string {
	t.Helper()
	dir, err := cache.Dir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "status.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime().String() + "\n" + string(b)
}

// A template without daily totals takes the Codex row from status.json while
// Status would, by the same checks, and collects it otherwise. It never
// writes the file: its document lacks the totals the file's readers show. A
// template with either tool's totals writes it as before. The snapshot is
// saved whatever the template (#582).
func TestRunStatuslineStatusCacheWithoutDailyTotals(t *testing.T) {
	const live, cached = "88%", "1%" // the 5h headroom left in the rollout, and in status.json
	for _, c := range []struct {
		name string
		// seed is status.json's age when the statusline runs, nil for none;
		// edit changes what it was assembled from.
		seed *time.Duration
		edit func(s *schema.Status, roots map[string]string)
		want string
	}{
		{"no status.json", nil, nil, live},
		{"fresh", ptr(10 * time.Second), nil, cached},
		{"expired", ptr(time.Minute), nil, live},
		{"from the future", ptr(-time.Minute), nil, live},
		{"another config dir's", ptr(time.Second), func(_ *schema.Status, roots map[string]string) { roots[schema.ToolCodex] = "/elsewhere" }, live},
		{"another day's", ptr(time.Second), func(s *schema.Status, _ map[string]string) {
			gen, _ := time.Parse(time.RFC3339, s.GeneratedAt)
			s.GeneratedAt = gen.Add(-24 * time.Hour).Format(time.RFC3339)
		}, live},
	} {
		t.Run(c.name, func(t *testing.T) {
			input, now := needsEnv(t)
			if c.seed != nil {
				used := 99.0
				s := core.Status(core.Options{Now: now, NoCache: true})
				s.Tools[1].Limits[0].UsedPct = &used
				roots := core.Roots(core.Options{})
				if c.edit != nil {
					c.edit(&s, roots)
				}
				if err := cache.WriteStatus(&s, roots); err != nil {
					t.Fatal(err)
				}
				stampStatusCache(t, now.Add(-*c.seed))
			}
			run := func(tmpl string) string {
				t.Helper()
				var out bytes.Buffer
				if code := runStatuslineWithIO([]string{"--template", tmpl, "--no-color"}, bytes.NewReader(input), &out, stoppedAt(now)); code != 0 {
					t.Fatalf("runStatuslineWithIO exit = %d", code)
				}
				return strings.TrimSpace(out.String())
			}

			before := statusCacheFile(t)
			if got := run("{codex.5h.pct}"); got != c.want {
				t.Errorf("codex 5h = %q, want %q", got, c.want)
			}
			if statusCacheFile(t) != before {
				t.Error("a template without daily totals wrote status.json")
			}
			if _, ok := cache.ReadSnapshot(schema.ToolClaudeCode, cache.SnapshotMaxAge, now, nil, core.Roots(core.Options{})[schema.ToolClaudeCode]); !ok {
				t.Error("the Claude snapshot was not saved")
			}

			for _, tmpl := range []string{"{claude.cost.all}", "{codex.tokens.all}"} {
				if c.want == cached {
					break // status.json serves these, unchanged
				}
				if statusCacheFile(t) != "" {
					stampStatusCache(t, now.Add(-time.Hour)) // expired, so it is written anew
				}
				before = statusCacheFile(t)
				if got := run(tmpl); !strings.HasSuffix(got, "/d") {
					t.Errorf("%s = %q, want today's total", tmpl, got)
				}
				if statusCacheFile(t) == before {
					t.Errorf("%s didn't write status.json", tmpl)
				}
				stampStatusCache(t, now)
				s, ok := cache.ReadStatus(cache.StatusTTL, now, nil, core.Roots(core.Options{}))
				if !ok {
					t.Fatalf("%s: status.json is not served", tmpl)
				}
				for _, tool := range s.Tools {
					if tool.Daily == nil {
						t.Errorf("%s: status.json has no daily totals for %s", tmpl, tool.Tool)
					}
				}
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }
