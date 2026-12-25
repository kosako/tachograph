package claude

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// lastUsageLine walks a transcript from the end and finds the last response
// EachUsageLine visits, whatever follows it: turns without usage, blank and
// CRLF line ends, lines that only mention "usage", malformed or half-written
// lines (#375), and the ones Claude Code writes itself (#597), which
// EachUsageLine does visit.
func TestLastUsageLine(t *testing.T) {
	for _, c := range lastUsageLineCases() {
		t.Run(c.name, func(t *testing.T) {
			got, _, ok := lastUsageLine([]byte(c.in), time.Now(), false)
			if ok != (c.want != "") || got.Timestamp != c.want {
				t.Errorf("lastUsageLine = %q, %v, want %q", got.Timestamp, ok, c.want)
			}
			last := ""
			if err := EachUsageLine(strings.NewReader(c.in), func(l TranscriptLine) { last = l.Timestamp }); err != nil {
				t.Fatal(err)
			}
			visited := c.want
			if c.synthetic != "" {
				visited = c.synthetic
			}
			if last != visited {
				t.Errorf("EachUsageLine's last line = %q, want %q", last, visited)
			}
		})
	}
}

type lastUsageLineCase struct {
	name string
	in   string
	want string // the found line's timestamp; "" when there is none
	// synthetic is the timestamp of the last line Claude Code wrote itself,
	// when that comes after the last response; "" otherwise.
	synthetic string
}

// lastUsageLineCases are TestLastUsageLine's transcripts, which seed
// FuzzUsageLines too (#549).
func lastUsageLineCases() []lastUsageLineCase {
	response := func(ts string) string {
		return `{"timestamp":"` + ts + `","message":{"id":"msg_` + ts + `","usage":{"input_tokens":1,"output_tokens":1}}}`
	}
	block := func(ts string) string { // one content block of response msg_a
		return `{"timestamp":"` + ts + `","requestId":"req_a","message":{"id":"msg_a","usage":{"input_tokens":1,"output_tokens":1}}}`
	}
	synthetic := func(ts string) string { // as Claude Code writes it: with an id, all zeros
		return `{"timestamp":"` + ts + `","message":{"id":"` + ts + `","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}`
	}
	return []lastUsageLineCase{
		{name: "empty", in: "", want: ""},
		{name: "no usage", in: `{"type":"user","timestamp":"t1"}` + "\n", want: ""},
		{name: "one line, no newline", in: response("t1"), want: "t1"},
		{name: "the first line", in: response("t1") + "\n" + `{"type":"user","timestamp":"t2"}`, want: "t1"},
		{name: "the last of several", in: response("t1") + "\n" + response("t2") + "\n" + response("t3") + "\n", want: "t3"},
		{name: "blank and CRLF line ends", in: response("t1") + "\r\n" + response("t2") + "\r\n\r\n\n  \n", want: "t2"},
		{
			name: "later turns without usage",
			in: response("t1") + "\n" + response("t2") + "\n" + `{"type":"user","timestamp":"t3"}` + "\n" +
				`{"type":"user","timestamp":"t4","content":"the \"usage\" flag"}` + "\n",
			want: "t2",
		},
		{
			name: "usage outside an assistant message",
			in: response("t1") + "\n" + `{"timestamp":"t2","message":{"usage":null}}` + "\n" +
				`{"timestamp":"t3","usage":{"input_tokens":1}}` + "\n",
			want: "t1",
		},
		{
			name: "malformed and half-written lines",
			in: response("t1") + "\n" + `{"timestamp":"t2","message":{"usage":` + "\n" +
				strings.TrimSuffix(response("t3"), "}}}"),
			want: "t1",
		},
		{name: "the newest block of one response", in: block("t1") + "\n" + block("t2") + "\n" + block("t3") + "\n", want: "t3"},
		{name: "synthetic lines after it", in: response("t1") + "\n" + synthetic("t2") + "\n" + synthetic("t3") + "\n", want: "t1", synthetic: "t3"},
		{name: "a synthetic line before it", in: synthetic("t1") + "\n" + response("t2") + "\n", want: "t2"},
		{name: "synthetic lines only", in: synthetic("t1") + "\n" + synthetic("t2") + "\n", want: "", synthetic: "t2"},
	}
}

