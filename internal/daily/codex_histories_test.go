package daily

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/pricing"
)

// codexHistory writes the rollouts of a thread's responses for
// TestCodexDaysWhateverTheHistory.
type codexHistory struct {
	kinds string // of each response, see write
	text  strings.Builder
	total int
	last  int
}

// write adds response i's lines, written at ts: "t" has only a total, as before
// Codex recorded responses, "r" a record and a total, "f" those with the total
// before told again in between, "c" a record that the total leaves out, and "C"
// that and the unchanged total again, as after a compaction. No two sets of
// responses add up to the same.
func (h *codexHistory) write(ts, thread string, i int) {
	n, id := 1<<i, fmt.Sprintf("r%d", i)
	if h.kinds[i] != 't' {
		h.text.WriteString(recordLine(ts, thread, id, "", n))
	}
	switch h.kinds[i] {
	case 'C':
		h.last = 0
		if h.total > 0 {
			h.text.WriteString(strings.Replace(totalLine(ts, h.total, 0), `"total_tokens":0}`, `"total_tokens":76431}`, 1))
		}
	case 'f':
		if h.total > 0 {
			h.text.WriteString(totalLine(ts, h.total, h.last))
		}
		fallthrough
	case 't', 'r':
		h.total, h.last = h.total+n, n
		h.text.WriteString(totalLine(ts, h.total, n))
	}
}

// writeAll writes responses [i, j), each at the time at tells.
func (h *codexHistory) writeAll(at func(int) string, thread string, i, j int) {
	for ; i < j; i++ {
		h.write(at(i), thread, i)
	}
}

// take returns what is written and starts over.
func (h *codexHistory) take() string {
	text := h.text.String()
	h.text.Reset()
	return text
}

