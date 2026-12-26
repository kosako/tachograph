package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
	"github.com/kosako/tachograph/internal/setup"
)

// Re-running `setup claude --write` must not clobber the .bak: the merge is
// idempotent, so without the once-only guard the second run would overwrite the
// original backup with tacho's own merged output and lose the user's pre-tacho
// statusLine.
func TestSetupWriteBackupNotClobberedOnRerun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	settings := filepath.Join(dir, "settings.json")
	original := []byte(`{"statusLine":{"type":"command","command":"OLD-USER-STATUSLINE","padding":0},"theme":"dark"}`)
	if err := os.WriteFile(settings, original, 0o644); err != nil {
		t.Fatal(err)
	}

	if code := runSetup([]string{"claude", "--write"}); code != 0 {
		t.Fatalf("first --write returned %d", code)
	}
	bak := settings + ".bak"
	if b, err := os.ReadFile(bak); err != nil || !bytes.Equal(b, original) {
		t.Fatalf(".bak after first write = %s (err %v), want the original settings", b, err)
	}
	requirePerm(t, bak, 0o600)
	requirePerm(t, settings, 0o600)

	if code := runSetup([]string{"claude", "--write"}); code != 0 {
		t.Fatalf("second --write returned %d", code)
	}
	if b, _ := os.ReadFile(bak); !bytes.Equal(b, original) {
		t.Errorf(".bak clobbered on rerun: got %s, want the original settings preserved", b)
	}
}

