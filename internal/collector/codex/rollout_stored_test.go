package codex

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
	"github.com/kosako/tachograph/internal/zst/zsttest"
)

const (
	storedID = "019e5933-2289-7e72-88fd-cccccccccccc"
	revertID = "019e5933-2289-7e72-88fd-eeeeeeeeeeee" // of a rollout, not of its thread
)

// ListAllRollouts lists the compressed and the archived rollouts along with
// the plain ones, each rollout once; ListRollouts, which the session and the
// limits are picked from, only the plain ones in the day directories (#583).
func TestListAllRollouts(t *testing.T) {
	root := t.TempDir()
	sessions, archived := SessionsDir(root), ArchivedDir(root)
	d23 := filepath.Join(sessions, "2026", "05", "23")
	d24 := filepath.Join(sessions, "2026", "05", "24")
	mkdirs(t, d23, d24, filepath.Join(archived, "dir.jsonl"), filepath.Join(d23, "dir.jsonl.zst"))
	dir := RolloutFile{Path: filepath.Join(d23, "dir.jsonl.zst"), Day: d23} // known for one only when looked at
	mod := func(hour int) time.Time { return time.Date(2026, 5, 24, hour, 0, 0, 0, time.UTC) }
	add := func(dir, name string, hour int) RolloutFile {
		day := dir
		if dir == archived {
			day = ""
		}
		writeRollout(t, dir, name, "{}", mod(hour))
		return RolloutFile{Path: filepath.Join(dir, name), Day: day, Mod: mod(hour)}
	}
	from := func(day string, f RolloutFile) RolloutFile { f.Day = day; return f }

	plain := add(d23, "rollout-2026-05-23T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl", 1)
	compressed := add(d23, "rollout-2026-05-23T10-00-00-019e5933-2289-7e72-88fd-bbbbbbbbbbbb.jsonl.zst", 2)
	both := add(d24, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-cccccccccccc.jsonl", 3)
	add(d24, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-cccccccccccc.jsonl.zst", 4)
	put := from(d23, add(archived, "rollout-2026-05-23T10-00-00-019e5933-2289-7e72-88fd-dddddddddddd.jsonl", 5))
	putCompressed := from(d24, add(archived, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-eeeeeeeeeeee.jsonl.zst", 6))
	// One in both directories: the one of the day directory, or the plain one.
	stays := add(d24, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-ffffffffffff.jsonl", 8)
	add(archived, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-ffffffffffff.jsonl", 9)
	add(d24, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-999999999999.jsonl.zst", 10)
	plainOne := from(d24, add(archived, "rollout-2026-05-24T10-00-00-019e5933-2289-7e72-88fd-999999999999.jsonl", 11))
	twoIDs := from(d23, add(archived, "rollout-2026-05-23T10-00-00-"+storedID+"_"+revertID+".jsonl", 12))
	// What Codex leaves while it works on one, and what isn't a rollout.
	add(d24, "rollout-compress-locked-1.tmp", 12)
	add(d24, ".rollout-materialize-1", 12)
	add(d24, "notes.zst", 12)
	add(archived, "notes.txt", 12)
	for _, name := range notRollouts {
		add(archived, name, 12)
	}

	for _, statCompressed := range []bool{true, false} {
		files, err := ListAllRollouts(root, statCompressed)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]RolloutFile{}
		for _, f := range files {
			got[f.Path] = f
		}
		want := []RolloutFile{plain, compressed, both, put, putCompressed, stays, plainOne, twoIDs}
		if !statCompressed {
			want = append(want, dir)
		}
		if len(files) != len(want) {
			t.Errorf("statCompressed %v: %d rollouts, want %d: %v", statCompressed, len(files), len(want), files)
		}
		for _, w := range want {
			if w.Compressed() && !statCompressed {
				w.Mod = time.Time{}
			}
			if g, ok := got[w.Path]; !ok || g.Day != w.Day || !g.Mod.Equal(w.Mod) {
				t.Errorf("statCompressed %v: %v, want %v", statCompressed, g, w)
			}
		}
	}

	files, err := ListRollouts(sessions)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[0].Path != plain.Path || files[1].Path != both.Path || files[2].Path != stays.Path {
		t.Errorf("ListRollouts = %v, want the plain ones of the day directories", files)
	}
}

// The archive counts without a sessions directory beside it, and a failure to
// list it is told apart from its absence.
func TestListAllRolloutsArchiveAlone(t *testing.T) {
	root := t.TempDir()
	if files, err := ListAllRollouts(root, true); len(files) != 0 || err != nil {
		t.Errorf("nothing there: %v, %v, want no rollouts", files, err)
	}
	mkdirs(t, ArchivedDir(root))
	writeRollout(t, ArchivedDir(root), "rollout-2026-05-23T10-00-00-019e5933-2289-7e72-88fd-aaaaaaaaaaaa.jsonl", "{}", time.Now())
	if files, err := ListAllRollouts(root, true); len(files) != 1 || err != nil {
		t.Errorf("only the archive: %v, %v, want 1 rollout", files, err)
	}
	denyArchive(t)
	if _, err := ListAllRollouts(root, true); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("an archive that can't be listed: err = %v, want the permission error", err)
	}
}

// With something else in the place of either directory, what Codex left isn't
// known: it is neither absent nor there with no session to show.
func TestCollectErrorWhenADirectoryIsUnlistable(t *testing.T) {
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	for _, dir := range []func(string) string{SessionsDir, ArchivedDir} {
		for what, put := range map[string]func(string) error{
			"a file":          func(path string) error { return os.WriteFile(path, nil, 0o644) },
			"a dangling link": func(path string) error { return os.Symlink(path+"-gone", path) },
			"a pipe":          mkfifo,
		} {
			root := t.TempDir()
			if err := put(dir(root)); err != nil {
				cantPut(t, what, err)
				continue
			}
			if dir(root) == SessionsDir(root) {
				mkdirs(t, ArchivedDir(root))
				writeRollout(t, ArchivedDir(root), name, "{}", time.Now())
			}
			if got := Collect(Options{Root: root}); got.Error == nil || got.Error.Code != "read_error" {
				t.Errorf("%s at %s: %+v, want a read_error", what, filepath.Base(dir(root)), got)
			}
		}
	}
}

// The two directories of rollouts are listed through a link; a link below them
// is skipped wherever it leads, and is no failure.
func TestListAllRolloutsLinks(t *testing.T) {
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	const other = "rollout-2026-05-24T10-00-00-" + revertID + ".jsonl"
	for _, c := range []struct {
		link, rest string // the rollout is at rest under where link leads
		want       int
	}{
		{"sessions", "2026/05/23", 2},
		{"archived_sessions", "", 2},
		{"sessions/2026", "05/23", 1},
		{"sessions/2026/05", "23", 1},
		{"sessions/2026/05/23", "", 1},
	} {
		for _, leads := range []bool{true, false} {
			if !leads && c.want == 2 {
				continue // a failure: TestCollectErrorWhenADirectoryIsUnlistable
			}
			root, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "elsewhere")
			beside := ArchivedDir(root)
			if c.link == "archived_sessions" {
				beside = filepath.Join(SessionsDir(root), "2026", "05", "24")
			}
			link := filepath.Join(root, filepath.FromSlash(c.link))
			mkdirs(t, beside, filepath.Dir(link))
			writeRollout(t, beside, other, "{}", time.Now())
			if leads {
				in := filepath.Join(elsewhere, filepath.FromSlash(c.rest))
				mkdirs(t, in)
				writeRollout(t, in, name, "{}", time.Now())
			}
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Skip("no symlinks:", err)
			}
			if files, err := ListAllRollouts(root, true); len(files) != c.want || err != nil {
				t.Errorf("%s a link (leading somewhere: %v): %v, %v, want %d rollouts", c.link, leads, files, err, c.want)
			}
		}
	}
}

// A directory Codex makes just as it is looked for is listed, not taken for
// something else in its place.
func TestListAllRolloutsWhileADirectoryIsMade(t *testing.T) {
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	for _, dir := range []func(string) string{SessionsDir, ArchivedDir} {
		root := t.TempDir()
		in := ArchivedDir(root)
		if dir(root) == SessionsDir(root) {
			in = filepath.Join(SessionsDir(root), "2026", "05", "23")
		}
		hookDirs(t, func(path string, list func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error) {
			entries, err := list(path)
			if path == dir(root) && err != nil {
				mkdirs(t, in)
				writeRollout(t, in, name, "{}", time.Now())
			}
			return entries, err
		})
		if files, err := ListAllRollouts(root, true); len(files) != 1 || err != nil {
			t.Errorf("%s made meanwhile: %v, %v, want its rollout", filepath.Base(dir(root)), files, err)
		}
	}
}

// A rollout that goes into the archive or comes out of it while the
// directories are listed is in one of the lists all the same.
func TestListAllRolloutsWhileArchiving(t *testing.T) {
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	for _, c := range []struct {
		what   string
		into   bool // the archive, or out of it
		listed bool // the day directory was, before the move
	}{
		{"archived before its day is listed", true, false},
		{"archived after", true, true},
		{"put back before its day is listed", false, false},
		{"put back after", false, true},
	} {
		root := t.TempDir()
		day := filepath.Join(SessionsDir(root), "2026", "05", "23")
		mkdirs(t, day, ArchivedDir(root))
		from, to := ArchivedDir(root), day
		if c.into {
			from, to = to, from
		}
		writeRollout(t, from, name, "{}", time.Now())
		hookDirs(t, func(dir string, list func(string) ([]os.DirEntry, error)) (entries []os.DirEntry, err error) {
			if dir == day && c.listed {
				entries, err = list(dir)
			}
			if dir == day {
				if err := os.Rename(filepath.Join(from, name), filepath.Join(to, name)); err != nil {
					t.Error(err)
				}
			}
			if dir != day || !c.listed {
				entries, err = list(dir)
			}
			return entries, err
		})
		files, err := ListAllRollouts(root, true)
		if err != nil || len(files) != 1 || files[0].Day != day || files[0].Mod.IsZero() {
			t.Errorf("%s: %v, %v, want the rollout once, of %s", c.what, files, err, day)
			continue
		}
		f, err := files[0].Open()
		if err != nil {
			t.Errorf("%s: %v", c.what, err)
			continue
		}
		f.Close()
	}
}

// listRollouts is what lists a directory of rollouts, before a test hooks it.
var listRollouts = readRollouts

// hookDirs puts hook in the place of what lists the directories, which it is
// given as list.
func hookDirs(t *testing.T, hook func(dir string, list func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error)) {
	t.Helper()
	prevDir, prevRollouts := readDir, readRollouts
	t.Cleanup(func() { readDir, readRollouts = prevDir, prevRollouts })
	readDir = func(dir string) ([]os.DirEntry, error) { return hook(dir, os.ReadDir) }
	readRollouts = func(dir string) ([]os.DirEntry, error) { return hook(dir, listRollouts) }
}

// denyArchive makes listing archived_sessions fail for the test's time.
func denyArchive(t *testing.T) {
	t.Helper()
	hookDirs(t, func(dir string, list func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "archived_sessions" {
			return nil, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrPermission}
		}
		return list(dir)
	})
}

// Wherever a rollout was listed, it is found where Codex has put it since,
// and read as the same text and with the same mtime.
func TestRolloutFileFoundWhereItMoved(t *testing.T) {
	const name, text = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl", "a\nb\n"
	mod := time.Date(2026, 5, 23, 12, 0, 0, 0, time.UTC)
	for from := range 4 {
		for to := range 4 {
			root := t.TempDir()
			day := filepath.Join(SessionsDir(root), "2026", "05", "23")
			mkdirs(t, day, ArchivedDir(root))
			paths := []string{
				filepath.Join(day, name), filepath.Join(day, name+".zst"),
				filepath.Join(ArchivedDir(root), name), filepath.Join(ArchivedDir(root), name+".zst"),
			}
			content := text
			if filepath.Ext(paths[to]) == ".zst" {
				content = string(zsttest.Frame([]byte(text)))
			}
			if err := os.WriteFile(paths[to], []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(paths[to], mod, mod); err != nil {
				t.Fatal(err)
			}
			f := RolloutFile{Path: paths[from], Day: day}
			if info, err := f.Stat(); err != nil || !info.ModTime().Equal(mod) {
				t.Errorf("listed at %s, now %s: Stat = %v, %v", paths[from], paths[to], info, err)
			}
			r, err := f.Open()
			if err != nil {
				t.Errorf("listed at %s, now %s: %v", paths[from], paths[to], err)
				continue
			}
			got, err := io.ReadAll(r)
			if cerr := r.Close(); err != nil || cerr != nil || string(got) != text {
				t.Errorf("listed at %s, now %s: read %q, %v, %v", paths[from], paths[to], got, err, cerr)
			}
			if f.Name() != paths[0] {
				t.Errorf("Name of %s = %s, want %s", paths[from], f.Name(), paths[0])
			}
		}
	}
	gone := RolloutFile{Path: filepath.Join(t.TempDir(), "2026", "05", "23", name+".zst")}
	gone.Day = filepath.Dir(gone.Path)
	var pathErr *fs.PathError
	if _, err := gone.Open(); !errors.Is(err, fs.ErrNotExist) || !errors.As(err, &pathErr) || pathErr.Path != gone.Path {
		t.Errorf("gone: %v, want not found at the listed path", err)
	}
	if _, err := gone.Stat(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("gone: %v, want not found", err)
	}
}

// notRollouts are names Codex doesn't take for a rollout's, and so doesn't
// archive: it wants a start time and the thread's id, with or without the
// rollout's own after it.
var notRollouts = []string{
	"other.jsonl",
	"rollout-2026-05-23Tbackup.jsonl",
	"rollout-2026-05-23T10-00-00.jsonl",
	"rollout-2026-05-23T10-00-00-.jsonl",
	"rollout-2026-05-23T10-00-00-a.jsonl",
	"rollout-2026-05-23T10-00-00_" + storedID + ".jsonl",
	"rollout-2026-05-23T10-00-00-copy-" + storedID + ".jsonl",
	"rollout-2026-05-23T10-00-00-" + storedID + "_a.jsonl",
	"rollout-2026-05-23T25-00-00-" + storedID + ".jsonl",
	"rollout-2026-13-23T10-00-00-" + storedID + ".jsonl",
	"2026-05-23T10-00-00-" + storedID + ".jsonl",
	"copy-rollout-2026-05-23T10-00-00-" + storedID + ".jsonl",
}

// A file whose name doesn't tell its day directory isn't one Codex archives:
// one of that name in the archive is another file.
func TestRolloutFileNotArchived(t *testing.T) {
	for _, name := range append([]string{
		"rollout-2026-05-22T10-00-00-" + storedID + ".jsonl", // of another day
	}, notRollouts...) {
		root := t.TempDir()
		day := filepath.Join(SessionsDir(root), "2026", "05", "23")
		mkdirs(t, day, ArchivedDir(root))
		writeRollout(t, ArchivedDir(root), name, "another", time.Now())
		f := RolloutFile{Path: filepath.Join(day, name), Day: day}
		if r, err := f.Open(); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: opened %v, %v, want not found", name, r, err)
		}
		if info, err := f.Stat(); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, %v, want not found", name, info, err)
		}
	}
}

// The last plain rollout archived between being listed and read leaves Codex
// as it is with every rollout archived: there, with no session to show. A
// rollout that was never readable is a failure all the same.
func TestCollectWhenTheLastRolloutIsArchivedMeanwhile(t *testing.T) {
	root := t.TempDir()
	day := filepath.Join(SessionsDir(root), "2026", "05", "23")
	mkdirs(t, day, ArchivedDir(root))
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	writeRollout(t, day, name, "{}", time.Now())
	hookDirs(t, func(dir string, list func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error) {
		entries, err := list(dir)
		if dir == day && len(entries) > 0 {
			if err := os.Rename(filepath.Join(day, name), filepath.Join(ArchivedDir(root), name)); err != nil {
				t.Error(err)
			}
		}
		return entries, err
	})
	if got := Collect(Options{Root: root}); !got.Available || got.Error != nil || got.Session != nil {
		t.Errorf("available %v, error %v, session %v, want available without either", got.Available, got.Error, got.Session)
	}
}

// However many compressed rollouts have piled up, nothing but their names is
// asked for unless statCompressed says so: not by what lists the directories
// either, on any file system.
func TestListAllRolloutsAsksNoCompressedMtime(t *testing.T) {
	root := t.TempDir()
	day := filepath.Join(SessionsDir(root), "2026", "05", "23")
	mkdirs(t, day, ArchivedDir(root))
	const n = 20
	for i := range n {
		dir := day
		if i%2 == 0 {
			dir = ArchivedDir(root)
		}
		writeRollout(t, dir, fmt.Sprintf("rollout-2026-05-23T10-00-00-019e5933-2289-7e72-88fd-%012d.jsonl.zst", i), "", time.Now())
	}
	writeRollout(t, day, "rollout-2026-05-23T10-00-00-plain.jsonl", "{}", time.Now())
	asked := 0
	hookDirs(t, func(dir string, list func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error) {
		entries, err := list(dir)
		for i, e := range entries {
			if _, ok := e.(nameEntry); !ok && filepath.Ext(e.Name()) == ".zst" && runtime.GOOS != "windows" {
				t.Errorf("%s was listed with more than its name", e.Name())
			}
			entries[i] = countedEntry{e, &asked}
		}
		return entries, err
	})
	for statCompressed, want := range map[bool]int{false: 0, true: n} {
		asked = 0
		files, err := ListAllRollouts(root, statCompressed)
		if err != nil || len(files) != n+1 || asked != want {
			t.Errorf("statCompressed %v: %d rollouts, %v, asked about %d compressed ones, want %d", statCompressed, len(files), err, asked, want)
		}
	}
	asked = 0
	if files, err := ListRollouts(SessionsDir(root)); err != nil || len(files) != 1 || asked != 0 {
		t.Errorf("ListRollouts: %d rollouts, %v, asked about %d compressed ones, want none", len(files), err, asked)
	}
}

// countedEntry counts how often a compressed rollout is asked about.
type countedEntry struct {
	os.DirEntry
	asked *int
}

func (e countedEntry) count() os.DirEntry {
	if filepath.Ext(e.Name()) == ".zst" {
		*e.asked++
	}
	return e.DirEntry
}

func (e countedEntry) Info() (fs.FileInfo, error) { return e.count().Info() }
func (e countedEntry) IsDir() bool                { return e.count().IsDir() }
func (e countedEntry) Type() fs.FileMode          { return e.count().Type() }

// oddities are what can be at the path of a rollout besides a file, and what
// that makes of it: a directory is passed over, a link to a file is one, and
// the rest can't be read.
var oddities = []struct {
	name string
	put  func(path string) error
	is   string
}{
	{"a directory", func(path string) error { return os.Mkdir(path, 0o755) }, "passed over"},
	{"a link to a file", func(path string) error {
		if err := os.WriteFile(path+"-target", stored(path), 0o644); err != nil {
			return err
		}
		return os.Symlink(path+"-target", path)
	}, "read"},
	{"a link that leads nowhere", func(path string) error { return os.Symlink(path+"-gone", path) }, "unreadable"},
	{"a link to a directory", func(path string) error { return os.Symlink(filepath.Dir(path), path) }, "unreadable"},
	{"a pipe", mkfifo, "unreadable"},
}

// stored is the content of the rollout at path, which tells the path.
func stored(path string) []byte {
	if filepath.Ext(path) == ".zst" {
		return zsttest.Frame([]byte(path))
	}
	return []byte(path)
}

// cantPut lets a test go on without what: a link needs privileges on Windows,
// which has no pipes there at all.
func cantPut(t *testing.T, what string, err error) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Fatalf("%s: %v", what, err)
	}
	t.Logf("no %s: %v", what, err)
}

