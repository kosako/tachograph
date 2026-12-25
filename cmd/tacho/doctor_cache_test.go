package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/daily"
	"github.com/kosako/tachograph/internal/schema"
)

// doctor reports status.json as the reader judges it, by the same checks
// (#446): a file just modified but not valid, written for another schema
// version, or assembled for other config dirs is present but not used, and
// one modified in the future past the slack isn't used either (#415), nor
// one whose day began at another instant than today, or that records no day
// (#552). Each line says fresh exactly when ReadStatus serves the file.
func TestReportStatusCache(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	dir := t.TempDir()
	t.Setenv("TACHO_CACHE_DIR", dir)
	path := filepath.Join(dir, "status.json")
	roots := core.Roots(core.Options{})
	report := func() string {
		return capture(t, &os.Stdout, func() { reportStatusCache(now, func() time.Time { return now }) })
	}
	if out := report(); !strings.Contains(out, "status.json:     missing — run `tacho` or `tacho status --json` once") {
		t.Errorf("missing file:\n%s", out)
	}
	generated := func(at string) func(t *testing.T) {
		return func(t *testing.T) {
			if err := cache.WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: at}, roots); err != nil {
				t.Fatal(err)
			}
		}
	}
	valid := generated(now.Format(time.RFC3339))
	yesterday := now.AddDate(0, 0, -1)
	today := daily.DayStart(now)
	laterStart := func(t *testing.T) { // a document whose day began an hour after today's: another zone's day
		valid(t)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		doc["day_start"] = today.Add(time.Hour).Format(time.RFC3339)
		if b, err = json.Marshal(doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	damagedDay := func(t *testing.T) { // a document whose recorded date is damaged
		valid(t)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		doc["day"] = "2026\n\x1b[31m"
		if b, err = json.Marshal(doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw := func(body string) func(t *testing.T) {
		return func(t *testing.T) {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	otherRoots := func(t *testing.T) {
		other := map[string]string{schema.ToolClaudeCode: filepath.Join(t.TempDir(), "other-profile")}
		if err := cache.WriteStatus(&schema.Status{SchemaVersion: schema.Version}, other); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		write func(t *testing.T)
		age   time.Duration
		want  string
	}{
		{"fresh", valid, 10 * time.Second, "present (modified 10s ago, fresh)"},
		{"expired", valid, cache.StatusTTL + time.Second, "present (modified 31s ago, expired)"},
		{"future within the slack", valid, -time.Second, "present (modified in the future, fresh)"},
		{"future", valid, -15 * time.Minute, "present (modified in the future, not used)"},
		{"not JSON", raw("not json"), 10 * time.Second, "present (modified 10s ago) but not used — not valid JSON; the next `tacho` run rewrites it"},
		{"no schema version", raw("{}"), 10 * time.Second, "present (modified 10s ago) but not used — it records no schema version, this tacho reads " + schema.Version},
		{"another schema", raw(`{"schema_version":"0.1"}`), 10 * time.Second, "present (modified 10s ago) but not used — written for schema \"0.1\", this tacho reads " + schema.Version},
		{"other config dirs", otherRoots, 10 * time.Second, "present (modified 10s ago) but not used — assembled for other Claude Code / Codex config dirs"},
		{"no config dirs recorded", raw(`{"schema_version":"` + schema.Version + `"}`), 10 * time.Second, "present (modified 10s ago) but not used — it records no config dirs"},
		{"generated yesterday", generated(yesterday.Format(time.RFC3339)), 10 * time.Second, "present (modified 10s ago) but not used — its daily totals are for " + daily.DayKey(yesterday) + ", which began " + daily.DayStart(yesterday).Format(time.RFC3339) + ", not today, " + daily.DayKey(now) + ", which began " + today.Format(time.RFC3339)},
		{"a day that began at another hour", laterStart, 10 * time.Second, "present (modified 10s ago) but not used — its daily totals are for " + daily.DayKey(now) + ", which began " + today.Add(time.Hour).Format(time.RFC3339) + ", not today"},
		{"a damaged date", damagedDay, 10 * time.Second, "present (modified 10s ago) but not used — it records no day its daily totals are for"},
		{"no generation time", generated(""), 10 * time.Second, "present (modified 10s ago) but not used — it records no day its daily totals are for"},
	} {
		c.write(t)
		if err := os.Chtimes(path, now.Add(-c.age), now.Add(-c.age)); err != nil {
			t.Fatal(err)
		}
		out := report()
		if !strings.Contains(out, c.want) {
			t.Errorf("%s:\n%s\nwant %q", c.name, out, c.want)
		}
		_, served := cache.ReadStatus(cache.StatusTTL, now, nil, roots)
		if fresh := strings.Contains(out, ", fresh)"); fresh != served {
			t.Errorf("%s: doctor says fresh %v, ReadStatus serves %v:\n%s", c.name, fresh, served, out)
		}
	}
}

// The clock can move on, or be set back, between doctor's start and its reading of
// status.json: the file's day is told apart from the one the run began on, which
// is what the readers compare it with, and its age from the time it was read at
// (#595).
func TestReportStatusCacheWhileTheClockMoves(t *testing.T) {
	at := func(day, hour, min, sec int) time.Time { return time.Date(2026, 7, day, hour, min, sec, 0, time.Local) }
	for _, c := range []struct {
		name                 string
		start, written, read time.Time
		want                 string
	}{
		{"past midnight", at(3, 23, 59, 58), at(4, 0, 0, 2), at(4, 0, 0, 5),
			"present (modified 3s ago) but not used — its daily totals are for 2026-07-04, which began " + at(4, 0, 0, 0).Format(time.RFC3339) +
				", not today, 2026-07-03, which began " + at(3, 0, 0, 0).Format(time.RFC3339)},
		{"written since the start", at(3, 12, 0, 0), at(3, 12, 0, 5), at(3, 12, 0, 12), "present (modified 7s ago, fresh)"},
		{"written before the start", at(3, 12, 0, 0), at(3, 11, 59, 55), at(3, 12, 0, 12), "present (modified 5s ago, fresh)"},
		{"set back since the start", at(3, 12, 0, 0), at(3, 11, 59, 55), at(3, 11, 0, 0), "present (modified in the future, not used)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TACHO_CACHE_DIR", dir)
			roots := core.Roots(core.Options{})
			if err := cache.WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: c.written.Format(time.RFC3339)}, roots); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(filepath.Join(dir, "status.json"), c.written, c.written); err != nil {
				t.Fatal(err)
			}
			clock := func() time.Time { return c.read }
			out := capture(t, &os.Stdout, func() { reportStatusCache(c.start, clock) })
			if !strings.Contains(out, c.want) {
				t.Errorf("got:\n%s\nwant %q", out, c.want)
			}
			_, served := cache.ReadStatus(cache.StatusTTL, c.start, clock, roots)
			if fresh := strings.Contains(out, ", fresh)"); fresh != served {
				t.Errorf("doctor says fresh %v, ReadStatus serves %v:\n%s", fresh, served, out)
			}
		})
	}
}

// A run that resolves no config dir (no CLAUDE_CONFIG_DIR, CODEX_HOME, or
// home) matches no status cache, not even the one it just wrote: doctor says
// so rather than blaming another profile (#446).
func TestReportStatusCacheWithoutConfigDirs(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "") // the home os.UserHomeDir reads on Windows
	roots := core.Roots(core.Options{})
	if len(roots) != 0 {
		t.Fatalf("roots = %v, want none without a home", roots)
	}
	if err := cache.WriteStatus(&schema.Status{SchemaVersion: schema.Version}, roots); err != nil {
		t.Fatal(err)
	}
	out := capture(t, &os.Stdout, func() { reportStatusCache(now, func() time.Time { return now }) })
	if want := "but not used — this run's Claude Code and Codex config dirs can't be resolved"; !strings.Contains(out, want) {
		t.Errorf("got:\n%s\nwant %q", out, want)
	}
	if _, served := cache.ReadStatus(cache.StatusTTL, now, nil, roots); served {
		t.Error("ReadStatus served a status cache with no roots")
	}
}

