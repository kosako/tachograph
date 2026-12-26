package main

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kosako/tachograph/internal/setup"
)

const otherPlugin = "#!/bin/bash\nexec tacho swiftbar\n"

// pluginTree fills dir with entries: "path" is a plugin's file, "path/" a
// folder, "path -> target" a symlink, and "path = target" a hard link, whose
// target is below dir's parent.
func pluginTree(t *testing.T, dir string, entries []string) {
	t.Helper()
	for _, e := range entries {
		name, target, link := strings.Cut(e, " -> ")
		name, linked, hard := strings.Cut(name, " = ")
		p := filepath.Join(dir, name)
		parent := filepath.Dir(p)
		if strings.HasSuffix(name, "/") {
			parent = p
		}
		if err := os.MkdirAll(parent, 0o755); err != nil {
			t.Fatal(err)
		}
		switch {
		case link:
			symlinkOrSkip(t, filepath.Join(filepath.Dir(dir), target), p)
		case hard:
			if err := os.Link(filepath.Join(filepath.Dir(dir), linked), p); err != nil {
				t.Fatal(err)
			}
		case !strings.HasSuffix(name, "/"):
			if err := os.WriteFile(p, []byte(otherPlugin), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// fileContents maps every regular file below dir to what it holds.
func fileContents(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// SwiftBar runs the plugins in the folders below its plugin folder too. With one
// there setup writes nothing and names it, and doctor finds the same; a folder
// whose plugins are all its own, or that has none, is treated as before (#607).
func TestSwiftBarPluginsInSubfolders(t *testing.T) {
	const (
		top    = "plugins/tacho.1m.sh"
		added  = "plugins/tacho.30s.sh"
		refuse = ""
	)
	for _, c := range []struct {
		name    string
		entries []string // in plugins, SwiftBar's folder
		outside []string // beside it, for links to lead to
		writes  string   // the file setup writes
		names   []string // what setup and doctor name
	}{
		{"nothing", nil, nil, added, nil},
		{"others only", []string{"other.1m.sh", "ai/other.1m.sh", "ai/tacho.sh"}, nil, added, nil},
		{"directly", []string{"tacho.1m.sh", "ai/other.1m.sh"}, nil, top, []string{"tacho.1m.sh"}},
		{"in a folder", []string{"ai/tacho.1m.sh"}, nil, refuse, []string{"ai/tacho.1m.sh"}},
		{"two folders down", []string{"a/b/tacho.1m.sh"}, nil, refuse, []string{"a/b/tacho.1m.sh"}},
		{"in a folder named like a plugin", []string{"tacho.dir.sh/tacho.1m.sh"}, nil, refuse, []string{"tacho.dir.sh/tacho.1m.sh"}},
		{"directly and in a folder", []string{"tacho.1m.sh", "ai/tacho.5m.sh"}, nil, refuse, []string{"tacho.1m.sh", "ai/tacho.5m.sh"}},
		{"in two folders", []string{"a/tacho.1m.sh", "b/tacho.1m.sh"}, nil, refuse, []string{"a/tacho.1m.sh", "b/tacho.1m.sh"}},
		{"in a hidden folder", []string{".git/tacho.1m.sh", "a/.old/tacho.1m.sh"}, nil, added, nil},
		{"in a package", []string{"x.swiftbar/tacho.1m.sh"}, nil, added, nil},
		{"in a linked folder", []string{"ai -> dotfiles"}, []string{"dotfiles/tacho.1m.sh"}, refuse, []string{"ai/tacho.1m.sh"}},
		{"below a linked folder", []string{"ai -> dotfiles"}, []string{"dotfiles/bar/tacho.1m.sh"}, refuse, []string{"ai/bar/tacho.1m.sh"}},
		{"a link in a folder", []string{"ai/tacho.1m.sh -> dotfiles/tacho.1m.sh"}, []string{"dotfiles/tacho.1m.sh"}, refuse, []string{"ai/tacho.1m.sh"}},
		// One plugin to SwiftBar, which knows a file by where it really is.
		{"a link to one in a folder", []string{"tacho.1m.sh -> plugins/ai/tacho.1m.sh", "ai/tacho.1m.sh"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.1m.sh"}},
		{"a hard link to one in a folder", []string{"ai/tacho.1m.sh", "tacho.1m.sh = plugins/ai/tacho.1m.sh"}, nil, refuse, []string{"tacho.1m.sh", "ai/tacho.1m.sh"}},
		{"two links to one, directly", []string{"tacho.1m.sh -> x.sh", "tacho.5m.sh -> x.sh"}, []string{"x.sh"}, refuse, []string{"tacho.1m.sh", "tacho.5m.sh"}}, // as before
		{"a folder and a link to it", []string{"a/tacho.1m.sh", "b -> plugins/a"}, nil, refuse, []string{"a/tacho.1m.sh"}},
		{"links round in a loop", []string{"a/up -> plugins", "a/tacho.1m.sh"}, nil, refuse, []string{"a/tacho.1m.sh"}},
		{"a loop and nothing else", []string{"a/up -> plugins", "self -> plugins/self"}, nil, added, nil},
		{"directly with a loop", []string{"tacho.1m.sh", "a/up -> plugins"}, nil, top, []string{"tacho.1m.sh"}},
		// A link that leads nowhere is still the installed one.
		{"a dead link in a folder", []string{"ai/tacho.1m.sh -> gone"}, nil, refuse, []string{"ai/tacho.1m.sh"}},
		{"directly with a dead link in a folder", []string{"tacho.1m.sh", "ai/tacho.5m.sh -> gone"}, nil, top, []string{"tacho.1m.sh"}},
		{"a dead link to a folder", []string{"ai -> gone"}, nil, added, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, setting := isolateSwiftBar(t)
			t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
			orig := resolveExe
			resolveExe = func() string { return "/opt/tools/tacho" }
			t.Cleanup(func() { resolveExe = orig })
			root := t.TempDir()
			*setting = filepath.Join(root, "plugins")
			if err := os.Mkdir(*setting, 0o755); err != nil {
				t.Fatal(err)
			}
			pluginTree(t, root, c.outside)
			pluginTree(t, *setting, c.entries)
			before := fileContents(t, root)

			doctor := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
			if got := strings.Contains(doctor, "plugin not found"); got != (c.names == nil) {
				t.Errorf("doctor: %q; want it to find %q", doctor, c.names)
			}
			var code int
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
			})
			for _, name := range c.names {
				p := filepath.Join(*setting, filepath.FromSlash(name))
				if !strings.Contains(doctor, p) {
					t.Errorf("doctor: %q; want it to name %s", doctor, p)
				}
				if c.writes == refuse && !strings.Contains(stderr, p) {
					t.Errorf("setup: %q; want it to name %s", stderr, p)
				}
			}
			if n := strings.Count(doctor, "plugin found ("); n > len(c.names) {
				t.Errorf("doctor: %q; want only %q", doctor, c.names)
			}
			if dead := "can't be resolved"; strings.Contains(doctor, dead) != strings.Contains(stderr, dead) {
				t.Errorf("doctor: %q, setup: %q; want both to stop at a dead link, or neither", doctor, stderr)
			}
			if many := len(c.names) > 1; many != strings.Contains(doctor, "multiple tacho plugins found in "+*setting+"\n") {
				t.Errorf("doctor: %q; multiple plugins: %v", doctor, many)
			}

			want := before
			if c.writes != refuse {
				want[c.writes] = setup.SwiftBarPlugin("/opt/tools/tacho")
			}
			if (code == 0) != (c.writes != refuse) || code > 1 {
				t.Errorf("setup: exit %d (%q), want it to write %q", code, stderr, c.writes)
			}
			got := fileContents(t, root)
			for name := range want {
				if got[name] != want[name] {
					t.Errorf("setup: %s holds %q, want %q", name, got[name], want[name])
				}
			}
			if len(got) != len(want) {
				t.Errorf("setup: left %d files, want %d: %v", len(got), len(want), got)
			}
		})
	}
}

// A folder below that can't be listed, or listed but not entered, could hold an
// installed plugin: setup writes nothing and names it, with a plugin directly in
// the plugin folder or without, and so does doctor (#607).
func TestSwiftBarSubfolderUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits don't block listing there")
	}
	for _, c := range []struct {
		name  string
		mode  os.FileMode
		inner string // in the folder
	}{
		{"not listed", 0o300, "tacho.5m.sh"},
		{"not entered", 0o400, "tacho.5m.sh"},
		{"a folder in it not entered", 0o400, "ai/other.sh"},
	} {
		for _, installed := range []bool{false, true} {
			t.Run(c.name, func(t *testing.T) {
				_, setting := isolateSwiftBar(t)
				t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
				orig := resolveExe
				resolveExe = func() string { return "/opt/tools/tacho" }
				t.Cleanup(func() { resolveExe = orig })
				*setting = t.TempDir()
				locked := filepath.Join(*setting, "locked")
				pluginTree(t, locked, []string{c.inner})
				top := filepath.Join(*setting, "tacho.1m.sh")
				if installed {
					pluginTree(t, *setting, []string{"tacho.1m.sh"})
				}
				if err := os.Chmod(locked, c.mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(locked, 0o755) })
				if _, err := os.Stat(filepath.Join(locked, c.inner)); err == nil && c.mode == 0o400 {
					t.Skip("the folder can still be entered (running as root?)")
				}
				if _, err := os.ReadDir(locked); err == nil && c.mode == 0o300 {
					t.Skip("the folder stays listable (running as root?)")
				}

				var code int
				stderr := capture(t, &os.Stderr, func() {
					capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
				})
				if code != 1 || !strings.Contains(stderr, locked) {
					t.Errorf("setup: exit %d, %q; want 1 naming %s", code, stderr, locked)
				}
				doctor := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
				if !strings.Contains(doctor, "warning: can't read all of SwiftBar's plugin folder: ") || !strings.Contains(doctor, locked) {
					t.Errorf("doctor: %q; want %s named", doctor, locked)
				}
				if strings.Contains(doctor, "plugin found ("+top+")") != installed || strings.Contains(doctor, "plugin not found") {
					t.Errorf("doctor: %q; a plugin directly there: %v", doctor, installed)
				}

				os.Chmod(locked, 0o755)
				want := map[string]string{"locked/" + c.inner: otherPlugin}
				if installed {
					want["tacho.1m.sh"] = otherPlugin
				}
				if got := fileContents(t, *setting); !maps.Equal(got, want) {
					t.Errorf("setup: the folder holds %q, want it unchanged", got)
				}
			})
		}
	}
}

// Where doctor points to setup for a plugin in a folder below, it says first what
// setup needs; a plugin with nothing wrong is fine where it is (#607).
func TestDoctorOnAPluginBelowSaysToMoveIt(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	*setting = t.TempDir()
	const move = "move it into "
	pluginTree(t, *setting, []string{"ai/tacho.1m.sh"})
	own := filepath.Join(t.TempDir(), "gauges.sh")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, script string
		move         bool
	}{
		{"runs a tacho that is gone", setup.SwiftBarPlugin("/nonexistent-607/tacho"), true},
		{"found on the PATH", otherPlugin, true},
		{"fine", setup.SwiftBarPlugin(own), runtime.GOOS == "windows"}, // no POSIX path to run there
	} {
		if err := os.WriteFile(filepath.Join(*setting, "ai", "tacho.1m.sh"), []byte(c.script), 0o755); err != nil {
			t.Fatal(err)
		}
		out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
		if strings.Contains(out, move+*setting+" itself first") != c.move {
			t.Errorf("%s: doctor says %q; want it to say to move the plugin: %v", c.name, out, c.move)
		}
	}
	// One directly there is replaced where it is.
	if err := os.Rename(filepath.Join(*setting, "ai", "tacho.1m.sh"), filepath.Join(*setting, "tacho.1m.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(*setting, "tacho.1m.sh"), []byte(otherPlugin), 0o755); err != nil {
		t.Fatal(err)
	}
	if out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") }); strings.Contains(out, move) {
		t.Errorf("doctor on a plugin directly in the folder says %q", out)
	}
}