func mkfifo(path string) error {
	if runtime.GOOS == "windows" {
		return errors.ErrUnsupported
	}
	return exec.Command("mkfifo", path).Run()
}

// Wherever a rollout was listed and whatever is by now at the places it can be
// at, the plain file is the one read, as it is the one listed. What is there
// without being readable isn't taken for its absence, nor waited on.
func TestRolloutFileWhateverIsThere(t *testing.T) {
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	for _, odd := range oddities {
		if err := odd.put(filepath.Join(t.TempDir(), "x")); err != nil {
			cantPut(t, odd.name, err)
			continue
		}
		for n := range 3 * 3 * 3 * 3 { // each place has nothing, a file, or the oddity
			root := t.TempDir()
			day := filepath.Join(SessionsDir(root), "2026", "05", "23")
			mkdirs(t, day, ArchivedDir(root))
			places := []string{
				filepath.Join(day, name),
				filepath.Join(ArchivedDir(root), name),
				filepath.Join(day, name+".zst"),
				filepath.Join(ArchivedDir(root), name+".zst"),
			}
			at, is := "", "gone" // the first place that isn't passed over
			for i, path := range places {
				var err error
				here := "passed over"
				switch n / []int{1, 3, 9, 27}[i] % 3 {
				case 1:
					here, err = "read", os.WriteFile(path, stored(path), 0o644)
				case 2:
					here, err = odd.is, odd.put(path)
				}
				if err != nil {
					t.Fatal(err)
				}
				if at == "" && here != "passed over" {
					at, is = path, here
				}
			}
			for i, listed := range places {
				is := is
				if is == "gone" && odd.is == "passed over" && n/[]int{1, 3, 9, 27}[i]%3 == 2 {
					is = "no rollout"
				}
				f := RolloutFile{Path: listed, Day: day}
				_, statErr := f.Stat()
				r, openErr := f.Open()
				var got []byte
				if openErr == nil {
					got, openErr = io.ReadAll(r)
					r.Close()
				}
				for call, err := range map[string]error{"Stat": statErr, "Open": openErr} {
					gone, none := errors.Is(err, fs.ErrNotExist), errors.Is(err, ErrNoRollout)
					var ok bool
					switch is {
					case "read":
						ok = err == nil
					case "unreadable":
						ok = err != nil && !gone && !none
					case "gone":
						ok = gone
					case "no rollout":
						ok = none
					}
					if !ok {
						t.Errorf("%s, case %d, listed at %d: %s: %v, want %s", odd.name, n, i, call, err, is)
					}
				}
				if is == "read" && string(got) != at {
					t.Errorf("%s, case %d, listed at %d: read %q, want %s", odd.name, n, i, got, at)
				}
			}
		}
	}
}

