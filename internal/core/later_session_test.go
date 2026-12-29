package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/schema"
)

// redraw is a session's statusline payload, with the transcript it names.
type redraw struct {
	id string // "" leaves it out
	// responded is when the last response on record was, before the redraw;
	// noResponse writes no transcript.
	responded time.Duration
	// asked is when the user's message after that response was, if any; the
	// payload is then already the response's to it, which isn't on record yet.
	asked time.Duration
	// running is how long the session has been, by the payload; 0 leaves it out.
	running time.Duration
	// awaits makes the payload's current_usage null: no response yet, or a
	// compacted session.
	awaits bool
	ctx    float64
	limits map[string]float64 // used_percentage by the payload's window
}

const noResponse = time.Duration(-1 << 62)

// payload is r's at now. The model and the cost follow from ctx, so that a row
// put together from two sessions shows.
func (r redraw) payload(t *testing.T, now time.Time) []byte {
	t.Helper()
	usage := map[string]any{"input_tokens": 1, "output_tokens": 1}
	window := map[string]any{"context_window_size": 200000, "used_percentage": r.ctx, "current_usage": usage}
	if r.awaits {
		window["current_usage"] = nil
	}
	if r.asked != 0 {
		window["current_usage"] = map[string]any{"input_tokens": 1, "cache_read_input_tokens": 1, "output_tokens": 1}
	}
	cost := map[string]any{"total_cost_usd": r.ctx / 10}
	if r.running != 0 {
		cost["total_duration_ms"] = r.running.Milliseconds()
	}
	p := map[string]any{"model": map[string]any{"id": modelOf(r.ctx)}, "context_window": window, "cost": cost}
	if r.id != "" {
		p["session_id"] = r.id
	}
	if r.responded != noResponse {
		path := filepath.Join(t.TempDir(), "session.jsonl")
		at := now.Add(-r.responded)
		line, _ := json.Marshal(map[string]any{
			"type": "assistant", "timestamp": at.UTC().Format(time.RFC3339Nano), "requestId": "r",
			"message": map[string]any{"id": "m", "model": "claude-x", "usage": usage},
		})
		lines := []string{string(line)}
		if r.asked != 0 {
			at = now.Add(-r.asked)
			lines = append(lines, `{"type":"user","timestamp":"`+at.UTC().Format(time.RFC3339Nano)+`","message":{"role":"user","content":"?"}}`)
		}
		writeLog(t, path, at, lines...)
		p["transcript_path"] = path
	}
	if len(r.limits) > 0 {
		windows := map[string]any{}
		for w, used := range r.limits {
			windows[w] = map[string]any{"used_percentage": used, "resets_at": now.Add(2 * time.Hour).Unix()}
		}
		p["rate_limits"] = windows
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func modelOf(ctx float64) string { return "claude-" + strings.Repeat("x", int(ctx)) }

// shows reports whether row is all r's: the session, model, context, and cost.
func (r redraw) shows(row schema.Tool) bool {
	s, f := row.Session, row.Fallback
	if s == nil || f == nil || row.Model == nil || s.ContextUsedPct == nil || f.EstimatedCostUSD == nil {
		return false
	}
	return (s.ID != nil && *s.ID == r.id || s.ID == nil && r.id == "") &&
		row.Model.ID == modelOf(r.ctx) && *s.ContextUsedPct == r.ctx && *f.EstimatedCostUSD == r.ctx/10
}

// Session "a", with a response a minute old, has saved its row when another
// statusline redraws. The other views go on showing a's when that is another
// session's and a was active later, going by each one's last response and
// start; otherwise the redraw's, as before (#596).
func TestStatuslineKeepsLaterSessionsRow(t *testing.T) {
	a := redraw{id: "a", responded: time.Minute, running: time.Hour, ctx: 80}
	base := time.Date(2026, 6, 12, 21, 0, 0, 250e6, time.UTC)
	const kept, saved = true, false
	for _, c := range []struct {
		name  string
		other redraw
		after time.Duration // the redraw, after a's
		want  bool
	}{
		{"an older response", redraw{id: "b", responded: 3 * time.Hour, running: 4 * time.Hour}, 0, kept},
		{"an older response, no start", redraw{id: "b", responded: 3 * time.Hour}, 0, kept},
		{"a later response", redraw{id: "b", responded: time.Second, running: 4 * time.Hour}, 0, saved},
		{"a response not on record, asked for since", redraw{id: "b", responded: 3 * time.Hour, asked: time.Second, running: 4 * time.Hour}, 0, saved},
		{"a later response than a's, older by now", redraw{id: "b", responded: 5 * time.Minute, running: 4 * time.Hour}, 5 * time.Minute, saved},
		{"the same time, as in a fork", redraw{id: "b", responded: time.Minute}, 0, saved},
		{"older within the second", redraw{id: "b", responded: time.Minute + 100*time.Millisecond}, 0, kept},
		{"later within the second", redraw{id: "b", responded: time.Minute - 100*time.Millisecond}, 0, saved},
		{"a's own, no response since", redraw{id: "a", responded: time.Minute, running: time.Hour}, 0, saved},
		{"a's own, the last response off the record", redraw{id: "a", responded: 3 * time.Hour, running: 4 * time.Hour}, 0, saved},

		{"no response yet, opened since", redraw{id: "b", responded: noResponse, running: time.Second, awaits: true}, 0, saved},
		{"no response yet, opened before", redraw{id: "b", responded: noResponse, running: 2 * time.Hour, awaits: true}, 0, kept},
		{"no response yet, no start", redraw{id: "b", responded: noResponse, awaits: true}, 0, saved},
		{"compacted, no response since", redraw{id: "b", responded: 3 * time.Hour, running: 4 * time.Hour, awaits: true}, 0, kept},
		{"resumed since", redraw{id: "b", responded: 3 * time.Hour, running: time.Second}, 0, saved},

		{"no response on record, opened before", redraw{id: "b", responded: noResponse, running: 2 * time.Hour}, 0, saved},
		{"a response from the future", redraw{id: "b", responded: -time.Hour, running: 2 * time.Hour}, 0, saved},
		{"no id", redraw{responded: 3 * time.Hour}, 0, saved},

		{"a's row about to go stale", redraw{id: "b", responded: 3 * time.Hour}, 59 * time.Minute, kept},
		{"a's row stale", redraw{id: "b", responded: 3 * time.Hour}, 61 * time.Minute, saved},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := statuslineEnv(t)
			opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: base, NoCache: true}
			Statusline(opts, a.payload(t, base), StatuslineNeeds{})
			if row := Status(opts).Tools[0]; !a.shows(row) {
				t.Fatalf("after a's redraw: %+v", row)
			}

			c.other.ctx = 5
			opts.Now = base.Add(c.after)
			if line := Statusline(opts, c.other.payload(t, opts.Now), StatuslineNeeds{}).Tools[0]; !c.other.shows(line) {
				t.Errorf("line = %+v, want the payload's own session whichever row is kept", line)
			}
			row := Status(opts).Tools[0]
			want, collected := c.other, opts.Now
			if c.want == kept {
				want, collected = a, base // a's row doesn't pass for just collected
			}
			if !want.shows(row) || row.Stale || row.CollectedAt == nil || *row.CollectedAt != collected.Local().Format(time.RFC3339) {
				b, _ := json.Marshal(row)
				t.Errorf("row = %s, want %+v's, collected at %v", b, want, collected)
			}

			// Whatever b's was, a is back with its next response.
			opts.Now = opts.Now.Add(time.Minute)
			a := redraw{id: "a", responded: time.Second, running: 3 * time.Hour, ctx: 81}
			Statusline(opts, a.payload(t, opts.Now), StatuslineNeeds{})
			if row := Status(opts).Tools[0]; !a.shows(row) {
				t.Errorf("after a's next response: %+v", row)
			}
		})
	}
}