// Re-running --write keeps what the user put in the statusLine since: its other
// fields stay as they are, and when the merge drops a command setup didn't
// write, or anything else it can't tell to be its own, the settings are first
// kept in a backup of their own, 0600. The first .bak stays the first one, and
// nothing printed shows the old command, which may hold a secret (#586).
func TestSetupClaudeWriteKeepsALaterStatusLine(t *testing.T) {
	const (
		first = `{"theme":"dark"}`
		timed = "settings.json.20261224T010203Z.bak"
	)
	root := "" // of an absolute path
	if runtime.GOOS == "windows" {
		root = "C:"
	}
	self := root + "/opt/node/v24/bin/tacho"
	for _, c := range []struct {
		name       string
		statusLine string // "" for none
		want       string // the statusLine after --write
		backedUp   bool
	}{
		{"none", "", `{"type":"command","command":"SELF","padding":0}`, false},
		{"as setup writes it", `{"type":"command","command":"SELF","padding":0}`, `{"type":"command","command":"SELF","padding":0}`, false},
		{"only the path is another", `{"type":"command","command":"ROOT/opt/node/v22/bin/tacho statusline","padding":0}`,
			`{"type":"command","command":"SELF","padding":0}`, false},
		{"a quoted path", `{"type":"command","command":"\"ROOT/Users/My Name/bin/tacho\" statusline","padding":0}`,
			`{"type":"command","command":"SELF","padding":0}`, false},
		{"the bare command", `{"type":"command","command":"tacho statusline"}`, `{"type":"command","command":"SELF"}`, false},
		{"fields added", `{"type":"command","command":"SELF","padding":2,"refreshInterval":30,"x":{"b":[1.50,null],"a":"<&>"}}`,
			`{"type":"command","command":"SELF","padding":2,"refreshInterval":30,"x":{"b":[1.50,null],"a":"<&>"}}`, false},
		{"no command", `{"padding":2}`, `{"padding":2,"type":"command","command":"SELF"}`, false},
		{"a program whose name differs in case", `{"type":"command","command":"ROOT/opt/bin/TACHO statusline"}`,
			`{"type":"command","command":"SELF"}`, true},
		{"arguments added", `{"type":"command","command":"SELF --template 'TOP-SECRET'","padding":2,"refreshInterval":30}`,
			`{"type":"command","command":"SELF","padding":2,"refreshInterval":30}`, true},
		{"another program", `{"command":"TOKEN=TOP-SECRET ~/bin/line.sh","type":"command","padding":1}`,
			`{"command":"SELF","type":"command","padding":1}`, true},
		{"another type", `{"type":"TOP-SECRET","command":"SELF"}`, `{"type":"command","command":"SELF"}`, true},
		{"a command that is no string", `{"type":"command","command":["TOP-SECRET"]}`, `{"type":"command","command":"SELF"}`, true},
		{"a string", `"TOP-SECRET"`, `{"type":"command","command":"SELF","padding":0}`, true},
		{"an array", `["TOP-SECRET"]`, `{"type":"command","command":"SELF","padding":0}`, true},
		{"null", `null`, `{"type":"command","command":"SELF","padding":0}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			t.Setenv("PATH", "")
			swap(t, &resolveExe, func() string { return self })
			now := time.Date(2026, 12, 24, 10, 2, 3, 0, time.FixedZone("JST", 9*60*60))
			swap(t, &backupNow, func() time.Time { now = now.Add(time.Second); return now.Add(-time.Second) })
			settings := filepath.Join(dir, "settings.json")
			write := func() {
				t.Helper()
				var code int
				out := capture(t, &os.Stderr, func() {
					capturedOut := capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
					if strings.Contains(capturedOut, "TOP-SECRET") {
						t.Errorf("stdout shows the old statusLine: %q", capturedOut)
					}
				})
				if code != 0 || out != "" {
					t.Fatalf("--write returned %d, stderr %q", code, out)
				}
			}

			if err := os.WriteFile(settings, []byte(first), 0o644); err != nil {
				t.Fatal(err)
			}
			write()
			fill := func(s string) string { return strings.NewReplacer("SELF", self+" statusline", "ROOT", root).Replace(s) }
			edited := `{"theme":"light"}`
			if c.statusLine != "" {
				edited = `{"statusLine":` + fill(c.statusLine) + `,"theme":"light"}`
			}
			if err := os.WriteFile(settings, []byte(edited), 0o600); err != nil {
				t.Fatal(err)
			}
			write()
			after, err := os.ReadFile(settings)
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			if err := json.Compact(&got, after); err != nil {
				t.Fatal(err)
			}
			want := `{"statusLine":` + fill(c.want) + `,"theme":"light"}`
			if got.String() != want {
				t.Errorf("settings.json = %s\nwant            %s", got.String(), want)
			}

			// Again, with nothing changed since: the same file, no backup.
			write()
			if b, _ := os.ReadFile(settings); !bytes.Equal(b, after) {
				t.Errorf("settings.json changed on the next run: %s\nwas %s", b, after)
			}
			wantFiles := map[string]string{"settings.json": string(after), "settings.json.bak": first}
			if c.backedUp {
				wantFiles[timed] = edited
				requirePerm(t, filepath.Join(dir, timed), 0o600)
			}
			if got := dirFiles(t, dir); !maps.Equal(got, wantFiles) {
				t.Errorf("files = %v\nwant    %v", got, wantFiles)
			}
		})
	}
}

// The backup of a later statusLine is made only when the settings aren't kept
// already, and when it can't be made (the name is taken, the write fails) or
// the first one can't be read to tell, settings.json stays as it was (#586).
func TestSetupClaudeWriteLaterBackup(t *testing.T) {
	const (
		edited = `{"statusLine":{"type":"command","command":"/opt/tacho statusline --no-color"}}`
		timed  = "settings.json.20261224T010203Z.bak"
	)
	for _, c := range []struct {
		name  string
		files map[string]string // beside settings.json
		fail  bool
		want  string // in stderr; "" for success
	}{
		{"kept in .bak already", map[string]string{"settings.json.bak": edited}, false, ""},
		{"the name is taken", map[string]string{"settings.json.bak": "{}", timed: "EARLIER"}, false, "could not write backup"},
		{"the write fails", map[string]string{"settings.json.bak": "{}"}, true, "could not write backup: disk full"},
		{"the first can't be read", map[string]string{"settings.json.bak": "{}"}, false, "cannot read the backup"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			swap(t, &resolveExe, func() string { return "/opt/tacho" })
			if c.name == "the first can't be read" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("permission bits don't make it unreadable")
			}
			swap(t, &backupNow, func() time.Time { return time.Date(2026, 12, 24, 1, 2, 3, 0, time.UTC) })
			if c.fail {
				failBackup(t)
			}
			want := maps.Clone(c.files)
			want["settings.json"] = edited
			for name, s := range want {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			bak := filepath.Join(dir, "settings.json.bak")
			if strings.HasPrefix(c.want, "cannot read") {
				if err := os.Chmod(bak, 0); err != nil {
					t.Fatal(err)
				}
			}
			var code int
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
			})
			if err := os.Chmod(bak, 0o600); err != nil {
				t.Fatal(err)
			}
			got := dirFiles(t, dir)
			if c.want == "" {
				if code != 0 || got["settings.json"] == edited {
					t.Errorf("exit %d, settings.json = %s; want it written", code, got["settings.json"])
				}
				delete(got, "settings.json")
				delete(want, "settings.json")
			} else if code != 1 || !strings.Contains(stderr, c.want) || !strings.Contains(stderr, "leaving "+filepath.Join(dir, "settings.json")+" untouched") {
				t.Errorf("exit %d, stderr %q; want 1 and %q", code, stderr, c.want)
			}
			if !maps.Equal(got, want) {
				t.Errorf("files = %v\nwant    %v", got, want)
			}
		})
	}
}

// Settings that --write made itself hold nothing from before it: running it
// again, from another path too, changes no number of backups (#586).
func TestSetupClaudeWriteMakesNoBackupOfItsOwn(t *testing.T) {
	for name, first := range map[string]*string{"no file": nil, "an empty file": new(string)} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			t.Setenv("PATH", "")
			if first != nil {
				if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(*first), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, exe := range []string{"v22", "v22", "v24"} {
				exe = filepath.Join(dir, exe, "tacho") // absolute on every OS
				swap(t, &resolveExe, func() string { return exe })
				var code int
				capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
				got := dirFiles(t, dir)
				if want, _ := json.Marshal(setup.Command(false, exe)); code != 0 || len(got) != 1 || !strings.Contains(got["settings.json"], string(want)) {
					t.Errorf("exit %d, files = %v; want settings.json alone, running %s", code, got, exe)
				}
			}
		})
	}
}

// The first backup never replaces a file either: one that appears after
// --write looked for it stays, and so does settings.json (#586).
func TestSetupClaudeWriteStopsWhenABackupAppears(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	want := map[string]string{"settings.json": `{"theme":"dark"}`, "settings.json.bak": "EARLIER"}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(want["settings.json"]), 0o600); err != nil {
		t.Fatal(err)
	}
	write := writeBackup
	swap(t, &writeBackup, func(path string, content []byte, perm os.FileMode) error {
		if err := os.WriteFile(filepath.Join(dir, "settings.json.bak"), []byte("EARLIER"), 0o600); err != nil {
			t.Fatal(err)
		}
		return write(path, content, perm)
	})
	var code int
	stderr := capture(t, &os.Stderr, func() {
		capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
	})
	if code != 1 || !strings.Contains(stderr, "could not write backup") || !strings.Contains(stderr, "untouched") {
		t.Errorf("exit %d, stderr %q; want 1 and the backup failure", code, stderr)
	}
	if got := dirFiles(t, dir); !maps.Equal(got, want) {
		t.Errorf("files = %v\nwant    %v", got, want)
	}
}

// A settings.json that is a link to its own .bak would take the first
// settings with it: --write stops. One that is a second name of the .bak's
// file doesn't, as writing it leaves the .bak alone (#586).
func TestSetupClaudeWriteStopsOnALinkToTheBackup(t *testing.T) {
	const settingsOf = `{"statusLine":{"type":"command","command":"my-line.sh"}}`
	for _, c := range []struct {
		name     string
		original string
		link     func(t *testing.T, target, link string)
		code     int
	}{
		{"a symlink", settingsOf, symlinkOrSkip, 1},
		{"a symlink to an empty one", "", symlinkOrSkip, 1},
		{"a symlink to one that is a symlink", "", func(t *testing.T, target, link string) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
			if err := os.Rename(target, elsewhere); err != nil {
				t.Fatal(err)
			}
			symlinkOrSkip(t, elsewhere, target)
			symlinkOrSkip(t, target, link)
		}, 1},
		{"a hard link", settingsOf, func(t *testing.T, target, link string) {
			if err := os.Link(target, link); err != nil {
				t.Skip("no hard links:", err)
			}
		}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			settings := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(settings+".bak", []byte(c.original), 0o600); err != nil {
				t.Fatal(err)
			}
			c.link(t, settings+".bak", settings)
			var code int
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
			})
			if code != c.code || (code == 1) != strings.Contains(stderr, "is a link to its own backup") {
				t.Errorf("exit %d, stderr %q; want %d", code, stderr, c.code)
			}
			got := dirFiles(t, dir)
			if got["settings.json.bak"] != c.original || len(got) != 2 || (got["settings.json"] == c.original) != (c.code == 1) {
				t.Errorf("files = %v, want the backup kept, and settings.json written unless it leads there", got)
			}
		})
	}
}

// swap sets *v to x for the rest of the test.
func swap[T any](t *testing.T, v *T, x T) {
	t.Helper()
	orig := *v
	*v = x
	t.Cleanup(func() { *v = orig })
}

// dirFiles is the content of every file in dir, by name.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(b)
	}
	return files
}

// A settings.json linked into place from a dotfiles repository is written
// through the link: the file it leads to gets the statusLine and keeps the
// other settings, the link stays, and the backup of the old settings is a
// file of its own next to the link (#413).
func TestSetupWritesThroughSymlinkedSettings(t *testing.T) {
	dir, dotfiles := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	target := filepath.Join(dotfiles, "settings.json")
	original := []byte(`{"theme":"dark"}`)
	if err := os.WriteFile(target, original, 0o644); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	symlinkOrSkip(t, target, settings)

	var code int
	capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
	if code != 0 {
		t.Fatalf("--write returned %d", code)
	}
	if dest, err := os.Readlink(settings); err != nil || dest != target {
		t.Errorf("settings.json now %q, %v; want the link to %s kept", dest, err, target)
	}
	if b, err := os.ReadFile(target); err != nil || !strings.Contains(string(b), `"statusLine"`) || !strings.Contains(string(b), `"theme"`) {
		t.Errorf("the link's target = %s (err %v); want the statusLine merged into the settings", b, err)
	}
	requirePerm(t, target, 0o600)
	bak := settings + ".bak"
	if fi, err := os.Lstat(bak); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf(".bak = %v, %v; want a file next to the link", fi, err)
	}
	if b, _ := os.ReadFile(bak); !bytes.Equal(b, original) {
		t.Errorf(".bak = %s, want the original settings", b)
	}

	// The backup of a statusLine edited since goes there too, and the link is
	// kept again (#586).
	swap(t, &backupNow, func() time.Time { return time.Date(2026, 12, 24, 1, 2, 3, 0, time.UTC) })
	edited := `{"statusLine":{"type":"command","command":"my-line.sh"}}`
	if err := os.WriteFile(target, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
	if code != 0 {
		t.Fatalf("--write again returned %d", code)
	}
	if dest, err := os.Readlink(settings); err != nil || dest != target {
		t.Errorf("settings.json now %q, %v; want the link to %s kept", dest, err, target)
	}
	merged, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirFiles(t, dir), map[string]string{
		"settings.json": string(merged), "settings.json.bak": string(original), "settings.json.20261224T010203Z.bak": edited,
	}; string(merged) == edited || !maps.Equal(got, want) {
		t.Errorf("files next to the link = %v\nwant %v, with the target written", got, want)
	}
	if got := dirFiles(t, dotfiles); len(got) != 1 {
		t.Errorf("files next to the target = %v, want settings.json alone", got)
	}
}

func requirePerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // no Unix permission bits there, only the read-only attribute
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %v, want %v", path, got, want)
	}
}

// Without CLAUDE_CONFIG_DIR, setup edits ~/.claude/settings.json, the file
// Claude Code reads; with it, settings.json in that directory.
func TestClaudeSettingsPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the home os.UserHomeDir reads on Windows
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, want := claudeSettingsPath(), filepath.Join(home, ".claude", "settings.json"); got != want {
		t.Errorf("claudeSettingsPath() without CLAUDE_CONFIG_DIR = %q, want %q", got, want)
	}

	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if got, want := claudeSettingsPath(), filepath.Join(dir, "settings.json"); got != want {
		t.Errorf("claudeSettingsPath() with CLAUDE_CONFIG_DIR = %q, want %q", got, want)
	}
}

func TestNewestJSONLPicksNewestNestedFile(t *testing.T) {
	root := t.TempDir()
	oldPath := filepath.Join(root, "projects", "old.jsonl")
	newPath := filepath.Join(root, "sessions", "2026", "07", "02", "new.jsonl")
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC)
	newTime := oldTime.Add(2 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}

	got, count, err := newestJSONL(root)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
	if !got.Equal(newTime) {
		t.Fatalf("newest = %v, want %v", got, newTime)
	}
}

func TestDoctorErrorHints(t *testing.T) {
	got := doctorErrorHint(schema.ToolCodex, "no_token_count")
	if !strings.Contains(got, "token_count") || !strings.Contains(got, "CODEX_HOME") {
		t.Fatalf("Codex no_token_count hint = %q", got)
	}
	got = doctorErrorHint(schema.ToolClaudeCode, "no_usage")
	if !strings.Contains(got, "Claude Code") || !strings.Contains(got, "usage") {
		t.Fatalf("Claude no_usage hint = %q", got)
	}
}

// doctor must find the plugin where SwiftBar actually loads it: the
// user-chosen PluginDirectory, SWIFTBAR_PLUGINS_PATH, or the default folder,
// under any tacho.*.sh name (#265).
func TestFindSwiftBarPlugin(t *testing.T) {
	home, setting := isolateSwiftBar(t)

	write := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/bash\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Another plugin and a folder named like ours don't count.
	defaultDir := filepath.Join(home, "Library", "Application Support", "SwiftBar", "Plugins")
	write(defaultDir, "other.30s.sh")
	if err := os.MkdirAll(filepath.Join(defaultDir, "tacho.dir.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := firstSwiftBarPlugin(t); got != "" {
		t.Fatalf("no tacho plugin: findSwiftBarPlugins() first = %q, want \"\"", got)
	}

	// Renamed interval in the default folder.
	renamed := write(defaultDir, "tacho.1m.sh")
	if got := firstSwiftBarPlugin(t); got != renamed {
		t.Errorf("renamed plugin: got %q, want %q", got, renamed)
	}

	// The PluginDirectory setting is searched before the default folder.
	custom := write(filepath.Join(t.TempDir(), "plugins"), "tacho.30s.sh")
	*setting = filepath.Dir(custom)
	if got := firstSwiftBarPlugin(t); got != custom {
		t.Errorf("PluginDirectory: got %q, want %q", got, custom)
	}

	// SWIFTBAR_PLUGINS_PATH is a folder; SWIFTBAR_PLUGIN_PATH is the file.
	viaEnv := write(t.TempDir(), "tacho.5m.sh")
	t.Setenv("SWIFTBAR_PLUGINS_PATH", filepath.Dir(viaEnv))
	if got := firstSwiftBarPlugin(t); got != viaEnv {
		t.Errorf("SWIFTBAR_PLUGINS_PATH: got %q, want %q", got, viaEnv)
	}
	self := write(t.TempDir(), "tacho.10s.sh")
	t.Setenv("SWIFTBAR_PLUGIN_PATH", self)
	if got := firstSwiftBarPlugin(t); got != self {
		t.Errorf("SWIFTBAR_PLUGIN_PATH: got %q, want %q", got, self)
	}
}

// firstSwiftBarPlugin is the first plugin findSwiftBarPlugins returns, or ""
// when it returns none; nothing stops setup in these cases.
func firstSwiftBarPlugin(t *testing.T) string {
	t.Helper()
	found, err := scanPluginDir(swiftBarPluginDirectory(), true)
	_, plugins := findSwiftBarPlugins(swiftBarPluginDirectory(), found)
	blocked := found.blocked(err)
	if blocked != "" {
		t.Fatalf("findSwiftBarPlugins blocked = %q, want none", blocked)
	}
	if len(plugins) == 0 {
		return ""
	}
	return plugins[0]
}

// isolateSwiftBar keeps doctor's plugin detection off the machine's real
// SwiftBar setup: a temp HOME, no SwiftBar plugin variables, and a
// PluginDirectory setting read from *setting (initially empty).
func isolateSwiftBar(t *testing.T) (home string, setting *string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the home os.UserHomeDir reads on Windows
	t.Setenv("SWIFTBAR_PLUGINS_PATH", "")
	t.Setenv("SWIFTBAR_PLUGIN_PATH", "")
	setting = new(string)
	orig := swiftBarPluginDirectory
	swiftBarPluginDirectory = func() string { return *setting }
	t.Cleanup(func() { swiftBarPluginDirectory = orig })
	return home, setting
}

// The bare-command decision must check identity, not mere presence: a
// different tacho on the PATH would silently serve the statusline instead of
// the binary being configured (#193).
func TestPathTachoIsSelf(t *testing.T) {
	dir := t.TempDir()
	selfDir := filepath.Join(dir, "self")
	otherDir := filepath.Join(dir, "other")
	emptyDir := filepath.Join(dir, "empty")
	linkDir := filepath.Join(dir, "link")
	for _, d := range []string{selfDir, otherDir, emptyDir, linkDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	self := filepath.Join(selfDir, "tacho")
	other := filepath.Join(otherDir, "tacho")
	for _, p := range []string{self, other} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// The negative cases must hold on every platform: an unverifiable or
	// mismatching PATH lookup never claims the bare command.
	if pathTachoIsSelf("") {
		t.Error("an unknown running binary must never claim the bare command")
	}
	t.Setenv("PATH", emptyDir)
	if pathTachoIsSelf(self) {
		t.Error("no tacho on PATH must not count as self")
	}
	t.Setenv("PATH", otherDir)
	if pathTachoIsSelf(self) {
		t.Error("a different tacho on PATH must not count as self")
	}

	// The positive cases need unix PATH lookup semantics (no PATHEXT) and
	// unprivileged symlinks.
	if runtime.GOOS == "windows" {
		t.Skip("positive cases need unix PATH lookup and symlinks")
	}
	if err := os.Symlink(self, filepath.Join(linkDir, "tacho")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", selfDir)
	if !pathTachoIsSelf(self) {
		t.Error("the same tacho on PATH should count as self")
	}
	// A symlink on the PATH pointing at this binary is still this binary.
	t.Setenv("PATH", linkDir)
	if !pathTachoIsSelf(self) {
		t.Error("a PATH symlink to this binary should count as self")
	}
}

// When the running binary can't be resolved, setup must fail without writing
// anything — the empty-exe fallback used to produce a bare command that could
// configure a different install (#199 must).
func TestSetupRefusesUnresolvableBinary(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	orig := resolveExe
	resolveExe = func() string { return "" }
	t.Cleanup(func() { resolveExe = orig })

	if code := runSetup([]string{"claude", "--write"}); code != 1 {
		t.Fatalf("runSetup with unresolvable binary = %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("settings.json was written despite the unresolvable binary")
	}
}

// A quoted-and-escaped command generated by setup.Command must round-trip
// through firstToken so the doctor resolves the real binary path instead of
// misdiagnosing a working setup (#194 L-01 / PR #208 review should).
func TestFirstTokenUnescapesQuotedCommand(t *testing.T) {
	dir := t.TempDir()
	name := `my"quoted $HOME` + "`bin`"
	if runtime.GOOS == "windows" {
		name = `my quoted $HOME` + "`bin`" // a file name can't hold " there
	}
	bin := filepath.Join(dir, name, "tacho")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	command := setup.Command(false, bin)
	if got, ok := firstToken(command); got != bin || !ok {
		t.Errorf("firstToken(%q) = %q, %v, want %q, true", command, got, ok, bin)
	}
	if !statusLineResolves(command) {
		t.Errorf("statusLineResolves(%q) = false, want true (binary exists)", command)
	}
}

// firstToken reads the first word the way the shell Claude Code runs the
// command in does (#362): line continuations are joined first, a leading ~ is
// the home directory, and quotes and escapes come off, so the form Claude
// Code's own docs use (~/.claude/statusline.sh) and a single-quoted name are
// what they run. Syntax tacho doesn't evaluate, and a command another one
// follows, are reported as such (ok false) rather than as a name that doesn't
// resolve.
func TestFirstTokenShellWords(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cases := []struct {
		command, want string
		ok            bool
	}{
		{"~/.claude/statusline.sh", home + "/.claude/statusline.sh", true},
		{"~", home, true},
		{"'tacho' statusline", "tacho", true},
		{"'/opt/my dir'/tacho statusline", "/opt/my dir/tacho", true},
		{`"/opt/my dir/tacho" statusline`, "/opt/my dir/tacho", true},
		{`/opt/my\ dir/tacho statusline`, "/opt/my dir/tacho", true},
		{" \ttacho\tstatusline", "tacho", true},
		{"tacho statusline\r\n", "tacho", true},
		{"/opt/statusline.sh\r\n", "/opt/statusline.sh", true},
		{"/opt/a#b/tacho", "/opt/a#b/tacho", true},
		{"/opt/a~b/tacho", "/opt/a~b/tacho", true},
		{"exec tacho statusline", "exec", true}, // a builtin: statusLineBinary decides
		{"", "", true},
		{"'tacho statusline", "", true}, // unterminated: the shell won't run it
		{`"tacho statusline`, "", true},
		// Line continuations go before the words are read.
		{"\\\n~/.claude/statusline.sh", home + "/.claude/statusline.sh", true},
		{"\\\n  tacho statusline", "tacho", true},
		{"/opt/a\\\nb/tacho", "/opt/ab/tacho", true},
		{"\"/opt/a\\\nb/tacho\"", "/opt/ab/tacho", true},
		{"'/opt/a\\\nb/tacho'", "/opt/a\\\nb/tacho", true},
		{"/opt/a\\\n#b/tacho", "/opt/a#b/tacho", true},
		// A comment ends at the newline even after a backslash.
		{"missing # old command \\\n~/.claude/statusline.sh", "", false},
		{"tacho statusline # old \\", "tacho", true},
		// What follows the first word: only a further command makes it unknown.
		{"tacho statusline;", "tacho", true},
		{"tacho statusline\n", "tacho", true},
		{"tacho statusline 2>&1", "tacho", true},
		{"tacho statusline &>/dev/null", "tacho", true},
		{"tacho statusline >|/tmp/out", "tacho", true},
		{"tacho statusline 'a;b' \"c|d\" e\\;f", "tacho", true},
		{"tacho statusline # a; b", "tacho", true},
		{"missing || ~/.claude/statusline.sh", "", false},
		{"tacho statusline | head -1", "", false},
		{"tacho;echo", "", false},
		{"tacho statusline # note\necho", "", false},
		{"cd ~/.claude && ./statusline.sh", "", false},
		{"if true; then tacho statusline; fi", "", false},
		// A command substitution or subshell in the arguments: another
		// command, whose nested quotes could hide an operator after it.
		{`my-statusline "$(jq .model.display_name | tr -d '"')" || printf 'Claude Code'`, "", false},
		{"tacho statusline $(date)", "", false},
		{`tacho statusline "a$(date)"`, "", false},
		{"tacho statusline `date`", "", false},
		{"tacho statusline <(cat)", "", false},
		{`tacho statusline '$(date)' "\$(date)"`, "tacho", true},
		// So does bash's quoting of its own: $'…' (\' inside), $"…", ${…}.
		{`my-statusline --label $'\e[36mClaude\'s session\e[0m' || printf 'Claude Code'`, "", false},
		{`my-statusline --label "${STATUS_LABEL:-"Claude #1"}" || printf 'Claude Code'`, "", false},
		{`tacho statusline ${LABEL}`, "", false},
		{`tacho statusline $"label"`, "", false},
		{`tacho statusline $HOME "$HOME"`, "tacho", true},
		// Syntax tacho doesn't evaluate.
		{"$HOME/.claude/statusline.sh", "", false},
		{`"$HOME"/.claude/statusline.sh`, "", false},
		{"${HOME}/.claude/statusline.sh", "", false},
		{"$(which tacho) statusline", "", false},
		{"`which tacho` statusline", "", false},
		{"~other/statusline.sh", "", false},
		{"FOO=1 tacho statusline", "", false},
		{"PATH+=:node_modules/.bin tacho statusline", "", false},
		{"/opt/a+=b/tacho", "/opt/a+=b/tacho", true},
		{"(tacho statusline)", "", false},
		{"{ tacho statusline; }", "", false},
		{"/opt/*/tacho statusline", "", false},
		{"2>/dev/null tacho statusline", "", false},
		{"# tacho statusline", "", false},
	}
	for _, c := range cases {
		if got, ok := firstTokenFor(c.command, "linux"); got != c.want || ok != c.ok {
			t.Errorf("firstTokenFor(%q, linux) = %q, %v, want %q, %v", c.command, got, ok, c.want, c.ok)
		}
	}
}

// On Windows the command runs in Git Bash or, without it, PowerShell, which
// read an unquoted backslash differently (an escape, a path separator), so a
// first word with one is unknown rather than mangled into a path that doesn't
// resolve; quoted backslashes mean the same to both (#362).
func TestFirstTokenWindowsBackslash(t *testing.T) {
	cases := []struct {
		command, want string
		ok            bool
	}{
		{`.\tools\statusline.exe`, "", false},
		{`C:\Users\a\tacho.exe statusline`, "", false},
		{"\\\ntacho statusline", "", false},
		{`'C:\Users\a\tacho.exe' statusline`, `C:\Users\a\tacho.exe`, true},
		{`"C:\Users\a\tacho.exe" statusline`, `C:\Users\a\tacho.exe`, true},
		{"C:/Users/a/tacho.exe statusline", "C:/Users/a/tacho.exe", true},
		{"./statusline.ps1\r\n", "./statusline.ps1", true},
	}
	for _, c := range cases {
		if got, ok := firstTokenFor(c.command, "windows"); got != c.want || ok != c.ok {
			t.Errorf("firstTokenFor(%q, windows) = %q, %v, want %q, %v", c.command, got, ok, c.want, c.ok)
		}
	}
	// Elsewhere the shell is a POSIX one, where the backslash is an escape.
	if got, ok := firstTokenFor(`.\tools\statusline.exe`, "darwin"); got != ".toolsstatusline.exe" || !ok {
		t.Errorf("firstTokenFor on darwin = %q, %v, want the escapes removed", got, ok)
	}
}

// On Windows only a path from a drive letter is checked, so a missing one
// doesn't resolve, including the quoted C:\…\tacho.exe setup writes there.
// A name off the PATH may be a PowerShell cmdlet, function, or alias, or in a
// directory Git Bash adds to the PATH; a relative path depends on Claude
// Code's working directory; /c/… is a Git Bash path: all unknown (#362).
// PATH is emptied so that nothing resolves by name.
func TestStatusLineBinaryWindows(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BASH_ENV", "") // the linux case would turn unknown
	cases := []struct {
		command, goos string
		checked       bool
	}{
		{"C:/no/such/statusline.exe", "windows", true},
		{`"C:\no\such\tacho.exe" statusline`, "windows", true},
		{"Get-Date -Format HH:mm", "windows", false},
		{"missing-statusline", "windows", false},
		{"./statusline.ps1", "windows", false},
		{"/c/Users/a/statusline.sh", "windows", false},
		{"Get-Date -Format HH:mm", "linux", true},
	}
	for _, c := range cases {
		if bin, checked := statusLineBinaryFor(c.command, c.goos); bin != "" || checked != c.checked {
			t.Errorf("statusLineBinaryFor(%q, %s) = %q, %v, want \"\", %v", c.command, c.goos, bin, checked, c.checked)
		}
	}
	for s, want := range map[string]bool{`C:\x`: true, "c:/x": true, "C:x": false, "/c/x": false, "1:/x": false, "C:": false} {
		if got := isDrivePath(s); got != want {
			t.Errorf("isDrivePath(%q) = %v, want %v", s, got, want)
		}
	}
}

// A Windows path runs a regular file as is (no execute bit there, and a POSIX
// shell's script has no extension) or with the extension the shell adds: .exe
// (Git Bash), or .ps1 or one of PATHEXT (PowerShell; .ps1 is usually not in
// PATHEXT), so C:\…\bin\tacho runs tacho.exe (#362).
func TestWindowsExecutable(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATHEXT", ".COM;.CMD")
	for _, name := range []string{"tacho.exe", "statusline.sh", "run.CMD", "status.ps1"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]string{
		filepath.Join(dir, "tacho"):         filepath.Join(dir, "tacho.exe"),
		filepath.Join(dir, "statusline.sh"): filepath.Join(dir, "statusline.sh"),
		filepath.Join(dir, "run"):           filepath.Join(dir, "run.CMD"),
		filepath.Join(dir, "status"):        filepath.Join(dir, "status.ps1"),
		filepath.Join(dir, "missing"):       "",
		dir:                                 "",
	}
	for path, want := range cases {
		if got := windowsExecutable(path); got != want {
			t.Errorf("windowsExecutable(%q) = %q, want %q", path, got, want)
		}
	}
}

// Outside Windows a name off the PATH still doesn't resolve, but the shell
// may run what tacho doesn't find, so these are unknown (#362): a relative
// path, or any name off the PATH when the PATH has a relative entry, found
// there or not, or is empty (both resolved from Claude Code's working
// directory, not doctor's), a function exported with export -f (either
// environment format), and any name when BASH_ENV may define functions.
func TestStatusLineBinaryPOSIXUnknowns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on the execute bit and a POSIX PATH")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "statusline.sh"), filepath.Join(dir, "bin", "statusline")} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	t.Setenv("BASH_ENV", "")
	t.Setenv("PATH", t.TempDir())
	check := func(name, command string, want bool) {
		t.Helper()
		if bin, checked := statusLineBinaryFor(command, "linux"); bin != "" || checked != want {
			t.Errorf("%s: statusLineBinaryFor(%q) = %q, %v, want \"\", %v", name, command, bin, checked, want)
		}
	}
	check("missing name", "missing-statusline", true)
	check("missing absolute path", filepath.Join(dir, "gone.sh"), true)
	check("relative path", "./statusline.sh", false)
	check("relative path below", "bin/statusline", false)
	abs := t.TempDir()
	t.Setenv("PATH", "bin")
	check("found through a relative PATH entry", "statusline", false)
	t.Setenv("PATH", "node_modules/.bin"+string(os.PathListSeparator)+abs)
	check("missing, with a relative PATH entry", "missing-statusline", false)
	t.Setenv("PATH", abs+string(os.PathListSeparator))
	check("missing, with an empty PATH entry", "missing-statusline", false)
	t.Setenv("PATH", "")
	check("missing, with an empty PATH", "missing-statusline", false)
	t.Setenv("PATH", abs)
	t.Setenv("BASH_FUNC_my_statusline%%", "() {  echo ready\n}")
	check("exported function", "my_statusline", false)
	t.Setenv("BASH_FUNC_old_statusline()", "() {  echo ready\n}")
	check("exported function, older format", "old_statusline", false)
	t.Setenv("BASH_ENV", filepath.Join(dir, "env.sh"))
	check("BASH_ENV", "missing-statusline", false)
}

// doctor accepts a statusLine that runs a script by ~/ or a quoted path, still
// warns when that script is missing, and only notes, without the warning and
// its advice to re-run setup, a command it can't follow to a program (#362):
// shell syntax it doesn't evaluate, a command another one follows, or a
// builtin. PATH is emptied so that no builtin also resolves as a program.
func TestStatusLineWarningShellForms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BASH_ENV", "")
	for _, p := range []string{
		filepath.Join(home, ".claude", "statusline.sh"),
		filepath.Join(home, "my dir", "statusline.sh"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	quoted := "'" + filepath.ToSlash(filepath.Join(home, "my dir", "statusline.sh")) + "'"
	// A name off the PATH doesn't resolve, except on Windows, where it may be
	// a PowerShell command (see TestStatusLineBinaryWindows).
	missingWarning, missingNote := "does not resolve", ""
	if runtime.GOOS == "windows" {
		missingWarning, missingNote = "", "not checked"
	}
	cases := []struct {
		name, command, warning, note string
	}{
		{"~/ path", "~/.claude/statusline.sh", "", ""},
		{"single-quoted path", quoted, "", ""},
		{"missing ~/ path", "~/.claude/gone.sh", "does not resolve", ""},
		{"missing name", "missing-statusline", missingWarning, missingNote},
		{"expansion", "$HOME/.claude/statusline.sh", "", "not checked"},
		{"appending assignment", "PATH+=:node_modules/.bin tacho statusline", "", "not checked"},
		{"compound", "cd ~/.claude && ./statusline.sh", "", "not checked"},
		{"fallback after a missing command", "missing-statusline || ~/.claude/statusline.sh", "", "not checked"},
		{"command after a comment's backslash", "missing-statusline # old command \\\n~/.claude/statusline.sh", "", "not checked"},
		{"fallback after a command substitution", `missing-statusline "$(jq .model.display_name | tr -d '"')" || printf 'Claude Code'`, "", "not checked"},
		{"fallback after an ANSI-C quote", `missing-statusline --label $'\e[36mClaude\'s session\e[0m' || printf 'Claude Code'`, "", "not checked"},
		{"builtin", "builtin printf ready", "", "not checked"},
		{"another builtin", "read -r line", "", "not checked"},
	}
	for _, c := range cases {
		warning, note := statusLineWarning(c.command, "")
		if (c.warning == "") != (warning == "") || !strings.Contains(warning, c.warning) {
			t.Errorf("%s: warning = %q, want containing %q", c.name, warning, c.warning)
		}
		if (c.note == "") != (note == "") || !strings.Contains(note, c.note) {
			t.Errorf("%s: note = %q, want containing %q", c.name, note, c.note)
		}
	}
}

// A leading ~ is HOME, as the shell reads it. On Windows Git Bash fills an
// unset HOME from USERPROFILE and PowerShell reads only USERPROFILE (as does
// os.UserHomeDir), so a HOME that differs leaves ~ unknown (#362).
func TestShellHomeFor(t *testing.T) {
	cases := []struct {
		goos, home, profile, want string
	}{
		{"darwin", "/Users/a", "", "/Users/a"},
		{"linux", "", "/home/b", ""},
		{"windows", "", `C:\Users\a`, `C:\Users\a`},
		{"windows", `c:\users\a`, `C:\Users\a`, `C:\Users\a`},
		{"windows", `D:\home\a`, `C:\Users\a`, ""},
		{"windows", "", "", ""},
	}
	for _, c := range cases {
		if got := shellHomeFor(c.goos, c.home, c.profile); got != c.want {
			t.Errorf("shellHomeFor(%q, %q, %q) = %q, want %q", c.goos, c.home, c.profile, got, c.want)
		}
	}
}

// goBin must name where `go install` actually puts binaries: GOBIN when set,
// else the first GOPATH entry's bin — both with the go toolchain and, when go
// isn't callable, from the environment (#264).
func TestGoBin(t *testing.T) {
	home, profile := os.Getenv("HOME"), os.Getenv("USERPROFILE")
	a, b := t.TempDir(), t.TempDir()
	gobin := filepath.Join(t.TempDir(), "gobin")
	sep := string(filepath.ListSeparator)
	// Ignore the developer's own go env file (`go env -w GOBIN=...`).
	t.Setenv("GOENV", "off")

	t.Setenv("GOBIN", gobin)
	t.Setenv("GOPATH", a)
	if got := goBin(); got != gobin {
		t.Errorf("GOBIN set: goBin() = %q, want %q", got, gobin)
	}
	// Paths are used verbatim: a trailing space is part of a valid path.
	spaced := gobin + " "
	t.Setenv("GOBIN", spaced)
	if got := goBin(); got != spaced {
		t.Errorf("GOBIN with a trailing space: goBin() = %q, want %q", got, spaced)
	}

	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", a+sep+b)
	if got, want := goBin(), filepath.Join(a, "bin"); got != want {
		t.Errorf("GOPATH list: goBin() = %q, want %q (the first entry)", got, want)
	}

	// Values only in the go env file must come from `go env` (the
	// environment alone would give ~/go/bin). With no home directory
	// (HOME, or USERPROFILE on Windows) GOPATH is empty, so the output ends
	// in an empty line that must still count.
	if _, err := exec.LookPath("go"); err == nil {
		envFile := filepath.Join(t.TempDir(), "go.env")
		t.Setenv("GOENV", envFile)
		t.Setenv("GOPATH", "")
		if err := os.WriteFile(envFile, []byte("GOPATH="+b+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, want := goBin(), filepath.Join(b, "bin"); got != want {
			t.Errorf("go env file GOPATH: goBin() = %q, want %q", got, want)
		}
		if err := os.WriteFile(envFile, []byte("GOBIN="+gobin+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		if got := goBin(); got != gobin {
			t.Errorf("go env file GOBIN, empty GOPATH: goBin() = %q, want %q", got, gobin)
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", profile)
		t.Setenv("GOENV", "off")
		t.Setenv("GOPATH", a+sep+b)
	}

	// No go toolchain on PATH: read the same variables from the environment.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GOBIN", gobin)
	if got := goBin(); got != gobin {
		t.Errorf("no go, GOBIN set: goBin() = %q, want %q", got, gobin)
	}
	t.Setenv("GOBIN", "")
	if got, want := goBin(), filepath.Join(a, "bin"); got != want {
		t.Errorf("no go, GOPATH list: goBin() = %q, want %q", got, want)
	}
}

// `tacho setup swiftbar` prints the plugin alone on stdout (so it can be
// redirected), with this binary's absolute path on the exec line (#270).
func TestSetupSwiftBarPrints(t *testing.T) {
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })

	var code int
	out := capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar"}) })
	if code != 0 || out != setup.SwiftBarPlugin("/opt/tools/tacho") {
		t.Errorf("setup swiftbar = %d, stdout %q; want 0 and the plugin", code, out)
	}
}

// --write installs into SwiftBar's PluginDirectory: a new tacho.30s.sh, or an
// installed tacho plugin replaced in place (keeping its interval name) with
// the old script backed up outside the plugin folder.
func TestSetupSwiftBarWrite(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	want := setup.SwiftBarPlugin("/opt/tools/tacho")
	write := func() int {
		var code int
		capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
		return code
	}

	// No plugin folder configured: nothing to guess.
	if code := write(); code != 1 {
		t.Errorf("unset PluginDirectory: exit = %d, want 1", code)
	}

	*setting = t.TempDir()
	if code := write(); code != 0 {
		t.Fatalf("fresh install: exit = %d, want 0", code)
	}
	fresh := filepath.Join(*setting, "tacho.30s.sh")
	info, err := os.Stat(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(fresh); string(b) != want {
		t.Errorf("fresh install: content %q, want the plugin", b)
	}
	// Windows has no execute bit (regular files report 0666).
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Errorf("fresh install: mode %v, want 0755", info.Mode().Perm())
	}

	// An installed, customized plugin is replaced in place and backed up.
	*setting = t.TempDir()
	old := "#!/bin/bash\nexport TACHO_APPEARANCE=light\nexec tacho swiftbar\n"
	renamed := filepath.Join(*setting, "tacho.1m.sh")
	if err := os.WriteFile(renamed, []byte(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := write(); code != 0 {
		t.Fatalf("replace: exit = %d, want 0", code)
	}
	if b, _ := os.ReadFile(renamed); string(b) != want {
		t.Errorf("replace: %s = %q, want the plugin", renamed, b)
	}
	if _, err := os.Stat(filepath.Join(*setting, "tacho.30s.sh")); !os.IsNotExist(err) {
		t.Error("replace: added tacho.30s.sh next to the installed tacho.1m.sh")
	}
	bak := filepath.Join(os.Getenv("TACHO_CONFIG_DIR"), "swiftbar-plugin.bak")
	if b, _ := os.ReadFile(bak); string(b) != old {
		t.Errorf("backup %s = %q, want the replaced script", bak, b)
	}
}

func TestSetupSwiftBarWriteRefusesMultiplePlugins(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	*setting = t.TempDir()
	cfgDir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", cfgDir)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })

	plugins := map[string][]byte{
		filepath.Join(*setting, "tacho.1m.sh"):  []byte("#!/bin/bash\nexec old-tacho swiftbar\n"),
		filepath.Join(*setting, "tacho.30s.sh"): []byte("#!/bin/bash\nexec another-tacho swiftbar\n"),
	}
	for path, content := range plugins {
		if err := os.WriteFile(path, content, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	stderr := capture(t, &os.Stderr, func() {
		capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
	})
	if code != 1 || !strings.Contains(stderr, "remove or move the others") {
		t.Errorf("--write: exit %d, stderr %q; want refusal and remedy", code, stderr)
	}
	for path, content := range plugins {
		if !strings.Contains(stderr, path) {
			t.Errorf("stderr %q does not name %s", stderr, path)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) {
			t.Errorf("plugin %s = %q, %v; want unchanged %q", path, got, err, content)
		}
	}
	if entries, err := os.ReadDir(cfgDir); err != nil || len(entries) != 0 {
		t.Errorf("backup directory contains %v, %v; want empty", entries, err)
	}
}

func TestSetupSwiftBarWriteKeepsEarlierBackups(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	cfgDir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", cfgDir)
	*setting = t.TempDir()
	origExe := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = origExe })
	origNow := backupNow
	backupNow = func() time.Time { return time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC) }
	t.Cleanup(func() { backupNow = origNow })
	plugin := filepath.Join(*setting, "tacho.30s.sh")
	first := []byte("#!/bin/bash\nexport TACHO_APPEARANCE=light\nexec tacho swiftbar\n")
	second := []byte("#!/bin/bash\nexport TACHO_SWIFTBAR_TEXT=1\nexec tacho swiftbar\n")
	write := func(content []byte) string {
		t.Helper()
		if err := os.WriteFile(plugin, content, 0o755); err != nil {
			t.Fatal(err)
		}
		var code int
		out := capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
		if code != 0 {
			t.Fatalf("--write returned %d", code)
		}
		return out
	}
	base := filepath.Join(cfgDir, "swiftbar-plugin.bak")
	stamped := filepath.Join(cfgDir, "swiftbar-plugin.20261201T020304Z.bak")
	if out := write(first); !strings.Contains(out, base) {
		t.Errorf("first backup path missing from output: %q", out)
	}
	if out := write(first); strings.Contains(out, "Backed up") {
		t.Errorf("matching backup was written again: %q", out)
	}
	if out := write(second); !strings.Contains(out, stamped) {
		t.Errorf("dated backup path missing from output: %q", out)
	}
	for path, want := range map[string][]byte{base: first, stamped: second} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("backup %s = %q, %v; want %q", path, got, err, want)
		}
		requirePerm(t, path, 0o600)
	}
	backups, err := filepath.Glob(filepath.Join(cfgDir, "swiftbar-plugin*.bak"))
	if err != nil || len(backups) != 2 {
		t.Errorf("backups = %v, %v; want exactly two", backups, err)
	}

	// A third different plugin in the same second must not replace the dated backup.
	third := []byte("#!/bin/bash\nexport PATH=/opt/homebrew/bin:$PATH\nexec tacho swiftbar\n")
	if err := os.WriteFile(plugin, third, 0o755); err != nil {
		t.Fatal(err)
	}
	var code int
	capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
	if code != 1 {
		t.Errorf("dated backup collision: exit = %d, want 1", code)
	}
	if got, _ := os.ReadFile(plugin); !bytes.Equal(got, third) {
		t.Errorf("dated backup collision rewrote plugin to %q", got)
	}
	if got, _ := os.ReadFile(stamped); !bytes.Equal(got, second) {
		t.Errorf("dated backup collision rewrote backup to %q", got)
	}
}

func TestSetupSwiftBarWriteRefusesNonRegularBackup(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	for _, kind := range []string{"directory", "dangling link", "link to the plugin", "link to another file"} {
		t.Run(kind, func(t *testing.T) {
			cfgDir := t.TempDir()
			t.Setenv("TACHO_CONFIG_DIR", cfgDir)
			*setting = t.TempDir()
			plugin := filepath.Join(*setting, "tacho.30s.sh")
			old := []byte("#!/bin/bash\nexec tacho swiftbar\n")
			if err := os.WriteFile(plugin, old, 0o755); err != nil {
				t.Fatal(err)
			}
			bak := filepath.Join(cfgDir, "swiftbar-plugin.bak")
			switch kind {
			case "directory":
				if err := os.Mkdir(bak, 0o755); err != nil {
					t.Fatal(err)
				}
			case "dangling link":
				symlinkOrSkip(t, filepath.Join(cfgDir, "missing"), bak)
			case "link to the plugin": // would pass for a backup of the same content (#551)
				symlinkOrSkip(t, plugin, bak)
			case "link to another file":
				other := filepath.Join(t.TempDir(), "elsewhere.sh")
				if err := os.WriteFile(other, old, 0o644); err != nil {
					t.Fatal(err)
				}
				symlinkOrSkip(t, other, bak)
			}
			var code int
			capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
			if code != 1 {
				t.Errorf("--write exit = %d, want 1", code)
			}
			if got, _ := os.ReadFile(plugin); !bytes.Equal(got, old) {
				t.Errorf("plugin changed to %q", got)
			}
		})
	}
}

// --write changes nothing when it can't do so safely: no config directory
// for the backup, or a plugin folder it can't list (which could hide an
// installed tacho plugin and leave two of them).
func TestSetupSwiftBarWriteRefusesUnsafe(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	write := func() int {
		var code int
		capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
		return code
	}

	*setting = t.TempDir()
	installed := filepath.Join(*setting, "tacho.1m.sh")
	old := "#!/bin/bash\nexec tacho swiftbar\n"
	if err := os.WriteFile(installed, []byte(old), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TACHO_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "") // os.UserHomeDir's source on Windows
	if code := write(); code != 1 {
		t.Errorf("no config dir: exit = %d, want 1", code)
	}
	if b, _ := os.ReadFile(installed); string(b) != old {
		t.Errorf("no config dir: plugin rewritten to %q", b)
	}

	if runtime.GOOS == "windows" {
		return // directory permission bits don't block listing there
	}
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	if err := os.Chmod(*setting, 0o300); err != nil { // writable, not listable
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(*setting, 0o755) })
	if _, err := os.ReadDir(*setting); err == nil {
		t.Skip("directory stays listable (running as root?)")
	}
	if code := write(); code != 1 {
		t.Errorf("unlistable folder: exit = %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(*setting, "tacho.30s.sh")); !os.IsNotExist(err) {
		t.Error("unlistable folder: added tacho.30s.sh next to the installed plugin")
	}
}

// An installed plugin linked into the plugin folder from elsewhere is
// replaced through the link: the file it leads to gets the new plugin,
// executable, the link stays, and no second plugin is added (#413).
func TestSetupSwiftBarWritesThroughSymlinkedPlugin(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })

	*setting = t.TempDir()
	target := filepath.Join(t.TempDir(), "tacho.1m.sh")
	if err := os.WriteFile(target, []byte("#!/bin/bash\nexec tacho swiftbar\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(*setting, "tacho.1m.sh")
	symlinkOrSkip(t, target, link)
	var code int
	capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
	if code != 0 {
		t.Fatalf("--write returned %d", code)
	}
	if dest, err := os.Readlink(link); err != nil || dest != target {
		t.Errorf("%s now %q, %v; want the link to %s kept", link, dest, err, target)
	}
	if b, _ := os.ReadFile(target); string(b) != setup.SwiftBarPlugin("/opt/tools/tacho") {
		t.Errorf("the link's target = %q, want the plugin", b)
	}
	requirePerm(t, target, 0o755)
	if _, err := os.Stat(filepath.Join(*setting, "tacho.30s.sh")); !os.IsNotExist(err) {
		t.Error("added tacho.30s.sh next to the linked plugin")
	}
}

// An installed plugin whose link can't be resolved — it leads nowhere, or
// round in a loop — isn't found as a plugin, but it is still the installed
// one: --write refuses rather than add tacho.30s.sh beside it, which would
// leave two plugins once the link is mended (#413). Nothing is written or
// backed up.
func TestSetupSwiftBarRefusesUnresolvedPluginLink(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	for _, loop := range []bool{false, true} {
		cfgDir := t.TempDir()
		t.Setenv("TACHO_CONFIG_DIR", cfgDir)
		*setting = t.TempDir()
		link := filepath.Join(*setting, "tacho.1m.sh")
		dest := filepath.Join(t.TempDir(), "tacho.1m.sh") // never created
		if loop {
			dest = filepath.Join(*setting, "other.sh")
			symlinkOrSkip(t, link, dest)
		}
		symlinkOrSkip(t, dest, link)
		var code int
		stderr := capture(t, &os.Stderr, func() {
			capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
		})
		if code != 1 || !strings.Contains(stderr, "can't be resolved") {
			t.Errorf("loop %v: exit %d, stderr %q; want 1 naming the link", loop, code, stderr)
		}
		if got, err := os.Readlink(link); err != nil || got != dest {
			t.Errorf("loop %v: link now %q, %v; want it unchanged", loop, got, err)
		}
		if _, err := os.Lstat(filepath.Join(*setting, "tacho.30s.sh")); !os.IsNotExist(err) {
			t.Errorf("loop %v: added tacho.30s.sh beside the unresolved link", loop)
		}
		if _, err := os.Lstat(filepath.Join(cfgDir, "swiftbar-plugin.bak")); !os.IsNotExist(err) {
			t.Errorf("loop %v: wrote a backup", loop)
		}
	}
}

// symlinkOrSkip makes link a symlink to dest. Windows lets only privileged
// accounts (or developer mode) create one, so there a refusal skips the test
// instead of failing it.
func symlinkOrSkip(t *testing.T, dest, link string) {
	t.Helper()
	if err := os.Symlink(dest, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("can't create a symlink on windows: %v", err)
		}
		t.Fatal(err)
	}
}

// failBackup makes writeBackup fail for the rest of the test.
func failBackup(t *testing.T) {
	t.Helper()
	orig := writeBackup
	writeBackup = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	t.Cleanup(func() { writeBackup = orig })
}

// When the backup can't be written, --write stops with exit 1 and the reason
// and leaves the settings it would have replaced as they were (#445).
func TestSetupClaudeWriteStopsWhenTheBackupFails(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	settings := filepath.Join(dir, "settings.json")
	original := []byte(`{"statusLine":{"type":"command","command":"OLD-USER-STATUSLINE"},"theme":"dark"}`)
	if err := os.WriteFile(settings, original, 0o644); err != nil {
		t.Fatal(err)
	}
	failBackup(t)
	var code int
	stderr := capture(t, &os.Stderr, func() {
		capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
	})
	if code != 1 || !strings.Contains(stderr, "could not write backup: disk full") {
		t.Errorf("exit %d, stderr %q; want 1 and the backup failure", code, stderr)
	}
	if b, _ := os.ReadFile(settings); !bytes.Equal(b, original) {
		t.Errorf("settings.json = %s, want it untouched", b)
	}
	if _, err := os.Stat(settings + ".bak"); !os.IsNotExist(err) {
		t.Errorf("a .bak was left behind (%v)", err)
	}
}

// A settings.json.bak that isn't a regular file itself (a directory, or a
// link of any kind) is no backup of the original statusLine: --write stops
// with exit 1 and leaves settings.json as it was, instead of replacing it
// with the original kept nowhere (#440). A link that leads to settings.json
// would be rewritten along with it (#551).
func TestSetupClaudeWriteStopsOnAnUnusableBackup(t *testing.T) {
	for _, c := range []struct {
		name  string
		plant func(t *testing.T, bak string)
		want  string
	}{
		{"a directory", func(t *testing.T, bak string) {
			if err := os.Mkdir(bak, 0o755); err != nil {
				t.Fatal(err)
			}
		}, "is not a regular file"},
		{"a link round in a loop", func(t *testing.T, bak string) {
			if runtime.GOOS == "windows" {
				t.Skip("symlink creation needs privileges on windows")
			}
			if err := os.Symlink(bak, bak); err != nil {
				t.Fatal(err)
			}
		}, "is not a regular file"},
		{"a link to settings.json", func(t *testing.T, bak string) {
			symlinkOrSkip(t, strings.TrimSuffix(bak, ".bak"), bak)
		}, "is not a regular file"},
		{"a link to another file", func(t *testing.T, bak string) {
			other := filepath.Join(t.TempDir(), "elsewhere.json")
			if err := os.WriteFile(other, []byte(`{}`), 0o644); err != nil {
				t.Fatal(err)
			}
			symlinkOrSkip(t, other, bak)
		}, "is not a regular file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			settings := filepath.Join(dir, "settings.json")
			original := []byte(`{"statusLine":{"type":"command","command":"OLD-USER-STATUSLINE"},"theme":"dark"}`)
			if err := os.WriteFile(settings, original, 0o644); err != nil {
				t.Fatal(err)
			}
			c.plant(t, settings+".bak")
			var code int
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { code = runSetup([]string{"claude", "--write"}) })
			})
			if code != 1 || !strings.Contains(stderr, c.want) || !strings.Contains(stderr, "leaving "+settings+" untouched") {
				t.Errorf("exit %d, stderr %q; want 1 and %q", code, stderr, c.want)
			}
			if b, _ := os.ReadFile(settings); !bytes.Equal(b, original) {
				t.Errorf("settings.json = %s, want it untouched", b)
			}
		})
	}
}

