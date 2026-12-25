package agentpath

import (
	"os"
	"path/filepath"
	"testing"
)

// A root passed in wins, then CLAUDE_CONFIG_DIR / CODEX_HOME; a user who sets
// neither gets the agents' own defaults under the home directory, ~/.claude
// and ~/.codex. With no home directory either, there is no root.
func TestRootsResolveInOrder(t *testing.T) {
	cases := []struct {
		name    string
		resolve func(string) (string, bool)
		env     string
		def     string
	}{
		{"ClaudeRoot", ClaudeRoot, "CLAUDE_CONFIG_DIR", ".claude"},
		{"CodexRoot", CodexRoot, "CODEX_HOME", ".codex"},
	}
	for _, c := range cases {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home) // the home os.UserHomeDir reads on Windows
		t.Setenv(c.env, "")
		if got, ok := c.resolve(""); !ok || got != filepath.Join(home, c.def) {
			t.Errorf("%s with no %s = %q, %v; want %q", c.name, c.env, got, ok, filepath.Join(home, c.def))
		}

		env := t.TempDir()
		t.Setenv(c.env, env)
		if got, ok := c.resolve(""); !ok || got != env {
			t.Errorf("%s with %s set = %q, %v; want %q", c.name, c.env, got, ok, env)
		}
		explicit := t.TempDir()
		if got, ok := c.resolve(explicit); !ok || got != explicit {
			t.Errorf("%s(%q) with %s set = %q, %v; want the root passed in", c.name, explicit, c.env, got, ok)
		}

		t.Setenv(c.env, "")
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		if got, ok := c.resolve(""); ok {
			t.Errorf("%s with no %s and no home = %q, want none", c.name, c.env, got)
		}
	}
}

// What a link that leads nowhere, or a file, stands in the way of is not absent,
// however far above the path it is; what a directory that is there doesn't hold
// is (#609).
func TestAbsent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "dangling")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"none":                true,
		"none/projects":       true,
		"none/a/b/projects":   true,
		"real":                false,
		"real/projects":       true,
		"link":                false,
		"link/projects":       true,
		"link/a/projects":     true,
		"file":                false,
		"file/projects":       false,
		"file/a/projects":     false,
		"dangling":            false,
		"dangling/projects":   false,
		"dangling/a/projects": false,
	} {
		if got := Absent(filepath.Join(dir, filepath.FromSlash(path))); got != want {
			t.Errorf("Absent(%q) = %v, want %v", path, got, want)
		}
	}
	t.Chdir(dir)
	for path, want := range map[string]bool{"none": true, "none/projects": true, "dangling/projects": false, "real": false} {
		if got := Absent(filepath.FromSlash(path)); got != want {
			t.Errorf("Absent(%q) from the working directory = %v, want %v", path, got, want)
		}
	}
}