// What the listing passes over on the way to an archived rollout's day
// directory holds no rollout, whatever it is: the archived one is read, not a
// copy of it behind a link. In a day directory of Codex's own it is the plain
// file that was taken out of the archive (#640).
func TestRolloutFileBehindWhatIsPassedOver(t *testing.T) {
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	levels := []string{"2026", "2026/05", "2026/05/23"}
	for _, c := range []struct {
		what string
		put  func(path, elsewhere string) error
		read bool // the copy, in Codex's own directory
	}{
		{"a directory", func(path, elsewhere string) error { return os.Rename(elsewhere, path) }, true},
		{"a link to a directory", func(path, elsewhere string) error { return os.Symlink(elsewhere, path) }, false},
		{"a link that leads nowhere", func(path, elsewhere string) error { return os.Symlink(elsewhere+"-gone", path) }, false},
		{"a link to itself", func(path, _ string) error { return os.Symlink(path, path) }, false},
		{"a link to a file", func(path, elsewhere string) error {
			if err := os.WriteFile(elsewhere+"-file", nil, 0o644); err != nil {
				return err
			}
			return os.Symlink(elsewhere+"-file", path)
		}, false},
		{"a file", func(path, _ string) error { return os.WriteFile(path, nil, 0o644) }, false},
		{"a pipe", func(path, _ string) error { return mkfifo(path) }, false},
	} {
		if err := c.put(filepath.Join(t.TempDir(), "x"), t.TempDir()); err != nil {
			cantPut(t, c.what, err)
			continue
		}
		for i, level := range levels {
			for _, copied := range []string{"", name, name + ".zst"} {
				for _, listed := range []string{name, name + ".zst"} {
					root, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "elsewhere")
					at := filepath.Join(SessionsDir(root), filepath.FromSlash(level))
					in := filepath.Join(elsewhere, filepath.FromSlash([]string{"05/23", "23", ""}[i]))
					mkdirs(t, filepath.Dir(at), in, ArchivedDir(root))
					archived := filepath.Join(ArchivedDir(root), listed)
					if err := os.WriteFile(archived, stored(archived), 0o644); err != nil {
						t.Fatal(err)
					}
					day := filepath.Join(SessionsDir(root), "2026", "05", "23")
					want := archived
					if copied != "" {
						path := filepath.Join(day, copied)
						if err := os.WriteFile(filepath.Join(in, copied), stored(path), 0o644); err != nil {
							t.Fatal(err)
						}
						// The plain file goes first, and then the one in the day directory.
						if c.read && (copied == name || listed != name) {
							want = path
						}
					}
					if err := c.put(at, elsewhere); err != nil {
						t.Fatal(err)
					}
					info, err := os.Stat(want)
					if err != nil {
						t.Fatal(err)
					}
					about := fmt.Sprintf("%s at %s, a copy %q there, %s archived", c.what, level, copied, listed)
					files, err := ListAllRollouts(root, true)
					if err != nil || len(files) != 1 {
						t.Errorf("%s: %v, %v, want one rollout", about, files, err)
						continue
					}
					f := files[0]
					if got, err := f.Stat(); err != nil || !os.SameFile(got, info) {
						t.Errorf("%s: Stat = %v, %v, want that of %s", about, got, err, want)
					}
					r, err := f.Open()
					if err != nil {
						t.Errorf("%s: %v", about, err)
						continue
					}
					got, err := io.ReadAll(r)
					r.Close()
					if err != nil || string(got) != want {
						t.Errorf("%s: read %q, %v, want %s", about, got, err, want)
					}
				}
			}
		}
	}
}