// A response that isn't on record yet dates its session by the message before.
// One of another session's in between then holds on, until the redraw that
// finds the response on record.
func TestStatuslineSavesSessionOnceItsResponseIsOnRecord(t *testing.T) {
	root := statuslineEnv(t)
	now := time.Date(2026, 6, 12, 21, 0, 0, 0, time.UTC)
	opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}
	a := redraw{id: "a", responded: 5 * time.Second, ctx: 80}
	b := redraw{id: "b", responded: 20 * time.Minute, asked: 10 * time.Second, ctx: 5}
	Statusline(opts, a.payload(t, now), StatuslineNeeds{})
	Statusline(opts, b.payload(t, now), StatuslineNeeds{})
	if row := Status(opts).Tools[0]; !a.shows(row) {
		t.Errorf("b's response not on record: %+v, want a's row", row)
	}
	b.responded, b.asked = time.Second, 0
	Statusline(opts, b.payload(t, now), StatuslineNeeds{})
	if row := Status(opts).Tools[0]; !b.shows(row) {
		t.Errorf("b's response on record: %+v, want b's row", row)
	}
}

// Two sessions neither of which can be dated go by the redraw, and one that
// can't doesn't stand in the way of one that can.
func TestStatuslineSavesOverUndatedSession(t *testing.T) {
	root := statuslineEnv(t)
	now := time.Date(2026, 6, 12, 21, 0, 0, 0, time.UTC)
	opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}
	for _, r := range []redraw{
		{id: "a", responded: noResponse, running: 2 * time.Hour, ctx: 1},
		{id: "b", responded: noResponse, running: 3 * time.Hour, ctx: 2},
		{id: "a", responded: noResponse, running: 2 * time.Hour, ctx: 3},
		{id: "c", responded: 3 * time.Hour, ctx: 4},
	} {
		Statusline(opts, r.payload(t, now), StatuslineNeeds{})
		if row := Status(opts).Tools[0]; !r.shows(row) {
			t.Errorf("after %+v: %+v", r, row)
		}
	}
}

