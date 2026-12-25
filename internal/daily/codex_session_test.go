package daily

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/pricing"
)

const (
	codexThread = "0197aaaa-0000-7000-8000-000000000001"
	codexParent = "0197aaaa-0000-7000-8000-000000000002"
	codexTurned = "0197aaaa-0000-7000-8000-000000000003" // a reverted thread's rollout id
	codexTurn2  = "0197aaaa-0000-7000-8000-000000000004"
)

// codexAt is a time of the day back days before daysClock's.
func codexAt(back int, clock string) string {
	_, today := daysClock()
	d := today.AddDate(0, 0, -back)
	ts, err := time.ParseInLocation("2006-01-02 15:04:05.000", d.Format("2006-01-02 ")+clock, time.Local)
	if err != nil {
		panic(err)
	}
	return ts.Format(time.RFC3339Nano)
}

// codexUnits is the usage of n responses alike: 1100 tokens each.
func codexUnits(n int) string {
	return fmt.Sprintf(`{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d,"total_tokens":%d}`, 1000*n, 400*n, 100*n, 1100*n)
}

func metaLine(ts, id, from string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"timestamp":%q%s}}`, ts, id, ts, from) + "\n"
}

// turnLine starts a turn: it is written at ts, when it started.
func turnLine(ts, model string) string {
	return startLine(ts, ts) + contextLine(ts, model)
}

func contextLine(ts, model string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"turn_context","payload":{"model":%q}}`, ts, model) + "\n"
}

// startLine and endLine are a turn's first and last line, written at ts: the
// turn's own time, at, is later or earlier than that in some rollouts.
func startLine(ts, at string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"task_started","started_at":%d}}`, ts, codexUnix(at)) + "\n"
}

func endLine(ts, at string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"task_complete","completed_at":%d}}`, ts, codexUnix(at)) + "\n"
}

func codexUnix(ts string) int64 {
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		panic(err)
	}
	return at.Unix()
}

func recordLine(ts, thread, response, model string, n int) string {
	if model != "" {
		model = fmt.Sprintf(`"model":%q,`, model)
	}
	return fmt.Sprintf(`{"timestamp":%q,"type":"token_usage_record","payload":{"thread_id":%q,"response_id":%q,%s"usage":%s,"thread_token_usage":%s}}`,
		ts, thread, response, model, codexUnits(n), codexUnits(999)) + "\n"
}

// totalLine is a token_count: the cumulative total, and the last response's.
func totalLine(ts string, n, last int) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":%s,"last_token_usage":%s}}}`,
		ts, codexUnits(n), codexUnits(last)) + "\n"
}

// bareTotalLine is a token_count that tells only the total.
func bareTotalLine(ts string, n int) string {
	return strings.Replace(totalLine(ts, n, 0), `"last_token_usage"`, `"other"`, 1)
}

// responseLines is one response as Codex 0.153 and later write it.
func responseLines(ts, thread, response string, n, total int) string {
	return recordLine(ts, thread, response, "", n) + totalLine(ts, total, n)
}

