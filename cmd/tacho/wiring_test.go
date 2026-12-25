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
	for _, name := range []string{"SWIFTBAR_PLUGIN_PATH", "TACHO_SWIFTBAR_TEXT", "TACHO_APPEARANCE"} {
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
	for _, c := range []struct {
		args   []string
		cached bool
	}{
		{[]string{"--no-color"}, true},
		{[]string{"--no-color", "--no-cache"}, false},
	} {
		code, stdout, stderr := runCaptured(t, c.args)
		if code != 0 || stderr != "" || strings.Contains(stdout, "20%") != c.cached {
			t.Errorf("tacho %q = %d, stdout %q, stderr %q; want 0 and the cached 20%% left shown: %v", c.args, code, stdout, stderr, c.cached)
		}
	}
}

// The menu bar, and its --png preview, take TACHO_APPEARANCE, and the dropdown
// takes the system's appearance; a click in the dropdown runs this binary.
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
		dark       bool   // the menu bar's
	}{{"", true}, {"dark", true}, {"light", false}} {
		for _, menuDark := range []bool{false, true} {
			t.Setenv("TACHO_APPEARANCE", c.appearance)
			stubSystemDark(t, menuDark)
			want := swiftbar.Renderer{MenuDark: menuDark, BinPath: exe}.Render(s, now, c.dark, cfg, core.DailyHistory{})
			if code, got, stderr := runCaptured(t, []string{"swiftbar"}); code != 0 || got != want {
				t.Errorf("TACHO_APPEARANCE=%s, a dark system: %v: exit %d, stderr %q, output\n%s\nwant\n%s", c.appearance, menuDark, code, stderr, got, want)
			}
			png := filepath.Join(t.TempDir(), "gauge.png")
			code, _, stderr := runCaptured(t, []string{"swiftbar", "--png", png})
			image, _ := os.ReadFile(png)
			if want, _ := swiftbar.MenubarImage(s, now, c.dark, cfg); code != 0 || base64.StdEncoding.EncodeToString(image) != want {
				t.Errorf("TACHO_APPEARANCE=%s, a dark system: %v: --png exit %d, stderr %q; want the menu bar's image", c.appearance, menuDark, code, stderr)
			}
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

// setup claude shows the settings file it is about and the command for this
// binary: the bare one only when the tacho on the PATH is this one.
func TestSetupClaudeShowsThisBinary(t *testing.T) {
	self, other, root := fakeTacho(t), fakeTacho(t), t.TempDir()
	swap(t, &resolveExe, func() string { return self })
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	for _, onPath := range []string{self, other} {
		t.Setenv("PATH", filepath.Dir(onPath))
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
// pricing.json: a warning for each that is off, and none when all are right.
func TestRunDoctorWarnings(t *testing.T) {
	self, other := fakeTacho(t), fakeTacho(t)
	swap(t, &resolveExe, func() string { return self })
	for _, c := range []struct {
		name            string
		tacho           string // on the PATH, in the plugin, and in the statusLine
		config, pricing string
		want            []string
	}{
		{"nothing off", self, `{"tools":["codex"]}`, `{"gpt-x":{"input":1}}`, []string{
			"  on PATH:   yes (" + self + ")\n", "  config.json:  present\n", "  pricing.json:  present\n",
		}},
		{"everything off", other, `{"menubar":{"style":"round"}}`, `{"gpt-x":{"input":-1}}`, []string{
			"  on PATH:   yes (" + other + ")\n  warning:   the `tacho` on PATH is a different binary than the one running\n",
			"  config.json:  present\n    warning:  menubar.style: \"round\" ",
			"  pricing.json:  present but INVALID (ignored) — ",
		}},
		{"a config.json of the wrong type", self, `{"tools":"codex"}`, `{}`, []string{
			"  config.json:  present but INVALID (ignored) — ",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, setting := isolateSwiftBar(t)
			*setting = t.TempDir()
			for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "TACHO_CONFIG_DIR", "TACHO_CACHE_DIR"} {
				t.Setenv(name, t.TempDir())
			}
			t.Setenv("PATH", filepath.Dir(c.tacho))
			plugin, command := filepath.Join(*setting, "tacho.30s.sh"), setup.Command(false, c.tacho)
			for path, content := range map[string]string{
				filepath.Join(os.Getenv("TACHO_CONFIG_DIR"), "config.json"):    c.config,
				filepath.Join(os.Getenv("TACHO_CONFIG_DIR"), "pricing.json"):   c.pricing,
				filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"): setup.Snippet(command),
				plugin: setup.SwiftBarPlugin(c.tacho),
			} {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want := append([]string{
				"  running:   " + self + "\n",
				"  SwiftBar:   plugin found (" + plugin + ")\n",
				"  command:   " + command + "\n",
			}, c.want...)
			if c.tacho == other && runtime.GOOS != "windows" { // the shells' paths aren't Windows's
				want = append(want, "    warning:  it runs a different tacho ("+other+") ", "  warning:   it runs a different tacho ("+other+") ")
			}
			code, out, _ := runCaptured(t, []string{"doctor"})
			for _, w := range want {
				if code != 0 || !strings.Contains(out, w) {
					t.Errorf("exit %d, no %q in\n%s", code, w, out)
				}
			}
			if c.name == "nothing off" && strings.Contains(out, "warning:") {
				t.Errorf("a warning in\n%s", out)
			}
		})
	}
}