// The row kept takes the limits the redraw would have saved: a window it lacks
// or an older reading of one, but no newer reading undone (#330). That is
// between subscriptions; with another backend on either side the redraw leaves
// the snapshot as it is.
func TestStatuslineMergesLimitsIntoLaterSessionsRow(t *testing.T) {
	five, seven := "five_hour", "seven_day"
	for _, c := range []struct {
		name       string
		envA, envB string // set to 1 for the session's statusline
		a, b       map[string]float64
		want       map[string]float64
		untouched  bool
	}{
		{name: "a window a lacks", a: map[string]float64{seven: 50}, b: map[string]float64{five: 7, seven: 40}, want: map[string]float64{schema.WindowFiveHour: 7, schema.WindowWeekly: 50}},
		{name: "none in the redraw", a: map[string]float64{seven: 50}, want: map[string]float64{schema.WindowWeekly: 50}},
		{name: "none in a", b: map[string]float64{seven: 40}, want: map[string]float64{schema.WindowWeekly: 40}},
		{name: "the redraw on an API key", envB: "ANTHROPIC_API_KEY", a: map[string]float64{seven: 50}, want: map[string]float64{schema.WindowWeekly: 50}, untouched: true},
		{name: "a on an API key", envA: "ANTHROPIC_API_KEY", b: map[string]float64{seven: 40}, want: map[string]float64{}, untouched: true},
		{name: "a on Bedrock", envA: "CLAUDE_CODE_USE_BEDROCK", b: map[string]float64{seven: 40}, want: map[string]float64{}, untouched: true},
		{name: "a on Foundry", envA: "CLAUDE_CODE_USE_FOUNDRY", b: map[string]float64{seven: 40}, want: map[string]float64{}, untouched: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := statuslineEnv(t)
			now := time.Date(2026, 6, 12, 21, 0, 0, 0, time.UTC)
			opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}
			run := func(env string, r redraw) {
				clearClaudeBackendEnv(t)
				if env != "" {
					t.Setenv(env, "1")
				}
				Statusline(opts, r.payload(t, now), StatuslineNeeds{})
			}
			file := filepath.Join(os.Getenv("TACHO_CACHE_DIR"), "snapshot-claude-code.json")
			a := redraw{id: "a", responded: time.Minute, ctx: 80, limits: c.a}
			run(c.envA, a)
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			run(c.envB, redraw{id: "b", responded: 3 * time.Hour, ctx: 5, limits: c.b})
			after, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if c.untouched && string(after) != string(before) {
				t.Errorf("snapshot = %s\nwant it left as\n%s", after, before)
			}
			if row := Status(opts).Tools[0]; !a.shows(row) {
				t.Errorf("row = %+v, want a's", row)
			}
			got := snapshotUsed(t, now, root)
			if len(got) != len(c.want) {
				t.Errorf("limits = %v, want %v", got, c.want)
			}
			for w, used := range c.want {
				if got[w] != used {
					t.Errorf("limits = %v, want %v", got, c.want)
				}
			}
		})
	}
}

