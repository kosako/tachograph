package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

// bucketTcLine builds a token_count tagged with a rate_limits.limit_id. Codex
// writes one token_count per limit bucket: "codex" carries the account's
// windows, while buckets such as "premium" (no windows) or model-specific
// ones like "codex_bengalfox" can follow it within the same turn (#258).
// windowMins <= 0 leaves primary null.
func bucketTcLine(ts, limitID string, total int64, windowMins int, used float64) string {
	primary := "null"
	if windowMins > 0 {
		primary = fmt.Sprintf(`{"used_percent":%g,"window_minutes":%d,"resets_at":1790000000}`, used, windowMins)
	}
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"cached_input_tokens":0,"output_tokens":0,"total_tokens":%d},"model_context_window":200000},"rate_limits":{"limit_id":%q,"primary":%s,"secondary":null,"credits":{"has_credits":false,"unlimited":false,"balance":"0"},"plan_type":"plus"}}}`,
		ts, total, total, limitID, primary)
}

func bucketDay(t *testing.T) (root, day string) {
	t.Helper()
	root = t.TempDir()
	day = filepath.Join(root, "sessions", "2026", "09", "26")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, day
}

func onlyLimit(t *testing.T, gotLimits int, wantMins int, gotMins *int, gotUsed *float64, wantUsed float64) {
	t.Helper()
	if gotLimits != 1 {
		t.Fatalf("len(Limits) = %d, want 1", gotLimits)
	}
	if gotMins == nil || *gotMins != wantMins {
		t.Errorf("WindowMinutes = %v, want %d", gotMins, wantMins)
	}
	if gotUsed == nil || *gotUsed != wantUsed {
		t.Errorf("UsedPct = %v, want %v", gotUsed, wantUsed)
	}
}

// A "premium" token_count (usage info and plan, but no windows) written right
// after the "codex" one must not replace the account's limits: the limits
// come from the codex bucket, while session usage still comes from the
// latest token_count.
func TestCollectLimitsIgnorePremiumBucketAtEnd(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000001.jsonl",
		ctxLine("2026-09-26T10:00:00.000Z", "gpt-x", "/x")+"\n"+
			bucketTcLine("2026-09-26T10:05:00.000Z", "codex", 100, 10080, 40)+"\n"+
			bucketTcLine("2026-09-26T10:05:01.000Z", "premium", 110, 0, 0),
		time.Date(2026, 9, 26, 10, 5, 1, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:06:00Z")
	got := Collect(Options{Root: root, Now: now})
	if got.Error != nil {
		t.Fatalf("Error = %+v", got.Error)
	}
	var mins *int
	var used *float64
	if len(got.Limits) > 0 {
		mins, used = got.Limits[0].WindowMinutes, got.Limits[0].UsedPct
	}
	onlyLimit(t, len(got.Limits), 10080, mins, used, 40)
	if got.Plan == nil || *got.Plan != "plus" {
		t.Errorf("Plan = %v, want plus", got.Plan)
	}
	if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != 110 {
		t.Errorf("Session.Tokens = %+v, want 110 from the latest token_count", got.Session)
	}
}

// A model-specific bucket (e.g. "codex_bengalfox") has its own weekly window;
// it must not stand in for the account's codex window.
func TestCollectLimitsIgnoreModelSpecificBucket(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000002.jsonl",
		ctxLine("2026-09-26T10:00:00.000Z", "gpt-x", "/x")+"\n"+
			bucketTcLine("2026-09-26T10:05:00.000Z", "codex", 100, 10080, 40)+"\n"+
			bucketTcLine("2026-09-26T10:05:01.000Z", "codex_bengalfox", 110, 10080, 90),
		time.Date(2026, 9, 26, 10, 5, 1, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:06:00Z")
	got := Collect(Options{Root: root, Now: now})
	var mins *int
	var used *float64
	if len(got.Limits) > 0 {
		mins, used = got.Limits[0].WindowMinutes, got.Limits[0].UsedPct
	}
	onlyLimit(t, len(got.Limits), 10080, mins, used, 40)
}

// When the freshest rollout holds only non-codex buckets, its session usage
// still wins, but the limits come from the freshest codex bucket in an older
// rollout — rate limits are account-global.
func TestCollectLimitsFromOlderRolloutWhenNewestHasNoCodexBucket(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000003.jsonl",
		ctxLine("2026-09-26T10:00:00.000Z", "gpt-old", "/old")+"\n"+
			bucketTcLine("2026-09-26T10:05:00.000Z", "codex", 100, 10080, 40),
		time.Date(2026, 9, 26, 10, 5, 0, 0, time.UTC))
	writeRollout(t, day, "rollout-2026-09-26T10-08-00-019e5933-2289-7e72-88fd-000000000004.jsonl",
		ctxLine("2026-09-26T10:08:00.000Z", "gpt-new", "/new")+"\n"+
			bucketTcLine("2026-09-26T10:10:00.000Z", "premium", 500, 0, 0),
		time.Date(2026, 9, 26, 10, 10, 0, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:11:00Z")
	got := Collect(Options{Root: root, Now: now})
	if got.Error != nil {
		t.Fatalf("Error = %+v", got.Error)
	}
	if got.Model == nil || got.Model.ID != "gpt-new" {
		t.Errorf("Model = %+v, want gpt-new (the freshest session)", got.Model)
	}
	if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != 500 {
		t.Errorf("Session.Tokens = %+v, want 500 from the freshest session", got.Session)
	}
	var mins *int
	var used *float64
	if len(got.Limits) > 0 {
		mins, used = got.Limits[0].WindowMinutes, got.Limits[0].UsedPct
	}
	onlyLimit(t, len(got.Limits), 10080, mins, used, 40)
}

// The limits search is bounded: limits more than the stale window older than
// the freshest session are not resurrected (they could only render stale, and
// a session that never carries limits must not make every rollout get read).
func TestCollectLimitsSearchBoundedByStaleWindow(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T01-00-00-019e5933-2289-7e72-88fd-000000000005.jsonl",
		ctxLine("2026-09-26T01:00:00.000Z", "gpt-old", "/old")+"\n"+
			bucketTcLine("2026-09-26T01:05:00.000Z", "codex", 100, 10080, 40),
		time.Date(2026, 9, 26, 1, 5, 0, 0, time.UTC))
	writeRollout(t, day, "rollout-2026-09-26T10-08-00-019e5933-2289-7e72-88fd-000000000006.jsonl",
		ctxLine("2026-09-26T10:08:00.000Z", "gpt-new", "/new")+"\n"+
			tcLine("2026-09-26T10:10:00.000Z", 500),
		time.Date(2026, 9, 26, 10, 10, 0, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:11:00Z")
	got := Collect(Options{Root: root, Now: now})
	if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != 500 {
		t.Errorf("Session.Tokens = %+v, want 500 from the freshest session", got.Session)
	}
	if got.Limits != nil || got.Plan != nil {
		t.Errorf("Limits = %+v, Plan = %v, want none (limits 9h older than the session are out of range)", got.Limits, got.Plan)
	}
	if got.Stale {
		t.Error("Stale = true, want false (the session itself is fresh)")
	}
}

// The stale-window bound applies to the limits' event time, not the file's
// mtime: an older rollout touched recently (a later non-token event) must not
// contribute limits recorded 9h before the freshest session.
func TestCollectLimitsBoundByEventTimeNotMtime(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T01-00-00-019e5933-2289-7e72-88fd-000000000007.jsonl",
		ctxLine("2026-09-26T01:00:00.000Z", "gpt-old", "/old")+"\n"+
			bucketTcLine("2026-09-26T01:05:00.000Z", "codex", 100, 10080, 40)+"\n"+
			ctxLine("2026-09-26T10:09:00.000Z", "gpt-old", "/old"),
		time.Date(2026, 9, 26, 10, 9, 0, 0, time.UTC))
	writeRollout(t, day, "rollout-2026-09-26T10-08-00-019e5933-2289-7e72-88fd-000000000008.jsonl",
		ctxLine("2026-09-26T10:08:00.000Z", "gpt-new", "/new")+"\n"+
			tcLine("2026-09-26T10:10:00.000Z", 500),
		time.Date(2026, 9, 26, 10, 10, 0, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:11:00Z")
	got := Collect(Options{Root: root, Now: now})
	if got.Limits != nil || got.Plan != nil {
		t.Errorf("Limits = %+v, Plan = %v, want none (limits recorded 9h before the session)", got.Limits, got.Plan)
	}
	if got.Stale {
		t.Error("Stale = true, want false (the session itself is fresh)")
	}
}

// When session and limits come from different token_counts, collected_at and
// stale follow the older one: here the limits (10:05) are past the 5h stale
// threshold at 15:07 while the session (10:10) is not.
func TestCollectCollectedAtFollowsOlderSource(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000009.jsonl",
		ctxLine("2026-09-26T10:00:00.000Z", "gpt-old", "/old")+"\n"+
			bucketTcLine("2026-09-26T10:05:00.000Z", "codex", 100, 10080, 40),
		time.Date(2026, 9, 26, 10, 5, 0, 0, time.UTC))
	writeRollout(t, day, "rollout-2026-09-26T10-08-00-019e5933-2289-7e72-88fd-000000000010.jsonl",
		ctxLine("2026-09-26T10:08:00.000Z", "gpt-new", "/new")+"\n"+
			bucketTcLine("2026-09-26T10:10:00.000Z", "premium", 500, 0, 0),
		time.Date(2026, 9, 26, 10, 10, 0, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T15:07:00Z")
	got := Collect(Options{Root: root, Now: now})
	if len(got.Limits) != 1 {
		t.Fatalf("len(Limits) = %d, want 1 (limits within the window are used)", len(got.Limits))
	}
	want := time.Date(2026, 9, 26, 10, 5, 0, 0, time.UTC)
	if got.CollectedAt == nil {
		t.Fatal("CollectedAt is nil")
	}
	if at, err := time.Parse(time.RFC3339, *got.CollectedAt); err != nil || !at.Equal(want) {
		t.Errorf("CollectedAt = %s, want %s (the older source)", *got.CollectedAt, want.Local().Format(time.RFC3339))
	}
	if !got.Stale {
		t.Error("Stale = false, want true (the limits are 5h02m old)")
	}
}

// lastEvents stops looking for limits past the stale window once the
// session's token_count and turn_context are found, instead of parsing a
// limits-less session back to its start.
func TestLastEventsLimitsSearchBounded(t *testing.T) {
	lines := [][]byte{
		[]byte(bucketTcLine("2026-09-26T03:00:00.000Z", "codex", 50, 10080, 40)),
		[]byte(ctxLine("2026-09-26T09:59:00.000Z", "gpt-x", "/x")),
		[]byte(tcLine("2026-09-26T10:00:00.000Z", 100)),
	}
	read := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	found, _ := lastEvents(lines, read)
	if found.tc == nil || found.turn == nil {
		t.Fatalf("tc = %v, turn = %v, want both found", found.tc, found.turn)
	}
	if found.windows != nil || found.account != nil {
		t.Errorf("windows = %+v, account = %+v, want nil (7h before the session, past the window)", found.windows, found.account)
	}
	// Within the window the same line is found.
	lines[0] = []byte(bucketTcLine("2026-09-26T06:00:00.000Z", "codex", 50, 10080, 40))
	if found, _ := lastEvents(lines, read); found.windows == nil || found.account == nil {
		t.Errorf("windows = %v, account = %v, want the codex bucket 4h before the session", found.windows, found.account)
	}
}

// A non-account bucket's token_count carrying only a plan (no usage info, no
// windows) is not usable: when it is all the freshest rollout holds, the
// previous valid session — with its account limits — keeps showing.
func TestCollectSkipsPlanOnlyNonAccountBucket(t *testing.T) {
	root, day := bucketDay(t)
	writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000011.jsonl",
		ctxLine("2026-09-26T10:00:00.000Z", "gpt-valid", "/v")+"\n"+
			bucketTcLine("2026-09-26T10:05:00.000Z", "codex", 150, 10080, 40),
		time.Date(2026, 9, 26, 10, 5, 0, 0, time.UTC))
	writeRollout(t, day, "rollout-2026-09-26T10-06-00-019e5933-2289-7e72-88fd-000000000012.jsonl",
		ctxLine("2026-09-26T10:06:00.000Z", "gpt-plan-only", "/p")+"\n"+
			`{"timestamp":"2026-09-26T10:06:01.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"premium","primary":null,"secondary":null,"credits":{"has_credits":false,"unlimited":false,"balance":"0"},"plan_type":"plus"}}}`,
		time.Date(2026, 9, 26, 10, 6, 1, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:07:00Z")
	got := Collect(Options{Root: root, Now: now})
	if got.Error != nil {
		t.Fatalf("Error = %+v", got.Error)
	}
	if got.Model == nil || got.Model.ID != "gpt-valid" {
		t.Errorf("Model = %+v, want gpt-valid (the plan-only premium token_count must not win)", got.Model)
	}
	if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != 150 {
		t.Errorf("Session.Tokens = %+v, want the valid session's 150", got.Session)
	}
	var mins *int
	var used *float64
	if len(got.Limits) > 0 {
		mins, used = got.Limits[0].WindowMinutes, got.Limits[0].UsedPct
	}
	onlyLimit(t, len(got.Limits), 10080, mins, used, 40)
}

func TestAccountLimits(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{bucketTcLine("2026-09-26T10:00:00Z", "codex", 1, 10080, 1), true},
		{bucketTcLine("2026-09-26T10:00:00Z", "premium", 1, 0, 0), false},
		{bucketTcLine("2026-09-26T10:00:00Z", "codex_bengalfox", 1, 10080, 1), false},
		{tcLine("2026-09-26T10:00:00Z", 1), false}, // no rate_limits at all
		// Legacy token_counts carry no limit_id; they are the account bucket.
		{`{"timestamp":"2026-09-26T10:00:00Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"primary":{"used_percent":5,"window_minutes":300,"resets_at":1},"secondary":null,"plan_type":null}}}`, true},
	}
	for i, c := range cases {
		ev, ok := ParseEvent([]byte(c.line))
		if !ok {
			t.Fatalf("case %d: ParseEvent failed", i)
		}
		tc := ev.TokenCount()
		if tc == nil {
			t.Fatalf("case %d: not a token_count", i)
		}
		if got := tc.AccountLimits(); got != c.want {
			t.Errorf("case %d: AccountLimits() = %v, want %v", i, got, c.want)
		}
	}
}

