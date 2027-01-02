package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/config"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
	"github.com/kosako/tachograph/internal/setup"
	"github.com/kosako/tachograph/internal/swiftbar"
)

// These tests run a command and check what it hands on: the flags, the
// environment, and its own binary's path. What is made of them is tested where
// it is made (#592).

// plantStatus has the commands read a status.json, fresh at the fixed noon it
// returns, with both tools' 5h window at 20% left. No log says so: only the
// cache does. configJSON is config.json, and every directory is temporary.
func plantStatus(t *testing.T, configJSON string) (schema.Status, time.Time) {
	t.Helper()
	now := time.Date(2026, 7, 3, 12, 0, 0, 0, time.Local)
	swap(t, &statusClock, func() time.Time { return now })
	stubSystemDark(t, false)
	for _, name := range []string{"HOME", "USERPROFILE", "TACHO_CACHE_DIR", "TACHO_CONFIG_DIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	for _, name := range []string{"SWIFTBAR_PLUGIN_PATH", "SWIFTBAR_VERSION", "TACHO_SWIFTBAR_TEXT", "TACHO_APPEARANCE"} {
		t.Setenv(name, "")
	}
	if err := os.WriteFile(config.Path(), []byte(configJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	observed := now.Format(time.RFC3339)
	limit := window(schema.WindowFiveHour, 300, 80, now.Add(2*time.Hour))
	limit.ObservedAt = &observed
	s := schema.Status{SchemaVersion: schema.Version, GeneratedAt: observed}
	for _, tool := range []string{schema.ToolClaudeCode, schema.ToolCodex} {
		s.Tools = append(s.Tools, schema.Tool{Tool: tool, Available: true, Backend: schema.BackendSubscription, CollectedAt: &observed, Limits: []schema.Limit{limit}})
	}
	if err := cache.WriteStatus(&s, core.Roots(core.Options{})); err != nil {
		t.Fatal(err)
	}
	stampStatusCache(t, now)
	return s, now
}

// The bare tacho serves the status cache, and collects anew with --no-cache.
func TestRunOnceNoCache(t *testing.T) {
	plantStatus(t, `{}`)
	const cached, collected = "20%", "(not found)" // the tools have no logs to collect
	for _, c := range []struct {
		args      []string
		want, not string
	}{
		{[]string{"--no-color"}, cached, collected},
		{[]string{"--no-color", "--no-cache"}, collected, cached},
	} {
		code, stdout, stderr := runCaptured(t, c.args)
		if code != 0 || stderr != "" || !strings.Contains(stdout, c.want) || strings.Contains(stdout, c.not) {
			t.Errorf("tacho %q = %d, stdout %q, stderr %q; want 0 and %s, not %s", c.args, code, stdout, stderr, c.want, c.not)
		}
	}
}

// A command goes on by the clock it took its start from: what a statusline
// saves while the command is at work is no snapshot from the future (#595).
// Read by a clock that says it is, as one set back since would, it isn't used.
func TestCommandsUseSnapshotSavedWhileTheyRan(t *testing.T) {
	now := time.Date(2026, 7, 3, 12, 0, 0, 0, time.Local)
	saved := now.Add(4 * time.Second)
	at := saved.Format(time.RFC3339)
	limit := window(schema.WindowFiveHour, 300, 37, now.Add(2*time.Hour))
	limit.ObservedAt = &at
	snap := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, CollectedAt: &at, Limits: []schema.Limit{limit}}
	for _, c := range []struct {
		command string
		uses    []string // in the output, when the snapshot is used
	}{
		{"", []string{"63%"}},
		{"status --json", []string{`"used_pct": 37`}},
		{"swiftbar", []string{"63%"}},
		{"watch", []string{"63%"}},
		{"doctor", []string{"status.json:     present (modified 0s ago, fresh)", "Claude snapshot: present (collected 0s ago, fresh)", "Claude:  ok"}},
	} {
		for _, goesOn := range []bool{true, false} {
			plantStatus(t, `{"menubar":{"history":"hide"}}`)
			if c.command == "doctor" { // it only reports the file
				stampStatusCache(t, saved)
			} else if err := os.Remove(filepath.Join(os.Getenv("TACHO_CACHE_DIR"), "status.json")); err != nil {
				t.Fatal(err)
			}
			if err := cache.WriteSnapshot(snap, saved, core.Roots(core.Options{})[schema.ToolClaudeCode]); err != nil {
				t.Fatal(err)
			}
			started := false
			clock := func() time.Time {
				if started && goesOn {
					return saved
				}
				started = true
				return now
			}
			swap(t, &statusClock, clock)
			var out string
			if c.command == "watch" { // it runs until it is stopped: one round of it
				s, _ := watchStatus(clock(), clock)
				out = render.StatusLines(s, now, render.Style{})
			} else if code, stdout, stderr := runCaptured(t, strings.Fields(c.command)); code != 0 {
				t.Fatalf("tacho %s = %d, stderr %q", c.command, code, stderr)
			} else {
				out = stdout
			}
			for _, want := range c.uses {
				if strings.Contains(out, want) != goesOn {
					t.Errorf("tacho %s, a clock that goes on: %v: output\n%s\n%q expected only with one", c.command, goesOn, out, want)
				}
			}
		}
	}
}

// The menu bar, and its --png preview, take TACHO_APPEARANCE, and the dropdown
// takes the system's appearance; a click in the dropdown runs this binary.
// Without TACHO_APPEARANCE, a SwiftBar that can picks the menu bar's (#614).
func TestRunSwiftbarAppearanceAndBinary(t *testing.T) {
	s, now := plantStatus(t, `{"menubar":{"history":"hide"}}`)
	cfg := config.Load()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	light, _ := swiftbar.MenubarImage(s, now, false, cfg)
	if dark, ok := swiftbar.MenubarImage(s, now, true, cfg); !ok || dark == light {
		t.Fatal("the menu bar's image doesn't tell the appearances apart")
	}
	for _, c := range []struct {
		appearance string // TACHO_APPEARANCE
		version    string // SWIFTBAR_VERSION
		dark       bool   // the menu bar's
		both       bool   // the menu bar's image is left to SwiftBar
	}{
		{"", "", true, false}, {"", "2.0.1", true, false}, {"", "2.1.1", true, true},
		{"dark", "", true, false}, {"dark", "2.1.1", true, false},
		{"light", "", false, false}, {"light", "2.1.1", false, false},
	} {
		for _, menuDark := range []bool{false, true} {
			t.Setenv("TACHO_APPEARANCE", c.appearance)
			t.Setenv("SWIFTBAR_VERSION", c.version)
			stubSystemDark(t, menuDark)
			want := swiftbar.Renderer{MenuDark: menuDark, BinPath: exe, BothBars: c.both}.Render(s, now, c.dark, cfg, core.DailyHistory{})
			if code, got, stderr := runCaptured(t, []string{"swiftbar"}); code != 0 || got != want {
				t.Errorf("TACHO_APPEARANCE=%s, SwiftBar %s, a dark system: %v: exit %d, stderr %q, output\n%s\nwant\n%s", c.appearance, c.version, menuDark, code, stderr, got, want)
			}
			png := filepath.Join(t.TempDir(), "gauge.png")
			code, _, stderr := runCaptured(t, []string{"swiftbar", "--png", png})
			image, _ := os.ReadFile(png)
			if want, _ := swiftbar.MenubarImage(s, now, c.dark, cfg); code != 0 || base64.StdEncoding.EncodeToString(image) != want {
				t.Errorf("TACHO_APPEARANCE=%s, SwiftBar %s, a dark system: %v: --png exit %d, stderr %q; want the menu bar's image", c.appearance, c.version, menuDark, code, stderr)
			}
		}
	}
}

func TestPicksImage(t *testing.T) {
	for version, want := range map[string]bool{
		"2.1.1": true, "2.1.2": true, "2.2": true, "2.10.0": true, "3": true, "2.1.2-beta-9": true,
		"2.1.0": false, "2.1": false, "2.0.1": false, "1.4.3": false, "1.10.9": false, "2.1.1-beta-2": false,
		"": false, "dev": false, "2.1.x": false, "2..1": false, "2.1.1.1": false, "v2.1.1": false, "2.1.+1": false, "-3": false,
	} {
		if got := picksImage(version); got != want {
			t.Errorf("SwiftBar %q: %v, want %v", version, got, want)
		}
	}
}

// The history cache is keyed by the binary as well as its version: a rebuilt
// one with the same version starts it over.
func TestRunSwiftbarHistoryKeyNamesTheBinary(t *testing.T) {
	plantStatus(t, `{}`)
	if code, _, stderr := runCaptured(t, []string{"swiftbar"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("TACHO_CACHE_DIR"), "daily-history.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%s@%d:%d|", buildVersion(), info.ModTime().UnixNano(), info.Size()); !strings.HasPrefix(file.Key, want) {
		t.Errorf("key %q, want it to start with %q", file.Key, want)
	}
}

// A tick under SwiftBar notifies about the tools shown, not the hidden ones.
func TestRunSwiftbarNotifiesAboutShownTools(t *testing.T) {
	for _, c := range []struct {
		tools string
		want  []string // how the notifications' texts start
	}{
		{`["claude-code","codex"]`, []string{"Claude", "Codex"}},
		{`["codex"]`, []string{"Codex"}},
		{`[]`, nil},
	} {
		t.Run(c.tools, func(t *testing.T) {
			plantStatus(t, `{"tools":`+c.tools+`,"notify":{"thresholds":[50]}}`)
			t.Setenv("SWIFTBAR_PLUGIN_PATH", pluginFile(t))
			var sent []string
			swap(t, &sendNotification, func(u string) error {
				q, err := url.Parse(u)
				if err != nil {
					t.Fatal(err)
				}
				sent = append(sent, q.Query().Get("body"))
				return nil
			})
			if code, _, stderr := runCaptured(t, []string{"swiftbar"}); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			ok := len(sent) == len(c.want)
			for i := range min(len(sent), len(c.want)) {
				ok = ok && strings.HasPrefix(sent[i], c.want[i])
			}
			if !ok {
				t.Errorf("notifications %q, want one about each of %q", sent, c.want)
			}
		})
	}
}

// fakeTacho writes an executable named tacho in a directory of its own.
func fakeTacho(t *testing.T) string {
	t.Helper()
	name := "tacho"
	if runtime.GOOS == "windows" {
		name = "tacho.exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// setPathTo makes tacho the only one a PATH lookup can find: on Windows, where
// these say so, the lookup takes the extensions of PATHEXT, and starts in the
// current directory.
func setPathTo(t *testing.T, tacho string) {
	t.Helper()
	t.Setenv("PATH", filepath.Dir(tacho))
	t.Setenv("PATHEXT", ".EXE")
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
}

// setup claude shows the settings file it is about and the command for this
// binary: the bare one only when the tacho on the PATH is this one.
func TestSetupClaudeShowsThisBinary(t *testing.T) {
	self, other, root := fakeTacho(t), fakeTacho(t), t.TempDir()
	swap(t, &resolveExe, func() string { return self })
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	for _, onPath := range []string{self, other} {
		setPathTo(t, onPath)
		code, stdout, stderr := runCaptured(t, []string{"setup", "claude"})
		for _, want := range []string{
			"Add this to " + filepath.Join(root, "settings.json") + ":\n",
			setup.Snippet(setup.Command(onPath == self, self)),
		} {
			if code != 0 || !strings.Contains(stdout, want) {
				t.Errorf("this tacho on the PATH: %v: exit %d, stderr %q, stdout\n%s\nwant 0 and\n%s", onPath == self, code, stderr, stdout, want)
			}
		}
	}
}

// doctor compares the tacho on the PATH, the one SwiftBar's plugin runs, and
// the one the statusLine runs with this binary, and checks config.json and
// pricing.json. Each case has one thing off, and only its own warning.
func TestRunDoctorWarnings(t *testing.T) {
	self, other := fakeTacho(t), fakeTacho(t)
	swap(t, &resolveExe, func() string { return self })
	type setting struct{ onPath, plugin, statusLine, config, pricing string }
	cases := []struct {
		name string
		off  func(*setting)
		want string
	}{
		{"nothing", func(s *setting) {}, ""},
		{"PATH", func(s *setting) { s.onPath = other }, "  warning:   the `tacho` on PATH is a different binary than the one running\n"},
		{"plugin", func(s *setting) { s.plugin = other }, "    warning:  it runs a different tacho (" + other + ") than this one — re-run `tacho setup swiftbar --write`"},
		{"statusLine", func(s *setting) { s.statusLine = other }, "  warning:   it runs a different tacho (" + other + ") than this one — re-run `tacho setup claude --write`"},
		{"a value in config.json", func(s *setting) { s.config = `{"menubar":{"style":"round"}}` }, "  config.json:  present\n    warning:  menubar.style: \"round\" "},
		{"a type in config.json", func(s *setting) { s.config = `{"tools":"codex"}` }, "  config.json:  present but INVALID (ignored) — "},
		{"a rate in pricing.json", func(s *setting) { s.pricing = `{"gpt-x":{"input":-1}}` }, "  pricing.json:  present but INVALID (ignored) — "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := setting{self, self, self, `{"tools":["codex"]}`, `{"gpt-x":{"input":1}}`}
			c.off(&s)
			if runtime.GOOS == "windows" && s.plugin == other {
				t.Skip("SwiftBar's plugin isn't for Windows")
			}
			_, folder := isolateSwiftBar(t)
			*folder = t.TempDir()
			for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "TACHO_CONFIG_DIR", "TACHO_CACHE_DIR"} {
				t.Setenv(name, t.TempDir())
			}
			setPathTo(t, s.onPath)
			for path, content := range map[string]string{
				filepath.Join(*folder, "tacho.30s.sh"):                         setup.SwiftBarPlugin(s.plugin),
				filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"): setup.Snippet(setup.Command(false, s.statusLine)),
				filepath.Join(os.Getenv("TACHO_CONFIG_DIR"), "config.json"):    s.config,
				filepath.Join(os.Getenv("TACHO_CONFIG_DIR"), "pricing.json"):   s.pricing,
			} {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			code, out, stderr := runCaptured(t, []string{"doctor"})
			if onPath := "  on PATH:   yes (" + s.onPath + ")\n"; code != 0 || !strings.Contains(out, onPath) {
				t.Errorf("exit %d, stderr %q; want 0 and %q in\n%s", code, stderr, onPath, out)
			}
			for _, w := range cases {
				if want := w.name == c.name; w.want != "" && strings.Contains(out, w.want) != want {
					t.Errorf("the warning about %s: want it %v, in\n%s", w.name, want, out)
				}
			}
			if n := strings.Count(out, "warning:"); n != strings.Count(c.want, "warning:") {
				t.Errorf("%d warnings in\n%s", n, out)
			}
		})
	}
}
