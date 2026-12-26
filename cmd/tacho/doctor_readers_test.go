package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/setup"
)

// newestTranscript is listTranscripts in the shape reportJSONLTree takes.
func newestTranscript(projects string) (time.Time, int, error) {
	newest, count, _, err := listTranscripts(projects)
	return newest, count, err
}

// doctor says "present" of a statusline.tmpl exactly when the statusline uses
// a template of it, and why it uses the default one otherwise (#626).
func TestReportConfigTemplate(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(path string) error
		want  string
		used  string // by the statusline
	}{
		{"missing", nil, "(default)", render.DefaultTemplate},
		{"empty", func(p string) error { return os.WriteFile(p, nil, 0o644) }, "present, but only blank lines and comments (the default is used)", render.DefaultTemplate},
		{"only comments", func(p string) error { return os.WriteFile(p, []byte("# {claude.model}\n\n  # x\n"), 0o644) }, "present, but only blank lines and comments (the default is used)", render.DefaultTemplate},
		{"a template", func(p string) error { return os.WriteFile(p, []byte("# x\n{claude.model}\n"), 0o644) }, "present", "{claude.model}"},
		{"a directory", func(p string) error { return os.Mkdir(p, 0o755) }, "unreadable (the default is used) — ", render.DefaultTemplate},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TACHO_CONFIG_DIR", dir)
			if c.write != nil {
				if err := c.write(filepath.Join(dir, "statusline.tmpl")); err != nil {
					t.Fatal(err)
				}
			}
			_, line, _ := strings.Cut(capture(t, &os.Stdout, reportConfig), "  statusline.tmpl:  ")
			line, _, _ = strings.Cut(line, "\n")
			if line != c.want && !(strings.HasSuffix(c.want, "— ") && strings.HasPrefix(line, c.want) && len(line) > len(c.want)) {
				t.Errorf("statusline.tmpl: %q, want %q", line, c.want)
			}
			if got := loadTemplate(); got != c.used {
				t.Errorf("the statusline uses %q, want %q", got, c.used)
			}
		})
	}
}

// doctor counts the transcripts the readers read: Claude's row finds a session
// exactly when doctor counts one of its own (#626).
func TestListTranscripts(t *testing.T) {
	const line = `{"type":"assistant","timestamp":"2026-12-26T01:00:00Z","sessionId":"s","message":{"id":"m","model":"claude-opus-5-6","usage":{"input_tokens":1,"output_tokens":1}}}` + "\n"
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	const note = "    note:     all of them are nested under a session"
	for _, c := range []struct {
		name  string
		files map[string]int // path under the Claude root → age in hours
		want  string
		note  bool
	}{
		{"nothing", nil, "missing (", false},
		{"in projects itself", map[string]int{"projects/s.jsonl": 1}, "but no .jsonl files — run Claude Code once", false},
		{"beside projects", map[string]int{"projects/p/notes.txt": 3, "s.jsonl": 1}, "but no .jsonl files — run Claude Code once", false},
		{"a session", map[string]int{"projects/p/s.jsonl": 2, "projects/x.jsonl": 1}, "present (1 .jsonl, newest 2h ago)", false},
		{"a session and nested ones", map[string]int{"projects/p/s.jsonl": 3, "projects/p/s/subagents/a.jsonl": 2, "projects/p/s/w/x/b.jsonl": 4}, "present (3 .jsonl, newest 2h ago)", false},
		{"only a nested one", map[string]int{"projects/p/s/subagents/a.jsonl": 2}, "present (1 .jsonl, newest 2h ago)", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, root := isolateRun(t)
			session := false
			for path, age := range c.files {
				p := filepath.Join(root, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(line), 0o644); err != nil {
					t.Fatal(err)
				}
				at := now.Add(-time.Duration(age) * time.Hour)
				if err := os.Chtimes(p, at, at); err != nil {
					t.Fatal(err)
				}
				session = session || path == "projects/p/s.jsonl"
			}
			out := capture(t, &os.Stdout, func() { reportDataSources(func() time.Time { return now }) })
			out, _, _ = strings.Cut(out, "  Codex sessions:")
			if !strings.Contains(out, c.want) || strings.Contains(out, note) != c.note {
				t.Errorf("reportDataSources =\n%s\nwant %q, and the note: %v", out, c.want, c.note)
			}
			if got := core.Status(core.Options{Now: now, NoCache: true}).Tools[0].Available; got != session {
				t.Errorf("the status finds a session: %v, want %v", got, session)
			}
		})
	}
}

// A link's transcript is as new as the file it leads to; a link where the tree
// should be is followed, and one that leads nowhere leaves what is there unknown,
// as it does for the daily totals (#609, #626).
func TestListTranscriptsThroughLinks(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	touch := func(path string, age time.Duration) string {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := func(to, path string) string {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, path); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("no symlinks here: %v", err)
			}
			t.Fatal(err)
		}
		return path
	}
	far := touch(filepath.Join(t.TempDir(), "s.jsonl"), 2*time.Hour)
	linked := filepath.Join(t.TempDir(), "projects")
	link(far, filepath.Join(linked, "p", "s.jsonl"))
	toDir := filepath.Join(t.TempDir(), "projects")
	link(t.TempDir(), filepath.Join(toDir, "p", "s.jsonl"))
	gone := filepath.Join(t.TempDir(), "gone")
	toFile := link(far, filepath.Join(t.TempDir(), "projects"))
	for _, c := range []struct{ name, projects, want string }{
		{"a transcript", linked, "present (1 .jsonl, newest 2h ago)"},
		{"projects", link(linked, filepath.Join(t.TempDir(), "projects")), "present (1 .jsonl, newest 2h ago)"},
		{"a transcript that is a directory", toDir, "leads to a directory"},
		{"projects that is a file", far, "unreadable (" + far + "): " + far + " is not a directory\n"},
		{"projects that leads to a file", toFile, "unreadable (" + toFile + "): " + toFile + " is not a directory\n"},
		{"projects that leads nowhere", link(gone, filepath.Join(t.TempDir(), "projects")), "behind a link that leads nowhere"},
		{"a root that leads nowhere", filepath.Join(link(gone, filepath.Join(t.TempDir(), "claude")), "projects"), "behind a link that leads nowhere"},
	} {
		out := capture(t, &os.Stdout, func() {
			reportJSONLTree("Logs", c.projects, newestTranscript, func() time.Time { return now }, "the hint")
		})
		if !strings.Contains(out, c.want) || strings.HasPrefix(out, "  Logs:            missing (") {
			t.Errorf("%s: %q, want %q", c.name, out, c.want)
		}
	}
}

