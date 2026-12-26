package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/schema"
)

// doctor's data-source lines tell a missing tree, an empty one, an
// unreadable one, and one with logs apart (#445).
func TestReportJSONLTree(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	present := t.TempDir()
	for i, name := range []string{"a.jsonl", "b.jsonl", "notes.txt"} {
		p := filepath.Join(present, "p", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mtime := now.Add(-time.Duration(10-i) * time.Minute)
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path, want string
	}{
		{"missing", filepath.Join(t.TempDir(), "none"), "missing ("},
		{"empty", t.TempDir(), "but no .jsonl files — the hint"},
		{"present", present, "present (2 .jsonl, newest "},
	}
	// Under a regular file the path is ENOTDIR on Unix; Windows reports it
	// as not found, which is the missing case.
	if runtime.GOOS != "windows" {
		cases = append(cases, struct{ name, path, want string }{"unreadable", filepath.Join(file, "sub"), "unreadable ("})
		// A tree linked into place counts the files where it leads, as the
		// collectors read them (#440).
		linked := filepath.Join(t.TempDir(), "projects")
		if err := os.Symlink(present, linked); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, struct{ name, path, want string }{"linked", linked, "present (2 .jsonl, newest "})
		// A link to a log file where the tree should be is no tree: the
		// collectors can't list it.
		linkedFile := filepath.Join(t.TempDir(), "sessions")
		if err := os.Symlink(filepath.Join(present, "p", "a.jsonl"), linkedFile); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, struct{ name, path, want string }{"linked to a file", linkedFile, "unreadable ("})
	}
	cases = append(cases, struct{ name, path, want string }{"a file", file, "unreadable ("})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := capture(t, &os.Stdout, func() { reportJSONLTree("Logs", c.path, newestTranscript, clock, "the hint") })
			if !strings.HasPrefix(out, "  Logs:") || !strings.Contains(out, c.want) {
				t.Errorf("reportJSONLTree(%s) = %q, want a Logs line with %q", c.name, out, c.want)
			}
		})
	}
}

// Without a plain rollout, doctor asks to run Codex once — unless there are
// compressed or archived ones, which it says what they are for (#583).
func TestReportDataSourcesCodexHint(t *testing.T) {
	const once = "run Codex once, or set CODEX_HOME"
	now := time.Now()
	for _, c := range []struct{ name, files, want string }{
		{"none", "", once},
		{"compressed", "sessions/2026/05/10/rollout-2026-05-10T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl.zst", "compressed or archived rollouts (1) count only in the daily totals"},
		{"archived", "archived_sessions/rollout-2026-05-10T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl", "compressed or archived rollouts (1) count only in the daily totals"},
		{"archived, with another .jsonl in sessions", "sessions/notes.jsonl archived_sessions/rollout-2026-05-10T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl", "compressed or archived rollouts (1) count only in the daily totals"},
		{"a directory named like one", "archived_sessions/rollout-2026-05-10T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl.zst/file", once},
		{"plain", "sessions/2026/05/10/rollout-2026-05-10T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl", "present (1 .jsonl, newest 2h ago"},
	} {
		root := t.TempDir()
		t.Setenv("CODEX_HOME", root)
		for _, file := range strings.Fields(c.files) {
			p := filepath.Join(root, filepath.FromSlash(file))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, now, now.Add(-150*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		out := capture(t, &os.Stdout, func() { reportDataSources(func() time.Time { return now }) })
		_, line, _ := strings.Cut(out, "Codex sessions:")
		if !strings.Contains(line, c.want) || strings.Contains(line, once) != (c.want == once) {
			t.Errorf("%s: Codex sessions:%s want %q", c.name, line, c.want)
		}
	}
}

// A directory of rollouts that can't be listed leaves the daily totals unknown:
// doctor says so whatever else is there, and doesn't ask to run Codex once.
func TestReportDataSourcesUnlistable(t *testing.T) {
	const name = "rollout-2026-05-10T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl"
	for what, put := range map[string]func(dir string) error{
		"a directory that can't be read": func(dir string) error {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				return errors.ErrUnsupported // permission bits don't make it unreadable
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
			return os.Mkdir(dir, 0o000)
		},
		"a file": func(dir string) error { return os.WriteFile(dir, nil, 0o644) },
		"a pipe": func(dir string) error {
			if runtime.GOOS == "windows" {
				return errors.ErrUnsupported
			}
			return exec.Command("mkfifo", dir).Run()
		},
		"a dangling link": func(dir string) error {
			err := os.Symlink(dir+"-gone", dir)
			if err != nil && runtime.GOOS == "windows" {
				return errors.ErrUnsupported // it needs privileges there
			}
			return err
		},
	} {
		for _, c := range []struct{ dir, line, rollout string }{
			{"archived_sessions", "Codex archive:   ", ""},
			{"archived_sessions", "Codex archive:   ", "sessions/2026/05/10/" + name},
			{"archived_sessions", "Codex archive:   ", "sessions/2026/05/10/" + name + ".zst"},
			{"sessions", "Codex sessions:  ", ""},
			{"sessions", "Codex sessions:  ", "archived_sessions/" + name},
		} {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			dir := filepath.Join(root, c.dir)
			if err := put(dir); errors.Is(err, errors.ErrUnsupported) {
				continue
			} else if err != nil {
				t.Fatal(err)
			}
			if c.rollout != "" {
				p := filepath.Join(root, filepath.FromSlash(c.rollout))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out := capture(t, &os.Stdout, func() { reportDataSources(time.Now) })
			if !strings.Contains(out, c.line+"unreadable ("+dir+"): ") || strings.Contains(out, "run Codex once") {
				t.Errorf("%s in place of %s, with %q: %s\nwant that it is unreadable", what, c.dir, c.rollout, out)
			}
		}
	}
}

// doctor's current-status lines tell a tool that isn't found, one that
// errors, one that is ok, and one whose reading is stale apart (#445), the last also when
// its reading is from the future and has no age (#601).
func TestReportToolStatus(t *testing.T) {
	now := time.Now()
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	ahead := now.Add(48 * time.Hour).Format(time.RFC3339)
	for _, c := range []struct {
		name string
		tool schema.Tool
		want string
	}{
		{"not found", schema.Tool{Tool: schema.ToolCodex}, "Codex:   not found — "},
		{"error", schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Error: &schema.Error{Code: "no_usage"}}, "Claude:  error no_usage — "},
		{"ok", schema.Tool{Tool: schema.ToolCodex, Available: true}, "Codex:   ok\n"},
		{"stale", schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Stale: true, CollectedAt: &old}, "Claude:  ok, but stale (3h)\n"},
		{"from the future", schema.Tool{Tool: schema.ToolCodex, Available: true, Stale: true, CollectedAt: &ahead}, "Codex:   ok, but stale (dated in the future; "},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := capture(t, &os.Stdout, func() { reportToolStatus(c.tool, now) })
			if !strings.HasPrefix(out, "  "+c.want) {
				t.Errorf("reportToolStatus(%s) = %q, want it to start with %q", c.name, out, "  "+c.want)
			}
		})
	}
}

