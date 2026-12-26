package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kosako/tachograph/internal/config"
	"github.com/kosako/tachograph/internal/pricing"
)

// jsonFileState is jsonStateOf for the file at path.
func jsonFileState(path string, validate func([]byte) error) string {
	b, err := os.ReadFile(path)
	return jsonStateOf(b, err, validate)
}

// jsonStateOf feeds the doctor's config.json / pricing.json lines; each
// branch carries a user-facing diagnosis, so pin all four.
func TestJSONFileState(t *testing.T) {
	dir := t.TempDir()

	if got := jsonFileState(filepath.Join(dir, "missing.json"), nil); got != "(default)" {
		t.Errorf("missing = %q, want (default)", got)
	}

	valid := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(valid, []byte(`{"tools": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := jsonFileState(valid, nil); got != "present" {
		t.Errorf("valid = %q, want present", got)
	}

	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{broken`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := jsonFileState(broken, nil); !strings.HasPrefix(got, "present but INVALID JSON") {
		t.Errorf("broken = %q, want INVALID JSON diagnosis", got)
	}

	// A directory in place of the file fails ReadFile with a non-NotExist
	// error on every platform.
	asDir := filepath.Join(dir, "dir.json")
	if err := os.Mkdir(asDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := jsonFileState(asDir, nil); !strings.HasPrefix(got, "unreadable — ") {
		t.Errorf("dir = %q, want unreadable diagnosis", got)
	}
}

// A file that is valid JSON but doesn't decode into what the loader expects
// (a wrongly typed value) is ignored in full by the render path, so doctor
// must flag it too — not report it as present (#260).
func TestJSONFileStateFlagsWrongTypes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name     string
		content  string
		validate func([]byte) error
	}{
		{"pricing.json", `{"claude-fable":{"input":"10"},"claude-opus":{"input":99}}`, pricing.Validate},
		{"config.json", `{"tools":"codex","menubar":{"metric":"cost"}}`, config.Validate},
	}
	for _, c := range cases {
		p := filepath.Join(dir, c.name)
		if err := os.WriteFile(p, []byte(c.content), 0o644); err != nil {
			t.Fatal(err)
		}
		got := jsonFileState(p, c.validate)
		if !strings.HasPrefix(got, "present but INVALID (ignored) — ") {
			t.Errorf("%s = %q, want the INVALID (ignored) diagnosis", c.name, got)
		}
	}
	// A well-typed file stays "present" under the same validators.
	ok := filepath.Join(dir, "ok.json")
	if err := os.WriteFile(ok, []byte(`{"claude-opus":{"input":99}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := jsonFileState(ok, pricing.Validate); got != "present" {
		t.Errorf("well-typed pricing.json = %q, want present", got)
	}
	// A number that overflows float64 in a field the loader skips is still
	// accepted by the loaders, so doctor must not call it invalid JSON.
	for _, c := range []struct {
		name, content string
		validate      func([]byte) error
	}{
		{"big-config.json", `{"tools":["codex"],"extra":1e1000}`, config.Validate},
		{"big-pricing.json", `{"claude-opus":{"input":99,"note":1e1000}}`, pricing.Validate},
	} {
		p := filepath.Join(dir, c.name)
		if err := os.WriteFile(p, []byte(c.content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := c.validate([]byte(c.content)); err != nil {
			t.Fatalf("%s: the loader rejects it (%v); the case assumes it is accepted", c.name, err)
		}
		if got := jsonFileState(p, c.validate); got != "present" {
			t.Errorf("%s = %q, want present (the loader accepts it)", c.name, got)
		}
	}
}

// The doctor's config section lists the values Load ignores; a missing or
// unparsable file yields no value warnings (its state is reported instead).
// The warnings come from the content doctor read for the state (#555).
func TestConfigValueWarnings(t *testing.T) {
	if got := configWarnings(nil, fs.ErrNotExist); len(got) != 0 {
		t.Errorf("no file: warnings = %q, want none", got)
	}
	got := configWarnings([]byte(`{"limits":{"display":"usage"}}`), nil)
	if len(got) != 1 || !strings.Contains(got[0], `limits.display: "usage"`) {
		t.Errorf("warnings = %q, want the limits.display one", got)
	}
	if got := configWarnings([]byte(`{"limits": INVALID`), nil); len(got) != 0 {
		t.Errorf("invalid JSON: warnings = %q, want none (reported as invalid JSON instead)", got)
	}
}

// Without a config directory (no TACHO_CONFIG_DIR, XDG_CONFIG_HOME, or home),
// tacho reads no config files, and doctor says the section is unavailable
// rather than check the working directory's files of the same names (#555).
func TestReportConfigWithoutAConfigDirectory(t *testing.T) {
	work := t.TempDir() // before the home is cleared: on Windows, the temp dir can derive from it
	t.Setenv("TACHO_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "") // the home os.UserHomeDir reads on Windows
	if _, err := os.UserHomeDir(); err == nil {
		t.Skip("a home directory is still found here")
	}
	for _, name := range []string{"config.json", "pricing.json"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte("{broken"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "statusline.tmpl"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	out := capture(t, &os.Stdout, reportConfig)
	if !strings.Contains(out, "config:\n  unavailable — cannot locate the config directory") ||
		strings.Contains(out, "present") || strings.Contains(out, "INVALID") {
		t.Errorf("doctor config section:\n%s\nwant unavailable, with no file of the working directory reported", out)
	}
}
