package daily

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/collector/claude"
	"github.com/kosako/tachograph/internal/pricing"
)

// advisedMsg is a response of 100 input and 10 output tokens at speed that
// called an advisor on advisorModel: 1000 input, 100 cache read, 300 cache
// write (200 of them 1-hour), and 50 output tokens, which only iterations
// holds.
func advisedMsg(ts time.Time, id, model, speed, advisorModel string) string {
	return `{"type":"assistant","timestamp":"` + ts.UTC().Format("2006-01-02T15:04:05.000Z") + `","requestId":"req_` + id + `","message":{"id":"msg_` + id + `","model":"` + model + `","role":"assistant","usage":{"input_tokens":100,"output_tokens":10,"speed":"` + speed + `","iterations":[` +
		`{"type":"message","input_tokens":60,"output_tokens":4},` +
		`{"type":"advisor_message","model":"` + advisorModel + `","input_tokens":1000,"cache_creation_input_tokens":300,"cache_read_input_tokens":100,"output_tokens":50,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":200}},` +
		`{"type":"message","input_tokens":40,"output_tokens":6}]}}}`
}

const advisedTokens = 110 + 1450 // the response's own, and its advisor call's

// An advisor call costs its own model's standard rate, whatever the speed or
// the price of the response that called it, and its tokens join the
// response's, cache reads and writes included (#577).
func TestClaudeLineTotalsAdvisor(t *testing.T) {
	prices := pricing.Table{
		"claude-opus-5-6":  {In: 4, Out: 20, CacheRead: 0.4, CacheWrite: 5},
		"claude-fable-5-2": {In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5},
	}
	const (
		own = (100*4 + 10*20) / 1e6
		// input 1000×10 + 5m write 100×12.5 + 1h write 200×(10×2) + read
		// 100×1 + output 50×50.
		advisor = 17_850 / 1e6
	)
	for _, c := range []struct {
		name, model, speed, advisor string
		advisorFast                 bool // the advisor's iteration says "fast" itself
		want                        float64
	}{
		{"standard", "claude-opus-5-6", "standard", "claude-fable-5-2", false, own + advisor},
		{"the response in fast mode", "claude-opus-5-6", "fast", "claude-fable-5-2", false, 2*own + advisor},
		{"a speed on the advisor's own", "claude-opus-5-6", "standard", "claude-fable-5-2", true, own + advisor},
		{"an advisor with no price", "claude-opus-5-6", "standard", "unpriced", false, own},
		{"a response with no price", "unpriced", "standard", "claude-fable-5-2", false, advisor},
	} {
		msg := advisedMsg(time.Now(), "a", c.model, c.speed, c.advisor)
		if c.advisorFast {
			msg = strings.Replace(msg, `"type":"advisor_message"`, `"type":"advisor_message","speed":"fast"`, 1)
		}
		var got []Totals
		if err := claude.EachUsageLine(strings.NewReader(msg), func(l claude.TranscriptLine) {
			got = append(got, claudeLineTotals(l, prices, nil))
		}); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("%s: %d usage lines, want 1", c.name, len(got))
		}
		if math.Abs(got[0].Cost-c.want) > 1e-12 {
			t.Errorf("%s: cost = %v, want %v", c.name, got[0].Cost, c.want)
		}
		got[0].Cost = 0
		if want := (Totals{Tokens: advisedTokens, Input: 1500, CachedInput: 100, Output: 60}); got[0] != want {
			t.Errorf("%s: tokens = %+v, want %+v", c.name, got[0], want)
		}
	}
}

// Every total takes the advisor's calls in, once per response: today's, each
// day's, the session's, and the session's share of today. The session's holds
// them for a transcript served from the tree cache too (#577).
func TestAdvisorCallsCountInEveryTotal(t *testing.T) {
	now := time.Now()
	yesterday := yesterdayOf(now)
	prices := pricing.Table{"claude-fable-5-2": {In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5}}
	const cost = 17_850 / 1e6 // the advisor's; the response's model has no price
	root := t.TempDir()
	mainPath := filepath.Join(root, "projects", "p", "main.jsonl")
	today := advisedMsg(now, "today", "unpriced", "standard", "claude-fable-5-2") + "\n"
	writeFile(t, mainPath, today+today, now) // one line per content block
	old := filepath.Join(root, "projects", "p", "main", "subagents", "old-agent.jsonl")
	writeFile(t, old, advisedMsg(yesterday, "old", "unpriced", "standard", "claude-fable-5-2")+"\n", yesterday)

	check := func(name string, got Totals) {
		t.Helper()
		if got.Tokens != advisedTokens || math.Abs(got.Cost-cost) > 1e-12 {
			t.Errorf("%s = %d tokens $%v, want %d $%v", name, got.Tokens, got.Cost, advisedTokens, cost)
		}
	}
	got, _, err := ClaudeTotals(root, now, prices)
	if err != nil {
		t.Fatal(err)
	}
	check("ClaudeTotals", got)
	from := DayStart(yesterday)
	days, err := ClaudeDays(root, from, DayStartFrom(from, 2), prices)
	if err != nil {
		t.Fatal(err)
	}
	check("ClaudeDays, today", days[DayKey(now)])
	check("ClaudeDays, yesterday", days[DayKey(yesterday)])

	fc := &memTreeCache{m: map[string]memTreeEntry{}}
	for _, read := range []string{"from the transcripts", "from the cache"} {
		cum, sessionToday, ok := ClaudeSessionTree(mainPath, now, prices, fc)
		if !ok || cum.Total != 2*advisedTokens {
			t.Errorf("ClaudeSessionTree %s = %d tokens (ok %v), want %d", read, cum.Total, ok, 2*advisedTokens)
		}
		check("ClaudeSessionTree's today "+read, sessionToday)
		if fc.puts != 1 { // yesterday's transcript, stored once and not read again
			t.Errorf("%s: puts = %d, want 1", read, fc.puts)
		}
	}
}