// schema.md promises limits in ascending window_minutes, but Codex reports
// primary / secondary in whatever order the server assigns them (the weekly
// window moved to primary when the 5h one was lifted in 2026-07). A 5h window
// returning as secondary must still come first (#268).
func TestCollectLimitsAscendingWindowMinutes(t *testing.T) {
	root, day := bucketDay(t)
	tc := `{"timestamp":"2026-09-26T10:05:00.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1,"cached_input_tokens":0,"output_tokens":0,"total_tokens":1},"model_context_window":200000},"rate_limits":{"limit_id":"codex","primary":{"used_percent":40,"window_minutes":10080,"resets_at":1790000000},"secondary":{"used_percent":7,"window_minutes":300,"resets_at":1790000000},"credits":null,"plan_type":"plus"}}}`
	writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000268.jsonl",
		ctxLine("2026-09-26T10:00:00.000Z", "gpt-x", "/x")+"\n"+tc,
		time.Date(2026, 9, 26, 10, 5, 0, 0, time.UTC))

	now, _ := time.Parse(time.RFC3339, "2026-09-26T10:06:00Z")
	got := Collect(Options{Root: root, Now: now})
	if got.Error != nil {
		t.Fatalf("Error = %+v", got.Error)
	}
	var order []string
	for _, l := range got.Limits {
		order = append(order, l.Window)
	}
	if len(order) != 2 || order[0] != "5h" || order[1] != "weekly" {
		t.Errorf("limit windows = %v, want [5h weekly]", order)
	}
}