// doctor's statusLine section names what is in settings.json as Claude Code and
// setup read it, and says when hooks, and with them the statusLine, are off (#626).
func TestReportClaudeStatusLineStates(t *testing.T) {
	const off = "  note:      disableAllHooks is true here, which turns the statusLine off too, unless other settings override it\n"
	t.Setenv("PATH", t.TempDir())
	for _, c := range []struct{ name, content, want string }{
		{"set up", `{"statusLine":{"type":"command","command":"COMMAND"}}`, "  command:   COMMAND\n"},
		{"hooks off", `{"disableAllHooks":true,"statusLine":{"command":"COMMAND"}}`, "  command:   COMMAND\n" + off},
		{"hooks on", `{"disableAllHooks":false,"statusLine":{"command":"COMMAND"}}`, "  command:   COMMAND\n"},
		{"hooks off, no statusLine", `{"disableAllHooks":true}`, "  settings.json exists but has no statusLine — run `tacho setup claude --write`\n" + off},
		{"another name too", `{"statusLine":{"command":"COMMAND"},"statusline":{"command":"other"}}`, "  command:   COMMAND\n"},
		{"empty", "", "  settings.json exists but has no statusLine — run `tacho setup claude --write`\n"},
		{"no command", `{"statusLine":{}}`, "  settings.json has a statusLine without a command — run `tacho setup claude --write`\n"},
		{"another shape", `{"statusLine":"COMMAND"}`, "  settings.json has a statusLine that isn't an object with a command string — run `tacho setup claude --write`\n"},
		{"not JSON", `{"statusLine":`, "  settings.json is not valid JSON — fix it, then `tacho setup claude`\n"},
		{"not an object", `[]`, "  settings.json is not a JSON object — fix it, then `tacho setup claude`\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			exe, err := os.Executable() // a file the command resolves to on every OS
			if err != nil {
				t.Fatal(err)
			}
			command := setup.Command(false, exe)
			quoted, err := json.Marshal(command)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, []byte(strings.ReplaceAll(c.content, `"COMMAND"`, string(quoted))), 0o644); err != nil {
				t.Fatal(err)
			}
			out := capture(t, &os.Stdout, func() { reportClaudeStatusLine(path, exe) })
			if want := "Claude Code statusLine (" + path + "):\n" + strings.ReplaceAll(c.want, "COMMAND", command); out != want {
				t.Errorf("reportClaudeStatusLine =\n%s\nwant\n%s", out, want)
			}
		})
	}
}

// A link that leads nowhere where one of the files belongs, or a directory above
// it, isn't a file that is yet to be made: setup can't write there (#626).
func TestDoctorOnFilesBehindDeadLinks(t *testing.T) {
	const inWay = ": a link that leads nowhere, or a file, is in the way"
	for _, linked := range []string{"", "settings.json", "config.json", "statusline.tmpl", "pricing.json", "the directory"} {
		dir := filepath.Join(t.TempDir(), "dir")
		at := filepath.Join(dir, linked)
		if linked == "the directory" {
			at = dir
		} else if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if linked != "" {
			symlinkOrSkip(t, filepath.Join(t.TempDir(), "gone"), at)
		}
		t.Setenv("TACHO_CONFIG_DIR", dir)
		settings := filepath.Join(dir, "settings.json")
		out := capture(t, &os.Stdout, func() {
			reportConfig()
			reportClaudeStatusLine(settings, "")
		})
		for name, line := range map[string][2]string{ // when it is just missing, and behind a link
			"config.json":     {"  config.json:  (default)\n", "  config.json:  unreadable — open "},
			"statusline.tmpl": {"  statusline.tmpl:  (default)\n", "  statusline.tmpl:  unreadable (the default is used) — open "},
			"pricing.json":    {"  pricing.json:  (default)\n", "  pricing.json:  unreadable — open "},
			"settings.json":   {"  not configured — run `tacho setup claude --write`\n", "  settings.json can't be read: open "},
		} {
			dead := linked == name || linked == "the directory"
			want := line[0]
			if dead {
				want = line[1] + filepath.Join(dir, name) + inWay
			}
			if !strings.Contains(out, want) {
				t.Errorf("a dead link at %q: doctor says\n%s\nwant %q", linked, out, want)
			}
		}
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
		var code int
		capture(t, &os.Stderr, func() {
			capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
		})
		if stops := linked == "settings.json" || linked == "the directory"; (code != 0) != stops {
			t.Errorf("a dead link at %q: setup exits %d, want it to stop: %v", linked, code, stops)
		}
	}
}