// The same for the SwiftBar plugin: whether the backup's folder can't be made
// or the backup itself can't be written, the installed plugin stays (#445).
func TestSetupSwiftBarWriteStopsWhenTheBackupFails(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	old := "#!/bin/bash\nexport TACHO_APPEARANCE=light\nexec tacho swiftbar\n"
	for _, c := range []struct {
		name   string
		cfgDir func(t *testing.T) string
		fail   bool
	}{
		// A regular file where the config directory's parent should be, so
		// MkdirAll fails on every platform.
		{"the backup's folder can't be made", func(t *testing.T) string {
			file := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(file, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(file, "cfg")
		}, false},
		{"the backup can't be written", func(t *testing.T) string { return t.TempDir() }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("TACHO_CONFIG_DIR", c.cfgDir(t))
			if c.fail {
				failBackup(t)
			}
			*setting = t.TempDir()
			plugin := filepath.Join(*setting, "tacho.30s.sh")
			if err := os.WriteFile(plugin, []byte(old), 0o755); err != nil {
				t.Fatal(err)
			}
			var code int
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
			})
			if code != 1 || !strings.Contains(stderr, "could not write backup") {
				t.Errorf("exit %d, stderr %q; want 1 and the backup failure", code, stderr)
			}
			if b, _ := os.ReadFile(plugin); string(b) != old {
				t.Errorf("plugin = %q, want the installed one untouched", b)
			}
		})
	}
}