// A window of unknown length sorts after the ones whose length is known,
// whichever slot the server put it in; two of them keep the server's order
// (#600).
func TestCollectLimitsUnknownLengthLast(t *testing.T) {
	const unknown, week, month = `{"used_percent":1,"window_minutes":null}`, `{"used_percent":2,"window_minutes":10080}`, `{"used_percent":3,"window_minutes":43200}`
	for _, tc := range []struct{ name, primary, secondary, want string }{
		{"unknown first", unknown, week, "[weekly 2 unknown 1]"},
		{"unknown second", month, unknown, "[720h 3 unknown 1]"},
		{"both unknown", unknown, `{"used_percent":4}`, "[unknown 1 unknown 4]"},
		{"other lengths", month, week, "[weekly 2 720h 3]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, day := bucketDay(t)
			event := `{"timestamp":"2026-09-26T10:05:00.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","primary":` + tc.primary + `,"secondary":` + tc.secondary + `,"credits":null,"plan_type":"free"}}}`
			writeRollout(t, day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000600.jsonl",
				ctxLine("2026-09-26T10:00:00.000Z", "gpt-x", "/x")+"\n"+event,
				time.Date(2026, 9, 26, 10, 5, 0, 0, time.UTC))
			now, _ := time.Parse(time.RFC3339, "2026-09-26T10:06:00Z")
			got := Collect(Options{Root: root, Now: now})
			var order []any
			for _, l := range got.Limits {
				order = append(order, l.Window, *l.UsedPct)
			}
			if s := fmt.Sprint(order); s != tc.want {
				t.Errorf("limits = %s, want %s (error %+v)", s, tc.want, got.Error)
			}
		})
	}
}

