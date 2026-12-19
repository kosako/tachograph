package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kosako/tachograph/internal/setup"
)

// doctor's SwiftBar check reads the program the plugin's exec line runs
// (#482): this binary or its npm launcher, one that is missing or not
// executable, a different tacho, or a user's own program. The plugins are
// the one `tacho setup swiftbar` writes, also with a display setting added
// and with a path it quotes, and hand-written ones of the same shape.
func TestSwiftBarPluginWarning(t *testing.T) {
	pathTacho, binary := npmLayout(t) // skips on Windows
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(path string, mode os.FileMode) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write(filepath.Join(t.TempDir(), "old node", "tacho"), 0o755) // setup quotes the space
	// setup also escapes $ ` " and \ inside the quotes (#482, round 3).
	const odd = "a $HOME `b` \"c\" \\d \\$ 'e'"
	oddStale := write(filepath.Join(t.TempDir(), odd, "tacho"), 0o755)
	oddMissing := filepath.Join(t.TempDir(), odd, "gone", "tacho")
	script := write(filepath.Join(t.TempDir(), "gauges.sh"), 0o755)
	unexecutable := write(filepath.Join(t.TempDir(), "tacho"), 0o644)
	missing := filepath.Join(t.TempDir(), "gone", "tacho")
	tweaked := strings.Replace(setup.SwiftBarPlugin(missing),
		"# export TACHO_APPEARANCE=light", "export TACHO_APPEARANCE=light", 1)
	if !strings.Contains(tweaked, "\nexport TACHO_APPEARANCE=light   # ") {
		t.Fatalf("the plugin no longer has the TACHO_APPEARANCE line to uncomment:\n%s", tweaked)
	}

	const gone = "missing or not executable — re-run `tacho setup swiftbar --write`"
	cases := []struct {
		name, script, warning string
	}{
		{"this binary", setup.SwiftBarPlugin(binary), ""},
		{"the npm launcher for this binary", setup.SwiftBarPlugin(pathTacho), ""},
		{"missing", setup.SwiftBarPlugin(missing), "runs " + missing + ", which is " + gone},
		{"not executable", setup.SwiftBarPlugin(unexecutable), "runs " + unexecutable + ", which is " + gone},
		{"another tacho at a quoted path", setup.SwiftBarPlugin(stale), "different tacho (" + stale + ")"},
		{"another tacho at an escaped path", setup.SwiftBarPlugin(oddStale), "different tacho (" + oddStale + ")"},
		{"missing at an escaped path", setup.SwiftBarPlugin(oddMissing), "runs " + oddMissing + ", which is " + gone},
		{"an escaped quote in an export", "#!/bin/bash\nexport TACHO_X=\"a\\\"b \\\\ \\c\"\nexec " + missing + " swiftbar\n", gone},
		{"not tacho", setup.SwiftBarPlugin(script), ""},
		{"a display setting added", tweaked, "runs " + missing + ", which is " + gone},
		{"an export of quotes, names, and a ~", "#!/bin/bash\nexport TACHO_X=~/bin:'b c'\"$X1:$PATH d\"\nexec " + missing + " swiftbar\n", gone},
		{"the agents' config dirs", "#!/bin/bash\nexport CLAUDE_CONFIG_DIR=~/.claude-work\nexport CODEX_HOME=\"$HOME/.codex-work\"\nexport TACHO_CACHE_DIR=/tmp/tacho\nexec " + missing + " swiftbar\n", gone},
		{"a ~/ path", "#!/bin/bash\nexec ~/gone/tacho swiftbar\n", "runs " + filepath.Join(home, "gone", "tacho") + ", which is " + gone},
		{"an env shebang", "#!/usr/bin/env bash\nexec " + missing + " swiftbar\n", gone},
		{"sh, indented, a comment, no final newline", "#!/bin/sh\n\n  exec " + missing + " swiftbar # gauges", gone},
	}
	for _, c := range cases {
		warning, note := swiftBarPluginWarning(c.script, binary)
		if (c.warning == "") != (warning == "") || !strings.Contains(warning, c.warning) {
			t.Errorf("%s: warning = %q, want containing %q", c.name, warning, c.warning)
		}
		if note != "" {
			t.Errorf("%s: note = %q, want none (the plugin is checkable)", c.name, note)
		}
	}
}