// doctor lists the models behind today's totals with the price table's row for
// each, and tells no use today, totals that are unknown, and a model without a
// row or an id apart. A tool that isn't found is left out, unless its logs tell
// of use today. An id that doesn't show as it is comes quoted: no control
// character of a log reaches the terminal, and no two look alike (#585).
func TestReportModels(t *testing.T) {
	const head = "models used today (→ the price table row used for the cost):\n"
	claude := schema.Tool{Tool: schema.ToolClaudeCode, Available: true}
	codex := schema.Tool{Tool: schema.ToolCodex, Available: true}
	for _, c := range []struct {
		name   string
		tools  []schema.Tool
		models map[string][]core.ModelRow
		want   string
	}{
		{"both", []schema.Tool{claude, codex}, map[string][]core.ModelRow{
			schema.ToolClaudeCode: {{Model: "claude-opus-5-6", Row: "claude-opus-5-6"}, {Model: "claude-opus-5-7", Row: "claude-opus"}},
			schema.ToolCodex:      {{}, {Model: "gpt-6.4-astra"}},
		}, "  Claude:  claude-opus-5-6 → claude-opus-5-6\n" +
			"           claude-opus-5-7 → claude-opus\n" +
			"  Codex:   (the log names no model) → no row — its tokens are counted, but not its cost\n" +
			"           gpt-6.4-astra → no row — its tokens are counted, but not its cost\n"},
		{"none today, and unknown", []schema.Tool{claude, codex}, map[string][]core.ModelRow{schema.ToolClaudeCode: {}},
			"  Claude:  none\n  Codex:   unknown — today's totals can't be counted\n"},
		{"one not found", []schema.Tool{{Tool: schema.ToolClaudeCode}, codex}, map[string][]core.ModelRow{schema.ToolClaudeCode: {}, schema.ToolCodex: {{Model: "gpt-5.5", Row: "gpt-5.5"}}},
			"  Codex:   gpt-5.5 → gpt-5.5\n"},
		{"neither found", []schema.Tool{{Tool: schema.ToolClaudeCode}, {Tool: schema.ToolCodex}},
			map[string][]core.ModelRow{schema.ToolClaudeCode: {}, schema.ToolCodex: {}}, "  none\n"},
		{"not found, but used or unknown", []schema.Tool{{Tool: schema.ToolClaudeCode}, {Tool: schema.ToolCodex}},
			map[string][]core.ModelRow{schema.ToolClaudeCode: {{Model: "claude-opus-5-6", Row: "claude-opus-5-6"}}},
			"  Claude:  claude-opus-5-6 → claude-opus-5-6\n  Codex:   unknown — today's totals can't be counted\n"},
		{"ids that don't show as they are", []schema.Tool{codex}, map[string][]core.ModelRow{schema.ToolCodex: {
			{Model: "a\x1b[31m\nb", Row: "a\x1b"}, {Model: "\x1b"}, {Model: "gpt-5|.5", Row: "|"}, {Model: `a"b`, Row: `"a"`}, {Model: "a → b", Row: " "}, {Model: "モデル\u202e", Row: "モデル"}}},
			`  Codex:   "a\x1b[31m\nb" → "a\x1b"
           "\x1b" → no row — its tokens are counted, but not its cost
           gpt-5|.5 → |
           "a\"b" → "\"a\""
           "a → b" → " "
           "モデル\u202e" → モデル
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out := capture(t, &os.Stdout, func() { reportModels(c.tools, c.models) }); out != head+c.want {
				t.Errorf("reportModels = %q\nwant           %q", out, head+c.want)
			}
		})
	}
}

// Logs that can't be read leave the models unknown, not doctor's exit code or
// its other sections (#585).
func TestRunDoctorUnreadableLogs(t *testing.T) {
	isolateSwiftBar(t)
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "TACHO_CONFIG_DIR", "TACHO_CACHE_DIR", "PATH"} {
		t.Setenv(name, t.TempDir())
	}
	for _, tree := range []string{filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects"), filepath.Join(os.Getenv("CODEX_HOME"), "sessions")} {
		if err := os.WriteFile(tree, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	out := capture(t, &os.Stdout, func() { code = runDoctor(nil) })
	if code != 0 {
		t.Errorf("runDoctor = %d, want 0", code)
	}
	_, after, ok := strings.Cut(out, "\nmodels used today (")
	if !ok || strings.Contains(after, "none\n") || !strings.Contains(after, "\nClaude Code statusLine (") {
		t.Errorf("doctor output = %q, want the models unknown and the statusLine section after them", out)
	}
}

// A whole doctor run, isolated from the machine (data, config, cache,
// SwiftBar, PATH, Go), reports every section and the data sources it was
// pointed at (#445).
func TestRunDoctorReportsEverySection(t *testing.T) {
	isolateSwiftBar(t)
	claudeRoot := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeRoot)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")
	if err := os.MkdirAll(filepath.Join(claudeRoot, "projects", "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeRoot, "projects", "p", "s.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var code int
	out := capture(t, &os.Stdout, func() { code = runDoctor(nil) })
	if code != 0 {
		t.Errorf("runDoctor = %d, want 0", code)
	}
	for _, want := range []string{
		"tachograph doctor\n",
		"\nbinary:\n",
		"\nconfig (",
		"\ndata sources:\n",
		"Claude projects: present (1 .jsonl, newest ",
		"Codex sessions:  missing (",
		"\ncache:\n",
		"\nintegrations:\n",
		"\ncurrent status:\n",
		"Codex:   not found — ",
		"\nmodels used today (",
		"\nClaude Code statusLine (",
		"not configured — run `tacho setup claude --write`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
}

// doctor's statusLine section tells a settings.json that can't be read (here
// a directory) from one that isn't there: the former names the error and
// asks for the file to be fixed, since `tacho setup claude --write` would fail
// on the same read. Without a home directory there is no path to report
// (#440).
func TestReportClaudeStatusLine(t *testing.T) {
	dir := t.TempDir()
	notThere := filepath.Join(dir, "settings.json")
	aDir := filepath.Join(dir, "settings-dir.json")
	if err := os.Mkdir(aDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, path, want, not string }{
		{"missing", notThere, "not configured — run `tacho setup claude --write`", "can't be read"},
		{"unreadable", aDir, "settings.json can't be read: ", "not configured"},
		{"no home", "", "unavailable — cannot locate the home directory", "not configured"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := capture(t, &os.Stdout, func() { reportClaudeStatusLine(c.path, "/usr/local/bin/tacho") })
			if !strings.Contains(out, c.want) || strings.Contains(out, c.not) {
				t.Errorf("reportClaudeStatusLine(%s) = %q, want %q and not %q", c.name, out, c.want, c.not)
			}
		})
	}
}
