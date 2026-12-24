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
	ts     time.Time // it counts on this day
	order  time.Time // its place among the thread's: never before the one above it in its rollout
	src    string    // the rollout it is in
	model  string    // current then, as far as the rollout tells
	usage  codex.TokenUsage
	goesOn bool // its rollout goes on from another's history
	copied bool // from another thread's rollout: counted there

	// Of a record only:
	record bool
	id     responseID
	named  bool // it names its thread

	// Of a total only:
	last *codex.TokenUsage // the response's it came with, if told
}

// responseID tells a response from the others: two threads' can have the same
// id.
type responseID struct{ thread, response string }

// before is what a total was before the response it came with: that much at
// least, if the total doesn't tell the response's usage.
func (e codexUse) before() codex.TokenUsage {
	if e.last == nil {
		return e.usage
	}
	return minus(e.usage, *e.last)
}

// cameWith reports whether a total came with a response of this usage.
func (e codexUse) cameWith(r codex.TokenUsage) bool {
	return e.last != nil && sameResponse(*e.last, r)
}

func sameResponse(a, b codex.TokenUsage) bool {
	return a.InputTokens == b.InputTokens && a.OutputTokens == b.OutputTokens
}

// unrecorded is how much of what a total grew by isn't among the responses
// recorded and not yet found in one. Not all of those have to be in it: totals
// leave out some, which compact the conversation. The latest ones are if they
// add up to it, with or without the response it came with, or else only that
// one is.
func (e codexUse) unrecorded(grown codex.TokenUsage, recorded []codex.TokenUsage) codex.TokenUsage {
	var sum codex.TokenUsage
	for _, r := range slices.Backward(recorded) {
		sum = plus(sum, r)
		if sameResponse(sum, grown) {
			return codex.TokenUsage{}
		}
		if rest := minus(grown, sum); e.cameWith(rest) {
			return rest
		}
	}
	if !slices.ContainsFunc(recorded, e.cameWith) {
		return grown
	}
	if grown.TotalTokens < e.last.TotalTokens {
		return codex.TokenUsage{}
	}
	return minus(grown, *e.last)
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
		uses    codexUses
		meta    *codex.SessionMeta
		began   string             // the time of its line
		made    time.Time          // when the thread was made
		turn    *bool              // whether the last turn started is this thread's own
		ctx     *codex.TurnContext // the last one
		unknown int                // the uses from here on: not known yet whose they are
	)
	add := func(e codexUse, timestamp string) {
		e.ts, _ = time.Parse(time.RFC3339Nano, timestamp)
		e.src = file.Name()
		e.goesOn = meta.Continues()
		if e.model == "" && ctx != nil {
			e.model = ctx.Model
		}
		uses = append(uses, e)
	}
	settle := func(own bool) {
		for i := unknown; i < len(uses) && !own; i++ {
			uses[i].copied = uses[i].copied || !uses[i].named // naming its thread tells better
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
			e := codexUse{record: true, id: responseID{thread, rec.ResponseID}, usage: *rec.Usage, model: rec.Model}
			if rec.ThreadID != "" && thread != "" {
				e.id.thread, e.named, e.copied = rec.ThreadID, true, rec.ThreadID != thread
			}
			add(e, ev.Timestamp)
		} else if tc := ev.TokenCount(); tc != nil {
			if tc.Info == nil || tc.Info.TotalTokenUsage == nil {
				return
			}
			e := codexUse{usage: *tc.Info.TotalTokenUsage, last: tc.Info.LastTokenUsage}
			if e.last != nil {
				// After a compaction no response came with it, and last's own
				// total is the size of what is left of the conversation.
				e.last.TotalTokens = e.last.InputTokens + e.last.OutputTokens
			}
			add(e, ev.Timestamp)
		} else if c := ev.TurnContext(); c != nil {
			if meta.Continues() && turn == nil && ctx == nil {
				settle(false) // as at the first turn's start below
			}
			ctx = c
		} else if m := ev.SessionMeta(); m != nil && meta == nil {
			meta, began = m, ev.Timestamp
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
		if len(uses) == 0 {
			// What it goes on from counts for its thread all the same: the next
			// rollout may not tell.
			add(codexUse{record: true, copied: true}, began)
		}
	}
	return uses.dated(file), nil
}