// A day directory that can't be looked into can hold the rollout by now: that is
// a failure, and not something the listing passes over.
func TestRolloutFileBehindWhatCannotBeTold(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("no directory is closed to the test here")
	}
	const name = "rollout-2026-05-23T10-00-00-" + storedID + ".jsonl"
	root := t.TempDir()
	day := filepath.Join(SessionsDir(root), "2026", "05", "23")
	mkdirs(t, day, ArchivedDir(root))
	writeRollout(t, ArchivedDir(root), name, "{}", time.Now())
	for _, closed := range []string{day, filepath.Dir(day), filepath.Dir(filepath.Dir(day))} {
		if err := os.Chmod(closed, 0); err != nil {
			t.Fatal(err)
		}
		files, listErr := ListAllRollouts(root, true)
		if len(files) != 1 {
			t.Fatalf("%s closed: %v, %v, want the archived rollout", closed, files, listErr)
		}
		_, statErr := files[0].Stat()
		r, openErr := files[0].Open()
		if err := os.Chmod(closed, 0o755); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(statErr, fs.ErrPermission) || !errors.Is(openErr, fs.ErrPermission) {
			t.Errorf("%s closed: Stat: %v, Open: %v, %v, want no permission", closed, statErr, r, openErr)
		}
	}
}

