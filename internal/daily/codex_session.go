package daily

import (
	"bytes"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/jsonl"
	"github.com/kosako/tachograph/internal/pricing"
)

// codexTC is one token_count's cumulative total: when it was written, the
// model current then, and the rollout it is in. What the thread used up to it
// is its growth since the total before, unless ref is set: then something else
// accounts for that (a record of the response, or the thread this one goes on
// from), and the total is only where the growth after it starts.
type codexTC struct {
	ts    time.Time
	usage codex.TokenUsage
	model string
	src   string
	ref   bool
}

// codexRecord is one response's own usage, from a token_usage_record.
type codexRecord struct {
	ts    time.Time
	id    string
	usage codex.TokenUsage
	model string
}

// codexUsage is what one rollout, or all those of a thread, say was used.
type codexUsage struct {
	totals  []codexTC
	records []codexRecord
}

// codexRolloutUsage reads one rollout's usage. A read failure is an error: a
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
func codexRolloutUsage(file codex.RolloutFile) (codexUsage, error) {
	f, err := openRollout(file)
	if err != nil {
		return codexUsage{}, err
	}
	defer f.Close()
	thread, _ := codex.SessionID(filepath.Base(file.Path))
	src := file.Name()
	var (
		u        codexUsage
		meta     *codex.SessionMeta
		made     time.Time // when the thread was made
		turn     *bool     // whether the last turn started is this thread's own
		unknown  int       // the totals from here on: not known yet whose they are
		model    string    // of the last turn_context
		recorded bool      // a response was recorded since the last total
		undated  *codexTC
	)
	settle := func(own bool) {
		for i := unknown; i < len(u.totals) && !own; i++ {
			u.totals[i].ref = true
		}
		unknown = len(u.totals)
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
			ts, err := time.Parse(time.RFC3339Nano, ev.Timestamp)
			if err != nil {
				return // its total, if that has a time, stands for it
			}
			recorded = true
			if thread != "" && rec.ThreadID != thread {
				return // copied: its own thread's rollout has it, on its day
			}
			r := codexRecord{ts: ts, id: rec.ResponseID, usage: *rec.Usage, model: rec.Model}
			if r.model == "" {
				r.model = model
			}
			u.records = append(u.records, r)
		} else if tc := ev.TokenCount(); tc != nil {
			if tc.Info == nil || tc.Info.TotalTokenUsage == nil {
				return
			}
			total := codexTC{usage: *tc.Info.TotalTokenUsage, model: model, src: src}
			ts, err := time.Parse(time.RFC3339Nano, ev.Timestamp)
			if err != nil {
				undated = &total
				return
			}
			total.ts, total.ref = ts, recorded
			if last := tc.Info.LastTokenUsage; meta.Continues() && len(u.totals) == 0 && last != nil {
				// The growth starts from what the first total had before the
				// response it came with: the other thread's history. After a
				// compaction no response came with it, and last's own total is
				// the size of what is left of the conversation.
				used := *last
				used.TotalTokens = used.InputTokens + used.OutputTokens
				u.totals = append(u.totals, codexTC{ts: ts, usage: minus(total.usage, used), src: src, ref: true})
			}
			u.totals = append(u.totals, total)
			recorded = false
		} else if ctx := ev.TurnContext(); ctx != nil {
			model = ctx.Model
		} else if m := ev.SessionMeta(); m != nil && meta == nil {
			meta = m
			made, _ = time.Parse(time.RFC3339Nano, m.Timestamp)
		} else if e := ev.Turn(); e != nil && meta.Continues() {
			// A turn copied from another thread ended before this one was made,
			// or never, having started before. Totals before any turn are what
			// the history had come to.
			if at, ok := e.Ended(); ok {
				settle(at.After(made))
			} else if at, ok := e.Started(); ok {
				settle(turn != nil && *turn)
				own := !at.Before(made.Truncate(time.Second)) // the turns' times are in whole seconds
				turn = &own
			}
		}
	})
	if err != nil {
		return codexUsage{}, err
	}
	if meta.Continues() {
		settle(turn == nil || *turn)
	}
	// Without any parsable timestamp the total can't be split across days, so
	// it goes to the session's start day, which its directory tells.
	if day, ok := dayOfDir(file.Day); ok && undated != nil && len(u.totals) == 0 && len(u.records) == 0 {
		undated.ts, undated.model = DayStartFrom(day, 1).Add(-time.Nanosecond), model
		u.totals = append(u.totals, *undated)
	}
	return u, nil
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
func (u codexUsage) usedIn(from, to time.Time) bool {
	in := func(ts time.Time) bool { return !ts.Before(from) && ts.Before(to) }
	return slices.ContainsFunc(u.totals, func(t codexTC) bool { return in(t.ts) }) ||
		slices.ContainsFunc(u.records, func(r codexRecord) bool { return in(r.ts) })
}

// byDay sums a thread's usage per local calendar day, for the days in window.
// It goes through everything the thread's rollouts hold, the days before the
// window too, so that a day's figure doesn't depend on the window (#435).
func (u codexUsage) byDay(window map[string]bool, prices pricing.Table) map[string]Totals {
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

	// A thread's rollouts can repeat a response; it counts where it was first.
	sort.SliceStable(u.records, func(i, j int) bool { return u.records[i].ts.Before(u.records[j].ts) })
	seen := map[string]bool{}
	for _, r := range u.records {
		if r.id != "" && seen[r.id] {
			continue
		}
		seen[r.id] = true
		add(r.ts, r.model, r.usage)
	}

	// Within a rollout the totals grow; one that falls takes the thread back to
	// an earlier point, and what follows is counted from there: what was used
	// before stays used. A thread resumed into another rollout carries its
	// total over, so that one's growth starts from the total the thread had,
	// and until it is reached the rollout repeats what was counted.
	sortCodexTC(u.totals)
	type progress struct {
		total   codex.TokenUsage
		repeats bool
	}
	files := map[string]*progress{}
	var thread codex.TokenUsage
	var model string // inherited by a total before its rollout's first turn_context
	for _, e := range u.totals {
		if e.model != "" {
			model = e.model
		}
		p := files[e.src]
		if p == nil {
			p = &progress{thread, true}
			files[e.src] = p
		}
		falls := e.usage.TotalTokens < p.total.TotalTokens
		if falls && p.repeats && !e.ref {
			continue
		}
		if !falls && !e.ref {
			add(e.ts, model, minus(e.usage, p.total))
		}
		p.total, p.repeats = e.usage, false
		thread = e.usage
	}

	out := map[string]Totals{}
	for key, d := range days {
		out[key] = d.totals(prices)
	}
	return out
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