// A thread's responses count once each, on their day and at their model,
// however they are recorded and however its rollouts go on from each other
// (#584). The first k responses are of yesterday and gpt-a, the others of today
// and gpt-b. Those go on from the first j, all of them unless the thread was
// taken back.
func TestCodexDaysWhateverTheHistory(t *testing.T) {
	const responses = 3
	_, today := daysClock()
	yesterday := func(i int) string { return codexAt(1, fmt.Sprintf("10:%02d:00.000", i)) }
	later := func(i int) string { return codexAt(0, fmt.Sprintf("00:%02d:00.000", 20+i)) }
	made := codexAt(0, "00:10:00.500")
	atMade := func(int) string { return made }
	const (
		forked = `,"forked_from_id":"` + codexParent + `"`
		revert = `,"history_base":{"thread_id":"` + codexThread + `","end_ordinal_exclusive":9}`
	)
	type rollout struct {
		back     int
		id, text string
	}
	first := func(h *codexHistory, thread string, k int) rollout {
		h.text.WriteString(metaLine(yesterday(0), thread, "") + turnLine(yesterday(0), "gpt-a"))
		h.writeAll(yesterday, thread, 0, k)
		return rollout{1, thread, h.take()}
	}
	rest := func(h *codexHistory, k int) string {
		h.text.WriteString(turnLine(later(0), "gpt-b"))
		h.writeAll(later, codexThread, k, responses)
		return h.take()
	}
	// again writes the first j responses once more.
	again := func(h *codexHistory, at func(int) string, thread string, j int) string {
		h.total, h.last = 0, 0
		h.writeAll(at, thread, 0, j)
		return h.take()
	}

	ways := map[string]func(h *codexHistory, k, j int) []rollout{
		"one rollout": func(h *codexHistory, k, j int) []rollout {
			r := first(h, codexThread, k)
			again(h, atMade, codexThread, j) // only for the total they come to
			r.text += rest(h, k)
			return []rollout{r}
		},
		"resumed": func(h *codexHistory, k, j int) []rollout {
			if j != k {
				return nil
			}
			return []rollout{first(h, codexThread, k), {0, codexThread, metaLine(made, codexThread, "") + rest(h, k)}}
		},
	}
	for name, at := range map[string]func(int) string{"their own times": yesterday, "the time they were copied at": atMade} {
		ways["resumed, with the responses at "+name] = func(h *codexHistory, k, j int) []rollout {
			if j != k {
				return nil
			}
			return []rollout{first(h, codexThread, k),
				{0, codexThread, metaLine(made, codexThread, "") + turnLine(at(0), "gpt-a") + again(h, at, codexThread, k) + rest(h, k)}}
		}
	}
	// What a rollout holds of the history it goes on from: nothing, or the
	// lines of a turn that ended before the thread was made, if only in the same
	// second, was still running, or tells that second for both its times.
	for how, wrap := range map[string][2]string{
		"without its lines": {},
		"with its lines":    {startLine(made, yesterday(0)) + contextLine(made, "gpt-a"), endLine(made, yesterday(9))},
		"with its lines, the turn just over": {
			strings.ReplaceAll(startLine(made, yesterday(0))+contextLine(made, "gpt-a"), `"payload":{`, `"payload":{"turn_id":"old",`),
			strings.Replace(endLine(made, made), `"payload":{`, `"payload":{"turn_id":"old",`, 1)},
		"with its lines, the turn running":         {startLine(made, yesterday(0)) + contextLine(made, "gpt-a"), ""},
		"with its lines, the turn's times unknown": {contextLine(made, "gpt-a") + startLine(made, made), endLine(made, made)},
	} {
		history := func(h *codexHistory, thread string, j int) string {
			text := again(h, atMade, thread, j)
			if wrap[0] == "" {
				return ""
			}
			return wrap[0] + text + wrap[1]
		}
		// The thread's own first turn can be over within the second, too.
		for when, own := range map[string]func(h *codexHistory, k int) string{
			"": rest,
			", its first turn within the second": func(h *codexHistory, k int) string {
				turn := strings.NewReplacer(`"payload":{`, `"payload":{"turn_id":"own",`)
				at := func(tenth int) string { return codexAt(0, fmt.Sprintf("00:10:00.%d00", tenth)) }
				h.write(at(7), codexThread, k)
				return turn.Replace(turnLine(at(6), "gpt-b")) + h.take() + turn.Replace(endLine(at(9), at(9))) + rest(h, k+1)
			},
		} {
			ways["forked "+how+when] = func(h *codexHistory, k, j int) []rollout {
				return []rollout{first(h, codexParent, k), {0, codexThread, metaLine(made, codexThread, forked) + history(h, codexParent, j) + own(h, k)}}
			}
			ways["reverted "+how+when] = func(h *codexHistory, k, j int) []rollout {
				return []rollout{first(h, codexThread, k), {0, codexThread + "_" + codexTurned, metaLine(made, codexThread, revert) + history(h, codexThread, j) + own(h, k)}}
			}
		}
		ways["forked "+how+", then resumed with all its lines"] = func(h *codexHistory, k, j int) []rollout {
			r := first(h, codexParent, k)
			text := metaLine(made, codexThread, forked) + history(h, codexParent, j)
			h.text.WriteString(turnLine(later(0), "gpt-b"))
			h.write(later(k), codexThread, k)
			text += h.take()
			return []rollout{r, {0, codexThread, text}, {0, codexThread, text + rest(h, k+1)}}
		}
	}

	// The responses' usage: as many units as write says, or of one size each,
	// told apart by what they are made of.
	units := func(n int) codex.TokenUsage {
		return codex.TokenUsage{InputTokens: int64(1000 * n), CachedInputTokens: int64(400 * n), OutputTokens: int64(100 * n), TotalTokens: int64(1100 * n)}
	}
	alike := func(n int) (sum codex.TokenUsage) {
		for i := range int64(responses) {
			if n>>i&1 == 1 {
				sum = plus(sum, codex.TokenUsage{InputTokens: 1000 * (i + 1), CachedInputTokens: 400 * (i + 1), OutputTokens: 9000 - 1000*i, TotalTokens: 10_000})
			}
		}
		return sum
	}
	usage := regexp.MustCompile(`{"input_tokens":(\d+)000,"cached_input_tokens":\d+,"output_tokens":\d+,"total_tokens":\d{4}}`)
	toAlike := func(text string) string {
		return usage.ReplaceAllStringFunc(text, func(s string) string {
			n, _ := strconv.Atoi(usage.FindStringSubmatch(s)[1])
			u := alike(n)
			return fmt.Sprintf(`{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d,"total_tokens":%d}`,
				u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.TotalTokens)
		})
	}

	prices := pricing.Table{"gpt-a": {In: 2, Out: 10, CacheRead: 0.5}, "gpt-b": {In: 20, Out: 100, CacheRead: 5}}
	same := func(a, b Totals) bool { return a.Tokens == b.Tokens && math.Abs(a.Cost-b.Cost) < 1e-12 }
	last, this := dayKeyBack(today, 1), dayKeyBack(today, 0)

	var texts sync.Map // by path
	prev := openRollout
	t.Cleanup(func() { openRollout = prev })
	openRollout = func(f codex.RolloutFile) (io.ReadCloser, error) {
		text, _ := texts.Load(f.Path)
		return io.NopCloser(strings.NewReader(text.(string))), nil
	}
	// days reads the rollouts, the last first, as CodexDays does, for both days
	// and for today alone.
	days := func(t *testing.T, way string, rollouts []rollout) (both, alone map[string]Totals) {
		threads := map[string]codexUses{}
		for i := len(rollouts) - 1; i >= 0; i-- {
			r := rollouts[i]
			f := codex.RolloutFile{Day: codex.DayDir("", today.AddDate(0, 0, -r.back))}
			f.Path = fmt.Sprintf("%s/%s/rollout-%sT00-0%d-00-%s.jsonl", way, f.Day, dayKeyBack(today, r.back), i, r.id)
			texts.Store(f.Path, r.text)
			u, err := codexRolloutUses(f)
			if err != nil {
				t.Fatal(err)
			}
			id, _ := codex.SessionID(f.Path[strings.LastIndex(f.Path, "/")+1:])
			threads[id] = append(threads[id], u...)
		}
		sum := func(window map[string]bool) map[string]Totals {
			got := map[string]Totals{}
			for _, u := range threads {
				for day, used := range u.byDay(window, prices, nil) {
					acc := got[day]
					acc.add(used)
					got[day] = acc
				}
			}
			return got
		}
		return sum(map[string]bool{last: true, this: true}), sum(map[string]bool{this: true})
	}
	// undated is the rollouts without the times of the lines that hold what,
	// of all of them or the one.
	undated := func(rollouts []rollout, what string, one int) []rollout {
		out := slices.Clone(rollouts)
		for i := range out {
			lines := strings.SplitAfter(out[i].text, "\n")
			for k, l := range lines {
				if strings.Contains(l, what) && (one < 0 || one == i) {
					lines[k] = strings.Replace(l, `{"timestamp":"`, `{"timestamp":"?`, 1)
				}
			}
			out[i].text = strings.Join(lines, "")
		}
		return out
	}

	for name, way := range ways {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for n := range 5 * 5 * 5 {
				kinds := string([]byte{"trfcC"[n%5], "trfcC"[n/5%5], "trfcC"[n/25]})
				for k := 1; k < responses; k++ {
					for j := range k + 1 {
						rollouts := way(&codexHistory{kinds: kinds}, k, j)
						if rollouts == nil {
							continue
						}
						if strings.HasPrefix(name, "forked without") && strings.HasPrefix(kinds[k:], "ct") {
							continue // its first total can as well be of the "c", told with a response of its parent's
						}
						for size, of := range map[string]func(int) codex.TokenUsage{"units": units, "alike": alike} {
							what := fmt.Sprintf("%s, %d and then the rest from %d, %s", kinds, k, j, size)
							rollouts := slices.Clone(rollouts)
							for i := range rollouts {
								if size == "alike" {
									rollouts[i].text = toAlike(rollouts[i].text)
								}
							}
							used := func(n int, model string) Totals {
								u := of(n)
								return Totals{Tokens: u.TotalTokens, Cost: prices[model].CodexCost(u.InputTokens, u.CachedInputTokens, u.OutputTokens)}
							}
							before, after := used(1<<k-1, "gpt-a"), used(1<<responses-1<<k, "gpt-b")
							got, alone := days(t, name, rollouts)
							if !same(got[last], before) || !same(got[this], after) {
								t.Errorf("%s: %+v, want %+v and %+v", what, got, before, after)
							}
							if !same(alone[this], after) || len(alone) > 1 {
								t.Errorf("%s: today alone %+v, want %+v", what, alone, after)
							}
							if size == "alike" || j < k {
								continue
							}
							// Without their times the day isn't sure, only the sum.
							both := before
							both.add(after)
							for _, lost := range []struct {
								what string
								one  int
							}{{"token_usage_record", -1}, {"token_count", -1}, {"token_", 0}, {"token_", 1}, {"token_", 2}} {
								if lost.one >= len(rollouts) {
									continue
								}
								got, _ := days(t, name, undated(rollouts, lost.what, lost.one))
								sum := got[last]
								sum.add(got[this])
								if !same(sum, both) {
									t.Errorf("%s, no times of %v: %+v, want %+v in all", what, lost, got, both)
								}
								if lost.one != 0 || len(rollouts) == 1 {
									continue
								}
								// The first can be of the day the others are of.
								sameDay := undated(rollouts, lost.what, 0)
								sameDay[0].back = 0
								got, _ = days(t, name, sameDay)
								sum = got[last]
								sum.add(got[this])
								if !same(sum, both) {
									t.Errorf("%s, no times in the first, of the same day: %+v, want %+v in all", what, got, both)
								}
							}
						}
					}
				}
			}
		})
	}
}
