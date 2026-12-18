package codex

import (
	"bytes"
	"os"
	"testing"
)

// FuzzParseEvent feeds Codex's rollout lines through the decode path the
// collector takes (#549): the envelope, then the token_count or turn_context
// payload. Usable is in it too: it is the collector's test of every decoded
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
	f.Fuzz(func(t *testing.T, line []byte) {
		ev, ok := ParseEvent(line)
		if !ok {
			return
		}
		if tc := ev.TokenCount(); tc != nil {
			tc.Usable()
		}
		ev.TurnContext()
	})
}