// The day a rollout is of and the thread it belongs to are read out of the same
// names, compressed or not.
func TestRolloutNames(t *testing.T) {
	sessions := SessionsDir("root")
	for _, ids := range []string{storedID, storedID + "_" + revertID} {
		for _, ext := range []string{".jsonl", ".jsonl.zst"} {
			name := "rollout-2026-05-23T10-00-00-" + ids + ext
			day := archivedFrom(sessions, name)
			if id, ok := SessionID(name); id != storedID || !ok || day != filepath.Join(sessions, "2026", "05", "23") {
				t.Errorf("%s: of %q, thread %q, %v", name, day, id, ok)
			}
		}
	}
}

// A session keeps its id in every rollout: compressed, and in one it goes on
// in after being taken back to an earlier turn, which has an id of its own
// after the session's (#584).
func TestSessionIDOfRollouts(t *testing.T) {
	const own = "_" + revertID
	for name, want := range map[string]bool{
		"rollout-2026-05-23T10-00-00-" + storedID + own + ".jsonl":                         true,
		"rollout-2026-05-23T10-00-00-" + storedID + own + ".jsonl.zst":                     true,
		"rollout-2026-05-23T10-00-00-" + storedID + ".jsonl":                               true,
		"rollout-2026-05-23T10-00-00-" + storedID + ".jsonl.zst":                           true,
		"rollout-2026-05-23T10-00-00-" + storedID + ".zst":                                 false,
		"rollout-2026-05-23T10-00-00-" + storedID + ".jsonl.tmp":                           false,
		"rollout-2026-05-23T10-00-00-" + strings.ToUpper(storedID) + ".jsonl":              false,
		"rollout-2026-05-23T10-00-00-" + strings.ReplaceAll(storedID, "-", "0") + ".jsonl": false,
	} {
		if id, ok := SessionID(name); ok != want || ok && id != storedID {
			t.Errorf("SessionID(%s) = %q, %v, want %v", name, id, ok, want)
		}
	}
}

