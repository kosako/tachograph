package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With no tool to show, each view says on stderr that the tools setting is why
// and how to undo it, and shows the tools again once it is undone (#613). It
// used to be a blank line, a table of dates, and a bare heading.
func TestNoToolsToShow(t *testing.T) {
	const note = "tacho: nothing to show — the tools setting names neither claude-code nor codex; `tacho config set tools claude-code,codex` shows both\n"
	cfgDir, _ := isolateRun(t)
	watch := func() (code int, stdout, stderr string) {
		stderr = capture(t, &os.Stderr, func() {
			stdout = capture(t, &os.Stdout, func() { drawWatch(5*time.Second, true) })
		})
		_, stdout, _ = strings.Cut(stdout, "ctrl-c to quit)\n\n") // the heading stays
		return 0, stdout, stderr
	}
	command := func(args ...string) func() (int, string, string) {
		return func() (int, string, string) { return runCaptured(t, args) }
	}
	for name, view := range map[string]func() (int, string, string){
		"tacho":       command(),
		"tacho daily": command("daily", "-days", "3"),
		"tacho watch": watch,
	} {
		for _, c := range []struct {
			config string
			none   bool
		}{
			{`{"tools":[]}`, true},
			{`{"tools":["codx"]}`, true},
			{`{"tools":["codx","codex"]}`, false},
			{`{"tools":null}`, false}, // the default: both
			{`{}`, false},
		} {
			if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(c.config), 0o644); err != nil {
				t.Fatal(err)
			}
			code, stdout, stderr := view()
			if want := map[bool]string{true: note}[c.none]; code != 0 || stderr != want || (stdout == "") != c.none {
				t.Errorf("%s with %s = %d, stdout %q, stderr %q; want 0, nothing on stdout: %v, stderr %q", name, c.config, code, stdout, stderr, c.none, want)
			}
		}
	}
}
