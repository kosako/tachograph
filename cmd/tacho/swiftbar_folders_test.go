package main

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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

		// Other spellings of e + U+0301, for one name where they don't count.
		cased, composed = "E\u0301", "\u00e9"
	)
	for _, c := range []struct {
		name    string
		entries []string // in plugins, SwiftBar's folder
		outside []string // beside it, for links to lead to
		writes  string   // the file setup writes
		names   []string // what setup and doctor name
		needs   string   // the spelling of a name that mustn't count
	}{
		{"nothing", nil, nil, added, nil, ""},
		{"others only", []string{"other.1m.sh", "ai/other.1m.sh", "ai/tacho.sh"}, nil, added, nil, ""},
		{"directly", []string{"tacho.1m.sh", "ai/other.1m.sh"}, nil, top, []string{"tacho.1m.sh"}, ""},
		{"in a folder", []string{"ai/tacho.1m.sh"}, nil, refuse, []string{"ai/tacho.1m.sh"}, ""},
		{"two folders down", []string{"a/b/tacho.1m.sh"}, nil, refuse, []string{"a/b/tacho.1m.sh"}, ""},
		{"in a folder named like a plugin", []string{"tacho.dir.sh/tacho.1m.sh"}, nil, refuse, []string{"tacho.dir.sh/tacho.1m.sh"}, ""},
		{"directly and in a folder", []string{"tacho.1m.sh", "ai/tacho.5m.sh"}, nil, refuse, []string{"tacho.1m.sh", "ai/tacho.5m.sh"}, ""},
		{"in two folders", []string{"a/tacho.1m.sh", "b/tacho.1m.sh"}, nil, refuse, []string{"a/tacho.1m.sh", "b/tacho.1m.sh"}, ""},
		{"in a hidden folder", []string{".git/tacho.1m.sh", "a/.old/tacho.1m.sh"}, nil, added, nil, ""},
		{"in a package", []string{"x.swiftbar/tacho.1m.sh"}, nil, added, nil, ""},
		{"in a linked folder", []string{"ai -> dotfiles"}, []string{"dotfiles/tacho.1m.sh"}, refuse, []string{"ai/tacho.1m.sh"}, ""},
		{"below a linked folder", []string{"ai -> dotfiles"}, []string{"dotfiles/bar/tacho.1m.sh"}, refuse, []string{"ai/bar/tacho.1m.sh"}, ""},
		{"a link in a folder", []string{"ai/tacho.1m.sh -> dotfiles/tacho.1m.sh"}, []string{"dotfiles/tacho.1m.sh"}, refuse, []string{"ai/tacho.1m.sh"}, ""},
		// One plugin, which setup replaces through the link.
		{"a link to one in a folder", []string{"tacho.1m.sh -> plugins/ai/tacho.1m.sh", "ai/tacho.1m.sh"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.1m.sh"}, ""},
		{"a link to another than the one in a folder", []string{"tacho.1m.sh -> x.sh", "ai/tacho.5m.sh"}, []string{"x.sh"}, refuse, []string{"tacho.1m.sh", "ai/tacho.5m.sh"}, ""},
		{"a hard link to one in a folder", []string{"ai/tacho.1m.sh", "tacho.1m.sh = plugins/ai/tacho.1m.sh"}, nil, refuse, []string{"tacho.1m.sh", "ai/tacho.1m.sh"}, ""},
		{"two links to one, in a folder", []string{"ai/tacho.1m.sh -> x.sh", "ai/tacho.5m.sh -> x.sh"}, []string{"x.sh"}, refuse, []string{"ai/tacho.1m.sh", "ai/tacho.5m.sh"}, ""},
		{"two links to one, directly", []string{"tacho.1m.sh -> x.sh", "tacho.5m.sh -> x.sh"}, []string{"x.sh"}, refuse, []string{"tacho.1m.sh", "tacho.5m.sh"}, ""}, // as before
		{"a folder and a link to it", []string{"a/tacho.1m.sh", "b -> plugins/a"}, nil, refuse, []string{"a/tacho.1m.sh"}, ""},
		{"a link to one in a folder, its folder in another case", []string{"tacho.1m.sh -> plugins/AI/tacho.1m.sh", "ai/tacho.1m.sh"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.1m.sh"}, cased},
		{"a link to one in a folder, in another case", []string{"tacho.1m.sh -> plugins/ai/TACHO.1M.sh", "ai/tacho.1m.sh"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.1m.sh"}, cased},
		{"a link to one in a folder, in another Unicode form", []string{"tacho.1m.sh -> plugins/e\u0301/tacho.caf\u00e9.sh", "e\u0301/tacho.cafe\u0301.sh"}, nil, "plugins/e\u0301/tacho.cafe\u0301.sh", []string{"tacho.1m.sh"}, composed},
		{"a link to one in a folder, its folder in another Unicode form", []string{"tacho.1m.sh -> plugins/\u00e9/tacho.1m.sh", "e\u0301/tacho.1m.sh"}, nil, "plugins/e\u0301/tacho.1m.sh", []string{"tacho.1m.sh"}, composed},
		{"a hard link beside the one linked to", []string{"ai/tacho.1m.sh", "ai/tacho.5m.sh = plugins/ai/tacho.1m.sh", "tacho.1m.sh -> plugins/ai/tacho.1m.sh"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.1m.sh"}, ""}, // as before: which one the link names can't always be told
		{"a hard link listed before the one linked to in another Unicode form", []string{"ai/tacho.cafe\u0301.sh", "ai/a.sh = plugins/ai/tacho.cafe\u0301.sh", "tacho.1m.sh -> plugins/ai/tacho.caf\u00e9.sh"}, nil, "plugins/ai/tacho.cafe\u0301.sh", []string{"tacho.1m.sh"}, composed},
		{"a link to one in a folder, by the name setup adds in another case", []string{"Tacho.30s.sh -> plugins/ai/tacho.1m.sh", "ai/tacho.1m.sh"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.30s.sh"}, cased},
		{"a link by that name beside a dead link in a folder", []string{"Tacho.30s.sh -> plugins/ai/tacho.1m.sh", "ai/tacho.1m.sh", "ai/tacho.5m.sh -> gone"}, nil, "plugins/ai/tacho.1m.sh", []string{"tacho.30s.sh"}, cased},
		{"a link in a folder to the name setup adds in another case", []string{"Tacho.30s.sh", "ai/tacho.1m.sh -> plugins/Tacho.30s.sh"}, nil, "plugins/Tacho.30s.sh", []string{"tacho.30s.sh"}, cased},
		{"one in a folder beside the name setup adds in another case", []string{"Tacho.30s.sh", "ai/tacho.1m.sh"}, nil, refuse, []string{"tacho.30s.sh", "ai/tacho.1m.sh"}, cased},
		{"a hard link in a folder to the name setup adds in another case", []string{"Tacho.30s.sh", "ai/tacho.1m.sh = plugins/Tacho.30s.sh"}, nil, refuse, []string{"tacho.30s.sh", "ai/tacho.1m.sh"}, cased},
		{"a folder by the name setup adds in another case", []string{"Tacho.30s.sh/", "ai/tacho.1m.sh"}, nil, refuse, []string{"ai/tacho.1m.sh"}, cased},
		{"one directly beside a link by that name to another in a folder", []string{"tacho.1m.sh", "Tacho.30s.sh -> plugins/ai/tacho.5m.sh", "ai/tacho.5m.sh"}, nil, refuse, []string{"tacho.1m.sh", "ai/tacho.5m.sh"}, cased},
		{"a link in a folder to the one directly", []string{"tacho.1m.sh", "ai/tacho.5m.sh -> plugins/tacho.1m.sh"}, nil, top, []string{"tacho.1m.sh"}, ""},
		{"a folder and a link to it in another case", []string{"a/tacho.1m.sh", "b -> plugins/A"}, nil, refuse, []string{"a/tacho.1m.sh"}, cased},
		{"a folder below a linked one, linked too", []string{"a -> x", "b -> x/y"}, []string{"x/y/tacho.1m.sh"}, refuse, []string{"a/y/tacho.1m.sh"}, ""},
		{"a folder in a linked one, linked to before it", []string{"a -> x/y", "b -> x"}, []string{"x/y/tacho.1m.sh"}, refuse, []string{"a/tacho.1m.sh"}, ""},
		{"a link to above the plugin folder", []string{"tacho.1m.sh", "up -> ."}, nil, top, []string{"tacho.1m.sh"}, ""},
		{"links round in a loop", []string{"a/up -> plugins", "a/tacho.1m.sh"}, nil, refuse, []string{"a/tacho.1m.sh"}, ""},
		{"a loop and nothing else", []string{"a/up -> plugins", "self -> plugins/self"}, nil, added, nil, ""},
		{"directly with a loop", []string{"tacho.1m.sh", "a/up -> plugins"}, nil, top, []string{"tacho.1m.sh"}, ""},
		// A link that leads nowhere is still the installed one.
		{"a dead link in a folder", []string{"ai/tacho.1m.sh -> gone"}, nil, refuse, []string{"ai/tacho.1m.sh"}, ""},
		{"directly with a dead link in a folder", []string{"tacho.1m.sh", "ai/tacho.5m.sh -> gone"}, nil, top, []string{"tacho.1m.sh"}, ""},
		{"a dead link to a folder", []string{"ai -> gone"}, nil, added, nil, ""},
		{"a link to below a file", []string{"other.1m.sh", "ai -> plugins/other.1m.sh/ai"}, nil, added, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, setting := isolateSwiftBar(t)
			t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
			orig := resolveExe
			resolveExe = func() string { return "/opt/tools/tacho" }
			t.Cleanup(func() { resolveExe = orig })
			root := resolved(t.TempDir())
			*setting = filepath.Join(root, "plugins")
			if err := os.Mkdir(*setting, 0o755); err != nil {
				t.Fatal(err)
			}
			pluginTree(t, root, c.outside)
			pluginTree(t, *setting, c.entries)
			if c.needs != "" {
				probe := t.TempDir()
				if err := os.Mkdir(filepath.Join(probe, "e\u0301"), 0o755); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(probe, c.needs)); err != nil {
					t.Skip("the spelling of a name counts here")
				}
			}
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
			for name, held := range got {
				// Windows lists a replaced file by setup's spelling of its name.
				if name != c.writes && strings.EqualFold(name, c.writes) {
					delete(got, name)
					got[c.writes] = held
					break
				}
			}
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
		{"a link in it not entered", 0o400, "tacho.5m.sh -> gone"},
	} {
		for _, installed := range []bool{false, true} {
			t.Run(c.name, func(t *testing.T) {
				_, setting := isolateSwiftBar(t)
				t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
				orig := resolveExe
				resolveExe = func() string { return "/opt/tools/tacho" }
				t.Cleanup(func() { resolveExe = orig })
				*setting = resolved(t.TempDir())
				locked := filepath.Join(*setting, "locked")
				pluginTree(t, locked, []string{c.inner})
				inner, _, link := strings.Cut(c.inner, " -> ")
				top := filepath.Join(*setting, "tacho.1m.sh")
				if installed {
					pluginTree(t, *setting, []string{"tacho.1m.sh"})
				}
				if err := os.Chmod(locked, c.mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(locked, 0o755) })
				if _, err := os.Lstat(filepath.Join(locked, inner)); err == nil && c.mode == 0o400 {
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
				want := map[string]string{}
				if !link {
					want["locked/"+inner] = otherPlugin
				}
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

// A link to a folder that can't be reached is one more that can't be read, and so
// is a folder whose path is too long; the plugin met before it is named (#607).
func TestSwiftBarSubfolderOutOfReach(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits or path limit to run into there")
	}
	_, setting := isolateSwiftBar(t)
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	write := func() string {
		t.Helper()
		var code int
		stderr := capture(t, &os.Stderr, func() {
			capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
		})
		if _, err := os.Lstat(filepath.Join(*setting, "tacho.30s.sh")); code != 1 || !os.IsNotExist(err) {
			t.Errorf("setup: exit %d, %v; want 1 and nothing written", code, err)
		}
		return stderr
	}

	// Made step by step, each from the one above: no path names the last.
	*setting = t.TempDir()
	at, err := os.OpenRoot(*setting)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("d", 200)
	for range 25 { // 5000 characters, past Linux's 4096 and macOS's 1024
		if err := at.Mkdir(long, 0o755); err != nil {
			t.Fatal(err)
		}
		next, err := at.OpenRoot(long)
		at.Close()
		if err != nil {
			t.Fatal(err)
		}
		at = next
	}
	at.Close()
	if stderr := write(); !strings.Contains(stderr, "cannot read all of SwiftBar's plugin folder") {
		t.Errorf("a path too long: setup says %q", stderr)
	}

	// A folder at the end of as many links as the system follows: a link in it
	// would be one too many.
	*setting = resolved(t.TempDir())
	chain, elsewhere := resolved(t.TempDir()), resolved(t.TempDir())
	pluginTree(t, *setting, []string{"z/other.1m.sh"})
	pluginTree(t, elsewhere, []string{"tacho.1m.sh"})
	symlinkOrSkip(t, elsewhere, filepath.Join(*setting, "z", "b"))
	last := filepath.Join(*setting, "z")
	for i := range 300 {
		next := filepath.Join(chain, strconv.Itoa(i))
		symlinkOrSkip(t, last, next)
		if _, err := os.Stat(filepath.Join(next, "other.1m.sh")); err != nil {
			break
		}
		last = next
	}
	if err := os.Rename(last, filepath.Join(*setting, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(*setting, "a", "b")); err == nil {
		t.Error("the links to b aren't too many to follow")
	}
	doctor := func() string { return capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") }) }
	p := filepath.Join(*setting, "z", "b", "tacho.1m.sh")
	if stderr, out := write(), doctor(); !strings.Contains(stderr, p) || !strings.Contains(out, "plugin found ("+p+")") {
		t.Errorf("reached by many links and by none: setup says %q, doctor %q, want %s named", stderr, out, p)
	}
	*setting = filepath.Join(*setting, "a")
	p = filepath.Join(*setting, "b")
	if stderr := write(); !strings.Contains(stderr, "cannot read all of SwiftBar's plugin folder") || !strings.Contains(stderr, p) {
		t.Errorf("one link too many: setup says %q, want %s named", stderr, p)
	}
	if out := doctor(); !strings.Contains(out, "can't read all of SwiftBar's plugin folder: ") || !strings.Contains(out, p) {
		t.Errorf("one link too many: doctor says %q, want %s named", out, p)
	}
	// No loop either when the way there is barred before its end.
	if err := os.Chmod(elsewhere, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(elsewhere, 0o755) })
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join(elsewhere, "bar"), p)
	if _, err := os.Lstat(filepath.Join(elsewhere, "tacho.1m.sh")); os.IsPermission(err) { // not as root
		if stderr := write(); !strings.Contains(stderr, p) {
			t.Errorf("one link too many, to a folder out of reach: setup says %q, want %s named", stderr, p)
		}
	}

	*setting = resolved(t.TempDir())
	locked := t.TempDir()
	pluginTree(t, locked, []string{"bar/tacho.5m.sh"})
	symlinkOrSkip(t, filepath.Join(locked, "bar"), filepath.Join(*setting, "ai"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if _, err := os.Stat(filepath.Join(*setting, "ai")); err == nil {
		t.Skip("the folder can still be entered (running as root?)")
	}
	if stderr := write(); !strings.Contains(stderr, filepath.Join(*setting, "ai")) {
		t.Errorf("a link out of reach: setup says %q", stderr)
	}
	// Whatever the link's name, and with a plugin directly there.
	ai, named := filepath.Join(*setting, "ai"), filepath.Join(*setting, "tacho.dir.sh")
	if err := os.Rename(ai, named); err != nil {
		t.Fatal(err)
	}
	pluginTree(t, *setting, []string{"tacho.1m.sh"})
	if stderr := write(); !strings.Contains(stderr, named) {
		t.Errorf("a link out of reach, named like a plugin: setup says %q", stderr)
	}
	if out := doctor(); !strings.Contains(out, "can't read all of SwiftBar's plugin folder: ") || !strings.Contains(out, named) {
		t.Errorf("a link out of reach, named like a plugin: doctor says %q", out)
	}
	if err := os.Remove(filepath.Join(*setting, "tacho.1m.sh")); err != nil {
		t.Fatal(err)
	}
	pluginTree(t, *setting, []string{"b/tacho.1m.sh"})
	if stderr, p := write(), filepath.Join(*setting, "b", "tacho.1m.sh"); !strings.Contains(stderr, p) {
		t.Errorf("a plugin below and a link out of reach: setup says %q, want it to name %s", stderr, p)
	}
}

// Where doctor points to setup for a plugin in a folder below, it says first what
// setup needs, as setup does; a plugin setup has nothing to do with is fine where
// it is (#607).
func TestDoctorOnAPluginBelowSaysToMoveIt(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	orig := resolveExe
	resolveExe = func() string { return "/opt/tools/tacho" }
	t.Cleanup(func() { resolveExe = orig })
	gone := setup.SwiftBarPlugin("/nonexistent-607/tacho")
	own := filepath.Join(t.TempDir(), "gauges.sh")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	const move, relink = "move it into ", "replace it with a link to its file in "
	for _, c := range []struct {
		name    string
		entries []string
		script  string // what the plugins hold
		running string // SWIFTBAR_PLUGIN_PATH
		slash   string // after the folder in the setting
		advice  string
	}{
		{"runs a tacho that is gone", []string{"ai/tacho.1m.sh"}, gone, "", "", move},
		{"found on the PATH", []string{"ai/tacho.1m.sh"}, otherPlugin, "", "", move},
		{"the one running", []string{"ai/tacho.1m.sh"}, gone, "ai/tacho.1m.sh", "", move},
		{"the one running, in a folder with a link to it", []string{"z/tacho.1m.sh", "a -> plugins/z"}, gone, "z/tacho.1m.sh", "", move},
		{"the one running, of several", []string{"ai/tacho.1m.sh", "ai/tacho.5m.sh"}, gone, "ai/tacho.1m.sh", "", ""},
		{"the one running, linked to directly there", []string{"ai/tacho.1m.sh", "tacho.1m.sh -> plugins/ai/tacho.1m.sh"}, gone, "ai/tacho.1m.sh", "", ""},
		{"a link", []string{"ai/run.sh", "ai/tacho.1m.sh -> plugins/ai/run.sh"}, gone, "", "", relink},
		{"directly there", []string{"tacho.1m.sh"}, gone, "", "", ""},
		{"directly there, the setting with a slash", []string{"tacho.1m.sh"}, gone, "", "/", ""},
		{"one of several", []string{"tacho.1m.sh", "ai/tacho.1m.sh"}, gone, "", "", ""},
		{"the user's own", []string{"ai/tacho.1m.sh"}, "#!/bin/bash\necho x\n", "", "", ""},
		{"fine", []string{"ai/tacho.1m.sh"}, setup.SwiftBarPlugin(own), "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "fine" && runtime.GOOS == "windows" {
				t.Skip("no POSIX path to run there")
			}
			dir := filepath.Join(t.TempDir(), "plugins")
			pluginTree(t, dir, c.entries)
			for name := range fileContents(t, dir) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(c.script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			*setting = dir + c.slash
			if c.running != "" {
				t.Setenv("SWIFTBAR_PLUGIN_PATH", filepath.Join(dir, filepath.FromSlash(c.running)))
			}
			doctor := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
			if c.advice == "" {
				if strings.Contains(doctor, move) || strings.Contains(doctor, relink) {
					t.Errorf("doctor: %q; want no advice to move it", doctor)
				}
				if c.running == "" && strings.Contains(doctor, "note:     first ") {
					t.Errorf("doctor: %q; want nothing said of several plugins twice", doctor)
				}
				return
			}
			if !strings.Contains(doctor, "    note:     first "+c.advice+dir+" itself, or remove it") {
				t.Errorf("doctor: %q; want %q", doctor, c.advice)
			}
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { runSetup([]string{"swiftbar", "--write"}) })
			})
			if !strings.Contains(stderr, c.advice+dir+" itself, or remove it") {
				t.Errorf("setup: %q; want the same advice as doctor", stderr)
			}
		})
	}
}

// What setup stops on in its folder is said with whichever plugin doctor finds,
// the one running or one in another folder, and those are still looked for: they
// may well be what is wrong (#607).
func TestDoctorSaysWhatStopsSetupWithAnyPlugin(t *testing.T) {
	const (
		unread   = "warning: can't read all of SwiftBar's plugin folder: "
		dead     = " is a symlink whose target can't be resolved; fix or remove it"
		several  = "    note:     first leave one tacho plugin in "
		below    = "    note:     first see to "
		apart    = "    note:     that writes only in "
		stopping = "(`tacho setup swiftbar --write` stops until then)"
	)
	gone := setup.SwiftBarPlugin("/nonexistent-607/tacho")
	for _, c := range []struct {
		name    string
		entries []string // in SwiftBar's folder
		mode    os.FileMode
		locked  string // the folder that mode is given to
		running string // SWIFTBAR_PLUGIN_PATH
		says    string // of what stops setup, or that it isn't for this plugin
		stops   bool   // setup
		cased   bool   // only where the case of a name doesn't count
	}{
		{"nothing stops it, the one running", []string{"tacho.1m.sh"}, 0, "", "plugins/tacho.1m.sh", "", false, false},
		{"nothing stops it, one of xbar's", []string{"other.1m.sh"}, 0, "", "", apart, false, false},
		{"nothing stops it, the one running linked to directly", []string{"tacho.1m.sh -> other/tacho.1m.sh"}, 0, "", "other/tacho.1m.sh", "", false, false},
		{"nothing stops it, the one running linked to directly from a folder unread", []string{"tacho.1m.sh -> OTHER/TACHO.1M.SH"}, 0o300, "../other", "other/tacho.1m.sh", "", false, true},
		{"nothing stops it, one of xbar's linked to by another name", []string{"Tacho.30s.sh -> xbar/tacho.1m.sh"}, 0, "", "xbar", "", false, true},
		{"a folder unread, the one running", []string{"tacho.1m.sh", "ai/other.1m.sh"}, 0o300, "ai", "plugins/tacho.1m.sh", unread, true, false},
		{"a folder unread, one of xbar's", []string{"ai/other.1m.sh"}, 0o300, "ai", "", unread + apart, true, false},
		{"the plugin folder unread, one of xbar's", []string{"other.1m.sh"}, 0o300, ".", "", unread + apart, true, false},
		{"a dead link, one of xbar's", []string{"tacho.1m.sh -> gone"}, 0, "", "", dead + apart, true, false},
		{"a dead link below, one of xbar's", []string{"ai/tacho.1m.sh -> gone"}, 0, "", "", dead + apart, true, false},
		{"a dead link, the one running from another folder", []string{"tacho.1m.sh -> gone"}, 0, "", "other/tacho.1m.sh", dead + apart, true, false},
		{"one of several, running", []string{"tacho.1m.sh", "ai/tacho.5m.sh"}, 0, "", "plugins/tacho.1m.sh", several, true, false},
		{"one below, the one running from another folder", []string{"ai/tacho.1m.sh"}, 0, "", "other/tacho.1m.sh", apart, true, false},
		{"a link to it below, the one running from another folder", []string{"ai/tacho.1m.sh -> other/tacho.1m.sh"}, 0, "", "other/tacho.1m.sh", below, true, false},
		{"several, one of xbar's running", []string{"a/tacho.1m.sh", "b/tacho.5m.sh"}, 0, "", "xbar", apart, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.locked != "" && runtime.GOOS == "windows" {
				t.Skip("directory permission bits don't block listing there")
			}
			home, setting := isolateSwiftBar(t)
			t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
			orig := resolveExe
			resolveExe = func() string { return "/opt/tools/tacho" }
			t.Cleanup(func() { resolveExe = orig })
			root := resolved(t.TempDir())
			*setting = filepath.Join(root, "plugins")
			xbar := filepath.Join(home, "Library", "Application Support", "xbar", "plugins")
			pluginTree(t, root, []string{"other/tacho.1m.sh"})
			if _, err := os.Stat(filepath.Join(root, "OTHER")); c.cased && err != nil {
				t.Skip("the case of a name counts here")
			}
			pluginTree(t, xbar, []string{"tacho.1m.sh"})
			symlinkOrSkip(t, xbar, filepath.Join(root, "xbar"))
			pluginTree(t, *setting, c.entries)
			for _, dir := range []string{root, xbar} {
				for name := range fileContents(t, dir) {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(gone), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			plugin := filepath.Join(xbar, "tacho.1m.sh")
			switch c.running {
			case "":
			case "xbar":
				t.Setenv("SWIFTBAR_PLUGIN_PATH", plugin)
			default:
				plugin = filepath.Join(root, filepath.FromSlash(c.running))
				t.Setenv("SWIFTBAR_PLUGIN_PATH", plugin)
			}
			if c.locked != "" {
				locked := filepath.Join(*setting, c.locked)
				if err := os.Chmod(locked, c.mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(locked, 0o755) })
				if _, err := os.ReadDir(locked); err == nil {
					t.Skip("the folder stays listable (running as root?)")
				}
			}

			doctor := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
			if !strings.Contains(doctor, "plugin found ("+plugin+")\n    warning:  ") {
				t.Errorf("doctor: %q; want %s found, and its tacho missing", doctor, plugin)
			}
			for _, what := range []string{unread, dead, several, below, apart} {
				if strings.Contains(doctor, what) != strings.Contains(c.says, what) {
					t.Errorf("doctor: %q; want %q of what stops setup", doctor, c.says)
				}
			}
			if at := filepath.Join(*setting, "ai", "tacho.1m.sh"); c.says == below && !strings.Contains(doctor, below+at+": replace it with a link to its file in "+*setting+" itself, or remove it") {
				t.Errorf("doctor: %q; want %s to be made anew", doctor, at)
			}
			if strings.Contains(doctor, stopping) != (strings.Contains(c.says, unread) || strings.Contains(c.says, dead)) {
				t.Errorf("doctor: %q; does it say that setup stops?", doctor)
			}
			var code int
			stderr := capture(t, &os.Stderr, func() {
				capture(t, &os.Stdout, func() { code = runSetup([]string{"swiftbar", "--write"}) })
			})
			if (code != 0) != c.stops {
				t.Errorf("setup: exit %d (%q), want it to stop: %v", code, stderr, c.stops)
			}
			b, err := os.ReadFile(plugin)
			if err != nil || strings.Contains(c.says, apart) && string(b) != gone {
				t.Errorf("setup: %s holds %q (%v), and doctor says setup leaves it", plugin, b, err)
			}
		})
	}
}

// The folder SwiftBar gives can be the one doctor runs in, and its path then
// leaves the files no folder (#607).
func TestDoctorInThePluginFolder(t *testing.T) {
	_, setting := isolateSwiftBar(t)
	*setting = resolved(t.TempDir())
	pluginTree(t, *setting, []string{"tacho.1m.sh"})
	if err := os.Mkdir(filepath.Join(*setting, "ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join("..", "tacho.1m.sh"), filepath.Join(*setting, "ai", "tacho.1m.sh"))
	t.Chdir(*setting)
	t.Setenv("SWIFTBAR_PLUGINS_PATH", ".")
	out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	if strings.Count(out, "plugin found (") != 1 || strings.Contains(out, "multiple") || strings.Contains(out, "    note:     that writes only in ") {
		t.Errorf("doctor: %q, want the one plugin, which setup writes", out)
	}
}

// pluginsFound is what doctor finds with SwiftBar's folder set to dir.
func pluginsFound(dir string) []string {
	found, _ := scanPluginDir(dir, true)
	_, plugins := findSwiftBarPlugins(dir, found)
	return plugins
}

// xbar runs only the plugins directly in its folder, so one below it isn't found
// there, unless the folder is one SwiftBar uses (#607).
func TestWhoseSubfoldersAreSearched(t *testing.T) {
	home, setting := isolateSwiftBar(t)
	xbar := filepath.Join(home, "Library", "Application Support", "xbar", "plugins")
	pluginTree(t, xbar, []string{"ai/tacho.1m.sh"})
	if plugins := pluginsFound(*setting); len(plugins) != 0 {
		t.Errorf("found %q in xbar's folder, which it doesn't run", plugins)
	}
	*setting = xbar
	if plugins := pluginsFound(*setting); !slices.Equal(plugins, []string{filepath.Join(xbar, "ai", "tacho.1m.sh")}) {
		t.Errorf("found %q in SwiftBar's folder, want the one in ai", plugins)
	}
	*setting = ""
	swiftBar := filepath.Join(home, "Library", "Application Support", "SwiftBar", "Plugins")
	pluginTree(t, swiftBar, []string{"ai/tacho.5m.sh"})
	if plugins := pluginsFound(*setting); !slices.Equal(plugins, []string{filepath.Join(swiftBar, "ai", "tacho.5m.sh")}) {
		t.Errorf("found %q in SwiftBar's default folder, want the one in ai", plugins)
	}
	given := t.TempDir()
	pluginTree(t, given, []string{"ai/tacho.10s.sh"})
	t.Setenv("SWIFTBAR_PLUGINS_PATH", given)
	if plugins := pluginsFound(*setting); !slices.Equal(plugins, []string{filepath.Join(given, "ai", "tacho.10s.sh")}) {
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

// The setting can go through a link and back out of it. setup writes where that
// leads, which isn't where the path without the link and the ".." does (#607).
func TestSwiftBarFolderThroughALink(t *testing.T) {
	for _, installed := range []bool{false, true} {
		_, setting := isolateSwiftBar(t)
		t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
		orig := resolveExe
		resolveExe = func() string { return "/opt/tools/tacho" }
		t.Cleanup(func() { resolveExe = orig })
		root := resolved(t.TempDir())
		pluginTree(t, root, []string{"p/plugins/", "q/plugins/", "q/sub/"})
		symlinkOrSkip(t, filepath.Join(root, "q", "sub"), filepath.Join(root, "p", "link"))
		want := map[string]string{"q/plugins/tacho.30s.sh": setup.SwiftBarPlugin("/opt/tools/tacho")}
		if installed {
			pluginTree(t, root, []string{"q/plugins/tacho.1m.sh"})
			want = map[string]string{"q/plugins/tacho.1m.sh": setup.SwiftBarPlugin("/opt/tools/tacho")}
		}
		*setting = filepath.Join(root, "p", "link") + filepath.FromSlash("/../plugins")
		if _, err := os.Stat(filepath.Join(root, "p", "link") + filepath.FromSlash("/../sub")); err != nil {
			t.Skip("the system drops the link along with the ..") // Windows
		}
		capture(t, &os.Stdout, func() { runSetup([]string{"swiftbar", "--write"}) })
		if got := fileContents(t, root); !maps.Equal(got, want) {
			t.Errorf("setup: %q, want %q", got, want)
		}
		doctor := func() string { return capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") }) }
		if out := doctor(); !strings.Contains(out, "plugin found ("+filepath.Join(root, "q", "plugins", "tacho.")) {
			t.Errorf("doctor: %q, want the plugin setup wrote", out)
		}

		// The plugin running is given by such a path as well.
		for name := range want {
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
		pluginTree(t, root, []string{"q/plugins/ai/tacho.1m.sh"})
		t.Setenv("SWIFTBAR_PLUGIN_PATH", *setting+filepath.FromSlash("/ai/tacho.1m.sh"))
		if out := doctor(); !strings.Contains(out, "note:     first move it into "+filepath.Join(root, "q", "plugins")+" itself") {
			t.Errorf("doctor: %q, want it to say to move the plugin first", out)
		}

		// A link that can't be gone through is no way to the folder behind it.
		sub := filepath.Join(root, "q", "sub")
		if err := os.Chmod(sub, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(sub, 0o755) })
		if _, err := os.Stat(*setting); err == nil {
			continue // running as root?
		}
		if err := os.RemoveAll(filepath.Join(root, "q", "plugins", "ai")); err != nil {
			t.Fatal(err)
		}
		capture(t, &os.Stderr, func() { runSetup([]string{"swiftbar", "--write"}) })
		if _, err := os.Lstat(filepath.Join(root, "q", "plugins", "tacho.30s.sh")); !os.IsNotExist(err) {
			t.Errorf("setup wrote through a link the system doesn't follow: %v", err)
		}
	}
}

// With no plugin folder set there is nothing for setup to stop on, and doctor
// doesn't go through the directory it runs in instead (#607).
func TestDoctorWithoutAPluginFolder(t *testing.T) {
	home, _ := isolateSwiftBar(t)
	xbar := filepath.Join(home, "Library", "Application Support", "xbar", "plugins")
	pluginTree(t, xbar, []string{"tacho.1m.sh"})
	here := t.TempDir()
	symlinkOrSkip(t, "gone", filepath.Join(here, "tacho.5m.sh"))
	pluginTree(t, here, []string{"tacho.30s.sh"})
	t.Chdir(here)
	out := capture(t, &os.Stdout, func() { reportSwiftBarPlugin("") })
	if !strings.Contains(out, "plugin found ("+xbar) || !strings.Contains(out, "tacho setup swiftbar --write") || strings.Contains(out, "first ") ||
		strings.Contains(out, "that writes only in") || strings.Contains(out, "can't be resolved") {
		t.Errorf("doctor: %q, want it to point to setup and say no more of it", out)
	}
	if found, _ := scanPluginDir("", true); len(found.plugins) > 0 {
		t.Errorf("no folder: found %q in the one doctor runs in", found.plugins)
	}
}
