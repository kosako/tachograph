package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"
)

// The fuzz targets below read what Claude Code writes: the statusline payload
// and the transcript lines (#549). Whatever the input, they must return
// without panicking. The seeds are the inputs the tests already use, so every
// go test runs them; the scheduled fuzz workflow mutates them.

// fuzzEnvs are the environments FuzzStatusline picks the backend from: the
// payload's rate limits are kept on a subscription only, and an API key gives
// way to a payload that carries them.
var fuzzEnvs = []map[string]string{
	{},
	{"ANTHROPIC_API_KEY": "sk-test"},
	{"CLAUDE_CODE_USE_BEDROCK": "1"},
	{"CLAUDE_CODE_USE_VERTEX": "1", "ANTHROPIC_API_KEY": "sk-test"},
	{"CLAUDE_CODE_USE_FOUNDRY": "1", "ANTHROPIC_API_KEY": "sk-test"},
}

func FuzzStatusline(f *testing.F) {
	payload, err := os.ReadFile("testdata/statusline_input.json")
	if err != nil {
		f.Fatal(err)
	}
	// fromStatusline reads the file the payload names in transcript_path, so a
	// mutated path would read whatever file it names on the machine running
	// the fuzzer, and a device such as /dev/zero never ends. Only the seed's
	// own transcript in testdata is read; the transcript's contents are
	// FuzzUsageLines' to mutate.
	var seed StatuslineInput
	if err := json.Unmarshal(payload, &seed); err != nil || seed.TranscriptPath == "" {
		f.Fatalf("the seed payload names no transcript: %v", err)
	}
	transcript := seed.TranscriptPath
	for _, input := range [][]byte{
		payload,
		// TestFromStatuslineMissingUsedPercentage's and
		// TestFromStatuslineLimitsObservedAt's payloads.
		[]byte(`{"model":{"id":"claude-x","display_name":"X"},"rate_limits":{"five_hour":{"resets_at":1779646858},"seven_day":{"used_percentage":null,"resets_at":1779646858}}}`),
		[]byte(`{"model":{"id":"claude-x"},"rate_limits":{"five_hour":{"used_percentage":12,"resets_at":1779646858},"seven_day":{"used_percentage":3,"resets_at":1779646858}}}`),
	} {
		for env := range fuzzEnvs {
			f.Add(input, uint8(env))
		}
	}
	now := time.Date(2026, 6, 12, 12, 5, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, input []byte, env uint8) {
		// The same decode as fromStatusline's: when it fails, fromStatusline
		// returns before reading any file.
		var in StatuslineInput
		if json.Unmarshal(input, &in) == nil && in.TranscriptPath != "" && in.TranscriptPath != transcript {
			t.Skip("names a transcript other than the seed's")
		}
		vars := fuzzEnvs[int(env)%len(fuzzEnvs)]
		fromStatusline(Options{Now: now, Clock: func() time.Time { return now }, StatuslineInput: input, Getenv: func(k string) string { return vars[k] }})
	})
}

// FuzzUsageLines also holds lastUsageLine to its contract: it finds the last
// line EachUsageLine visits that is an API response's, as TestLastUsageLine
// checks for its cases (#375, #597).
func FuzzUsageLines(f *testing.F) {
	b, err := os.ReadFile("testdata/clauderoot/projects/-Users-example-dev-project/abc12345-1234-5678-9abc-def012345678.jsonl")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(b)
	for _, c := range lastUsageLineCases() {
		f.Add([]byte(c.in))
	}
	for _, c := range eachCallCases() {
		f.Add([]byte(c.line()))
	}
	noFuture := time.Unix(1<<40, 0) // after any date a line can carry
	f.Fuzz(func(t *testing.T, b []byte) {
		var responses []TranscriptLine
		if err := EachUsageLine(bytes.NewReader(b), func(l TranscriptLine) {
			l.Message.EachCall(func(string, *Usage) {})
			if l.Message.Model != syntheticModel {
				responses = append(responses, l)
			}
		}); err != nil {
			t.Fatal(err)
		}
		last, _, ok := lastUsageLine(b, noFuture, false)
		if ok != (len(responses) > 0) {
			t.Fatalf("lastUsageLine found a line: %v, EachUsageLine visited %d responses", ok, len(responses))
		}
		if ok && !reflect.DeepEqual(last, responses[len(responses)-1]) {
			t.Fatalf("lastUsageLine = %+v, EachUsageLine's last response = %+v", last, responses[len(responses)-1])
		}
	})
}
