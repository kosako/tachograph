package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/schema"
)

// The statusline route end to end (payload, template, snapshot files) is
// tested through `tacho statusline` in cmd/tacho; these cover the snapshot
// lock, which needs a lock function the CLI can't pass in.

// statuslineEnv isolates the cache and the Claude root, and clears the
// backend variables so the tools read as subscription. It returns the root.
func statuslineEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	clearClaudeBackendEnv(t)
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	return root
}

// seedSnapshot saves a fresh subscription snapshot (collected 2 minutes ago)
// carrying limits observed at observed.
func seedSnapshot(t *testing.T, now, observed time.Time, root string, limits ...schema.Limit) {
	t.Helper()
	collected := now.Add(-2 * time.Minute).Format(time.RFC3339)
	tool := schema.Tool{
		Tool:        schema.ToolClaudeCode,
		Available:   true,
		Backend:     schema.BackendSubscription,
		CollectedAt: &collected,
		Limits:      limits,
	}
	if err := cache.WriteSnapshot(tool, observed, root); err != nil {
		t.Fatal(err)
	}
}

// liveTool is a collected statusline payload whose windows were observed at
// observed.
func liveTool(now, observed time.Time, windows ...schema.Limit) schema.Tool {
	collected := now.Format(time.RFC3339)
	obs := observed.Format(time.RFC3339)
	for i := range windows {
		windows[i].ObservedAt = &obs
	}
	return schema.Tool{Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, CollectedAt: &collected, Limits: windows}
}

func limitWindow(name string, minutes int, usedPct float64, resetsAt time.Time) schema.Limit {
	r := resetsAt.Format(time.RFC3339)
	return schema.Limit{Window: name, WindowMinutes: &minutes, UsedPct: &usedPct, ResetsAt: &r}
}

// snapshotUsed is the snapshot's used_pct by window.
func snapshotUsed(t *testing.T, now time.Time, root string) map[string]float64 {
	t.Helper()
	used := map[string]float64{}
	if snap, ok := cache.ReadSnapshot(schema.ToolClaudeCode, cache.SnapshotMaxAge, now, nil, root); ok {
		for _, l := range snap.Limits {
			used[l.Window] = *l.UsedPct
		}
	}
	return used
}