// A plugin whose program doctor can't tell from its text gets a note, not a
// warning (#482), as a statusLine does (#362). Each runs a missing program
// if misread, so a warning means doctor took the script for one it can
// check. The first case is the control: the same program in the plugin
// setup writes is checked.
func TestSwiftBarPluginWarningNotChecked(t *testing.T) {
	const gone = "/nonexistent-482/tacho"
	if warning, _ := swiftBarPluginWarning(setup.SwiftBarPlugin(gone), ""); !strings.Contains(warning, "missing or not executable") {
		t.Fatalf("control: setup's plugin for %s: warning = %q, want the missing one", gone, warning)
	}
	contrib, err := os.ReadFile(filepath.Join("..", "..", "contrib", "tacho.30s.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout may turn the line endings to CRLF.
	contrib = []byte(strings.ReplaceAll(string(contrib), "\r\n", "\n"))
	const unknown = "not checked — tacho can't tell which program this plugin runs"
	execGone := "exec " + gone + " swiftbar\n"
	cases := []struct {
		name, script, note string
	}{
		{"contrib's PATH lookup", string(contrib), "not checked — the plugin looks `tacho` up on the PATH SwiftBar gives it"},
		{"a name off the PATH", "#!/bin/bash\nexec gone-482 swiftbar\n", "looks `gone-482` up on the PATH"},
		{"a relative path", "#!/bin/bash\nexec ./tacho swiftbar\n", unknown},
		{"an expansion", "#!/bin/bash\nexec \"$HOME/gone/tacho\" swiftbar\n", unknown},
		{"an option of exec", "#!/bin/bash\nexec -a tacho " + execGone[len("exec "):], unknown},
		{"an unterminated quote", "#!/bin/bash\nexec \"" + gone + " swiftbar\n", unknown},
		{"exec without a command", "#!/bin/bash\nexec\n", unknown},
		{"a fallback on the exec line", "#!/bin/bash\nexec " + gone + " swiftbar || echo tacho\n", unknown},
		// A syntax error or a failed redirection keeps the shell from
		// running exec at all.
		{"an unterminated quote after the program", strings.Replace(setup.SwiftBarPlugin(gone), " swiftbar\n", " swiftbar \"\n", 1), unknown},
		{"a stray operator", "#!/bin/bash\nexec " + gone + " swiftbar ;;\n", unknown},
		{"a redirection", "#!/bin/bash\nexec " + gone + " swiftbar 2>/nonexistent-482/log\n", unknown},
		{"in the background", "#!/bin/bash\nexec " + gone + " swiftbar &\n", unknown},
		{"an empty word", "#!/bin/bash\nexec '' swiftbar\n", unknown},
		{"a command after exec", "#!/bin/bash\n" + execGone + "echo tacho\n", unknown},
		{"another exec after exec", "#!/bin/bash\n" + execGone + "exec /bin/sh -c true\n", unknown},
		{"an export after exec", "#!/bin/bash\n" + execGone + "export TACHO_X=1\n", unknown},
		{"a branch before exec", "#!/bin/bash\nif [ -x /opt/tacho ]; then exec /opt/tacho swiftbar; fi\n" + execGone, unknown},
		{"another command before exec", "#!/bin/bash\ncd /tmp\n" + execGone, unknown},
		{"a line continuation", "#!/bin/bash\nexec " + gone + " \\\n  swiftbar\n", unknown},
		// The backslash-newline joins the next line to the word, so it is
		// no comment: the program is /nonexistent-482/tacho#x.
		{"a word continued onto a comment-like line", "#!/bin/bash\nexec " + gone + "\\\n#x swiftbar\n", unknown},
		{"a command substitution in an export", "#!/bin/bash\nexport TACHO_X=$(/opt/tacho swiftbar)\n" + execGone, unknown},
		{"an expansion that can exit", "#!/bin/bash\nexport TACHO_X=${UNSET:?}\n" + execGone, unknown},
		{"a quoted expansion that can exit", "#!/bin/bash\nexport TACHO_X=\"${UNSET:?}\"\n" + execGone, unknown},
		// Some shells (dash, which /bin/sh can be) split it into words.
		{"an unquoted $NAME", "#!/bin/sh\nexport TACHO_X=$X\n" + execGone, unknown},
		// The ~ is the new HOME, which doctor doesn't look under.
		{"HOME changed before a ~", "#!/bin/bash\nexport HOME=\"$HOME/alt\"\nexec ~/bin/tacho swiftbar\n", unknown},
		// A readonly variable's export ends sh there, before exec.
		{"a readonly variable", "#!/bin/sh\nexport UID=1\n" + execGone, unknown},
		// bash 5 evaluates RANDOM's value as arithmetic, which sets HOME.
		{"an assignment through arithmetic", "#!/bin/bash\nexport RANDOM=HOME=0\nexec ~/bin/tacho swiftbar\n", unknown},
		{"a name tacho doesn't read", "#!/bin/bash\nexport LANG=C\n" + execGone, unknown},
		{"TACHO_ alone", "#!/bin/bash\nexport TACHO_=1\n" + execGone, unknown},
		{"an escaped closing quote", "#!/bin/bash\nexport TACHO_X=\"a\\\"\n" + execGone, unknown},
		{"a backslash ending the quotes' line", "#!/bin/bash\nexport TACHO_X=\"a\\\n\"\n" + execGone, unknown},
		// \" doesn't end the quotes, so the shell runs exit before exec.
		{"an escaped quote hiding a command", "#!/bin/bash\nexport TACHO_X=\"\\\" #\"; exit\n" + execGone, unknown},
		{"a backquote in double quotes", "#!/bin/bash\nexport TACHO_X=\"`/opt/tacho swiftbar`\"\n" + execGone, unknown},
		{"a special parameter", "#!/bin/bash\nexport TACHO_X=\"$1\"\n" + execGone, unknown},
		{"two assignments", "#!/bin/bash\nexport TACHO_X=1 TACHO_Y=2\n" + execGone, unknown},
		{"an export with no value", "#!/bin/bash\nexport TACHO_X\n" + execGone, unknown},
		{"an unterminated quote in an export", "#!/bin/bash\nexport TACHO_X='x\n" + execGone, unknown},
		{"another shell", "#!/bin/zsh\n" + execGone, unknown},
		{"a shell option", "#!/bin/bash -n\n" + execGone, unknown},
		{"a relative interpreter", "#!bash\n" + execGone, unknown},
		{"no shebang", execGone, unknown},
		{"CRLF line ends", "#!/bin/bash\r\nexec " + gone + " swiftbar\r\n", unknown},
		// The kernel looks for an interpreter named "/bin/bash\r".
		{"a CR on the shebang only", "#!/bin/bash\r\n" + execGone, unknown},
		{"no exec line", "#!/bin/bash\nexport TACHO_X=1\n" + gone + " swiftbar\n", unknown},
		{"too large", "#!/bin/bash\n" + strings.Repeat("#\n", maxPluginScript/2) + execGone, unknown},
	}
	for _, c := range cases {
		warning, note := swiftBarPluginWarning(c.script, "")
		if warning != "" {
			t.Errorf("%s: warning = %q, want none (the plugin isn't checkable)", c.name, warning)
		}
		if !strings.Contains(note, c.note) {
			t.Errorf("%s: note = %q, want containing %q", c.name, note, c.note)
		}
	}
}

// doctor's integrations lines: the plugin found, then the warning or note
// on what it runs, or neither when it's fine (#482).
func TestReportSwiftBarPlugin(t *testing.T) {
	isolateSwiftBar(t)
	plugin := filepath.Join(t.TempDir(), "tacho.30s.sh")
	t.Setenv("SWIFTBAR_PLUGIN_PATH", plugin)
	report := func(script string) string {
		t.Helper()
		if err := os.WriteFile(plugin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	}
	found := "  SwiftBar:   plugin found (" + plugin + ")\n"

	out := report(setup.SwiftBarPlugin("/nonexistent-482/tacho"))
	if want := found + "    warning:  the plugin runs /nonexistent-482/tacho, which is missing or not executable"; !strings.HasPrefix(out, want) {
		t.Errorf("missing program: got %q, want it to start with %q", out, want)
	}
	out = report("#!/bin/bash\nexec tacho swiftbar\n")
	if want := found + "    note:     not checked — the plugin looks `tacho` up on the PATH"; !strings.HasPrefix(out, want) {
		t.Errorf("PATH lookup: got %q, want it to start with %q", out, want)
	}
	if runtime.GOOS == "windows" {
		return // the rest runs a POSIX path, and Windows has no mode bits to deny reading
	}
	own := filepath.Join(t.TempDir(), "gauges.sh")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out := report(setup.SwiftBarPlugin(own)); out != found {
		t.Errorf("a program that's there: got %q, want only %q", out, found)
	}
	if os.Geteuid() == 0 {
		return // root reads the file whatever its mode
	}
	report("#!/bin/bash\n")
	if err := os.Chmod(plugin, 0o000); err != nil {
		t.Fatal(err)
	}
	out = capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	if want := found + "    note:     not checked — can't read it: "; !strings.HasPrefix(out, want) {
		t.Errorf("unreadable plugin: got %q, want it to start with %q", out, want)
	}
}

func TestReportSwiftBarMultiplePlugins(t *testing.T) {
	home, setting := isolateSwiftBar(t)
	*setting = t.TempDir()
	first := filepath.Join(*setting, "tacho.1m.sh")
	second := filepath.Join(*setting, "tacho.30s.sh")
	if err := os.WriteFile(first, []byte(setup.SwiftBarPlugin("/nonexistent-506/tacho")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("#!/bin/bash\nexec tacho swiftbar\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	defaultDir := filepath.Join(home, "Library", "Application Support", "SwiftBar", "Plugins")
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(defaultDir, "tacho.5m.sh")
	if err := os.WriteFile(later, []byte("#!/bin/bash\nexec tacho swiftbar\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	for _, want := range []string{
		"warning: multiple tacho plugins",
		"plugin found (" + first + ")",
		"runs /nonexistent-506/tacho, which is missing or not executable",
		"plugin found (" + second + ")",
		"not checked — the plugin looks `tacho` up on the PATH",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output %q does not contain %q", out, want)
		}
	}
	if strings.Index(out, first) > strings.Index(out, second) {
		t.Errorf("plugin order in doctor output: %q", out)
	}
	if strings.Contains(out, later) {
		t.Errorf("doctor included a plugin from a later folder: %q", out)
	}

	t.Setenv("SWIFTBAR_PLUGIN_PATH", second)
	out = capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	if !strings.Contains(out, second) || strings.Contains(out, first) || strings.Contains(out, "multiple tacho plugins") {
		t.Errorf("SWIFTBAR_PLUGIN_PATH did not select only the running plugin: %q", out)
	}
}

// When the plugin folder's only tacho plugin is a link whose target can't be
// resolved, setup stops on it, so doctor reports that link rather than "plugin
// not found" and a pointer to setup (#556). Both name the same link.
func TestDoctorAndSetupAgreeOnAnUnresolvedPluginLink(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	*setting = t.TempDir()
	link := filepath.Join(*setting, "tacho.30s.sh")
	symlinkOrSkip(t, filepath.Join(t.TempDir(), "gone.sh"), link)

	out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	if !strings.Contains(out, link+" is a symlink whose target can't be resolved") || strings.Contains(out, "plugin not found") {
		t.Errorf("doctor output %q, want the unresolved link reported, not plugin not found", out)
	}

	var code int
	stderr := capture(t, &os.Stderr, func() {
		capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
	})
	if code != 1 || !strings.Contains(stderr, link+" is a symlink whose target can't be resolved") {
		t.Errorf("setup swiftbar --write = %d, stderr %q; want 1 naming the same link", code, stderr)
	}
}

// A link whose target can't be resolved in a folder setup doesn't write to is
// passed over: setup writes to SwiftBar's PluginDirectory and succeeds there,
// so doctor goes on and reports the plugin it finds in a later folder (#556).
func TestDoctorPassesOverAnUnresolvedLinkOutsideTheSetupFolder(t *testing.T) {
	home, setting := isolateSwiftBar(t)
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	*setting = t.TempDir() // the folder setup writes to, empty
	swiftBarDefault := filepath.Join(home, "Library", "Application Support", "SwiftBar", "Plugins")
	xbarDefault := filepath.Join(home, "Library", "Application Support", "xbar", "plugins")
	for _, dir := range []string{swiftBarDefault, xbarDefault} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(swiftBarDefault, "tacho.1m.sh")
	symlinkOrSkip(t, filepath.Join(t.TempDir(), "gone.sh"), link)
	plugin := filepath.Join(xbarDefault, "tacho.5m.sh")
	if err := os.WriteFile(plugin, []byte("#!/bin/bash\nexec tacho swiftbar\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	if !strings.Contains(out, "plugin found ("+plugin+")") || strings.Contains(out, "can't be resolved") {
		t.Errorf("doctor output %q, want the later folder's plugin and no unresolved link", out)
	}

	var code int
	capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
	if code != 0 {
		t.Errorf("setup swiftbar --write = %d, want 0 (it writes to its own folder)", code)
	}
	if _, err := os.Stat(filepath.Join(*setting, "tacho.30s.sh")); err != nil {
		t.Errorf("setup didn't write tacho.30s.sh to its folder: %v", err)
	}
}