// --write stops with exit 1 and the reason when it can't read the file it
// would replace, make sense of it, or write it: every file stays as it was,
// with no backup added, and nothing says it was written (#588).
func TestSetupWriteStopsOnAFileItCantReplace(t *testing.T) {
	const (
		settings = `{"theme":"dark"}`
		plugin   = "#!/bin/bash\nexport TACHO_APPEARANCE=light\nexec tacho swiftbar\n"
	)
	for _, c := range []struct {
		name   string
		target string            // what setup configures
		files  map[string]string // by name, in the one directory all of them go to
		folder string            // SwiftBar's plugin folder in there; "" for the directory itself
		deny   string            // the file made unreadable; "." makes the directory read-only
		want   string            // in stderr
	}{
		{"settings.json can't be read", "claude", map[string]string{"settings.json": settings}, "", "settings.json", "settings.json: "},
		{"settings.json isn't JSON", "claude", map[string]string{"settings.json": `{"theme":`}, "", "", "not valid JSON"},
		// The backup is there already, so that the last write is what fails.
		{"settings.json can't be written", "claude", map[string]string{"settings.json": settings, "settings.json.bak": settings}, "", ".", "settings.json.tmp-"},
		{"the plugin folder is a file", "swiftbar", map[string]string{"tacho.1m.sh": plugin}, "tacho.1m.sh", "", "is not a directory"},
		{"the plugin can't be read", "swiftbar", map[string]string{"tacho.1m.sh": plugin}, "", "tacho.1m.sh", "tacho.1m.sh: "},
		{"the plugin's backup can't be read", "swiftbar", map[string]string{"tacho.1m.sh": plugin, "swiftbar-plugin.bak": "EARLIER"}, "", "swiftbar-plugin.bak", "cannot read the backup"},
		{"the plugin can't be written", "swiftbar", map[string]string{"tacho.1m.sh": plugin, "swiftbar-plugin.bak": plugin}, "", ".", "tacho.1m.sh.tmp-"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.deny != "" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("permission bits don't deny it")
			}
			_, setting := isolateSwiftBar(t)
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			t.Setenv("TACHO_CONFIG_DIR", dir)
			*setting = filepath.Join(dir, c.folder)
			swap(t, &resolveExe, func() string { return "/opt/tools/tacho" })
			for name, s := range c.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			chmod := func(file, folder os.FileMode) {
				t.Helper()
				mode := file
				if c.deny == "." {
					mode = folder
				}
				if err := os.Chmod(filepath.Join(dir, c.deny), mode); err != nil {
					t.Fatal(err)
				}
			}
			if c.deny != "" {
				chmod(0, 0o500)
			}
			var code int
			var stdout string
			stderr := capture(t, &os.Stderr, func() {
				stdout = capture(t, &os.Stdout, func() { code = runSetup([]string{c.target, "--write"}) })
			})
			if c.deny != "" {
				chmod(0o600, 0o700)
			}
			if code != 1 || stdout != "" || !strings.Contains(stderr, c.want) {
				t.Errorf("exit %d, stdout %q, stderr %q; want 1, nothing on stdout, and %q", code, stdout, stderr, c.want)
			}
			if got := dirFiles(t, dir); !maps.Equal(got, c.files) {
				t.Errorf("files = %v\nwant    %v", got, c.files)
			}
		})
	}
}

// Without --write, setup claude only shows what to add: settings.json stays as
// it is, or missing (#588).
func TestSetupClaudeWithoutWriteChangesNothing(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"with settings": {"settings.json": `{"statusLine":{"type":"command","command":"my-line.sh"}}`},
		"without":       {},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			for name, s := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var code int
			stdout := capture(t, &os.Stdout, func() { code = runSetup([]string{"claude"}) })
			if code != 0 || !strings.Contains(stdout, `"statusLine"`) {
				t.Errorf("exit %d, stdout %q; want 0 and the statusLine to add", code, stdout)
			}
			if got := dirFiles(t, dir); !maps.Equal(got, files) {
				t.Errorf("files = %v, want %v", got, files)
			}
		})
	}
}