// With ANTHROPIC_API_KEY set (for another tool, say), a payload without
// rate_limits reads as api, but before the session's first response it may as
// well be a subscription's: it leaves the snapshot, and its windows, alone.
// Once there is a response, the row is saved as the API session it is. The
// providers' variables don't depend on the payload, those that read as api
// included (#598), nor does a subscription without the key, which carries the
// windows over (#625).
func TestStatuslineKeepsSnapshotUntilAPISessionResponds(t *testing.T) {
	const (
		awaiting   = `{"context_window_size":200000,"used_percentage":null,"current_usage":null}`
		omitted    = `{"context_window_size":200000}`
		responded  = `{"context_window_size":200000,"used_percentage":8,"current_usage":{"input_tokens":3,"output_tokens":5}}`
		zeroed     = `{"context_window_size":200000,"used_percentage":0,"current_usage":{"input_tokens":0,"output_tokens":0}}`
		withWindow = `,"rate_limits":{"seven_day":{"used_percentage":95,"resets_at":%d}}`
	)
	for _, c := range []struct {
		name          string
		env           string // set to 1
		contextWindow string // "" leaves it out of the payload
		rateLimits    string
		backend       string // the line's
		saved         string // the snapshot's session: the payload's "new", or "old"
		weekly        float64
	}{
		{"api key, before the first response", "ANTHROPIC_API_KEY", awaiting, "", schema.BackendAPI, "old", 92},
		{"api key, current_usage left out", "ANTHROPIC_API_KEY", omitted, "", schema.BackendAPI, "old", 92},
		{"api key, after a response", "ANTHROPIC_API_KEY", responded, "", schema.BackendAPI, "new", 0},
		{"api key, all-zero usage", "ANTHROPIC_API_KEY", zeroed, "", schema.BackendAPI, "new", 0},
		{"api key, no context_window", "ANTHROPIC_API_KEY", "", "", schema.BackendAPI, "new", 0},
		{"api key, rate limits before the first response", "ANTHROPIC_API_KEY", awaiting, withWindow, schema.BackendSubscription, "new", 95},
		{"bedrock, before the first response", "CLAUDE_CODE_USE_BEDROCK", awaiting, "", schema.BackendBedrock, "new", 0},
		{"vertex, before the first response", "CLAUDE_CODE_USE_VERTEX", awaiting, "", schema.BackendVertex, "new", 0},
		{"foundry, before the first response", "CLAUDE_CODE_USE_FOUNDRY", awaiting, "", schema.BackendAPI, "new", 0},
		{"foundry, rate limits before the first response", "CLAUDE_CODE_USE_FOUNDRY", awaiting, withWindow, schema.BackendAPI, "new", 0},
		{"mantle, before the first response", "CLAUDE_CODE_USE_MANTLE", awaiting, "", schema.BackendBedrock, "new", 0},
		{"no key, before the first response", "", awaiting, "", schema.BackendSubscription, "new", 92},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := statuslineEnv(t)
			if c.env != "" {
				t.Setenv(c.env, "1")
			}
			now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
			resets := now.Add(time.Hour)
			collected, old := now.Add(-2*time.Minute).Format(time.RFC3339), "old"
			seeded := schema.Tool{
				Tool: schema.ToolClaudeCode, Available: true, Backend: schema.BackendSubscription, CollectedAt: &collected,
				Session: &schema.Session{ID: &old}, Limits: []schema.Limit{limitWindow(schema.WindowWeekly, 10080, 92, resets)},
			}
			if err := cache.WriteSnapshot(seeded, now.Add(-time.Hour), root); err != nil {
				t.Fatal(err)
			}

			payload := `{"session_id":"new","model":{"id":"claude-x"}`
			if c.contextWindow != "" {
				payload += `,"context_window":` + c.contextWindow
			}
			if c.rateLimits != "" {
				payload += fmt.Sprintf(c.rateLimits, resets.Unix())
			}
			opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}
			line := Statusline(opts, []byte(payload+"}"), StatuslineNeeds{}).Tools[0]
			if line.Backend != c.backend || line.Session == nil || line.Session.ID == nil || *line.Session.ID != "new" {
				t.Errorf("line: backend = %q, session = %+v, want %q and the payload's session", line.Backend, line.Session, c.backend)
			}

			// What the other views show from now on.
			row := Status(opts).Tools[0]
			if row.Session == nil || row.Session.ID == nil || *row.Session.ID != c.saved {
				t.Errorf("snapshot session = %+v, want %q", row.Session, c.saved)
			}
			var weekly float64
			for _, l := range row.Limits {
				weekly += *l.UsedPct
			}
			if weekly != c.weekly {
				t.Errorf("snapshot limits = %+v, want weekly %v", row.Limits, c.weekly)
			}
		})
	}
}

// The snapshot is read only once its lock is held, and saved before it is
// let go: a session that saved a newer reading while this one waited is
// merged with, not overwritten (#330).
func TestWriteStatuslineSnapshotMergesUnderLock(t *testing.T) {
	root := statuslineEnv(t)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	resets := now.Add(time.Hour)
	seedSnapshot(t, now, now.Add(-time.Hour), root, limitWindow(schema.WindowWeekly, 10080, 90, resets))
	tool := liveTool(now, now.Add(-5*time.Minute),
		limitWindow(schema.WindowFiveHour, 300, 4, now.Add(3*time.Hour)),
		limitWindow(schema.WindowWeekly, 10080, 91, resets))

	var atUnlock map[string]float64
	lock := func(string) (func(), error) {
		// Another session saves a newer weekly reading while this one waits.
		seedSnapshot(t, now, now.Add(-time.Minute), root, limitWindow(schema.WindowWeekly, 10080, 92, resets))
		return func() { atUnlock = snapshotUsed(t, now, root) }, nil
	}
	writeStatuslineSnapshot(&tool, now, nil, root, lock)

	want := map[string]float64{schema.WindowFiveHour: 4, schema.WindowWeekly: 92}
	if fmt.Sprint(atUnlock) != fmt.Sprint(want) {
		t.Errorf("snapshot at unlock = %v, want %v: this session's 5h merged with the other's newer weekly, saved before the unlock", atUnlock, want)
	}
}

