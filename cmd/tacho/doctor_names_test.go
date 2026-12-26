package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctor names what a config file spells wrong, under the file's own line, and
// says no more than before of files that are right, or ignored as a whole (#605).
func TestReportConfigUnknownNames(t *testing.T) {
	for _, c := range []struct {
		name                      string
		config, template, pricing string
		want                      string
	}{
		{"right", `{"Tools":["codex"],"menubar":{"style":"number"}}`, "\ufeff# mine\n{claude.wk.pct} {codex.cost.all}\n", `{"claude-opus":{"input":1},"claude-new":{"output":2}}`, `
  config.json:  present
  statusline.tmpl:  present
  pricing.json:  present
`},
		{"mistyped", `{"toolz":["codex"],"menubar":{"style":"big","styl":"number"}}`, "{claude.week.pct} {claude.model}", `{"claude-opus-5-6":{"inputs":99}}`, `
  config.json:  present
    warning:  menubar.style: "big" is not meter or number — shown as meter
    warning:  "menubar.styl" is not a setting — ignored
    warning:  "toolz" is not a setting — ignored
  statusline.tmpl:  present
    warning:  {claude.week.pct} is not a placeholder — shown as --
  pricing.json:  present
    warning:  model "claude-opus-5-6": "inputs" is not a price (input, output, cache_read, cache_write) — ignored
`},
		{"ignored as a whole", `{"toolz":1,"tools":"codex"}`, "# {claude.week.pct}\n", `{"a":{"inputs":1,"input":-1}}`, `
  config.json:  present but INVALID (ignored) — json: cannot unmarshal string into Go struct field Config.tools of type []string
  statusline.tmpl:  present, but only blank lines and comments (the default is used)
  pricing.json:  present but INVALID (ignored) — model "a": input must not be negative
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TACHO_CONFIG_DIR", dir)
			for name, content := range map[string]string{"config.json": c.config, "statusline.tmpl": c.template, "pricing.json": c.pricing} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, out, _ := strings.Cut(capture(t, &os.Stdout, reportConfig), "\n")
			if want := c.want[1:]; out != want {
				t.Errorf("reportConfig =\n%s\nwant\n%s", out, want)
			}
		})
	}
}