// The account's limits come from the latest token_count that carries them: a
// turn writes several, and every rollout keeps its own, so the readings
// compete within a file and across files, and an older one would show the
// wrong headroom (#579). The mtimes only order the visit: none is before the
// latest event, so no rollout is skipped unread whichever is visited first.
func TestCollectLimitsFromLatestObservation(t *testing.T) {
	type rollout struct {
		// The account limits' observations in the file, oldest first: when,
		// by minutes past 10:00, and the use they report.
		minutes []int
		used    []float64
	}
	for _, c := range []struct {
		name string
		// Rollouts in the order pickSession visits them.
		visited     []rollout
		wantUsed    float64
		wantSession int64
	}{
		{"one file, several in a turn", []rollout{{[]int{1, 2, 3}, []float64{40, 45, 50}}}, 50, 3},
		{"files visited oldest observation first", []rollout{
			{[]int{1}, []float64{40}}, {[]int{2}, []float64{45}}, {[]int{3}, []float64{50}},
		}, 50, 3},
		{"files visited newest observation first", []rollout{
			{[]int{3}, []float64{50}}, {[]int{2}, []float64{45}}, {[]int{1}, []float64{40}},
		}, 50, 3},
		// The reading can also fall, when the window resets: the latest
		// observation counts, not the highest use.
		{"use fell since, one file", []rollout{{[]int{1, 2}, []float64{90, 5}}}, 5, 2},
		{"use fell since, across files", []rollout{
			{[]int{1}, []float64{90}}, {[]int{2}, []float64{5}},
		}, 5, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			mod := time.Date(2026, 9, 26, 10, 3, 0, 0, time.UTC)
			for i, r := range c.visited {
				lines := ctxLine("2026-09-26T10:00:00.000Z", "gpt-x", "/x")
				for j, min := range r.minutes {
					// The session total repeats the minute, so it names the
					// token_count it came from.
					lines += "\n" + bucketTcLine(fmt.Sprintf("2026-09-26T10:%02d:00.000Z", min), "codex", int64(min), 10080, r.used[j])
				}
				// With equal mtimes the path decides, the highest first.
				name := fmt.Sprintf("rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-%012d.jsonl", len(c.visited)-i)
				writeRollout(t, day, name, lines, mod)
			}

			now := time.Date(2026, 9, 26, 10, 4, 0, 0, time.UTC)
			got := Collect(Options{Root: root, Now: now})
			if got.Error != nil {
				t.Fatalf("Error = %+v", got.Error)
			}
			var mins *int
			var used *float64
			if len(got.Limits) > 0 {
				mins, used = got.Limits[0].WindowMinutes, got.Limits[0].UsedPct
			}
			onlyLimit(t, len(got.Limits), 10080, mins, used, c.wantUsed)
			if got.Session == nil || got.Session.Tokens == nil || got.Session.Tokens.Total != c.wantSession {
				t.Errorf("Session.Tokens = %+v, want %d from the latest token_count", got.Session, c.wantSession)
			}
		})
	}
}