// A rollout that isn't a file can't be read: it doesn't keep the current
// session, an older one, from being shown, and isn't waited on.
func TestCollectRolloutThatIsNoFile(t *testing.T) {
	now := time.Date(2026, 5, 24, 12, 0, 0, 0, time.UTC)
	for _, odd := range oddities {
		if odd.is != "unreadable" {
			continue
		}
		root := t.TempDir()
		day := filepath.Join(SessionsDir(root), "2026", "05", "24")
		mkdirs(t, day)
		if err := odd.put(filepath.Join(day, "rollout-2026-05-24T11-00-00-"+revertID+".jsonl")); err != nil {
			cantPut(t, odd.name, err)
			continue
		}
		if got := Collect(Options{Root: root, Now: now}); got.Error == nil || got.Error.Code != "read_error" {
			t.Errorf("only %s: %+v, want a read_error", odd.name, got)
		}
		writeRollout(t, day, "rollout-2026-05-24T10-00-00-"+storedID+".jsonl",
			`{"timestamp":"2026-05-24T10:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1,"total_tokens":1}}}}`+"\n", now.Add(-time.Hour))
		if got := Collect(Options{Root: root, Now: now}); got.Error != nil || got.Session == nil || got.Session.ID == nil || *got.Session.ID != storedID {
			t.Errorf("%s besides a session: %+v, want the session", odd.name, got)
		}
	}
}

