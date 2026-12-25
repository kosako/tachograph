package daily

import (
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/pricing"
)

// Both ways a day's Codex usage is known — a response's record and the growth
// of the cumulative total — bill its cached input at the cache-read rate and
// only the rest at the input rate, through pricing's one Codex rule (#383).
func TestCodexDayCostBillsCachedInputOnce(t *testing.T) {
	prices := pricing.Table{"gpt-a": {In: 2, Out: 10, CacheRead: 0.5}}
	before := codex.TokenUsage{InputTokens: 100_000, CachedInputTokens: 50_000, OutputTokens: 10_000, TotalTokens: 110_000}
	last := codex.TokenUsage{InputTokens: 1_100_000, CachedInputTokens: 450_000, OutputTokens: 110_000, TotalTokens: 1_210_000}
	// Growth: input 1M, of it cached 400k; output 100k.
	// (600_000*2 + 400_000*0.5 + 100_000*10) / 1e6 = 1.2 + 0.2 + 1.0
	const want = 2.4

	_, today := daysClock()
	day := map[string]bool{DayKey(today): true}
	for name, u := range map[string]codexUses{
		"record": {{ts: today, record: true, id: responseID{response: "r"}, usage: minus(last, before), model: "gpt-a"}},
		"totals": {
			{ts: today.Add(-time.Hour), order: today.Add(-time.Hour), usage: before, model: "gpt-a", src: "a"},
			{ts: today, order: today, usage: last, model: "gpt-a", src: "a"},
		},
	} {
		if got := u.byDay(day, prices, nil)[DayKey(today)]; got.Cost != want || got.Tokens != 1_100_000 {
			t.Errorf("%s: %+v, want $%v for 1.1M tokens", name, got, want)
		}
	}
}
