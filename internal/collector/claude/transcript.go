// Transcript-line parsing shared by this collector and internal/daily. The
// on-disk transcript format is an external contract owned by Claude Code, so
// its line structure, usage fields, and dedup rule live here in one place.

package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/kosako/tachograph/internal/jsonl"
	"github.com/kosako/tachograph/internal/schema"
)

// TranscriptLine is one transcript entry carrying assistant usage.
type TranscriptLine struct {
	Timestamp string             `json:"timestamp"`
	SessionID string             `json:"sessionId"`
	CWD       string             `json:"cwd"`
	RequestID string             `json:"requestId"`
	Message   *TranscriptMessage `json:"message"`
}

type TranscriptMessage struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	Usage *Usage `json:"usage"`
}

// Usage is one assistant response's token usage.
type Usage struct {
	InputTokens              int64          `json:"input_tokens"`
	CacheCreationInputTokens int64          `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64          `json:"cache_read_input_tokens"`
	OutputTokens             int64          `json:"output_tokens"`
	CacheCreation            *CacheCreation `json:"cache_creation"`
	// Speed is "fast" for a response served in fast mode and "standard"
	// otherwise; transcripts from before the field was recorded leave it
	// empty. It sets which rate the response bills at (#407).
	Speed string `json:"speed"`
	// Iterations are the model calls the response took. The figures above sum
	// the answering model's; an advisor's are only in here (#577). Kept raw for
	// EachCall, so an iteration in a shape tacho doesn't know can't fail the
	// line and take the response's own figures with it.
	Iterations json.RawMessage `json:"iterations"`
}

// iteration is one entry of Usage.Iterations. An advisor's names the model it
// ran on; the answering model's don't.
type iteration struct {
	Type  string `json:"type"`
	Model string `json:"model"`
	Usage
}

// iterationAdvisor is the type of a call to the advisor.
const iterationAdvisor = "advisor_message"

// EachCall calls fn with each usage tacho counts for the response and the
// model it bills at: the answering model's (the top-level figures), then every
// advisor call's. The advisor's are picked out by name, because the answering
// model's iterations are already in the top-level figures and so can be a
// fallback's; what other types bill on top of those figures isn't counted.
func (m *TranscriptMessage) EachCall(fn func(model string, u *Usage)) {
	fn(m.Model, m.Usage)
	// The error is dropped on purpose: a response from before iterations was
	// recorded has none to decode, and where one entry doesn't fit, Unmarshal
	// still decodes the others.
	var its []iteration
	_ = json.Unmarshal(m.Usage.Iterations, &its)
	for i := range its {
		if its[i].Type == iterationAdvisor {
			its[i].Speed = "" // billed at the advisor model's standard rate
			fn(its[i].Model, &its[i].Usage)
		}
	}
}

// inputs are the figures that tell one response's usage from another's: what it
// read, set as it begins and growing over a session. The output is counted as
// the response goes on.
func (u *Usage) inputs() [3]int64 {
	return [3]int64{u.InputTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens}
}

type CacheCreation struct {
	Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
	Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
}

// CacheWrites splits the cache-creation tokens by TTL: 5-minute, 1-hour, and
// unknown (no breakdown present, or the breakdown disagrees with the
// top-level total). total is always CacheCreationInputTokens.
func (u *Usage) CacheWrites() (fiveMinute, oneHour, unknown, total int64) {
	total = u.CacheCreationInputTokens
	if u.CacheCreation == nil {
		return 0, 0, total, total
	}
	fiveMinute = u.CacheCreation.Ephemeral5mInputTokens
	oneHour = u.CacheCreation.Ephemeral1hInputTokens
	known := fiveMinute + oneHour
	if total >= known {
		return fiveMinute, oneHour, total - known, total
	}
	// Trust the top-level total when the TTL breakdown is inconsistent; there
	// is no reliable way to reconstruct the 5m/1h split from malformed logs.
	return 0, 0, total, total
}

// EachUsageLine calls fn for every line of the transcript r that carries
// assistant usage. Blank, non-JSON, and usage-less lines are skipped. The error
// is r's, and fn has then been called for the lines before it: a caller that
// wants the whole transcript or nothing drops what it got.
func EachUsageLine(r io.Reader, fn func(TranscriptLine)) error {
	return jsonl.EachLine(r, func(raw []byte) {
		if line, ok := usageLine(raw); ok {
			fn(line)
		}
	})
}

// syntheticModel is the model Claude Code names on the messages it writes
// itself, without an API response behind them: an error's, an interruption's.
// Their usage is all zeros.
const syntheticModel = "<synthetic>"

// lastUsageLine returns the last line in b that is an API response's — the
// last one EachUsageLine visits that Claude Code didn't write itself
// (syntheticModel): such a line says nothing of the model in use, and nothing
// was observed when it was written (#597). It is false when there is none. It
// walks b from the end, so only the lines after that one are parsed, not the
// whole transcript (#375).
//
// A response from the future (schema.FromFuture) at read, the time b was read
// at, is the one only when b holds no other that can be dated, and future is
// then set (#601). With dated, for a caller that has no use for one that can't
// be, neither is that taken while b holds any other.
func lastUsageLine(b []byte, read time.Time, dated bool) (last TranscriptLine, future, ok bool) {
	for {
		i := bytes.LastIndexByte(b, '\n')
		if line, is := usageLine(b[i+1:]); is && line.Message.Model != syntheticModel {
			ts, err := time.Parse(time.RFC3339Nano, line.Timestamp)
			switch {
			case err != nil && ok: // whatever else there is comes first
			case err != nil && dated:
				last, ok = line, true
			case err != nil || !schema.FromFuture(ts, read):
				return line, false, true
			case !future:
				last, future, ok = line, true, true
			}
		}
		if i < 0 {
			return last, future, ok
		}
		b = b[:i]
	}
}

// transcriptTailBytes is how much of a transcript's end eachTail reads
// first.
const transcriptTailBytes = 256 << 10

// lastUsageLineOf is lastUsageLine over the transcript at path (eachTail).
// clock tells the time each part of it was read at. A part whose responses are
// all from the future is the last one read: any before them are older
// observations, and looking for one would read the transcript whole, on every
// run, until the clock caught up with it (#601).
func lastUsageLineOf(path string, clock func() time.Time, dated bool) (last TranscriptLine, future, ok bool, err error) {
	err = eachTail(path, func(b []byte) bool {
		last, future, ok = lastUsageLine(b, clock(), dated)
		return ok
	})
	return last, future, ok, err
}

// lastMessageAt is when the last message in the transcript at path was written,
// the user's (a tool's result included) or the assistant's; zero when there is
// none, or the transcript can't be read. A message without a date, or from the
// future (schema.FromFuture), is passed over.
func lastMessageAt(path string, clock func() time.Time) (at time.Time) {
	_ = eachTail(path, func(b []byte) bool {
		read := clock()
		for {
			i := bytes.LastIndexByte(b, '\n')
			var line struct {
				Type      string `json:"type"`
				Timestamp string `json:"timestamp"`
			}
			if json.Unmarshal(b[i+1:], &line) == nil && (line.Type == "user" || line.Type == "assistant") {
				if ts, err := time.Parse(time.RFC3339Nano, line.Timestamp); err == nil && !schema.FromFuture(ts, read) {
					at = ts
					return true
				}
			}
			if i < 0 {
				return false
			}
			b = b[:i]
		}
	})
	return at
}

// eachTail calls fn with whole lines from the end of the transcript at path, a
// larger part each time until fn has found what it looks for or been given the
// whole file: a long session's transcript grows to hundreds of megabytes, and
// its last response is almost always near the end (#581).
func eachTail(path string, fn func(b []byte) (found bool)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		// Its size doesn't say where it ends. Reading a directory fails here;
		// one whose size reads as 0 would otherwise pass as an empty file.
		b, err := io.ReadAll(f)
		if err == nil {
			fn(b)
		}
		return err
	}
	for size := int64(transcriptTailBytes); ; size *= 4 {
		off := max(info.Size()-size, 0)
		b := make([]byte, info.Size()-off)
		n, err := f.ReadAt(b, off)
		if err != nil && !errors.Is(err, io.EOF) { // EOF: the file shrank since Stat
			return err
		}
		b = b[:n]
		if off > 0 {
			// The first line is most likely cut; the next, larger part has it whole.
			_, b, _ = bytes.Cut(b, []byte("\n"))
		}
		if fn(b) || off == 0 {
			return nil
		}
	}
}

// usageLine parses one raw transcript line, reporting whether it carries
// assistant usage.
func usageLine(raw []byte) (TranscriptLine, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || !bytes.Contains(raw, []byte(`"usage"`)) {
		return TranscriptLine{}, false
	}
	var line TranscriptLine
	if json.Unmarshal(raw, &line) != nil || line.Message == nil || line.Message.Usage == nil {
		return TranscriptLine{}, false
	}
	return line, true
}

// usageKey identifies one assistant API response. Claude Code writes a
// transcript line per content block (thinking/text/tool_use…), each repeating
// that response's full usage, so counting per line multiplies a turn by its
// block count. Summing once per (message id, request id) counts each response
// once — across its blocks and across files duplicated by resume/compaction.
type usageKey struct{ id, req string }

// UsageSet tracks which assistant responses have been counted. One set can
// span multiple files so a response copied forward by resume/compaction is
// still counted once.
type UsageSet map[usageKey]bool

// UsageKey is the identity of line's response: its message id and request
// id. ok is false for lines without a message id (rare, e.g. synthetic),
// which can't be deduped. This is the one place the dedup rule lives; the
// dedup over whole files here and the hashed keys internal/daily stores for
// its session-tree cache both derive from it (#309).
func (l TranscriptLine) UsageKey() (id, requestID string, ok bool) {
	if l.Message.ID == "" {
		return "", "", false
	}
	return l.Message.ID, l.RequestID, true
}

// Dup reports whether line's response was already counted, recording it
// otherwise. Lines without a UsageKey are never treated as duplicates.
func (s UsageSet) Dup(line TranscriptLine) bool {
	id, req, ok := line.UsageKey()
	if !ok {
		return false
	}
	k := usageKey{id, req}
	if s[k] {
		return true
	}
	s[k] = true
	return false
}