// A turn's events tell its start and its end apart: one that ends a turn can
// have the start with it, and is no start (#584).
func TestTurnTimes(t *testing.T) {
	for payload, want := range map[string][2]int64{
		`{"type":"task_started","started_at":100}`:                       {100, 0},
		`{"type":"task_complete","started_at":100,"completed_at":160}`:   {0, 160},
		`{"type":"task_complete","started_at":100}`:                      {0, 0},
		`{"type":"turn_aborted","reason":"replaced","completed_at":170}`: {0, 170},
	} {
		ev, _ := ParseEvent([]byte(`{"type":"event_msg","payload":` + payload + `}`))
		turn := ev.Turn()
		if turn == nil {
			t.Fatalf("%s: not a turn's event", payload)
		}
		var got [2]int64
		if at, ok := turn.Started(); ok {
			got[0] = at.Unix()
		}
		if at, ok := turn.Ended(); ok {
			got[1] = at.Unix()
		}
		if got != want {
			t.Errorf("%s: started, ended = %v, want %v", payload, got, want)
		}
	}
	for _, line := range []string{
		`{"type":"event_msg","payload":{"type":"token_count"}}`,
		`{"type":"response_item","payload":{"type":"task_started","started_at":100}}`,
	} {
		if ev, _ := ParseEvent([]byte(line)); ev.Turn() != nil {
			t.Errorf("%s: taken for a turn's event", line)
		}
	}
}