// doctor reports the Claude snapshot as the readers judge it (#379): one
// written for another config dir or schema version is present but not used,
// though its file was just modified, and the age is the snapshot's own
// collected_at, not the file's modification time.
func TestReportSnapshot(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	write := func(root string, age time.Duration) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			collected := now.Add(-age).Format(time.RFC3339)
			tool := schema.Tool{Tool: schema.ToolClaudeCode, Available: true, CollectedAt: &collected}
			if err := cache.WriteSnapshot(tool, time.Time{}, root); err != nil {
				t.Fatal(err)
			}
		}
	}
	raw := func(body string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "snapshot-"+schema.ToolClaudeCode+".json"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	this := func() string { return core.Roots(core.Options{})[schema.ToolClaudeCode] }
	other := filepath.Join(t.TempDir(), "other-profile")
	otherStored, _ := cache.NormalizeRoot(other)
	// noHome leaves this run without a Claude config dir: no CLAUDE_CONFIG_DIR
	// and no home directory to find ~/.claude in.
	noHome := func(t *testing.T) {
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "") // the home os.UserHomeDir reads on Windows
	}

	for _, c := range []struct {
		name string
		env  func(t *testing.T) // after the Claude root is isolated
		seed func(t *testing.T, dir string)
		want string // {here} stands for this run's root, as stored
	}{
		{"missing", nil, func(*testing.T, string) {}, "missing — run Claude Code with `tacho statusline` configured"},
		{"fresh", nil, func(t *testing.T, dir string) { write(this(), 2*time.Minute)(t, dir) }, "present (collected 2m ago, fresh)"},
		{"stale", nil, func(t *testing.T, dir string) { write(this(), 2*time.Hour)(t, dir) }, "present (collected 2h ago, stale but usable)"},
		{"expired", nil, func(t *testing.T, dir string) { write(this(), cache.SnapshotMaxAge+24*time.Hour)(t, dir) }, "present (collected 31d ago, expired)"},
		{"from the future", nil, func(t *testing.T, dir string) { write(this(), -10*time.Minute)(t, dir) },
			"present but not used — collected in the future (" + now.Add(10*time.Minute).Local().Format(time.RFC3339) + "; the clock was set back?)"},
		{"other root", nil, write(other, 2*time.Minute),
			"present but not used — observed from another Claude config dir (" + otherStored + ", not {here})"},
		{"no root recorded", nil, write("", 2*time.Minute),
			"present but not used — it records no Claude config dir (written by a tacho before v0.9.0, or one that couldn't resolve it)"},
		{"this run has no root", noHome, write(other, 2*time.Minute),
			"present but not used — this run's Claude config dir can't be resolved"},
		{"other schema", nil, raw(`{"schema_version":"9.9","collected_at":"` + now.Format(time.RFC3339) + `"}`),
			`present but not used — written for schema "9.9", this tacho reads ` + schema.Version},
		{"not JSON", nil, raw(`{`), "present but not used — not a valid snapshot"},
		{"unreadable", nil, func(t *testing.T, dir string) {
			// A directory where the snapshot goes: there, but not readable as a file.
			if err := os.Mkdir(filepath.Join(dir, "snapshot-"+schema.ToolClaudeCode+".json"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "unreadable: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TACHO_CACHE_DIR", dir)
			isolateClaudeRoot(t)
			if c.env != nil {
				c.env(t)
			}
			c.seed(t, dir)
			here, _ := cache.NormalizeRoot(this())
			want := strings.ReplaceAll(c.want, "{here}", here)
			out := capture(t, &os.Stdout, func() { reportSnapshot(now, func() time.Time { return now }) })
			if !strings.HasPrefix(out, "  Claude snapshot: ") || !strings.Contains(out, want) {
				t.Errorf("reportSnapshot =\n%s\nwant a Claude snapshot line with %q", out, want)
			}
		})
	}
}