// Which row to keep is decided on the snapshot as it is once the lock is had:
// a session that responded and saved while this one waited isn't overwritten,
// though it did so after this run started. Without the lock nothing is saved.
func TestWriteStatuslineSnapshotKeepsSessionSavedWhileWaiting(t *testing.T) {
	now := time.Date(2026, 6, 12, 21, 0, 0, 0, time.UTC)
	const wait = 4 * time.Second
	for _, c := range []struct {
		name string
		err  error
	}{{"had", nil}, {"still held", errors.New("still held")}, {"unsupported", errors.ErrUnsupported}} {
		t.Run(c.name, func(t *testing.T) {
			root := statuslineEnv(t)
			clock := now
			opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, Clock: func() time.Time { return clock }, NoCache: true}
			a := redraw{id: "a", responded: time.Second, ctx: 80}
			b := redraw{id: "b", responded: time.Minute, ctx: 5}
			statusline(opts, b.payload(t, now), StatuslineNeeds{}, func(string) (func(), error) {
				clock = now.Add(wait)
				other := opts
				other.Now = clock
				Statusline(other, a.payload(t, clock), StatuslineNeeds{})
				return func() {}, c.err
			})
			opts.Now = clock
			if row := Status(opts).Tools[0]; !a.shows(row) {
				t.Errorf("row = %+v, want the one saved while waiting", row)
			}
		})
	}
}

// A snapshot of another config root's, or one written before the session's
// date was kept, gives way as before.
func TestStatuslineSavesOverSnapshotItCannotCompare(t *testing.T) {
	now := time.Date(2026, 6, 12, 21, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		alter func(snapshot map[string]any)
	}{
		{"no date", func(s map[string]any) { delete(s, "session_active_at") }},
		{"a date that can't be read", func(s map[string]any) { s["session_active_at"] = "yesterday" }},
		{"another root", func(s map[string]any) { s["root"] = filepath.Join(t.TempDir(), "other") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := statuslineEnv(t)
			opts := Options{ClaudeRoot: root, CodexRoot: t.TempDir(), Now: now, NoCache: true}
			a := redraw{id: "a", responded: time.Minute, ctx: 80}
			Statusline(opts, a.payload(t, now), StatuslineNeeds{})

			file := filepath.Join(os.Getenv("TACHO_CACHE_DIR"), "snapshot-claude-code.json")
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot map[string]any
			if err := json.Unmarshal(raw, &snapshot); err != nil {
				t.Fatal(err)
			}
			if _, ok := snapshot["session_active_at"]; !ok {
				t.Fatalf("snapshot = %s, want session_active_at", raw)
			}
			c.alter(snapshot)
			if raw, err = json.Marshal(snapshot); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, ok := cache.ReadSnapshot(schema.ToolClaudeCode, cache.SnapshotMaxAge, now, nil, root); ok != (c.name != "another root") {
				t.Errorf("altered snapshot served = %v", ok)
			}

			b := redraw{id: "b", responded: 3 * time.Hour, ctx: 5}
			Statusline(opts, b.payload(t, now), StatuslineNeeds{})
			if row := Status(opts).Tools[0]; !b.shows(row) {
				t.Errorf("row = %+v, want b's", row)
			}
		})
	}
}