// While another session keeps the snapshot locked past the wait, this
// statusline still merges for its own line but doesn't save, since saving
// could roll back what the holder saves (#330).
func TestWriteStatuslineSnapshotSkipsSaveWithoutLock(t *testing.T) {
	root := statuslineEnv(t)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	seedSnapshot(t, now, now.Add(-time.Minute), root,
		limitWindow(schema.WindowFiveHour, 300, 6, now.Add(3*time.Hour)),
		limitWindow(schema.WindowWeekly, 10080, 92, now.Add(time.Hour)))
	tool := liveTool(now, now, limitWindow(schema.WindowWeekly, 10080, 95, now.Add(time.Hour)))

	writeStatuslineSnapshot(&tool, now, nil, root, func(string) (func(), error) { return nil, errors.New("still held") })

	if got := snapshotUsed(t, now, root); got[schema.WindowWeekly] != 92 {
		t.Errorf("snapshot weekly = %v, want 92 left as the holder saves it", got[schema.WindowWeekly])
	}
	if len(tool.Limits) != 2 {
		t.Errorf("line limits = %+v, want the payload's weekly with the snapshot's 5h", tool.Limits)
	}
}

// A system without a file lock saves unlocked: not saving would leave the
// snapshot never updated there (#330).
func TestWriteStatuslineSnapshotSavesWhereLockUnsupported(t *testing.T) {
	root := statuslineEnv(t)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	seedSnapshot(t, now, now.Add(-time.Minute), root, limitWindow(schema.WindowWeekly, 10080, 92, now.Add(time.Hour)))
	tool := liveTool(now, now, limitWindow(schema.WindowWeekly, 10080, 95, now.Add(time.Hour)))

	writeStatuslineSnapshot(&tool, now, nil, root, func(string) (func(), error) { return nil, errors.ErrUnsupported })

	if got := snapshotUsed(t, now, root); got[schema.WindowWeekly] != 95 {
		t.Errorf("snapshot weekly = %v, want the newer 95 saved", got[schema.WindowWeekly])
	}
}

// What another session saves while this one waits for the lock is weighed by
// the clock at the read, not by the time this one started at: a wait past the
// clock slack doesn't make it a reading from the future (#595). That goes for
// this session's line however the lock turns out. What is after the clock's
// time too comes from a clock since set back, and is left out as ever (#438).
func TestWriteStatuslineSnapshotKeepsReadingSavedWhileWaiting(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	const wait = 4 * time.Second
	for _, lock := range []struct {
		name  string
		err   error
		saved bool
	}{{"had", nil, true}, {"still held", errors.New("still held"), false}, {"unsupported", errors.ErrUnsupported, true}} {
		for _, c := range []struct {
			name     string
			read     time.Duration // the clock's time at the read, after now
			line     float64
			snapshot float64 // where the merge is saved
		}{{"clock running on", wait, 92, 92}, {"clock set back", 0, 20, 20}} {
			t.Run("lock "+lock.name+", "+c.name, func(t *testing.T) {
				root := statuslineEnv(t)
				tool := liveTool(now, now.Add(-3*time.Hour), limitWindow(schema.WindowWeekly, 10080, 20, now.Add(time.Hour)))
				read := now
				writeStatuslineSnapshot(&tool, now, func() time.Time { return read }, root, func(string) (func(), error) {
					saved := now.Add(wait)
					seedSnapshot(t, saved.Add(2*time.Minute), saved, root, limitWindow(schema.WindowWeekly, 10080, 92, now.Add(time.Hour)))
					read = now.Add(c.read)
					return func() {}, lock.err
				})
				if len(tool.Limits) != 1 || *tool.Limits[0].UsedPct != c.line {
					t.Errorf("line limits = %+v, want weekly %v", tool.Limits, c.line)
				} else if stale := tool.Limits[0].Projection.UnavailableReason != nil; stale != (c.line == 20) {
					t.Errorf("projection = %+v, want one from the saved reading only: this session's is 3h old (#601)", tool.Limits[0].Projection)
				}
				want := 92.0 // as the other session saved it
				if lock.saved {
					want = c.snapshot
				}
				if got := snapshotUsed(t, now.Add(wait), root)[schema.WindowWeekly]; got != want {
					t.Errorf("snapshot weekly = %v, want %v", got, want)
				}
			})
		}
	}
}

