package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/schema"
)

// clearOfMidnight waits out the last seconds before local midnight, if the
// test starts in them: the status cache it writes is served only on the day
// it was generated (#552), and the command reads the real clock.
func clearOfMidnight(t *testing.T) {
	t.Helper()
	now := time.Now()
	y, m, d := now.Date()
	if wait := time.Date(y, m, d+1, 0, 0, 0, 0, time.Local).Sub(now); wait < 5*time.Second {
		time.Sleep(wait + time.Second)
	}
}

// tacho status --json is the way out of the public JSON contract
// (docs/schema.md): one JSON document alone on stdout, from the TTL cache
// unless --no-cache, and exit 2 without --json (#445).
func TestRunStatusJSON(t *testing.T) {
	clearOfMidnight(t)
	t.Setenv("TACHO_CACHE_DIR", t.TempDir())
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	if err := cache.WriteStatus(&schema.Status{
		SchemaVersion: schema.Version,
		GeneratedAt:   time.Now().Format(time.RFC3339),
		Tools:         []schema.Tool{{Tool: schema.ToolCodex, Available: true}}, // a fresh document has both tools
	}, core.Roots(core.Options{})); err != nil {
		t.Fatal(err)
	}
	stampStatusCache(t, time.Now()) // fresh: the cache answers unless bypassed

	status := func(args ...string) (int, schema.Status) {
		t.Helper()
		var code int
		out := capture(t, &os.Stdout, func() { code = run(append([]string{"status"}, args...)) })
		dec := json.NewDecoder(strings.NewReader(out))
		var s schema.Status
		if err := dec.Decode(&s); err != nil {
			t.Fatalf("status %q: stdout isn't JSON: %v\n%s", args, err, out)
		}
		var rest json.RawMessage
		if err := dec.Decode(&rest); !errors.Is(err, io.EOF) {
			t.Fatalf("status %q: more on stdout after the JSON document (%v)\n%s", args, err, out)
		}
		return code, s
	}

	if code, s := status("--json"); code != 0 || len(s.Tools) != 1 {
		t.Errorf("status --json = %d, %d tools; want 0 and the cached document", code, len(s.Tools))
	}
	code, s := status("--json", "--no-cache")
	if code != 0 || len(s.Tools) == 1 || s.SchemaVersion != schema.Version {
		t.Errorf("status --json --no-cache = %d, %d tools, schema %q; want 0 and a fresh document of schema %s",
			code, len(s.Tools), s.SchemaVersion, schema.Version)
	}

	var stdout string
	stderr := capture(t, &os.Stderr, func() {
		stdout = capture(t, &os.Stdout, func() { code = run([]string{"status"}) })
	})
	if code != 2 || stdout != "" || !strings.Contains(stderr, "--json") {
		t.Errorf("status without --json = %d, stdout %q, stderr %q; want 2, nothing on stdout, and the --json hint", code, stdout, stderr)
	}
}