// With every rollout compressed or archived, Codex is there but has no session
// or limits to show; a plain one beside them is shown as ever.
func TestCollectWithoutPlainRollouts(t *testing.T) {
	now := time.Date(2026, 5, 24, 12, 0, 0, 0, time.UTC)
	for name, dir := range map[string]string{
		"compressed": filepath.Join("sessions", "2026", "05", "10"),
		"archived":   "archived_sessions",
	} {
		root := t.TempDir()
		mkdirs(t, filepath.Join(root, dir))
		file := "rollout-2026-05-10T10-00-00-" + storedID + ".jsonl"
		if name == "compressed" {
			file += ".zst"
		}
		writeRollout(t, filepath.Join(root, dir), file, "{}", now)
		got := Collect(Options{Root: root, Now: now})
		want := schema.Unavailable(schema.ToolCodex)
		want.Available = true
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want available and nothing else", name, got)
		}
	}

	root := t.TempDir()
	mkdirs(t, filepath.Join(ArchivedDir(root), "rollout-2026-05-10T10-00-00-"+storedID+".jsonl.zst"))
	if got := Collect(Options{Root: root, Now: now}); !reflect.DeepEqual(got, schema.Unavailable(schema.ToolCodex)) {
		t.Errorf("a directory named like a rollout: %+v, want unavailable", got)
	}
	writeRollout(t, ArchivedDir(root), "rollout-2026-05-11T10-00-00-"+revertID+".jsonl.zst", "", now)
	if got := Collect(Options{Root: root, Now: now}); !got.Available || got.Error != nil {
		t.Errorf("a rollout besides: %+v, want available", got)
	}

	root = t.TempDir()
	mkdirs(t, ArchivedDir(root))
	gone := "rollout-2026-05-11T10-00-00-" + revertID + ".jsonl.zst"
	writeRollout(t, ArchivedDir(root), gone, "", now)
	hookDirs(t, func(dir string, list func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error) {
		if dir == ArchivedDir(root) {
			if err := os.WriteFile(filepath.Join(dir, gone), nil, 0o644); err != nil {
				t.Error(err)
			}
			defer os.Remove(filepath.Join(dir, gone))
		}
		return list(dir)
	})
	if got := Collect(Options{Root: root, Now: now}); !got.Available || got.Error != nil {
		t.Errorf("a rollout that can't be looked at once listed: %+v, want available", got)
	}

	root = t.TempDir()
	denyArchive(t)
	if got := Collect(Options{Root: root, Now: now}); got.Error == nil || got.Error.Code != "read_error" {
		t.Errorf("an archive that can't be listed: %+v, want a read_error", got)
	}
}
