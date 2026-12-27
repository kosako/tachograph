package main

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
)

func TestWatchStatusSkipsDailyTotalsWithoutChangingDisplay(t *testing.T) {
	_, now := needsEnv(t)
	got, cfg := watchStatus(now, stoppedAt(now))
	full := cfg.FilterStatus(core.Status(core.Options{Now: now, NoCache: true}))
	if len(got.Tools) != 2 || len(full.Tools) != 2 {
		t.Fatal("expected both tools in watch and full status")
	}
	for i, tool := range got.Tools {
		if full.Tools[i].Daily == nil || tool.Daily != nil {
			t.Errorf("%s: expected daily totals only in the full status", tool.Tool)
		}
	}
	// Without Claude limits the line shows the whole session's tokens,
	// including yesterday's and the subagent's (#603).
	st := style(true, cfg)
	want := render.StatusLines(full, now, st)
	if !strings.Contains(want, "tokens ") {
		t.Fatal("expected the session token fallback in the full display")
	}
	if lines := render.StatusLines(got, now, st); lines != want {
		t.Errorf("watch = %q, want %q", lines, want)
	}
}

func TestWatchStatusBypassesTTLCache(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())

	now := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	if err := cache.WriteStatus(&schema.Status{
		SchemaVersion: schema.Version,
		GeneratedAt:   now.Local().Format(time.RFC3339),                         // as core writes it, in the local zone (#552)
		Tools:         []schema.Tool{{Tool: schema.ToolCodex, Available: true}}, // a fresh document has both tools
	}, core.Roots(core.Options{})); err != nil {
		t.Fatal(err)
	}
	stampStatusCache(t, now) // fresh at now: only bypassing the cache keeps it out
	if s := core.Status(core.Options{Now: now}); len(s.Tools) != 1 {
		t.Fatalf("precondition: an ordinary read at now got %d tools, want the cached document's 1", len(s.Tools))
	}

	got, _ := watchStatus(now, nil)
	if len(got.Tools) == 1 {
		t.Fatal("watchStatus used the TTL cache")
	}
}

// -n is a whole number of seconds: below one it runs every second, and past
// a day it is refused, as such a value is most likely mistyped and, far past
// it, overflows time.Duration into a negative sleep that redraws without
// pause (#415).
func TestWatchInterval(t *testing.T) {
	for _, c := range []struct {
		sec  int
		want time.Duration
	}{
		{-5, time.Second},
		{0, time.Second},
		{1, time.Second},
		{5, 5 * time.Second},
		{maxWatchInterval, 24 * time.Hour},
	} {
		if got, err := watchInterval(c.sec); err != nil || got != c.want {
			t.Errorf("watchInterval(%d) = %v, %v; want %v", c.sec, got, err, c.want)
		}
	}
	for _, sec := range []int{maxWatchInterval + 1, math.MaxInt} {
		if got, err := watchInterval(sec); err == nil {
			t.Errorf("watchInterval(%d) = %v, want an error", sec, got)
		}
	}
}

// `tacho watch -n` past a day exits 2 with the reason before drawing
// anything, rather than redrawing without pause. The dirs a draw would read
// are temp dirs.
func TestRunWatchRefusesIntervalPastADay(t *testing.T) {
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	var code int
	var stdout string
	stderr := capture(t, &os.Stderr, func() {
		stdout = capture(t, &os.Stdout, func() {
			code = runWatch([]string{"-n", strconv.Itoa(math.MaxInt)})
		})
	})
	if code != 2 {
		t.Errorf("runWatch exit = %d, want 2", code)
	}
	if !strings.Contains(stderr, "-n must be at most 86400") {
		t.Errorf("stderr = %q, want the limit", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing drawn", stdout)
	}
}