// A day holds what the thread's responses used on it, whatever the thread's
// history: another thread's responses and the thread's own repeated ones are
// not counted again, the responses the cumulative total leaves out are, and so
// is what was used before the thread was taken back to an earlier turn (#584).
// The figures don't depend on the window they are read in.
func TestCodexDaysCountsEachResponseOnce(t *testing.T) {
	const (
		forked  = `,"forked_from_id":"` + codexParent + `"`
		based   = forked + `,"history_base":{"thread_id":"` + codexParent + `","end_ordinal_exclusive":9}`
		revert  = `,"history_base":{"thread_id":"` + codexThread + `","end_ordinal_exclusive":9}`
		spawned = `,"parent_thread_id":"` + codexParent + `"`
	)
	type rollout struct {
		back int    // days ago its thread was made
		id   string // the end of its name
		text string
	}
	type used map[int]map[string]int // days ago → model → responses' worth
	a := func(n int) map[string]int { return map[string]int{"gpt-a": n} }

	parentToday := rollout{0, codexParent, metaLine(codexAt(0, "00:01:00.000"), codexParent, "") +
		turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
		responseLines(codexAt(0, "00:02:00.000"), codexParent, "p1", 1, 1) +
		responseLines(codexAt(0, "00:03:00.000"), codexParent, "p2", 2, 3)}
	parentYesterday := rollout{1, codexParent, metaLine(codexAt(1, "10:00:00.000"), codexParent, "") +
		turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
		responseLines(codexAt(1, "10:01:00.000"), codexParent, "p1", 1, 1) +
		responseLines(codexAt(1, "10:02:00.000"), codexParent, "p2", 2, 3)}
	// As parentYesterday, from before responses were recorded.
	parentOld := rollout{1, codexParent, metaLine(codexAt(1, "10:00:00.000"), codexParent, "") +
		turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
		totalLine(codexAt(1, "10:01:00.000"), 1, 1) +
		totalLine(codexAt(1, "10:02:00.000"), 3, 2)}
	// The parent's lines as they stand in a rollout forked from it, all with
	// the time they were copied at. The parent is a fork itself.
	copiedAt := codexAt(0, "00:10:00.130")
	copiedMeta := fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"timestamp":%q,"forked_from_id":%q}}`,
		copiedAt, codexParent, codexAt(1, "10:00:00.000"), codexTurned) + "\n"
	copied := copiedMeta + startLine(copiedAt, codexAt(1, "10:00:01.000")) + contextLine(copiedAt, "gpt-a") +
		responseLines(copiedAt, codexParent, "p1", 1, 1) +
		responseLines(copiedAt, codexParent, "p2", 2, 3)
	// In two turns, of which the second was still running.
	copiedOld := copiedMeta + startLine(copiedAt, codexAt(1, "10:00:01.000")) + contextLine(copiedAt, "gpt-a") +
		totalLine(copiedAt, 1, 1) + endLine(copiedAt, codexAt(1, "10:01:01.000")) +
		startLine(copiedAt, codexAt(1, "10:01:30.000")) + contextLine(copiedAt, "gpt-a") + totalLine(copiedAt, 3, 2)
	// A subagent's rollout of which every line has the time the thread was made.
	made := codexAt(0, "00:10:00.500")

	for _, tc := range []struct {
		name     string
		rollouts []rollout
		want     used
	}{
		{"recorded responses", []rollout{parentToday}, used{0: a(3)}},
		{"a fork that refers to its parent's history", []rollout{parentToday, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, based) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(4)}},
		{"a fork that copies its parent's lines", []rollout{parentToday, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + copied +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(4)}},
		{"a fork of yesterday's thread, referring to it", []rollout{parentYesterday, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, based) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(1), 1: a(3)}},
		{"a fork of yesterday's thread, with its lines", []rollout{parentYesterday, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + copied +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(1), 1: a(3)}},
		{"a fork with no response of its own yet", []rollout{parentYesterday, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + copied}},
			used{1: a(3)}},

		{"an older fork, with its parent's lines", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + copiedOld +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1) +
				totalLine(codexAt(0, "00:12:00.000"), 6, 2)}},
			used{0: a(3), 1: a(3)}},
		{"an older fork with no response of its own yet", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + copiedOld}},
			used{1: a(3)}},
		{"an older fork of a thread that recorded nothing, going on with records", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + copiedOld +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(1), 1: a(3)}},
		{"an older subagent whose total starts from its parent's", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1) +
				totalLine(codexAt(0, "00:11:30.000"), 4, 1) + // written again without a response
				totalLine(codexAt(0, "00:12:00.000"), 6, 2)}},
			used{0: a(3), 1: a(3)}},
		{"an older subagent whose total starts from nothing", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 1, 1) +
				totalLine(codexAt(0, "00:12:00.000"), 3, 2)}},
			used{0: a(3)}},
		{"an older subagent still in its first turn", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.500"), codexThread, spawned) + copiedOld +
				startLine(codexAt(0, "00:10:00.700"), codexAt(0, "00:10:00.000")) + contextLine(codexAt(0, "00:10:00.700"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1)}},
			used{0: a(1), 1: a(3)}},
		{"a total before any turn is what the other thread's had come to", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				totalLine(codexAt(0, "00:14:00.000"), 7, 2) +
				turnLine(codexAt(0, "00:14:00.000"), "gpt-a") +
				totalLine(codexAt(0, "00:14:00.000"), 8, 1)}},
			used{0: a(1)}},
		{"a total before the first of turns that don't tell when they ran", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				totalLine(codexAt(0, "00:14:00.000"), 7, 2) +
				contextLine(codexAt(0, "00:14:00.000"), "gpt-a") + totalLine(codexAt(0, "00:15:00.000"), 8, 1) +
				contextLine(codexAt(0, "00:16:00.000"), "gpt-a") + totalLine(codexAt(0, "00:17:00.000"), 10, 2)}},
			used{0: a(3)}},
		{"its parent's recorded responses, in turns that don't tell when they ran", []rollout{parentYesterday, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + contextLine(copiedAt, "gpt-a") +
				responseLines(copiedAt, codexParent, "p1", 1, 1) + responseLines(copiedAt, codexParent, "p2", 2, 3) +
				contextLine(codexAt(0, "00:10:01.000"), "gpt-a") + responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 4, 7)}},
			used{0: a(4), 1: a(3)}},
		{"going on from another thread, told by its history alone", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, strings.Replace(revert, codexThread, codexParent, 1)) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 7, 2)}},
			used{0: a(2)}},
		{"a thread's first total, after more than one response", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 7, 2)}},
			used{0: a(7)}},
		{"its first total, with only the last response recorded", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r3", 2, 7)}},
			used{0: a(7)}},
		{"its first total, with only the last response not recorded", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:11:00.000"), codexThread, "r1", "", 5) +
				totalLine(codexAt(0, "00:12:00.000"), 7, 2)}},
			used{0: a(7)}},
		{"a total that grew, with the last response told again", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 8, 8) + totalLine(codexAt(0, "00:12:00.000"), 9, 8) +
				recordLine(codexAt(0, "00:13:00.000"), codexThread, "r3", "", 2) + totalLine(codexAt(0, "00:13:00.000"), 11, 8)}},
			used{0: a(11)}},
		{"taken back, then a larger response", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 1, 1) + totalLine(codexAt(0, "00:12:00.000"), 3, 2) +
				totalLine(codexAt(0, "00:13:00.000"), 9, 8)}},
			used{0: a(11)}},
		{"a fork taken back to where it started", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1) +
				totalLine(codexAt(0, "00:12:00.000"), 8, 5)}},
			used{0: a(6)}},
		{"its parent's total, told again and again after its first record", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:11:00.000"), codexThread, "r1", "", 4) +
				totalLine(codexAt(0, "00:11:00.000"), 3, 2) + totalLine(codexAt(0, "00:12:00.000"), 3, 2) +
				totalLine(codexAt(0, "00:13:00.000"), 7, 4)}},
			used{0: a(4)}},
		{"records of two responses, then their totals", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:11:00.000"), codexThread, "r1", "", 1) + recordLine(codexAt(0, "00:11:00.000"), codexThread, "r2", "", 2) +
				totalLine(codexAt(0, "00:12:00.000"), 1, 1) + totalLine(codexAt(0, "00:12:00.000"), 3, 2)}},
			used{0: a(3)}},
		{"responses the total leaves out, not named", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 4) +
				recordLine(codexAt(0, "00:12:00.000"), codexThread, "", "", 1) + totalLine(codexAt(0, "00:12:00.000"), 4, 0) +
				recordLine(codexAt(0, "00:13:00.000"), codexThread, "", "", 2) + totalLine(codexAt(0, "00:13:00.000"), 4, 0)}},
			used{0: a(7)}},
		{"a response the total leaves out, one it holds, and one not recorded", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:11:00.000"), codexThread, "r1", "", 1) + recordLine(codexAt(0, "00:12:00.000"), codexThread, "r2", "", 2) +
				totalLine(codexAt(0, "00:13:00.000"), 6, 4)}},
			used{0: a(7)}},
		{"a total that grew by less than the response recorded", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 4) +
				recordLine(codexAt(0, "00:12:00.000"), codexThread, "r2", "", 5) + totalLine(codexAt(0, "00:12:00.000"), 6, 5)}},
			used{0: a(9)}},
		{"totals alone, taken back", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				bareTotalLine(codexAt(0, "00:11:00.000"), 5) +
				bareTotalLine(codexAt(0, "00:12:00.000"), 3) + bareTotalLine(codexAt(0, "00:13:00.000"), 4)}},
			used{0: a(6)}},
		{"a response as large as one the total left out before", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:11:00.000"), codexThread, "r1", "", 2) +
				totalLine(codexAt(0, "00:12:00.000"), 3, 3) + totalLine(codexAt(0, "00:13:00.000"), 5, 2)}},
			used{0: a(7)}},
		{"totals alone, told again from the start", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") + bareTotalLine(codexAt(1, "10:01:00.000"), 5)},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				bareTotalLine(codexAt(0, "00:10:01.000"), 1) + bareTotalLine(codexAt(0, "00:10:01.000"), 3) +
				bareTotalLine(codexAt(0, "00:10:01.000"), 5) + bareTotalLine(codexAt(0, "00:11:00.000"), 6)}},
			used{0: a(1), 1: a(5)}},
		{"taken back in another rollout, by a total without a time", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				totalLine(codexAt(1, "10:01:00.000"), 1, 1) + totalLine(codexAt(1, "10:02:00.000"), 3, 2)},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine("", 2, 1) + totalLine(codexAt(0, "00:12:00.000"), 4, 2)}},
			used{0: a(3), 1: a(3)}},
		{"its own recorded response, in a turn that could be its parent's", []rollout{{0, codexThread,
			metaLine(copiedAt, codexThread, forked) +
				startLine(copiedAt, copiedAt) + contextLine(copiedAt, "gpt-a") +
				responseLines(copiedAt, codexThread, "r1", 3, 3) + endLine(copiedAt, copiedAt)}},
			used{0: a(3)}},
		{"a rollout without times, older than one of the same day", []rollout{
			{1, codexThread, metaLine("", codexThread, "") + contextLine("", "gpt-a") + totalLine("", 1, 1)},
			{1, codexThread, metaLine(codexAt(1, "22:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "22:00:01.000"), "gpt-a") + totalLine(codexAt(1, "22:01:00.000"), 3, 2)},
			{0, codexThread, metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") + totalLine(codexAt(0, "00:02:00.000"), 7, 4)}},
			used{0: a(4), 1: a(3)}},
		{"a rollout with a record but no times, older than one of the same day", []rollout{
			{0, codexThread, metaLine("", codexThread, "") + contextLine("", "gpt-a") + responseLines("", codexThread, "r1", 1, 1)},
			{0, codexThread, metaLine(codexAt(0, "22:00:00.000"), codexThread, "") +
				turnLine(codexAt(0, "22:00:01.000"), "gpt-a") + responseLines(codexAt(0, "22:01:00.000"), codexThread, "r2", 2, 3)}},
			used{0: a(3)}},
		{"its parent's response and its own with the same id", []rollout{{0, codexThread,
			metaLine(copiedAt, codexThread, forked) +
				startLine(copiedAt, codexAt(1, "10:00:01.000")) + contextLine(copiedAt, "gpt-a") +
				responseLines(copiedAt, codexParent, "r1", 1, 1) + endLine(copiedAt, codexAt(1, "10:01:01.000")) +
				turnLine(codexAt(0, "00:11:00.000"), "gpt-a") +
				recordLine(codexAt(0, "00:12:00.000"), codexThread, "r1", "", 2) + totalLine(codexAt(0, "00:12:00.000"), 1, 0)}},
			used{0: a(2)}},
		{"a fork's first total, told with a response of its parent's", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:11:00.000"), codexThread, "f1", "", 4) + totalLine(codexAt(0, "00:11:00.000"), 7, 2)}},
			used{0: a(4)}},
		{"a fork whose first total is told with a response of its parent's, resumed", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, forked) + turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				recordLine(codexAt(1, "10:01:00.000"), codexThread, "f1", "", 4) + totalLine(codexAt(1, "10:01:00.000"), 7, 2)},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f2", 1, 8)}},
			used{0: a(1), 1: a(4)}},
		{"a fork resumed after its parent's total was told again", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, forked) + turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				recordLine(codexAt(1, "10:01:00.000"), codexThread, "f1", "", 4) + totalLine(codexAt(1, "10:01:00.000"), 3, 2)},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 7, 4)}},
			used{1: a(4)}},
		{"a thread taken back, its next total told with a response before", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r1", 3, 3) + responseLines(codexAt(0, "00:12:00.000"), codexThread, "r2", 1, 4) +
				turnLine(codexAt(0, "00:13:00.000"), "gpt-a") + recordLine(codexAt(0, "00:14:00.000"), codexThread, "r3", "", 2) +
				totalLine(codexAt(0, "00:14:00.000"), 5, 3)}},
			used{0: a(6)}},
		{"the same, as large as if it went on from another total", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r1", 1, 1) + responseLines(codexAt(0, "00:12:00.000"), codexThread, "r2", 2, 3) +
				responseLines(codexAt(0, "00:13:00.000"), codexThread, "r3", 3, 6) +
				turnLine(codexAt(0, "00:14:00.000"), "gpt-a") + recordLine(codexAt(0, "00:15:00.000"), codexThread, "r4", "", 5) +
				totalLine(codexAt(0, "00:15:00.000"), 8, 2)}},
			used{0: a(11)}},
		{"a fork's second total told with its first response, then taken back to where it started", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 11) +
				recordLine(codexAt(0, "00:12:00.000"), codexThread, "f2", "", 2) + totalLine(codexAt(0, "00:12:00.000"), 13, 1) +
				turnLine(codexAt(0, "00:13:00.000"), "gpt-a") + recordLine(codexAt(0, "00:14:00.000"), codexThread, "f3", "", 3) +
				totalLine(codexAt(0, "00:14:00.000"), 10, 5) + totalLine(codexAt(0, "00:14:00.000"), 13, 3)}},
			used{0: a(6)}},
		{"a fork resumed before it told a total", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, forked) + turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				recordLine(codexAt(1, "10:01:00.000"), codexThread, "f1", "", 4)},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f2", 1, 4)}},
			used{0: a(1), 1: a(4)}},
		{"a fork resumed before it used anything", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, forked) + turnLine(codexAt(1, "10:00:01.000"), "gpt-a")},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(1)}},
		{"the same, on one day, with a name that tells a later time: another zone's", []rollout{
			{0, codexThread, metaLine(codexAt(0, "00:05:00.000"), codexThread, forked) + turnLine(codexAt(0, "00:05:01.000"), "gpt-a")},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 4)}},
			used{0: a(1)}},
		{"a fork resumed before it used anything, by a version without records", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, forked) + turnLine(codexAt(1, "10:00:01.000"), "gpt-a")},
			{0, codexThread, metaLine(codexAt(0, "00:10:00.000"), codexThread, "") + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1)}},
			used{0: a(1)}},
		{"a fork's first total, with no record but its parent's", []rollout{{0, codexThread,
			metaLine(copiedAt, codexThread, forked) +
				startLine(copiedAt, codexAt(1, "10:00:01.000")) + contextLine(copiedAt, "gpt-a") +
				recordLine(copiedAt, codexParent, "p1", "", 2) + endLine(copiedAt, codexAt(1, "10:01:01.000")) +
				turnLine(codexAt(0, "00:11:00.000"), "gpt-a") + totalLine(codexAt(0, "00:12:00.000"), 7, 1)}},
			used{0: a(1)}},
		{"a fork taken back to where it started, its own and its parent's total told again", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "f1", 1, 11) + totalLine(codexAt(0, "00:11:01.000"), 11, 1) +
				turnLine(codexAt(0, "00:12:00.000"), "gpt-a") + recordLine(codexAt(0, "00:13:00.000"), codexThread, "f2", "", 2) +
				totalLine(codexAt(0, "00:13:00.000"), 10, 5) + totalLine(codexAt(0, "00:13:00.000"), 12, 2)}},
			used{0: a(3)}},
		{"a clock set back between a record and its total", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r1", 1, 1) +
				recordLine(codexAt(0, "00:12:00.000"), codexThread, "r2", "", 2) + totalLine(codexAt(0, "00:05:00.000"), 3, 2) +
				totalLine(codexAt(0, "00:06:00.000"), 7, 4)}},
			used{0: a(7)}},
		{"its parent's turn, with a record that doesn't name the thread", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, forked) +
				startLine(copiedAt, codexAt(1, "10:00:01.000")) + contextLine(copiedAt, "gpt-a") +
				responseLines(copiedAt, "", "p1", 2, 2) + endLine(copiedAt, codexAt(1, "10:01:01.000"))}},
			used{}},
		{"another thread's total, and no turn yet", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) +
				totalLine(codexAt(0, "00:14:00.000"), 7, 2)}},
			used{}},
		{"its parent's turns, then its own, all with the time it was made", []rollout{parentOld, {0, codexThread,
			metaLine(made, codexThread, spawned) + contextLine(made, "gpt-a") + totalLine(made, 1, 1) +
				startLine(made, made) + totalLine(made, 2, 1) + endLine(made, codexAt(1, "10:01:30.000")) + endLine(made, made) +
				startLine(made, codexAt(1, "10:01:40.000")) + contextLine(made, "gpt-a") + totalLine(made, 3, 1) +
				startLine(made, made) + contextLine(made, "gpt-a") + totalLine(made, 4, 1) + totalLine(made, 6, 2) +
				endLine(made, codexAt(0, "00:20:00.000"))}},
			used{0: a(3), 1: a(3)}},
		{"only its own turns, all with the time it was made", []rollout{parentOld, {0, codexThread,
			metaLine(made, codexThread, spawned) + contextLine(made, "gpt-a") + totalLine(made, 3, 2) +
				startLine(made, made) + totalLine(made, 4, 1) + endLine(made, codexAt(0, "00:20:00.000")) + endLine(made, made) +
				startLine(made, codexAt(0, "00:21:00.000")) + contextLine(made, "gpt-a") + totalLine(made, 6, 2)}},
			used{0: a(3), 1: a(3)}},
		{"its parent's aborted turn, then its own, all with the time it was made", []rollout{parentOld, {0, codexThread,
			metaLine(made, codexThread, spawned) + contextLine(made, "gpt-a") + totalLine(made, 1, 1) +
				startLine(made, made) + totalLine(made, 3, 2) +
				strings.Replace(endLine(made, codexAt(1, "10:02:30.000")), "task_complete", "turn_aborted", 1) +
				startLine(made, made) + contextLine(made, "gpt-a") + totalLine(made, 4, 1)}},
			used{0: a(1), 1: a(3)}},
		{"an older subagent with a turn of its own that never ended", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) + copiedOld +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") + totalLine(codexAt(0, "00:11:00.000"), 4, 1) +
				turnLine(codexAt(0, "00:12:00.000"), "gpt-a") + totalLine(codexAt(0, "00:13:00.000"), 6, 2)}},
			used{0: a(3), 1: a(3)}},
		{"an older subagent that starts by compacting its parent's conversation", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) + turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				strings.Replace(totalLine(codexAt(0, "00:10:02.000"), 3, 0), `"total_tokens":0}`, `"total_tokens":76431}`, 1) +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1)}},
			used{0: a(1), 1: a(3)}},
		{"a subagent whose turns don't tell when they ran", []rollout{parentOld, {0, codexThread,
			metaLine(codexAt(0, "00:10:00.000"), codexThread, spawned) + contextLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 4, 1) +
				totalLine(codexAt(0, "00:12:00.000"), 6, 2)}},
			used{0: a(3), 1: a(3)}},

		{"reverted the same day", []rollout{
			{0, codexThread, metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r1", 1, 1) +
				responseLines(codexAt(0, "00:03:00.000"), codexThread, "r2", 4, 5)},
			{0, codexThread + "_" + codexTurned, metaLine(codexAt(0, "00:10:00.000"), codexThread, revert) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r3", 2, 3)}},
			used{0: a(7)}},
		{"reverted the next day, to the same total", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				responseLines(codexAt(1, "10:01:00.000"), codexThread, "r1", 1, 1) +
				responseLines(codexAt(1, "10:02:00.000"), codexThread, "r2", 2, 3)},
			{0, codexThread + "_" + codexTurned, metaLine(codexAt(0, "00:10:00.000"), codexThread, revert) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r3", 2, 3)}},
			used{0: a(2), 1: a(3)}},
		{"reverted twice", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				responseLines(codexAt(1, "10:01:00.000"), codexThread, "r1", 1, 1) +
				responseLines(codexAt(1, "10:02:00.000"), codexThread, "r2", 2, 3)},
			{1, codexThread + "_" + codexTurned, metaLine(codexAt(1, "11:00:00.000"), codexThread, revert) +
				turnLine(codexAt(1, "11:00:01.000"), "gpt-a") +
				responseLines(codexAt(1, "11:01:00.000"), codexThread, "r3", 3, 4)},
			{0, codexThread + "_" + codexTurn2, metaLine(codexAt(0, "00:10:00.000"), codexThread, revert) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:11:00.000"), codexThread, "r4", 5, 6)}},
			used{0: a(5), 1: a(6)}},
		{"reverted before responses were recorded", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				totalLine(codexAt(1, "10:01:00.000"), 1, 1) +
				totalLine(codexAt(1, "10:02:00.000"), 9, 8)},
			{0, codexThread + "_" + codexTurned, metaLine(codexAt(0, "00:10:00.000"), codexThread, revert) +
				turnLine(codexAt(0, "00:10:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:11:00.000"), 3, 2) +
				totalLine(codexAt(0, "00:12:00.000"), 4, 1)}},
			used{0: a(3), 1: a(9)}},
		{"a total that falls within a rollout", []rollout{{1, codexThread,
			metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				totalLine(codexAt(1, "10:01:00.000"), 5, 5) +
				totalLine(codexAt(1, "10:02:00.000"), 2, 2) +
				totalLine(codexAt(1, "10:03:00.000"), 3, 1) +
				totalLine(codexAt(0, "00:01:00.000"), 1, 1) +
				totalLine(codexAt(0, "00:02:00.000"), 3, 2)}},
			used{0: a(3), 1: a(8)}},
		{"a total told again when the thread is taken back to it", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:02:00.000"), 1, 1) +
				totalLine(codexAt(0, "00:03:00.000"), 9, 8) +
				totalLine(codexAt(0, "00:04:00.000"), 1, 1) +
				totalLine(codexAt(0, "00:05:00.000"), 3, 2)}},
			used{0: a(11)}},

		{"a response the total leaves out", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r1", 1, 1) +
				recordLine(codexAt(0, "00:03:00.000"), codexThread, "compact", "", 5) +
				responseLines(codexAt(0, "00:04:00.000"), codexThread, "r2", 1, 2)}},
			used{0: a(7)}},
		{"records from partway on", []rollout{{1, codexThread,
			metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				totalLine(codexAt(1, "10:01:00.000"), 1, 1) +
				totalLine(codexAt(1, "10:02:00.000"), 3, 2) +
				responseLines(codexAt(1, "10:03:00.000"), codexThread, "r3", 1, 4) +
				totalLine(codexAt(0, "00:01:00.000"), 6, 2) +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r5", 1, 7) +
				totalLine(codexAt(0, "00:03:00.000"), 8, 1)}},
			used{0: a(4), 1: a(4)}},
		{"a record without a time", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				recordLine("", codexThread, "r1", "", 1) + totalLine(codexAt(0, "00:02:00.000"), 1, 1) +
				responseLines(codexAt(0, "00:03:00.000"), codexThread, "r2", 2, 3)}},
			used{0: a(3)}},
		{"a response on each side of midnight", []rollout{{1, codexThread,
			metaLine(codexAt(1, "23:50:00.000"), codexThread, "") +
				turnLine(codexAt(1, "23:50:01.000"), "gpt-a") +
				recordLine(codexAt(1, "23:59:59.999"), codexThread, "r1", "", 1) + totalLine(codexAt(0, "00:00:00.001"), 1, 1) +
				responseLines(codexAt(0, "00:01:00.000"), codexThread, "r2", 2, 3)}},
			used{0: a(2), 1: a(1)}},
		{"a resumed thread that repeats its responses", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				responseLines(codexAt(1, "10:01:00.000"), codexThread, "r1", 1, 1)},
			{0, codexThread, metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:01:02.000"), codexThread, "r1", 1, 1) +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r2", 2, 3)}},
			used{0: a(2), 1: a(1)}},
		{"a resumed thread's response before its rollout tells the model", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-b") +
				responseLines(codexAt(1, "10:01:00.000"), codexThread, "r1", 1, 1)},
			{0, codexThread, metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				responseLines(codexAt(0, "00:01:02.000"), codexThread, "r2", 2, 3) +
				turnLine(codexAt(0, "00:01:03.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r3", 4, 7)}},
			used{0: {"gpt-b": 2, "gpt-a": 4}, 1: {"gpt-b": 1}}},
		{"a compaction the total holds, told with what is left", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r1", 1, 1) +
				recordLine(codexAt(0, "00:03:00.000"), codexThread, "compact", "", 5) + totalLine(codexAt(0, "00:03:00.000"), 6, 1) +
				responseLines(codexAt(0, "00:04:00.000"), codexThread, "r2", 2, 8)}},
			used{0: a(8)}},
		{"the total again between a record and its total", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "r1", 1, 1) +
				recordLine(codexAt(0, "00:03:00.000"), codexThread, "r2", "", 2) +
				totalLine(codexAt(0, "00:03:00.000"), 1, 1) + totalLine(codexAt(0, "00:03:00.000"), 3, 2)}},
			used{0: a(3)}},
		{"records that don't name their responses", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), codexThread, "", 1, 1) +
				responseLines(codexAt(0, "00:03:00.000"), codexThread, "", 2, 3)}},
			used{0: a(3)}},
		{"a total without a time, after midnight", []rollout{{1, codexThread,
			metaLine(codexAt(1, "23:50:00.000"), codexThread, "") +
				turnLine(codexAt(1, "23:50:01.000"), "gpt-a") +
				totalLine(codexAt(1, "23:51:00.000"), 1, 1) + totalLine(codexAt(0, "00:01:00.000"), 3, 2) +
				totalLine("", 7, 4) + totalLine(codexAt(0, "00:03:00.000"), 15, 8)}},
			used{0: a(14), 1: a(1)}},
		{"a record that doesn't name its thread", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				responseLines(codexAt(0, "00:02:00.000"), "", "r1", 1, 1)}},
			used{0: a(1)}},
		{"an older resumed thread that repeats its totals", []rollout{
			{1, codexThread, metaLine(codexAt(1, "10:00:00.000"), codexThread, "") +
				turnLine(codexAt(1, "10:00:01.000"), "gpt-a") +
				totalLine(codexAt(1, "10:01:00.000"), 1, 1) +
				totalLine(codexAt(1, "10:02:00.000"), 3, 2)},
			{0, codexThread, metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				totalLine(codexAt(0, "00:01:02.000"), 1, 1) +
				totalLine(codexAt(0, "00:01:02.000"), 3, 2) +
				totalLine(codexAt(0, "00:02:00.000"), 4, 1)}},
			used{0: a(1), 1: a(3)}},
		{"a new thread's total before any turn", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				totalLine(codexAt(0, "00:01:00.500"), 1, 1) +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a")}},
			used{0: {"": 1}}},
		{"the model a response names, or else its turn's", []rollout{{0, codexThread,
			metaLine(codexAt(0, "00:01:00.000"), codexThread, "") +
				turnLine(codexAt(0, "00:01:01.000"), "gpt-a") +
				recordLine(codexAt(0, "00:02:00.000"), codexThread, "r1", "", 1) +
				recordLine(codexAt(0, "00:03:00.000"), codexThread, "r2", "gpt-b", 2) +
				turnLine(codexAt(0, "00:03:30.000"), "gpt-b") +
				recordLine(codexAt(0, "00:04:00.000"), codexThread, "r3", "", 4)}},
			used{0: {"gpt-a": 1, "gpt-b": 6}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			now, today := daysClock()
			for i, r := range tc.rollouts {
				name := "rollout-" + today.AddDate(0, 0, -r.back).Format("2006-01-02") + fmt.Sprintf("T%02d-00-00-", i+1) + r.id + ".jsonl"
				mod := today.Add(time.Hour)
				if !strings.Contains(r.text, today.Format("2006-01-02")) {
					mod = today.AddDate(0, 0, -r.back).Add(20 * time.Hour)
				}
				writeFile(t, filepath.Join(codexDayDir(root, now, r.back), name), r.text, mod)
			}
			prices := pricing.Table{"gpt-a": {In: 2, Out: 10, CacheRead: 0.5}, "gpt-b": {In: 20, Out: 100, CacheRead: 5}}
			for _, days := range []int{1, 2, 7, 30} {
				got, err := CodexDays(root, DayStartFrom(today, 1-days), DayStartFrom(today, 1), prices)
				if err != nil {
					t.Fatal(err)
				}
				for back := range days {
					var tokens int64
					var cost float64
					for model, n := range tc.want[back] {
						tokens += int64(1100 * n)
						cost += prices[model].CodexCost(int64(1000*n), int64(400*n), int64(100*n))
					}
					day := got[dayKeyBack(today, back)]
					if day.Tokens != tokens || day.Input+day.Output != tokens || math.Abs(day.Cost-cost) > 1e-12 {
						t.Errorf("%d days, %d back: %d tokens, $%v; want %d, $%v", days, back, day.Tokens, day.Cost, tokens, cost)
					}
				}
			}
		})
	}
}

// Usage without any time is of the time its rollout's name tells, if that is of
// the day whose directory holds it, and else of the end of that day.
func TestCodexUsesDatedByTheRollout(t *testing.T) {
	_, today := daysClock()
	end := DayStartFrom(today, 1).Add(-time.Nanosecond)
	for name, want := range map[string]time.Time{
		"rollout-" + today.Format("2006-01-02") + "T21-04-05-" + codexThread + ".jsonl":                   today.Add(21*time.Hour + 4*time.Minute + 5*time.Second),
		"rollout-" + today.AddDate(0, 0, -1).Format("2006-01-02") + "T21-04-05-" + codexThread + ".jsonl": end,
		"rollout-" + codexThread + ".jsonl": end,
	} {
		day := codex.DayDir("", today)
		u := codexUses{{}, {}}.dated(codex.RolloutFile{Path: filepath.Join(day, name), Day: day})
		for _, e := range u {
			if !e.ts.Equal(want) || !e.order.Equal(want) {
				t.Errorf("%s: %v, in the place of %v, want %v", name, e.ts, e.order, want)
			}
		}
	}
}