// A rollout that can't be read doesn't end the search: the limits still come
// from one visited after it. The broken link goes first or second, before and
// after a session has been found, which are two ways to pass over it (#590).
func TestCollectLimitsReadPastUnreadableRollout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on windows")
	}
	for _, c := range []struct {
		name string
		// How far the mtimes of the two readable rollouts (the second holds the
		// later limits) are from the link's. That is when it was made, since
		// nothing sets a broken link's, so the events are timed from it too.
		firstMod, secondMod time.Duration
		linkAt              int // the link's place in the order pickSession visits
	}{
		{"link visited first", -time.Hour, -2 * time.Hour, 0},
		{"link visited second", time.Hour, -time.Hour, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			link := filepath.Join(day, "rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000002.jsonl")
			if err := os.Symlink(filepath.Join(root, "gone"), link); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(link)
			if err != nil {
				t.Fatal(err)
			}
			start := info.ModTime().Add(-3 * time.Hour) // before every mtime
			at := func(minute int) time.Time { return start.Add(time.Duration(minute) * time.Minute) }
			write := func(name string, minute int, used float64, mod time.Time) {
				writeRollout(t, day, name, ctxLine(start.Format(time.RFC3339Nano), "gpt-x", "/x")+"\n"+
					bucketTcLine(at(minute).Format(time.RFC3339Nano), "codex", int64(minute), 10080, used), mod)
			}
			write("rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000001.jsonl", 1, 40, info.ModTime().Add(c.firstMod))
			write("rollout-2026-09-26T10-00-00-019e5933-2289-7e72-88fd-000000000003.jsonl", 2, 50, info.ModTime().Add(c.secondMod))
			if files, err := rolloutsByMtime(SessionsDir(root)); err != nil || len(files) != 3 || files[c.linkAt].Path != link {
				t.Fatalf("visits %+v (%v), want the link at %d of 3", files, err, c.linkAt)
			}

			got := Collect(Options{Root: root, Now: at(4)})
			if got.Error != nil {
				t.Fatalf("Error = %+v, want the readable rollouts' values", got.Error)
			}
			var mins *int
			var used *float64
			if len(got.Limits) > 0 {
				mins, used = got.Limits[0].WindowMinutes, got.Limits[0].UsedPct
			}
			onlyLimit(t, len(got.Limits), 10080, mins, used, 50)
		})
	}
}