// dated gives the lines without a readable time that of the one before them
// or, for the first ones, after them. Without any the usage can't be split
// across days, so it goes to the session's start day, which its directory
// tells, at the time its name tells: before what a rollout the thread was
// resumed into that day holds.
func (u codexUses) dated(file codex.RolloutFile) codexUses {
	var order time.Time
	first := slices.IndexFunc(u, func(e codexUse) bool { return !e.ts.IsZero() })
	var ts time.Time
	if first >= 0 {
		ts = u[first].ts
	} else if day, ok := dayOfDir(file.Day); ok {
		ts = DayStartFrom(day, 1).Add(-time.Nanosecond)
		if at, ok := file.Started(); ok && DayKey(at) == DayKey(ts) {
			ts = at
		}
	} else {
		return nil
	}
	for i := range u {
		if u[i].ts.IsZero() {
			u[i].ts = ts
		}
		ts = u[i].ts
		if ts.After(order) {
			order = ts
		}
		u[i].order = order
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

// usedIn reports whether the usage holds anything of the thread's own in the
// window [from, to).
func (u codexUses) usedIn(from, to time.Time) bool {
	return slices.ContainsFunc(u, func(e codexUse) bool { return !e.copied && !e.ts.Before(from) && e.ts.Before(to) })
}

// byDay sums a thread's usage per local calendar day, for the days in window.
// It goes through everything the thread's rollouts hold, the days before the
// window too, so that a day's figure doesn't depend on the window (#435). The
// models used on those days are added to models.
func (u codexUses) byDay(window map[string]bool, prices pricing.Table, models Models) map[string]Totals {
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
	// from the last one it repeats. One that starts from an earlier point takes
	// the thread back to it, and what was used before stays used: the response
	// the total came with is counted from there. What was recorded is counted
	// from the record, and the totals for the rest of what they grew by.
	u.sort()
	type progress struct {
		total codex.TokenUsage
		begun bool // it has told a total
		fresh bool // and one that no rollout had before
	}
	files := map[string]*progress{}
	responses := map[responseID]bool{}
	totals := map[codex.TokenUsage]bool{{}: true} // the thread has been at
	var (
		total    codex.TokenUsage   // the last new one
		recorded []codex.TokenUsage // the responses not yet found in a total
		told     bool               // whether one was the thread's own
		model    string             // inherited by what comes before a rollout's first turn_context
	)
	goesOn := len(u) > 0 && u[0].goesOn // from another history, whose total it hasn't told yet
	for i, e := range u {
		if e.model != "" {
			model = e.model
		}
		p := files[e.src]
		if p == nil {
			p = &progress{}
			files[e.src] = p
		}
		if e.record {
			if e.id.response != "" && responses[e.id] {
				continue
			}
			responses[e.id] = true
			recorded = append(recorded, e.usage)
			if !e.copied {
				add(e.ts, model, e.usage)
				told = true
			}
			continue
		}
		if !p.begun {
			p.total, p.begun = total, true
		}
		before := e.before()
		if n := len(recorded); n > 0 {
			// The last recorded tells its response, if the total came with the
			// usage of an earlier one.
			prior := minus(e.usage, recorded[n-1])
			if totals[prior] || told && !totals[before] {
				before = prior
			}
		}
		if goesOn {
			if u[i+1:].cameNext(e.usage, recorded) {
				before = e.usage // what the other history had come to, told again
			}
			p.total, total, goesOn = before, before, false
			totals[before] = true
		}
		// The last response's usage can be told again with a total that grew by
		// another's: if that is larger, only a point the thread was at before
		// tells that it was taken back.
		back := e.usage.TotalTokens < p.total.TotalTokens ||
			before.TotalTokens < p.total.TotalTokens && totals[before]
		if (back || !p.fresh) && totals[e.usage] {
			p.total = e.usage
			continue
		}
		if back {
			if e.last == nil && !p.fresh {
				continue // not known to be new
			}
			p.total = before
		}
		grown := minus(e.usage, p.total)
		if !e.copied {
			add(e.ts, model, e.unrecorded(grown, recorded))
		}
		if i := slices.IndexFunc(recorded, e.cameWith); i >= 0 {
			recorded = recorded[i+1:]
		} else if grown.TotalTokens != 0 {
			recorded = nil
		}
		p.total, total, p.fresh = e.usage, e.usage, true
		totals[e.usage] = true
	}

	out := map[string]Totals{}
	for key, d := range days {
		out[key] = d.totals(prices)
		for model, s := range d.byModel {
			models.add(model, max(s.TotalTokens, s.InputTokens, s.OutputTokens))
		}
	}
	return out
}

// cameNext reports whether the next total in u other than this one is one of
// the responses recorded more.
func (u codexUses) cameNext(total codex.TokenUsage, recorded []codex.TokenUsage) bool {
	i := slices.IndexFunc(u, func(e codexUse) bool { return !e.record && e.usage != total })
	return i >= 0 && slices.ContainsFunc(recorded, func(r codex.TokenUsage) bool {
		return sameResponse(r, minus(u[i].usage, total))
	})
}

// sort restores emission order across a thread's rollouts: by timestamp, and at
// the same time in their files' path order, not the order they were merged in,
// which depends on the window: so every window breaks such a tie alike (#436).
// A file's own keep their order.
func (u codexUses) sort() {
	slices.SortStableFunc(u, func(a, b codexUse) int {
		if c := a.order.Compare(b.order); c != 0 {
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