// xbar runs only the plugins directly in its folder, so one below it isn't found
// there, unless the folder is one SwiftBar uses (#607).
func TestWhoseSubfoldersAreSearched(t *testing.T) {
	home, setting := isolateSwiftBar(t)
	xbar := filepath.Join(home, "Library", "Application Support", "xbar", "plugins")
	pluginTree(t, xbar, []string{"ai/tacho.1m.sh"})
	if _, plugins, _ := findSwiftBarPlugins(); len(plugins) != 0 {
		t.Errorf("found %q in xbar's folder, which it doesn't run", plugins)
	}
	*setting = xbar
	if _, plugins, _ := findSwiftBarPlugins(); !slices.Equal(plugins, []string{filepath.Join(xbar, "ai", "tacho.1m.sh")}) {
		t.Errorf("found %q in SwiftBar's folder, want the one in ai", plugins)
	}
	*setting = ""
	swiftBar := filepath.Join(home, "Library", "Application Support", "SwiftBar", "Plugins")
	pluginTree(t, swiftBar, []string{"ai/tacho.5m.sh"})
	if _, plugins, _ := findSwiftBarPlugins(); !slices.Equal(plugins, []string{filepath.Join(swiftBar, "ai", "tacho.5m.sh")}) {
		t.Errorf("found %q in SwiftBar's default folder, want the one in ai", plugins)
	}
	given := t.TempDir()
	pluginTree(t, given, []string{"ai/tacho.10s.sh"})
	t.Setenv("SWIFTBAR_PLUGINS_PATH", given)
	if _, plugins, _ := findSwiftBarPlugins(); !slices.Equal(plugins, []string{filepath.Join(given, "ai", "tacho.10s.sh")}) {
		t.Errorf("found %q in SWIFTBAR_PLUGINS_PATH, want the one in ai", plugins)
	}
}

// A plugin folder that isn't there has no plugin, which is all doctor says of it
// (#607 left that as it was).
func TestSwiftBarFolderMissing(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	*setting = filepath.Join(t.TempDir(), "gone")
	if out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") }); !strings.Contains(out, "plugin not found") {
		t.Errorf("doctor: %q, want plugin not found", out)
	}
}