// A status put together while a session saves its snapshot takes that one's
// limits, though it was collected after the run started (#595): dropped, the
// status.json written next would hold no limits for as long as it is served.
func TestStatusServesSnapshotSavedWhileItRan(t *testing.T) {
	root := statuslineEnv(t)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	saved := now.Add(4 * time.Second)
	weekly := limitWindow(schema.WindowWeekly, 10080, 92, now.Add(time.Hour))
	weekly.ObservedAt = rfc(saved)
	seedSnapshot(t, saved.Add(2*time.Minute), saved, root, weekly)
	opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}

	opts.Clock = func() time.Time { return saved }
	if got := Status(opts).Tools[0]; got.Stale || len(got.Limits) != 1 || *got.Limits[0].UsedPct != 92 || got.Limits[0].Projection.UnavailableReason != nil {
		t.Errorf("claude = %+v, want the snapshot's weekly 92, projected", got)
	}
	if s, _ := StatusWithModels(opts); len(s.Tools[0].Limits) != 1 {
		t.Errorf("claude for doctor = %+v, want the snapshot's weekly", s.Tools[0])
	}
	opts.Clock = func() time.Time { return now } // set back since
	if got := Status(opts).Tools[0]; got.Available {
		t.Errorf("claude = %+v, want the snapshot from the future left out", got)
	}
}

// So does a status.json written meanwhile get served.
func TestStatusServesCacheWrittenWhileItRan(t *testing.T) {
	opts := Options{ClaudeRoot: statuslineEnv(t), CodexRoot: t.TempDir(), Now: time.Date(2026, 6, 12, 12, 0, 0, 0, time.Local)}
	written := opts.Now.Add(4 * time.Second)
	if err := cache.WriteStatus(&schema.Status{SchemaVersion: schema.Version, GeneratedAt: opts.Now.Format(time.RFC3339)}, Roots(opts)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(os.Getenv("TACHO_CACHE_DIR"), "status.json"), written, written); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		clock  time.Time
		served bool
	}{{written, true}, {opts.Now, false}} {
		opts.Clock = func() time.Time { return c.clock }
		if _, ok := cachedStatus(opts); ok != c.served {
			t.Errorf("read at %v, written at %v: served = %v, want %v", c.clock, written, ok, c.served)
		}
	}
}

// statusline takes the lock it is given to save the payload's snapshot: the
// wiring the lock tests above rely on, through the route the CLI calls.
func TestStatuslineSavesUnderGivenLock(t *testing.T) {
	statuslineEnv(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	input := []byte(`{"session_id":"s1","model":{"id":"claude-opus-5-5"}}`)

	var locked []string
	statusline(Options{Now: now}, input, StatuslineNeeds{}, func(tool string) (func(), error) {
		locked = append(locked, tool)
		return func() {}, nil
	})
	if fmt.Sprint(locked) != fmt.Sprint([]string{schema.ToolClaudeCode}) {
		t.Errorf("locked = %v, want the Claude snapshot's lock taken once", locked)
	}
}
