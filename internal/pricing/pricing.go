// Package pricing holds approximate model prices used to estimate daily cost.
// Prices are never exact and change often, so the built-in table is a rough
// default that users override via ~/.config/tachograph/pricing.json.
package pricing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kosako/tachograph/internal/config"
)

// Rate is the price per one million tokens, in USD.
type Rate struct {
	In         float64 `json:"input"`
	Out        float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

// defaults are approximate first-party API prices (USD per million tokens),
// matched by model-id prefix. Cache rates follow each provider's convention:
// Anthropic cache read = 0.1x input (0.025x on Fable 5.1 / 5.2 and Mythos
// 5.1 / 5.2, 0.05x on Opus 5.5 / 5.6 and Sonnet 5.5 / 5.6, the documented
// exceptions), write (5-min ephemeral) = 1.25x input; OpenAI uses its
// published cached-input price for reads. For
// cache writes, gpt-5.5 and earlier are modeled at the input rate (OpenAI
// didn't bill writes separately), while gpt-5.6 and later publish a 1.25x-input
// write price. Long-prompt premiums (the GPT-5.4/5.5/5.6 and GPT-6 >272K rates,
// and Claude Haiku 5.5's 5x for prompts over 100K tokens) are not modeled —
// this is a flat table, so such prompts come out low. Other Claude 4.6+ models
// have no such premium: the full 1M window bills at standard rates. Override or
// extend via the pricing.json file.
var defaults = map[string]Rate{
	// Opus 4.5+ — Opus 5 kept the same $5/$25, so claude-opus-5 intentionally
	// resolves here by prefix; no dedicated entry needed (unlike Sonnet 5).
	// Opus 4 (claude-opus-4-20250514), retired from the Claude API, also
	// matches this prefix, so old logs use $5/$25 instead of its $15/$75.
	"claude-opus":     {In: 5, Out: 25, CacheRead: 0.5, CacheWrite: 6.25},
	"claude-opus-4-1": {In: 15, Out: 75, CacheRead: 1.5, CacheWrite: 18.75}, // Opus 4.1 kept the older $15/$75
	// Opus 5.5 (2026-09-23) cut the price to $4/$20 and bills cache hits at
	// 0.05x input ($0.20); without this key it would resolve to claude-opus
	// and be over-billed (#252).
	"claude-opus-5-5": {In: 4, Out: 20, CacheRead: 0.2, CacheWrite: 5},
	// Opus 5.6 keeps Opus 5.5's $4/$20 and 0.05x cache hits; without this key
	// it would resolve to claude-opus and be over-billed like 5.5 was (#573).
	"claude-opus-5-6": {In: 4, Out: 20, CacheRead: 0.2, CacheWrite: 5},
	"claude-sonnet":   {In: 3, Out: 15, CacheRead: 0.3, CacheWrite: 3.75}, // Sonnet 4.6 and earlier
	// Sonnet 5's launch price. Announced as introductory through 2026-08-31,
	// but Anthropic made it permanent — the scheduled increase to $3/$15 on
	// 2026-09-01 was cancelled (#200). The bare "sonnet" alias below can't
	// tell versions apart and keeps the older tiers' standard rate.
	"claude-sonnet-5": {In: 2, Out: 10, CacheRead: 0.2, CacheWrite: 2.5},
	// Sonnet 5.5 (2026-09-28) keeps Sonnet 5's $2/$10 but bills cache hits at
	// 0.05x input ($0.10), like Opus 5.5; without this key it would resolve to
	// claude-sonnet-5 and bill cache reads at 2x (#359).
	"claude-sonnet-5-5": {In: 2, Out: 10, CacheRead: 0.1, CacheWrite: 2.5},
	// Sonnet 5.6 keeps Sonnet 5.5's prices; without this key it would resolve
	// to claude-sonnet-5 and bill cache reads at 2x (#573).
	"claude-sonnet-5-6": {In: 2, Out: 10, CacheRead: 0.1, CacheWrite: 2.5},
	"claude-haiku":      {In: 1, Out: 5, CacheRead: 0.1, CacheWrite: 1.25}, // Haiku 4.5
	// Haiku 5.5 (2026-10-07) at its rate for prompts up to 100K tokens. Prompts
	// over that bill every category at 5x ($0.50/$2.50), which this flat table
	// doesn't model, so they come out low. Without this key it would resolve to
	// claude-haiku (Haiku 4.5) and be billed at about 10x (#359).
	"claude-haiku-5-5": {In: 0.1, Out: 0.5, CacheRead: 0.01, CacheWrite: 0.125},
	"claude-fable":     {In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5}, // Fable 5
	"claude-mythos":    {In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5}, // Mythos 5
	// Fable 5.1 / Mythos 5.1 match the 5 series everywhere except cache hits,
	// which Anthropic prices at 0.025x input ($0.25) instead of the usual 0.1x.
	// Without these keys the 5.1 ids resolve to the 5 series by prefix and bill
	// cache reads at 4x (#225).
	"claude-fable-5-1":  {In: 10, Out: 50, CacheRead: 0.25, CacheWrite: 12.5},
	"claude-mythos-5-1": {In: 10, Out: 50, CacheRead: 0.25, CacheWrite: 12.5},
	// Fable 5.2 / Mythos 5.2 cut the price to $8/$40 and keep 5.1's 0.025x
	// cache hits ($0.20). Without these keys the 5.2 ids resolve to the 5
	// series by prefix and bill cache reads at 5x, the rest at 1.25x (#484).
	"claude-fable-5-2":  {In: 8, Out: 40, CacheRead: 0.2, CacheWrite: 10},
	"claude-mythos-5-2": {In: 8, Out: 40, CacheRead: 0.2, CacheWrite: 10},
	// GPT-6 ships as per-tier ids — Astra (2026-09-03, #220), Sol and Luna
	// (2026-09-23, #252) — which Codex logs verbatim. OpenAI publishes no bare
	// "gpt-6" alias, so none is added here — an unknown future gpt-6 tier stays
	// unpriced rather than guessing. Cache writes are the published 1.25x input.
	"gpt-6-astra": {In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5},
	"gpt-6-sol":   {In: 2, Out: 10, CacheRead: 0.2, CacheWrite: 2.5},
	"gpt-6-luna":  {In: 0.1, Out: 0.5, CacheRead: 0.01, CacheWrite: 0.125},
	// GPT-6.1 Sol (2026-09-29, #296) keeps 6 Sol's price except cache hits at
	// 0.05x input. "gpt-6.1-sol" prefix-matches none of the gpt-6-* keys, so it
	// needs its own; likewise no bare "gpt-6.1" alias is guessed.
	// GPT-6.1 Terra (2026-10-26, #431), the successor to GPT-5.6 Terra, has the
	// same multipliers (0.05x cache hits, 1.25x cache writes); rates are the
	// Standard tier for inputs up to 272K tokens on OpenAI's API pricing page.
	"gpt-6.1-sol":   {In: 2, Out: 10, CacheRead: 0.1, CacheWrite: 2.5},
	"gpt-6.1-terra": {In: 1, Out: 5, CacheRead: 0.05, CacheWrite: 1.25},
	// GPT-6.2 Astra and Sol (2026-11-17, #490) bill cache hits at 0.05x input
	// and writes at 1.25x. Astra's input, output, and write rates are 20% below
	// GPT-6 Astra's, and its cache hits 60% below; Sol keeps 6.1 Sol's rates.
	// No bare "gpt-6.2" alias is guessed. The -law configuration of 6.2 Astra
	// prices the same and resolves here by prefix.
	"gpt-6.2-astra": {In: 8, Out: 40, CacheRead: 0.4, CacheWrite: 10},
	"gpt-6.2-sol":   {In: 2, Out: 10, CacheRead: 0.1, CacheWrite: 2.5},
	// GPT-6.3 Astra (December 2026, #541), OpenAI's new flagship, keeps 6.2
	// Astra's Standard rates for inputs up to 272K tokens: cache hits at 0.05x
	// input, writes at 1.25x. No bare "gpt-6.3" alias is guessed. Its
	// Healthcare configuration prices the same and resolves here by prefix.
	"gpt-6.3-astra": {In: 8, Out: 40, CacheRead: 0.4, CacheWrite: 10},
	// Trusted-access tiers from the Specialized section, which no other key
	// prefix-matches (#490, #695). 6.2 Cyber costs twice as much as 6 Cyber,
	// except its cache hits, which are at 0.05x input like the other 6.2
	// models'. Rosalind's rate is promotional, through at least 2026-12-31 per
	// OpenAI's pricing page.
	"gpt-6-cyber":    {In: 20, Out: 100, CacheRead: 2, CacheWrite: 25},
	"gpt-6.2-cyber":  {In: 40, Out: 200, CacheRead: 2, CacheWrite: 50},
	"gpt-6-rosalind": {In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5},
	// gpt-5.2 / gpt-5.4 / gpt-5.5 / gpt-5.6, their variants, and gpt-5's
	// mini / nano / pro are priced separately from the original gpt-5; the more
	// specific keys win by longest-prefix match. -codex variants aren't
	// separately priced, so they fall to the base (gpt-5.2-codex to gpt-5.2).
	// gpt-5.3 is published only as gpt-5.3-codex, so that is its key and no
	// bare "gpt-5.3" is guessed (#486).
	// gpt-5.6 ships Sol/Terra/Luna/Cyber tiers; bare "gpt-5.6" is OpenAI's alias
	// for the default Sol tier, and Codex logs the full "gpt-5.6-sol" id (which
	// prefix-matches this base). Unlike earlier gpt-5.x, 5.6 publishes a
	// cache-write price at 1.25x input (the 30-minute write). Rates reflect the
	// 2026-07-30 Terra/Luna cuts (#216). Sol's 2026-08-21 promotional price
	// ($4/$20) ended on 2026-11-30, and the pricing page now lists Sol at its
	// standard rates (#484, #516). The table has one rate per model, so days
	// before the change are priced at it too.
	"gpt-5.6":       {In: 5, Out: 30, CacheRead: 0.5, CacheWrite: 6.25}, // Sol (default tier); alias of gpt-5.6-sol
	"gpt-5.6-terra": {In: 2, Out: 12, CacheRead: 0.2, CacheWrite: 2.5},
	"gpt-5.6-luna":  {In: 0.2, Out: 1.2, CacheRead: 0.02, CacheWrite: 0.25},
	"gpt-5.6-cyber": {In: 12.5, Out: 75, CacheRead: 1.25, CacheWrite: 15.625},
	"gpt-5.5":       {In: 5, Out: 30, CacheRead: 0.5, CacheWrite: 5},
	"gpt-5.5-pro":   {In: 30, Out: 180, CacheRead: 3, CacheWrite: 30}, // cached input unpublished; 0.1x convention
	// A Cyber tier for trusted access, at 5.6 Cyber's rates but without a
	// published cache-write price, so writes take the input rate (#486).
	"gpt-5.5-cyber-preview": {In: 12.5, Out: 75, CacheRead: 1.25, CacheWrite: 12.5},
	"gpt-5.4":               {In: 2.5, Out: 15, CacheRead: 0.25, CacheWrite: 2.5},
	"gpt-5.4-mini":          {In: 0.75, Out: 4.5, CacheRead: 0.075, CacheWrite: 0.75},
	"gpt-5.4-nano":          {In: 0.2, Out: 1.25, CacheRead: 0.02, CacheWrite: 0.2},
	"gpt-5.4-pro":           {In: 30, Out: 180, CacheRead: 3, CacheWrite: 30}, // cached input unpublished; 0.1x convention
	"gpt-5.3-codex":         {In: 1.75, Out: 14, CacheRead: 0.175, CacheWrite: 1.75},
	"gpt-5.2":               {In: 1.75, Out: 14, CacheRead: 0.175, CacheWrite: 1.75},
	"gpt-5.2-pro":           {In: 21, Out: 168, CacheRead: 2.1, CacheWrite: 21}, // cached input unpublished; 0.1x convention
	"gpt-5-mini":            {In: 0.25, Out: 2, CacheRead: 0.025, CacheWrite: 0.25},
	"gpt-5-nano":            {In: 0.05, Out: 0.4, CacheRead: 0.005, CacheWrite: 0.05},
	"gpt-5-pro":             {In: 15, Out: 120, CacheRead: 1.5, CacheWrite: 15},      // cached input unpublished; 0.1x convention
	"gpt-5":                 {In: 1.25, Out: 10, CacheRead: 0.125, CacheWrite: 1.25}, // original gpt-5 / base
	// Codex's auto-review agent logs this id; OpenAI publishes no price for it
	// but announced (2026-07-30) it runs on GPT-5.6 Luna, so approximate at
	// Luna's rate instead of letting it fall to the codex catch-all (#216).
	"codex-auto-review": {In: 0.2, Out: 1.2, CacheRead: 0.02, CacheWrite: 0.25},
	"codex":             {In: 1.25, Out: 10, CacheRead: 0.125, CacheWrite: 1.25}, // fallback for "codex*" ids
	// Bare aliases some tools record instead of the full model id (e.g. a
	// transcript that logs just "sonnet"). Same rate as the matching claude-* tier.
	"opus":   {In: 5, Out: 25, CacheRead: 0.5, CacheWrite: 6.25},
	"sonnet": {In: 3, Out: 15, CacheRead: 0.3, CacheWrite: 3.75},
	"haiku":  {In: 1, Out: 5, CacheRead: 0.1, CacheWrite: 1.25},
}

// Table is the merged price table (overrides applied over defaults).
type Table map[string]Rate

// OverrideStamp identifies the user's pricing.json by its mtime and size
// ("" when there is none), so a cache of priced figures can tell when the
// override changed (#243). The built-in table is identified by the binary
// version instead.
func OverrideStamp() string {
	dir := config.Dir()
	if dir == "" {
		return ""
	}
	info, err := os.Stat(filepath.Join(dir, "pricing.json"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
}

// Load returns the built-in defaults merged with the user's pricing.json,
// if present. Unparseable files are ignored (defaults stand).
func Load() Table {
	t := Table{}
	for k, v := range defaults {
		t[k] = v
	}
	dir := config.Dir()
	if dir == "" {
		return t
	}
	b, err := os.ReadFile(filepath.Join(dir, "pricing.json"))
	if err != nil {
		return t
	}
	// Merge field-by-field over the existing rate so a partial override
	// (e.g. {"claude-opus":{"input":20}}) tweaks one price without zeroing the
	// others. Pointer fields distinguish an explicit 0 from an omitted field.
	if over, err := parseOverrides(b); err == nil {
		for k, o := range over {
			r := t[k] // existing default, or zero Rate for a brand-new model id
			if o.In != nil {
				r.In = *o.In
			}
			if o.Out != nil {
				r.Out = *o.Out
			}
			if o.CacheRead != nil {
				r.CacheRead = *o.CacheRead
			}
			if o.CacheWrite != nil {
				r.CacheWrite = *o.CacheWrite
			}
			t[k] = r
		}
	}
	return t
}

// Validate reports whether b decodes as a pricing.json the way Load reads it.
// Load ignores the whole file on any decode or rate error, so doctor uses this
// to surface invalid values (#260).
func Validate(b []byte) error {
	_, err := parseOverrides(b)
	return err
}

// Warnings lists the names in a pricing.json that Load reads and that change no
// price, for doctor: a price mistyped, or a built-in model in another case. Any
// other model is one the user adds, whatever its name (#605).
func Warnings(b []byte) []string {
	var w []string
	for model, rate := range config.Members(b) {
		for known := range defaults {
			if model != known && strings.EqualFold(model, known) {
				w = append(w, fmt.Sprintf("model %q doesn't replace the built-in %q: the case counts", model, known))
			}
		}
		for _, name := range config.UnknownNames(rate, rateOverride{}) {
			w = append(w, fmt.Sprintf("model %q: %q is not a price (input, output, cache_read, cache_write) — ignored", model, name))
		}
	}
	slices.Sort(w)
	return slices.Compact(w)
}

// parseOverrides is the single decode path shared by Load and Validate.
func parseOverrides(b []byte) (map[string]rateOverride, error) {
	var over map[string]rateOverride
	if err := json.Unmarshal(b, &over); err != nil {
		return nil, err
	}
	for model, rate := range over {
		for _, field := range []struct {
			name  string
			value *float64
		}{
			{"input", rate.In},
			{"output", rate.Out},
			{"cache_read", rate.CacheRead},
			{"cache_write", rate.CacheWrite},
		} {
			if field.value != nil && *field.value < 0 {
				return nil, fmt.Errorf("model %q: %s must not be negative", model, field.name)
			}
		}
	}
	return over, nil
}

// rateOverride mirrors Rate with pointer fields so an omitted price keeps the
// built-in default instead of becoming 0.
type rateOverride struct {
	In         *float64 `json:"input"`
	Out        *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

// bedrockProviders are the provider prefixes Amazon Bedrock prepends to a model
// id (optionally after a cross-region prefix like "us."). Stripping them lets a
// Bedrock id match the same bare keys as the first-party id.
var bedrockProviders = []string{"anthropic.", "openai."}

// canonical strips a Bedrock "[region.]provider." prefix so ids like
// "openai.gpt-5.5" or "us.anthropic.claude-sonnet-4-6" match the bare keys.
func canonical(model string) string {
	for _, p := range bedrockProviders {
		if i := strings.Index(model, p); i != -1 {
			return model[i+len(p):]
		}
	}
	return model
}

// For returns the rate for a model id by longest-prefix match, and whether a
// price was found. The id is matched as given first — so a pricing.json key for
// a provider-prefixed id (e.g. "openai.gpt-5") wins — then retried with the
// Bedrock provider prefix stripped, so a Bedrock-hosted model still prices like
// its first-party form when no provider-specific key exists.
func (t Table) For(model string) (Rate, bool) {
	key, ok := t.Key(model)
	if !ok {
		return Rate{}, false
	}
	return t[key], true
}

// Key returns the key of the row For prices a model id by, and whether there
// is one.
func (t Table) Key(model string) (string, bool) {
	if key, ok := t.match(model); ok {
		return key, true
	}
	if c := canonical(model); c != model {
		return t.match(c)
	}
	return "", false
}

// match does a single longest-prefix lookup against the table's keys.
func (t Table) match(model string) (string, bool) {
	best := ""
	for key := range t {
		if keyMatches(model, key) && len(key) > len(best) {
			best = key
		}
	}
	return best, best != ""
}

// keyMatches reports whether key is a prefix of model that doesn't stop in
// the middle of a number: a key ending in a digit doesn't match where the
// model id goes on with another digit. Without this, "claude-fable-5-2"
// would capture a dated Fable 5 id such as "claude-fable-5-20260801" (#484).
func keyMatches(model, key string) bool {
	if !strings.HasPrefix(model, key) {
		return false
	}
	if key == "" || len(model) == len(key) {
		return true
	}
	return !isDigit(key[len(key)-1]) || !isDigit(model[len(key)])
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// SpeedFast is the usage.speed an Anthropic response reports when it was
// served in fast mode ("standard" otherwise).
const SpeedFast = "fast"

// fastModeMultipliers are Anthropic's fast-mode premiums, by bare model id
// (see fastModelID): a fast response bills every category at the standard
// rate times this
// (Fable 5.2 and Mythos 5.2 $16/$80 against $8/$40, Opus 5.6 and Opus 5.5
// $8/$40 against $4/$20, Opus 5 and Opus 4.8 $10/$50 against $5/$25),
// prompt-caching multipliers applying on top so cache reads and writes scale
// too. Fast mode exists only for these models (#407, #484, #573). The pricing
// page no longer lists Opus 4.8 in its fast-mode table; its entry stays so
// the days it ran fast keep the price they were billed at.
var fastModeMultipliers = map[string]float64{
	"claude-fable-5-2":  2,
	"claude-mythos-5-2": 2,
	"claude-opus-5-6":   2,
	"claude-opus-5-5":   2,
	"claude-opus-5":     2,
	"claude-opus-4-8":   2,
}

// ForSpeed returns the rate for a model at the speed one response reports
// (its usage.speed). A fast response on a model with a fast-mode premium
// bills at the standard rate — built-in or pricing.json — times that
// premium. Any other speed, or a fast response on a model without a known
// premium, bills at the standard rate: an unknown premium isn't guessed.
func (t Table) ForSpeed(model, speed string) (Rate, bool) {
	r, ok := t.For(model)
	if !ok || speed != SpeedFast {
		return r, ok
	}
	if m, known := fastModeMultipliers[fastModelID(model)]; known {
		r = Rate{In: r.In * m, Out: r.Out * m, CacheRead: r.CacheRead * m, CacheWrite: r.CacheWrite * m}
	}
	return r, true
}

// fastModelID reduces a model id to the bare form fastModeMultipliers is
// keyed by, dropping what the price lookup tolerates around a model's id:
// the Bedrock provider prefix (canonical), a context-window suffix such as
// "[1m]", and a date suffix such as "-20260923". Anything else, a "-preview"
// say, names a different id and keeps no premium.
func fastModelID(model string) string {
	id := canonical(model)
	if i := strings.IndexByte(id, '['); i != -1 && strings.HasSuffix(id, "]") {
		id = id[:i]
	}
	if i := strings.LastIndexByte(id, '-'); i != -1 && isDate(id[i+1:]) {
		id = id[:i]
	}
	return id
}

// isDate reports whether s is an 8-digit YYYYMMDD-style date.
func isDate(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Cost returns the USD cost of a token breakdown at the given rate.
func (r Rate) Cost(in, cacheWrite, cacheRead, out int64) float64 {
	return r.CostByTTL(in, cacheWrite, 0, 0, cacheRead, out)
}

// CodexCost prices input as Codex logs it, including cached input, which
// is billed at the cache-read rate. It counts zero cache writes, so the
// cache_write rate in pricing.json has no effect on session or daily costs
// (#383). A cached count above the input bills no uncached input.
func (r Rate) CodexCost(input, cachedInput, output int64) float64 {
	return r.Cost(max(input-cachedInput, 0), 0, cachedInput, output)
}

// CostByTTL prices a breakdown whose cache writes are split by TTL, as
// claude.Usage.CacheWrites reports them: 5-minute writes at CacheWrite (the
// table's rate), 1-hour writes at twice the input rate (Anthropic's
// published multiplier for the longer TTL, which the table has no column
// for), and writes of unknown TTL at the 5-minute rate (#310).
func (r Rate) CostByTTL(in, cacheWrite5m, cacheWrite1h, cacheWriteUnknown, cacheRead, out int64) float64 {
	return (float64(in)*r.In +
		float64(cacheWrite5m+cacheWriteUnknown)*r.CacheWrite +
		float64(cacheWrite1h)*r.In*2 +
		float64(cacheRead)*r.CacheRead +
		float64(out)*r.Out) / 1_000_000
}