// planTcLine is the account's token_count as Codex writes one now and then: a
// plan, but both windows null (#599). balance is the credits', "" for none.
func planTcLine(ts, plan, balance string, total int64) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"cached_input_tokens":0,"output_tokens":0,"total_tokens":%d},"model_context_window":200000},"rate_limits":{"limit_id":"codex","primary":null,"secondary":null,"credits":{"has_credits":%t,"unlimited":false,"balance":%q},"plan_type":%q}}}`,
		ts, total, total, balance != "", balance, plan)
}

// A token_count of the account with a plan and no windows doesn't take back
// the windows read just before it, in its own rollout or another: they stay,
// dated by their own token_count, which the row is then as old as, while the
// plan, the credits, and the session are the later one's. With no windows in
// reach the plan shows alone (#599).
func TestCollectKeepsWindowsBesidePlanOnlyLimits(t *testing.T) {
	const sessionID = "019e5933-2289-7e72-88fd-"
	windows := func(ts string) string { return bucketTcLine(ts, "codex", 100, 10080, 40) }
	plan := planTcLine("2026-09-26T10:05:20.000Z", "pro", "12.5", 110)
	type rollout struct {
		lines string
		mod   string // the file's mtime, which orders the visit: newest first
	}
	for _, c := range []struct {
		name        string
		rollouts    []rollout
		windows     bool
		collectedAt string
	}{
		{"one rollout", []rollout{
			{windows("2026-09-26T10:05:00.000Z") + "\n" + plan, "10:05:20"},
		}, true, "10:05:00"},
		{"windows in a rollout visited second", []rollout{
			{plan, "10:05:20"}, {windows("2026-09-26T10:05:00.000Z"), "10:05:00"},
		}, true, "10:05:00"},
		{"windows in a rollout visited first", []rollout{
			{plan, "10:05:20"}, {windows("2026-09-26T10:05:00.000Z"), "10:06:00"},
		}, true, "10:05:00"},
		{"later windows elsewhere", []rollout{
			{windows("2026-09-26T10:04:00.000Z") + "\n" + plan, "10:05:20"},
			{windows("2026-09-26T10:05:00.000Z"), "10:05:00"},
		}, true, "10:05:00"},
		{"a window as secondary", []rollout{
			{strings.NewReplacer(`"primary":{`, `"secondary":{`, `"secondary":null`, `"primary":null`).
				Replace(windows("2026-09-26T10:05:00.000Z")) + "\n" + plan, "10:05:20"},
		}, true, "10:05:00"},
		{"no windows", []rollout{{plan, "10:05:20"}}, false, "10:05:20"},
		{"windows too old beside the session, one rollout", []rollout{
			{windows("2026-09-26T05:05:00.000Z") + "\n" + plan, "10:05:20"},
		}, false, "10:05:20"},
		// The walk doesn't go on for windows past the stale threshold: a
		// rollout last written before it isn't read, or the reading planted in
		// this one, later than its mtime, would show.
		{"windows in a rollout too old to read", []rollout{
			{plan, "10:05:20"}, {windows("2026-09-26T10:05:00.000Z"), "05:05:00"},
		}, false, "10:05:20"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			for i, r := range c.rollouts {
				mod, err := time.Parse(time.RFC3339, "2026-09-26T"+r.mod+"Z")
				if err != nil {
					t.Fatal(err)
				}
				writeRollout(t, day, fmt.Sprintf("rollout-2026-09-26T05-00-00-%s%012d.jsonl", sessionID, i),
					ctxLine("2026-09-26T05:00:00.000Z", "gpt-x", "/x")+"\n"+r.lines, mod)
			}
			now, _ := time.Parse(time.RFC3339, "2026-09-26T10:06:00Z")
			got := Collect(Options{Root: root, Now: now})
			if got.Error != nil {
				t.Fatalf("Error = %+v", got.Error)
			}
			if got.Plan == nil || *got.Plan != "pro" || got.Credits == nil || *got.Credits != 12.5 || got.Backend != schema.BackendSubscription {
				t.Errorf("Plan = %v, Credits = %v, Backend = %q, want the later token_count's pro, 12.5, subscription", got.Plan, got.Credits, got.Backend)
			}
			if got.Session == nil || got.Session.ID == nil || *got.Session.ID != sessionID+"000000000000" || got.Session.Tokens == nil || got.Session.Tokens.Total != 110 {
				t.Errorf("Session = %+v, want the later token_count's, with 110 tokens", got.Session)
			}
			want, _ := time.Parse(time.RFC3339, "2026-09-26T"+c.collectedAt+"Z")
			if got.CollectedAt == nil || *got.CollectedAt != want.Local().Format(time.RFC3339) || got.Stale {
				t.Errorf("CollectedAt = %v, Stale = %v, want %s and fresh", got.CollectedAt, got.Stale, c.collectedAt)
			}
			if !c.windows {
				if got.Limits != nil {
					t.Errorf("Limits = %+v, want none", got.Limits)
				}
				return
			}
			if len(got.Limits) != 1 {
				t.Fatalf("Limits = %+v, want the weekly window", got.Limits)
			}
			l := got.Limits[0]
			onlyLimit(t, 1, 10080, l.WindowMinutes, l.UsedPct, 40)
			if l.ObservedAt == nil || *l.ObservedAt != want.Local().Format(time.RFC3339) {
				t.Errorf("ObservedAt = %v, want the windows' own %s", l.ObservedAt, c.collectedAt)
			}
		})
	}
}

// An account without windows costs no more reading than one without limits: a
// rollout is read past its tail only until that reaches back past the stale
// threshold, its own or that of a fresher rollout read before it, or past the
// windows already found. Only for the session on display is all of it read, for
// the model (#599).
func TestCollectPlanOnlyLimitsBoundTheReading(t *testing.T) {
	// output is more than a tail of it, from at.
	output := func(at string) string {
		filler := `{"timestamp":"2026-09-26T` + at + `.000Z","type":"response_item","payload":{"text":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
		return strings.Repeat(filler, tailBytes*3/2/len(filler))
	}
	turn := func(at string) string { return ctxLine("2026-09-26T"+at+".000Z", "gpt-x", "/x") + "\n" }
	plan := func(at string) string { return planTcLine("2026-09-26T"+at+".000Z", "pro", "", 110) }
	windows := func(at string) string { return bucketTcLine("2026-09-26T"+at+".000Z", "codex", 100, 10080, 40) }
	latest := turn("10:05:20") + plan("10:05:20")
	const all = -1
	for _, c := range []struct {
		name     string
		rollouts []string // visited in this order
		reads    []int64  // after the tails'
		windows  bool
	}{
		{"its own threshold", []string{output("05:00:00") + latest}, nil, false},
		{"a fresher rollout's", []string{latest, output("05:00:00") + turn("06:05:20") + plan("06:05:20")}, nil, false},
		{"a fresher rollout's, the turn out of the tail", []string{latest, turn("04:59:00") + output("05:00:00") + plan("05:06:00")}, nil, false},
		{"a fresher rollout's, no token_count in the tail", []string{latest, turn("04:59:00") + output("05:00:00")}, nil, false},
		{"a fresher rollout's, out of the tail", []string{latest, turn("03:59:00") + strings.Repeat(output("04:00:00"), 4) + output("06:00:00") + plan("06:05:20")}, []int64{2 * tailBytes}, false},
		{"a fresher rollout's, windows out of the tail", []string{latest, turn("06:00:00") + windows("06:00:00") + "\n" + output("06:01:00")}, []int64{2 * tailBytes}, true},
		{"a fresher rollout's, windows out of the tail and the turn between", []string{turn("10:05:20") + bucketTcLine("2026-09-26T10:05:20.000Z", "premium", 110, 0, 0),
			windows("10:00:00") + "\n" + output("10:01:00") + turn("10:02:00") + output("10:03:00") + tcLine("2026-09-26T10:04:00.000Z", 100)}, []int64{2 * tailBytes, 4 * tailBytes}, true},
		{"a fresher rollout's, windows in the tail and the turn out of it", []string{latest, turn("10:00:00") + output("10:01:00") + windows("10:05:00")}, nil, true},
		{"the windows already found", []string{turn("10:05:20") + windows("10:05:20"), output("10:05:10") + latest}, nil, true},
		{"none, while there is no session", []string{latest + "\n" + output("10:05:30")}, []int64{all}, false},
		{"none, for the session on display", []string{turn("10:05:00") + windows("10:05:00"), turn("04:59:00") + output("05:00:00") + plan("10:05:20")}, []int64{all}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, day := bucketDay(t)
			for i, lines := range c.rollouts {
				writeRollout(t, day, fmt.Sprintf("rollout-2026-09-26T04-00-00-019e5933-2289-7e72-88fd-%012d.jsonl", i), lines,
					time.Date(2026, 9, 26, 10, 5, 40-i, 0, time.UTC))
			}
			var reads []int64
			rereadHook = func(size int64) { reads = append(reads, size) }
			t.Cleanup(func() { rereadHook = nil })

			now, _ := time.Parse(time.RFC3339, "2026-09-26T10:06:00Z")
			got := Collect(Options{Root: root, Now: now})
			if !slices.Equal(reads, c.reads) {
				t.Errorf("read past the tails: %v, want %v", reads, c.reads)
			}
			if got.Plan == nil || (got.Limits != nil) != c.windows || got.Model == nil || got.Model.ID != "gpt-x" {
				t.Errorf("Plan = %v, Limits = %+v, Model = %+v; want a plan, windows: %v, and gpt-x", got.Plan, got.Limits, got.Model, c.windows)
			}
		})
	}
}