// EachCall reports the response's own figures and each advisor call's, under
// the advisor's model, and nothing else in iterations: the answering model's
// entries are already in the top-level figures, and a fallback's can be too
// (#577).
func TestEachCall(t *testing.T) {
	for _, c := range eachCallCases() {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			err := EachUsageLine(strings.NewReader(c.line()), func(l TranscriptLine) {
				l.Message.EachCall(func(model string, u *Usage) {
					_, oneHour, _, writes := u.CacheWrites()
					got = append(got, fmt.Sprintf("%s in=%d write=%d(1h %d) read=%d out=%d", model, u.InputTokens, writes, oneHour, u.CacheReadInputTokens, u.OutputTokens))
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			want := append([]string{"claude-sonnet-5-6 in=100 write=0(1h 0) read=0 out=10"}, c.want...)
			if !slices.Equal(got, want) {
				t.Errorf("calls = %q, want %q", got, want)
			}
		})
	}
}

type eachCallCase struct {
	name       string
	iterations string   // the usage's iterations value; "" leaves the key out
	want       []string // the calls after the response's own
}

func (c eachCallCase) line() string {
	it := ""
	if c.iterations != "" {
		it = `,"iterations":` + c.iterations
	}
	return `{"timestamp":"t1","requestId":"req_a","message":{"id":"msg_a","model":"claude-sonnet-5-6","usage":{"input_tokens":100,"output_tokens":10` + it + `}}}`
}

// eachCallCases are TestEachCall's usages, which seed FuzzUsageLines too.
func eachCallCases() []eachCallCase {
	const (
		own     = `{"type":"message","input_tokens":60,"output_tokens":4}`
		advisor = `{"type":"advisor_message","model":"claude-fable-5-2","input_tokens":1000,"cache_creation_input_tokens":300,"cache_read_input_tokens":50,"output_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":200}}`
		counted = "claude-fable-5-2 in=1000 write=300(1h 200) read=50 out=200"
	)
	return []eachCallCase{
		{name: "no iterations key"},
		{name: "null", iterations: `null`},
		{name: "empty", iterations: `[]`},
		{name: "the answering model only", iterations: `[` + own + `]`},
		{name: "an advisor call", iterations: `[` + own + `,` + advisor + `,` + own + `]`, want: []string{counted}},
		{name: "two advisor calls", iterations: `[` + advisor + `,` + advisor + `]`, want: []string{counted, counted}},
		{name: "other types", iterations: `[` + own + `,{"type":"fallback_message","model":"claude-opus-5-6","input_tokens":7,"output_tokens":7},{"type":"compaction","input_tokens":7,"output_tokens":7},{"input_tokens":7}]`},
		{name: "not a list", iterations: `{"type":"message"}`},
		{name: "another type in an unknown shape", iterations: `[{"type":"next","input_tokens":{"text":7}}]`},
		{name: "an advisor call beside an unknown shape", iterations: `[7,{"type":"next","input_tokens":"many"},` + advisor + `]`, want: []string{counted}},
	}
}

// lastUsageLineOf finds in a file, read from its end, the line lastUsageLine
// finds in the whole of it — wherever the parts it reads cut the transcript
// (#581).
func TestLastUsageLineOf(t *testing.T) {
	type file struct{ name, in, want string }
	var files []file
	for _, c := range lastUsageLineCases() {
		files = append(files, file{c.name, c.in, c.want})
	}

	response := func(ts string) string {
		return `{"timestamp":"` + ts + `","message":{"id":"msg_` + ts + `","usage":{"input_tokens":1,"output_tokens":1}}}` + "\n"
	}
	// turn is a line without usage of n bytes, its newline included.
	turn := func(n int) string {
		const head, tail = `{"type":"user","content":"`, `"}` + "\n"
		return head + strings.Repeat("x", n-len(head)-len(tail)) + tail
	}
	const part = transcriptTailBytes
	line := response("t2")
	// The first part read starts at each of these places in t2's line.
	for _, cut := range []int{-1, 0, 1, len(line) / 2, len(line) - 1, len(line), len(line) + 1} {
		files = append(files, file{
			fmt.Sprintf("the first part starts %d bytes into the line", cut),
			response("t1") + turn(100) + line + turn(part-len(line)+cut), "t2",
		})
	}
	files = append(files,
		file{"a later line in the first part", response("t1") + turn(part) + response("t2") + turn(100), "t2"},
		file{"the line itself longer than the first part", response("t1") +
			`{"timestamp":"t2","message":{"content":"` + strings.Repeat("x", 2*part) + `","usage":{"input_tokens":1}}}` + "\n", "t2"},
		file{"a turn longer than the first part after it", response("t1") + turn(2*part), "t1"},
		file{"many turns after it", response("t1") + strings.Repeat(turn(part/2), 12), "t1"},
		file{"no usage in several parts", strings.Repeat(turn(part/2), 12), ""},
	)
	for _, c := range files {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, []byte(c.in), 0o644); err != nil {
				t.Fatal(err)
			}
			got, _, ok, err := lastUsageLineOf(path, time.Now, false)
			if err != nil {
				t.Fatal(err)
			}
			if ok != (c.want != "") || got.Timestamp != c.want {
				t.Errorf("lastUsageLineOf = %q, %v, want %q", got.Timestamp, ok, c.want)
			}
			whole, _, wholeOK := lastUsageLine([]byte(c.in), time.Now(), false)
			if ok != wholeOK || got.Timestamp != whole.Timestamp {
				t.Errorf("lastUsageLineOf = %q, %v, but lastUsageLine over the whole file = %q, %v", got.Timestamp, ok, whole.Timestamp, wholeOK)
			}
		})
	}

	if _, _, _, err := lastUsageLineOf(filepath.Join(t.TempDir(), "missing.jsonl"), time.Now, false); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lastUsageLineOf(missing) error = %v, want not exist", err)
	}
	// A directory's size reads as 0 on some systems (Windows): still a
	// failure to read, not a transcript without usage.
	if _, _, ok, err := lastUsageLineOf(t.TempDir(), time.Now, false); err == nil {
		t.Errorf("lastUsageLineOf(directory) = %v, nil, want an error", ok)
	}
}
