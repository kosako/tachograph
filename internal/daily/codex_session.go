package daily

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/jsonl"
	"github.com/kosako/tachograph/internal/pricing"
)

// codexUse is one line of a rollout that tells what was used: a response's own
// usage, from a token_usage_record, or the cumulative total after one, from a
// token_count.
type codexUse struct {
	ts     time.Time
	src    string // the rollout it is in
	model  string // current then, as far as the rollout tells
	usage  codex.TokenUsage
	record bool
	id     string // the response's, for a record

	// Of a total only:
	before  *codex.TokenUsage // what it was before the response it came with, if told
	start   bool              // the rollout's first, going on from another history's
	counted bool              // its growth isn't this thread's, or a record has it
}

// codexUses is what one rollout, or all those of a thread, say was used.
type codexUses []codexUse

// codexRolloutUses reads one rollout's usage. A read failure is an error: a
// rollout that was listed but can't be read means the day's total is unknown,
// not smaller.
//
// Codex 0.153 and later record every response's usage, and that is counted.
// The cumulative totals, all that older ones write, are counted for what no
// record accounts for: they leave out some responses (those that compact the
// conversation), and in a thread that goes on from another's history (a fork,
// a reverted thread, some subagents) they start from that history's. Such a
// rollout can hold the other thread's lines too, all with the time they were
// copied at; the turns they are in tell them apart, by when these ran.
func codexRolloutUses(file codex.RolloutFile) (codexUses, error) {
	f, err := openRollout(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	thread, _ := codex.SessionID(filepath.Base(file.Path))
	var (
		uses     codexUses
		meta     *codex.SessionMeta
		made     time.Time          // when the thread was made
		turn     *bool              // whether the last turn started is this thread's own
		ctx      *codex.TurnContext // the last one
		unknown  int                // the totals from here on: not known yet whose they are
		recorded []codex.TokenUsage // the responses recorded since the total last changed
		total    *codex.TokenUsage  // the last one
	)
	add := func(e codexUse, timestamp string) {
		e.ts, _ = time.Parse(time.RFC3339Nano, timestamp)
		e.src = file.Name()
		if e.model == "" && ctx != nil {
			e.model = ctx.Model
		}
		uses = append(uses, e)
	}
	settle := func(own bool) {
		for i := unknown; i < len(uses) && !own; i++ {
			uses[i].counted = true
		}
		unknown = len(uses)
	}
	err = jsonl.EachLine(f, func(raw []byte) {
		// Cheap prefilters; the full envelope decode runs only for candidate
		// lines. Most of a rollout is the conversation, whose lines tell their
		// type at the start: those need no search through the whole line.
		if bytes.Contains(raw[:min(len(raw), 128)], []byte(`"type":"response_item"`)) {
			return
		}
		if !bytes.Contains(raw, []byte("token_count")) &&
			!bytes.Contains(raw, []byte("token_usage_record")) &&
			!bytes.Contains(raw, []byte("turn_context")) &&
			(meta != nil || !bytes.Contains(raw, []byte("session_meta"))) &&
			(!meta.Continues() || !bytes.Contains(raw, []byte("task_")) && !bytes.Contains(raw, []byte("turn_aborted"))) {
			return
		}
		ev, _ := codex.ParseEvent(raw)
		if rec := ev.UsageRecord(); rec != nil {
			recorded = append(recorded, *rec.Usage)
			if thread != "" && rec.ThreadID != "" && rec.ThreadID != thread {
				return // copied: its own thread's rollout has it, on its day
			}
			add(codexUse{record: true, id: rec.ResponseID, usage: *rec.Usage, model: rec.Model}, ev.Timestamp)
		} else if tc := ev.TokenCount(); tc != nil {
			if tc.Info == nil || tc.Info.TotalTokenUsage == nil {
				return
			}
			e := codexUse{usage: *tc.Info.TotalTokenUsage, start: total == nil && meta.Continues()}
			grown := e.usage.TotalTokens
			if total != nil {
				grown -= total.TotalTokens
			}
			last := tc.Info.LastTokenUsage
			if last != nil {
				// After a compaction no response came with it, and last's own
				// total is the size of what is left of the conversation.
				used := *last
				used.TotalTokens = used.InputTokens + used.OutputTokens
				before := minus(e.usage, used)
				e.before = &before
			}
			e.counted = accounted(recorded, last, grown)
			if grown != 0 {
				recorded = nil
			}
			total = &e.usage
			add(e, ev.Timestamp)
		} else if c := ev.TurnContext(); c != nil {
			if meta.Continues() && turn == nil && ctx == nil {
				settle(false) // as at the first turn's start below
			}
			ctx = c
		} else if m := ev.SessionMeta(); m != nil && meta == nil {
			meta = m
			made, _ = time.Parse(time.RFC3339Nano, m.Timestamp)
		} else if e := ev.Turn(); e != nil && meta.Continues() {
			// A turn copied from another thread ended before this one was made,
			// or never, having started before. Totals before any turn are what
			// the history had come to. The turns' times are in whole seconds:
			// one that ran within the second the thread was made in is its own
			// if it has a context. Some versions copy turns that didn't tell
			// their times with this second for both, and without one.
			second := made.Truncate(time.Second)
			if at, ok := e.Ended(); ok {
				own := at.After(made)
				if at.Equal(second) && turn != nil && *turn {
					own = ctx != nil && e.TurnID != "" && ctx.TurnID == e.TurnID
				}
				settle(own)
			} else if at, ok := e.Started(); ok {
				settle(turn != nil && *turn)
				own := !at.Before(second)
				turn = &own
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if meta.Continues() {
		settle(turn == nil && ctx != nil || turn != nil && *turn)
	}
	return uses.dated(file), nil
}

// accounted reports whether the responses recorded since the total before
// account for what this one grew by: the last response is among them, or they
// add up to it. One that a total leaves out, which compacted the conversation,
// doesn't account for the next, of a response that wasn't recorded.
func accounted(recorded []codex.TokenUsage, last *codex.TokenUsage, grown int64) bool {
	var sum int64
	for _, r := range slices.Backward(recorded) {
		sum += r.TotalTokens
		if sum == grown || last != nil && r.InputTokens == last.InputTokens && r.OutputTokens == last.OutputTokens {
			return true
		}
	}
	return false
}

// dated gives the lines without a readable time that of the one before them
// or, for the first ones, after them. Without any the usage can't be split
// across days, so it goes to the session's start day, which its directory
// tells.
func (u codexUses) dated(file codex.RolloutFile) codexUses {
	first := slices.IndexFunc(u, func(e codexUse) bool { return !e.ts.IsZero() })
	var ts time.Time
	if first >= 0 {
		ts = u[first].ts
	} else if day, ok := dayOfDir(file.Day); ok {
		ts = DayStartFrom(day, 1).Add(-time.Nanosecond)
	} else {
		return nil
	}
	for i := range u {
		if u[i].ts.IsZero() {
			u[i].ts = ts
		}
		ts = u[i].ts
	}
	return u
}

// dayOfDir is the day whose rollouts the day directory dir (codex.DayDir)
// holds.
func dayOfDir(dir string) (time.Time, bool) {
	month := filepath.Dir(dir)
	date := filepath.Base(filepath.Dir(month)) + "-" + filepath.Base(month) + "-" + filepath.Base(dir)
	noon, err := time.ParseInLocation("2006-01-02 15", date+" 12", time.Local)
	return DayStart(noon), err == nil
}

// usedIn reports whether the usage holds anything of the window [from, to).
func (u codexUses) usedIn(from, to time.Time) bool {
	return slices.ContainsFunc(u, func(e codexUse) bool { return !e.ts.Before(from) && e.ts.Before(to) })
}

// byDay sums a thread's usage per local calendar day, for the days in window.
// It goes through everything the thread's rollouts hold, the days before the
// window too, so that a day's figure doesn't depend on the window (#435).
func (u codexUses) byDay(window map[string]bool, prices pricing.Table) map[string]Totals {
	days := map[string]*codexDay{}
	add := func(ts time.Time, model string, used codex.TokenUsage) {
		key := DayKey(ts)
		if !window[key] {
			return
		}
		if days[key] == nil {
			days[key] = &codexDay{byModel: map[string]*codex.TokenUsage{}}
		}
		days[key].add(model, used)
	}

	// A thread's rollouts can repeat its responses and totals: each counts
	// where it was first. A thread resumed into another rollout carries its
	// total over, so that one's growth starts from the total the thread had, or
	// from the last one it repeats. One that starts below that takes the thread
	// back to an earlier point, and what was used before stays used: the
	// response the total came with is counted from there.
	u.sort()
	type progress struct {
		total   codex.TokenUsage
		repeats bool // nothing new in this rollout so far
	}
	files := map[string]*progress{}
	responses := map[string]bool{}
	totals := map[codex.TokenUsage]bool{}
	var thread codex.TokenUsage
	var model string // inherited by what comes before a rollout's first turn_context
	for _, e := range u {
		if e.model != "" {
			model = e.model
		}
		if e.record {
			if e.id == "" || !responses[e.id] {
				add(e.ts, model, e.usage)
			}
			responses[e.id] = true
			continue
		}
		p := files[e.src]
		if p == nil {
			p = &progress{thread, true}
			if e.start && e.before != nil {
				p.total = *e.before
			}
			files[e.src] = p
		}
		from := e.usage // what the total is known to start from, at the most
		if e.before != nil {
			from = *e.before
		}
		back := from.TotalTokens < p.total.TotalTokens
		if (back || p.repeats) && totals[e.usage] {
			p.total = e.usage
			continue
		}
		if back {
			if e.before == nil && p.repeats {
				continue // not known to be new
			}
			p.total = from
		}
		if !e.counted {
			add(e.ts, model, minus(e.usage, p.total))
		}
		p.total, p.repeats = e.usage, false
		thread = e.usage
		totals[e.usage] = true
	}

	out := map[string]Totals{}
	for key, d := range days {
		out[key] = d.totals(prices)
	}
	return out
}

// sort restores emission order across a thread's rollouts: by timestamp, and at
// the same time in their files' path order, not the order they were merged in,
// which depends on the window: so every window breaks such a tie alike (#436).
// A file's own keep their order.
func (u codexUses) sort() {
	slices.SortStableFunc(u, func(a, b codexUse) int {
		if c := a.ts.Compare(b.ts); c != 0 {
			return c
		}
		return strings.Compare(a.src, b.src)
	})
}

// codexDay is one thread's usage of one day by the model that produced it, so
// that a model switch within the day doesn't reprice what came before it
// (#191). A component of the cumulative total can dip while the total grows
// (e.g. a corrected counter), so its steps are summed with their sign and
// clamped once, at the end of the day.
type codexDay struct {
	byModel map[string]*codex.TokenUsage
	models  []string // in order of appearance, to add up the cost in a set order
}

func (d *codexDay) add(model string, used codex.TokenUsage) {
	sum := d.byModel[model]
	if sum == nil {
		sum = &codex.TokenUsage{}
		d.byModel[model] = sum
		d.models = append(d.models, model)
	}
	*sum = plus(*sum, used)
}

// totals prices the day. Tokens is the total as Codex reports it (cached input
// included), like session.tokens.total.
func (d *codexDay) totals(prices pricing.Table) Totals {
	var sum codex.TokenUsage
	var cost float64
	for _, model := range d.models {
		s := *d.byModel[model]
		sum = plus(sum, s)
		if r, ok := prices.For(model); ok {
			cost += r.CodexCost(clamp0(s.InputTokens), clamp0(s.CachedInputTokens), clamp0(s.OutputTokens))
		}
	}
	return Totals{
		Tokens:      clamp0(sum.TotalTokens),
		Input:       clamp0(sum.InputTokens),
		CachedInput: clamp0(sum.CachedInputTokens),
		Output:      clamp0(sum.OutputTokens),
		Cost:        cost,
	}
}
