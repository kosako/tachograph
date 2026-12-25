package codex

import (
	"bytes"
	"os"
	"testing"
)

// FuzzParseEvent feeds Codex's rollout lines through the decode path the
// collectors take (#549): the envelope, then the payload of each type of line
// they read. Usable is in it too: it is the collector's test of every decoded
// token_count, and where rate_limits.credits, whose shape the decode leaves
// open, is looked into. Whatever the line, they must return without
// panicking. The seeds are the inputs the tests already use, so every go test
// runs them; the scheduled fuzz workflow mutates them.
func FuzzParseEvent(f *testing.F) {
	rollout, err := os.ReadFile("testdata/codexroot/sessions/2026/05/24/rollout-2026-05-24T17-56-23-019e5933-2289-7e72-88fd-c494201693fa.jsonl")
	if err != nil {
		f.Fatal(err)
	}
	for _, line := range bytes.Split(rollout, []byte("\n")) {
		f.Add(line)
	}
	for _, c := range tokenCountUsableCases() {
		f.Add([]byte(c.line))
	}
	f.Add([]byte(`{"timestamp":"2026-12-22T15:41:40.076Z","type":"token_usage_record","payload":{"thread_id":"t","response_id":"r","model":"gpt-6.2-sol","usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":10,"total_tokens":110}}}`))
	f.Add([]byte(`{"timestamp":"2026-12-22T15:41:40.786Z","type":"session_meta","payload":{"id":"t","timestamp":"2026-12-22T15:41:40.516Z","forked_from_id":"p","history_base":{"thread_id":"p","end_ordinal_exclusive":45}}}`))
	f.Add([]byte(`{"timestamp":"2026-12-22T15:41:40.082Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t","started_at":1798040500,"completed_at":1798040501,"duration_ms":130}}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		ev, ok := ParseEvent(line)
		if !ok {
			return
		}
		if tc := ev.TokenCount(); tc != nil {
			tc.Usable()
		}
		ev.TurnContext()
		ev.UsageRecord()
		if turn := ev.Turn(); turn != nil {
			turn.Started()
			turn.Ended()
		}
		ev.SessionMeta().Continues()
	})
}
