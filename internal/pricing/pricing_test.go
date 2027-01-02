package pricing

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForLongestPrefix(t *testing.T) {
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir()) // pure defaults, ignore any local pricing.json
	tab := Load()
	if _, ok := tab.For("claude-opus-4-8"); !ok {
		t.Error("claude-opus-4-8 should match claude-opus")
	}
	if r, ok := tab.For("claude-fable-5"); !ok || r.In == 0 {
		t.Errorf("claude-fable-5 should be priced: %+v %v", r, ok)
	}
	if _, ok := tab.For("totally-unknown-model"); ok {
		t.Error("unknown model should not match")
	}
}

// Bedrock provider-prefixed ids and bare aliases (the strings actually seen in
// Codex/Claude logs) must price the same as their first-party / full-tier form.
func TestForBedrockPrefixAndAliases(t *testing.T) {
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir()) // pure defaults, ignore any local pricing.json
	tab := Load()
	cases := []struct {
		model string
		want  Rate
	}{
		{"openai.gpt-5.5", tab["gpt-5.5"]},                       // Bedrock OpenAI → version key
		{"openai.gpt-5.4", tab["gpt-5.4"]},                       // Bedrock OpenAI → version key
		{"us.anthropic.claude-sonnet-4-6", tab["claude-sonnet"]}, // Bedrock cross-region Claude
		{"anthropic.claude-opus-4-8", tab["claude-opus"]},        // Bedrock Claude
		{"sonnet", tab["claude-sonnet"]},                         // bare alias
		{"opus", tab["claude-opus"]},                             // bare alias
		{"haiku", tab["claude-haiku"]},                           // bare alias
		{"gpt-5.5", tab["gpt-5.5"]},                              // first-party → version key
		{"gpt-5-codex", tab["gpt-5"]},                            // no version → gpt-5 base
		{"gpt-5.4-codex", tab["gpt-5.4"]},                        // -codex variant → 5.4 base
		{"gpt-5.6-sol", tab["gpt-5.6"]},                          // Sol tier id → base alias
		{"gpt-5.6-codex", tab["gpt-5.6"]},                        // -codex variant → 5.6 base (Sol)
		{"openai.gpt-5.6-terra", tab["gpt-5.6-terra"]},           // Bedrock OpenAI → tier key
		{"openai.gpt-6-astra", tab["gpt-6-astra"]},               // Bedrock OpenAI → GPT-6 Astra key
		{"anthropic.claude-fable-5-1", tab["claude-fable-5-1"]},  // Bedrock Claude → 5.1 key, not the 5 series
		{"claude-opus-4-8", tab["claude-opus"]},                  // first-party (regression)
	}
	for _, c := range cases {
		r, ok := tab.For(c.model)
		if !ok {
			t.Errorf("%s: expected a price, got none", c.model)
			continue
		}
		if r != c.want {
			t.Errorf("%s: rate = %+v, want %+v", c.model, r, c.want)
		}
	}
	// A synthetic/placeholder model carries no billable price.
	if _, ok := tab.For("<synthetic>"); ok {
		t.Error("<synthetic> should not be priced")
	}
}

// The built-in defaults must reflect current first-party API prices (per-1M
// input/output). Locks the table against drift back to stale values.
func TestDefaultPricesCurrent(t *testing.T) {
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir())
	tab := Load()
	// Rate fields are {In, Out, CacheRead, CacheWrite}.
	cases := []struct {
		model string
		want  Rate
	}{
		{"claude-opus-4-8", Rate{5, 25, 0.5, 6.25}},
		{"claude-opus-5", Rate{5, 25, 0.5, 6.25}},              // same price as 4.8; resolves via the claude-opus key (#213)
		{"anthropic.claude-opus-5", Rate{5, 25, 0.5, 6.25}},    // Bedrock form of the same
		{"claude-opus-4-1-20250805", Rate{15, 75, 1.5, 18.75}}, // 4.1 kept the older price; not shadowed by claude-opus
		// 5.5 cut the price and bills cache hits at 0.05x input, so it needs its
		// own key rather than falling to claude-opus's $5/$25 and 0.1x (#252).
		{"claude-opus-5-5", Rate{4, 20, 0.2, 5}},
		{"anthropic.claude-opus-5-5", Rate{4, 20, 0.2, 5}}, // Bedrock form of the same
		{"claude-opus-5-5-20260923", Rate{4, 20, 0.2, 5}},  // dated id → 5.5 key
		{"claude-opus-5-5[1m]", Rate{4, 20, 0.2, 5}},       // 1M-context suffix → 5.5 key
		// 5.6 keeps 5.5's prices, so it needs its own key too (#573).
		{"claude-opus-5-6", Rate{4, 20, 0.2, 5}},
		{"anthropic.claude-opus-5-6", Rate{4, 20, 0.2, 5}}, // Bedrock form of the same
		{"claude-opus-5-6-20261221", Rate{4, 20, 0.2, 5}},  // dated id → 5.6 key
		{"claude-opus-5-6[1m]", Rate{4, 20, 0.2, 5}},       // 1M-context suffix → 5.6 key
		// Neighbouring Opus 5 ids must not be captured by the 5.5 key.
		{"claude-opus-5[1m]", Rate{5, 25, 0.5, 6.25}},
		{"claude-opus-5-20260501", Rate{5, 25, 0.5, 6.25}},
		{"claude-sonnet-4-6", Rate{3, 15, 0.3, 3.75}},
		{"claude-sonnet-5", Rate{2, 10, 0.2, 2.5}},          // launch price made permanent, no 2026-09-01 increase (#200)
		{"claude-sonnet-5-20260401", Rate{2, 10, 0.2, 2.5}}, // dated id → sonnet-5 key, not shadowed by claude-sonnet
		// Sonnet 5.5 keeps $2/$10 but bills cache hits at 0.05x input, so it
		// needs its own key rather than falling to claude-sonnet-5's 0.1x (#359).
		{"claude-sonnet-5-5", Rate{2, 10, 0.1, 2.5}},
		{"anthropic.claude-sonnet-5-5", Rate{2, 10, 0.1, 2.5}}, // Bedrock form of the same
		{"claude-sonnet-5-5[1m]", Rate{2, 10, 0.1, 2.5}},       // 1M-context suffix → 5.5 key
		// Sonnet 5.6 keeps Sonnet 5.5's prices and needs its own key (#573).
		{"claude-sonnet-5-6", Rate{2, 10, 0.1, 2.5}},
		{"anthropic.claude-sonnet-5-6", Rate{2, 10, 0.1, 2.5}}, // Bedrock form of the same
		{"claude-sonnet-5-6-20261221", Rate{2, 10, 0.1, 2.5}},  // dated id → 5.6 key
		{"claude-sonnet-5-6[1m]", Rate{2, 10, 0.1, 2.5}},       // 1M-context suffix → 5.6 key
		{"claude-sonnet-5-20261221", Rate{2, 10, 0.2, 2.5}},    // a dated Sonnet 5 id is not captured by the 5.6 key
		{"claude-haiku-4-5", Rate{1, 5, 0.1, 1.25}},
		{"claude-haiku-4-5-20251001", Rate{1, 5, 0.1, 1.25}}, // dated 4.5 id stays on claude-haiku
		// Haiku 5.5 (2026-10-07) at its rate for prompts up to 100K tokens;
		// without its own key it fell to claude-haiku, 10x its price (#359).
		{"claude-haiku-5-5", Rate{0.1, 0.5, 0.01, 0.125}},
		{"anthropic.claude-haiku-5-5", Rate{0.1, 0.5, 0.01, 0.125}}, // Bedrock form of the same
		{"claude-fable-5", Rate{10, 50, 1, 12.5}},
		// 5.2 cuts the price to $8/$40 and keeps 0.025x cache hits; without its
		// own key it fell to claude-fable / claude-mythos, the 5 series (#484).
		{"claude-fable-5-2", Rate{8, 40, 0.2, 10}},
		{"claude-mythos-5-2", Rate{8, 40, 0.2, 10}},
		{"claude-fable-5-2-20261110", Rate{8, 40, 0.2, 10}},  // dated id → 5.2 key
		{"claude-fable-5-2[1m]", Rate{8, 40, 0.2, 10}},       // 1M-context suffix → 5.2 key
		{"anthropic.claude-fable-5-2", Rate{8, 40, 0.2, 10}}, // Bedrock form of the same
		{"us.anthropic.claude-mythos-5-2", Rate{8, 40, 0.2, 10}},
		// A dated Fable 5 / Mythos 5 id starts with "...-5-2" too; the 5.2 key
		// must not capture it (#484).
		{"claude-fable-5-20260801", Rate{10, 50, 1, 12.5}},
		{"claude-mythos-5-20260801", Rate{10, 50, 1, 12.5}},
		{"claude-fable-5-20260801[1m]", Rate{10, 50, 1, 12.5}},
		{"anthropic.claude-mythos-5-20260801", Rate{10, 50, 1, 12.5}},
		// 5.1 prices cache hits at 0.025x input, so it needs its own key rather
		// than falling to claude-fable's 0.1x (#225).
		{"claude-fable-5-1", Rate{10, 50, 0.25, 12.5}},
		{"claude-mythos-5-1", Rate{10, 50, 0.25, 12.5}},
		{"claude-fable-5-1-20260901", Rate{10, 50, 0.25, 12.5}}, // dated id → 5.1 key
		{"gpt-6-astra", Rate{10, 50, 1, 12.5}},                  // GPT-6 Astra, launched 2026-09-03; previously unpriced (#220)
		{"gpt-6-sol", Rate{2, 10, 0.2, 2.5}},                    // GPT-6 Sol, launched 2026-09-23; previously unpriced (#252)
		{"gpt-6-luna", Rate{0.1, 0.5, 0.01, 0.125}},             // GPT-6 Luna, launched 2026-09-23; previously unpriced (#252)
		{"gpt-6.1-sol", Rate{2, 10, 0.1, 2.5}},                  // GPT-6.1 Sol, launched 2026-09-29; previously unpriced (#296)
		{"gpt-6.1-terra", Rate{1, 5, 0.05, 1.25}},               // GPT-6.1 Terra, launched 2026-10-26; previously unpriced (#431)
		{"gpt-6.2-astra", Rate{8, 40, 0.4, 10}},                 // GPT-6.2 Astra, launched 2026-11-17; previously unpriced (#490)
		{"openai.gpt-6.2-astra", Rate{8, 40, 0.4, 10}},          // Bedrock form of the same
		{"gpt-6.2-astra-law", Rate{8, 40, 0.4, 10}},             // legal configuration, same price, by prefix
		{"gpt-6.2-sol", Rate{2, 10, 0.1, 2.5}},                  // GPT-6.2 Sol, launched 2026-11-17; previously unpriced (#490)
		{"gpt-6.3-astra", Rate{8, 40, 0.4, 10}},                 // GPT-6.3 Astra, launched 2026-12; previously unpriced (#541)
		{"openai.gpt-6.3-astra", Rate{8, 40, 0.4, 10}},          // Bedrock form of the same
		{"gpt-6.3-astra-healthcare", Rate{8, 40, 0.4, 10}},      // Healthcare configuration, same price, by prefix
		{"gpt-6-cyber", Rate{20, 100, 2, 25}},                   // Specialized trusted-access tier; previously unpriced (#490)
		{"gpt-6.2-cyber", Rate{40, 200, 2, 50}},                 // Specialized trusted-access tier; previously unpriced (#695)
		{"gpt-6.2-cyber-2027-01-01", Rate{40, 200, 2, 50}},      // a dated id, by prefix
		{"gpt-6-rosalind", Rate{10, 50, 1, 12.5}},               // Specialized, promotional rate; previously unpriced (#490)
		{"gpt-5.6", Rate{5, 30, 0.5, 6.25}},                     // Sol (default tier), standard price after the promo ended 2026-11-30 (#516)
		{"gpt-5.6-sol", Rate{5, 30, 0.5, 6.25}},                 // full Sol id → base alias
		{"gpt-5.6-terra", Rate{2, 12, 0.2, 2.5}},                // 2026-07-30 cut
		{"gpt-5.6-luna", Rate{0.2, 1.2, 0.02, 0.25}},            // 2026-07-30 cut (-80%)
		{"gpt-5.6-cyber", Rate{12.5, 75, 1.25, 15.625}},         // dedicated key, not shadowed by the gpt-5.6 Sol alias
		{"codex-auto-review", Rate{0.2, 1.2, 0.02, 0.25}},       // GPT-5.6 Luna under the hood, not the codex catch-all
		{"gpt-5.5", Rate{5, 30, 0.5, 5}},                        // and openai.gpt-5.5 via canonical
		{"gpt-5.5-pro", Rate{30, 180, 3, 30}},
		{"gpt-5.4", Rate{2.5, 15, 0.25, 2.5}},
		{"gpt-5.4-codex", Rate{2.5, 15, 0.25, 2.5}}, // -codex variant falls to the base price
		{"gpt-5.4-mini", Rate{0.75, 4.5, 0.075, 0.75}},
		{"gpt-5.4-nano", Rate{0.2, 1.25, 0.02, 0.2}},
		{"gpt-5.4-pro", Rate{30, 180, 3, 30}},
		// Tiers OpenAI's pricing page lists that had no key and fell to a
		// shorter one, mostly gpt-5's $1.25/$10 (#486).
		{"gpt-5.5-cyber-preview", Rate{12.5, 75, 1.25, 12.5}}, // not gpt-5.5
		{"gpt-5.3-codex", Rate{1.75, 14, 0.175, 1.75}},
		{"gpt-5.2", Rate{1.75, 14, 0.175, 1.75}},
		{"openai.gpt-5.2", Rate{1.75, 14, 0.175, 1.75}}, // Bedrock form of the same
		{"gpt-5.2-codex", Rate{1.75, 14, 0.175, 1.75}},  // -codex variant falls to the base price
		{"gpt-5.2-pro", Rate{21, 168, 2.1, 21}},         // not gpt-5.2
		{"gpt-5-mini", Rate{0.25, 2, 0.025, 0.25}},
		{"gpt-5-mini-2025-08-07", Rate{0.25, 2, 0.025, 0.25}}, // dated id → mini key
		{"gpt-5-nano", Rate{0.05, 0.4, 0.005, 0.05}},
		{"gpt-5-nano-2025-08-07", Rate{0.05, 0.4, 0.005, 0.05}}, // dated id → nano key
		{"gpt-5-pro", Rate{15, 120, 1.5, 15}},
		// The original gpt-5 and the ids priced like it stay on the base.
		{"gpt-5", Rate{1.25, 10, 0.125, 1.25}},
		{"gpt-5-2025-08-07", Rate{1.25, 10, 0.125, 1.25}},
		{"gpt-5-codex", Rate{1.25, 10, 0.125, 1.25}},
		{"gpt-5.1", Rate{1.25, 10, 0.125, 1.25}},
		{"gpt-5.1-codex", Rate{1.25, 10, 0.125, 1.25}},
	}
	for _, c := range cases {
		r, ok := tab.For(c.model)
		if !ok || r != c.want {
			t.Errorf("%s: got %+v (ok=%v), want %+v", c.model, r, ok, c.want)
		}
	}
}

// GPT-6 / GPT-6.1 / GPT-6.2 / GPT-6.3 have no bare alias: an id that isn't a
// published tier stays unpriced instead of borrowing a guessed rate (#220,
// #252, #296, #490, #541).
func TestNoBareGPT6Alias(t *testing.T) {
	t.Setenv("TACHO_CONFIG_DIR", t.TempDir()) // pure defaults, ignore any local pricing.json
	tab := Load()
	for _, model := range []string{"gpt-6", "gpt-6-unknown", "gpt-6.1", "gpt-6.1-unknown", "gpt-6.2", "gpt-6.2-unknown", "gpt-6.3", "gpt-6.3-unknown"} {
		if r, ok := tab.For(model); ok {
			t.Errorf("%s: priced %+v, want unpriced", model, r)
		}
	}
}

// A pricing.json key for the provider-prefixed id must win over the canonical
// fallback to the bare default — otherwise a user couldn't price a Bedrock
// model separately from its first-party form.
func TestProviderOverrideBeatsCanonicalFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"openai.gpt-5":{"input":2,"output":20,"cache_read":0.2,"cache_write":2}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := Load().For("openai.gpt-5.5")
	// The provider-specific override (In=2) must win over the bare gpt-5 default (In=1.25).
	if !ok || r.In != 2 || r.Out != 20 {
		t.Errorf("provider override not honored: %+v %v, want In=2 Out=20", r, ok)
	}
}

func TestOverrideFromFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"claude-fable":{"input":99,"output":1,"cache_read":0,"cache_write":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := Load().For("claude-fable-5")
	if !ok || r.In != 99 || r.Out != 1 {
		t.Errorf("override not applied: %+v %v", r, ok)
	}
}

// A partial override must keep the other prices at their built-in defaults
// rather than zeroing them (which would silently undercount cost).
// A built-in key more specific than the override's key still wins, because
// lookup is longest-prefix: overriding "claude-fable" reaches Fable 5 but not
// Fable 5.1, which has its own entry. Users overriding such a tier must name it
// exactly — documented in the README (#225 review).
func TestOverrideDoesNotReachMoreSpecificDefault(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"claude-fable":{"cache_read":99}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tab := Load()
	if r, ok := tab.For("claude-fable-5"); !ok || r.CacheRead != 99 {
		t.Errorf("claude-fable-5 = %+v %v, want the override's CacheRead=99", r, ok)
	}
	if r, ok := tab.For("claude-fable-5-1"); !ok || r.CacheRead != 0.25 {
		t.Errorf("claude-fable-5-1 = %+v %v, want the built-in CacheRead=0.25 (longest prefix wins)", r, ok)
	}
}

// Naming the specific tier does override it.
func TestOverrideOfSpecificTierApplies(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"claude-fable-5-1":{"cache_read":0.5}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := Load().For("claude-fable-5-1")
	if !ok || r.CacheRead != 0.5 || r.In != 10 {
		t.Errorf("claude-fable-5-1 = %+v %v, want CacheRead=0.5 with In=10 from defaults", r, ok)
	}
}

// A pricing.json key ending in a digit follows the same rule as the built-in
// keys: it doesn't match where the id goes on with another digit, and does
// where the id ends there or goes on with a non-digit (#484).
func TestOverrideKeyStopsAtNumber(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	over := `{"gpt-5.1":{"input":3,"output":30,"cache_read":0.3,"cache_write":3},` +
		`"claude-opus-5-5-2026":{"input":7,"output":7,"cache_read":7,"cache_write":7},` +
		`"gpt-7.":{"input":9,"output":9,"cache_read":9,"cache_write":9}}`
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"), []byte(over), 0o644); err != nil {
		t.Fatal(err)
	}
	tab := Load()
	user := Rate{3, 30, 0.3, 3}
	for _, c := range []struct {
		model string
		want  Rate
	}{
		{"gpt-5.1", user},
		{"gpt-5.1-codex", user},
		{"gpt-5.1[1m]", user},
		{"gpt-5.10", tab["gpt-5"]},                           // a different number
		{"claude-opus-5-5-20260923", tab["claude-opus-5-5"]}, // the key stops inside the date
		{"claude-opus-5-5-2026-preview", Rate{7, 7, 7, 7}},   // the number ends with the key
		{"gpt-7.2", Rate{9, 9, 9, 9}},                        // a key ending in a non-digit
	} {
		if r, ok := tab.For(c.model); !ok || r != c.want {
			t.Errorf("%s: got %+v (ok=%v), want %+v", c.model, r, ok, c.want)
		}
	}
}

func TestPartialOverrideMergesOverDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"claude-opus":{"input":20}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := Load().For("claude-opus-4-8")
	if !ok {
		t.Fatal("claude-opus should be priced")
	}
	// input overridden; output / cache_read / cache_write keep defaults.
	if r.In != 20 || r.Out != 25 || r.CacheRead != 0.5 || r.CacheWrite != 6.25 {
		t.Errorf("partial override = %+v, want In=20 with default Out/CacheRead/CacheWrite", r)
	}
}

// An explicit 0 must be honored (distinct from an omitted field).
func TestExplicitZeroOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"claude-opus":{"cache_read":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := Load().For("claude-opus-4-8")
	if r.CacheRead != 0 || r.In != 5 {
		t.Errorf("explicit zero override = %+v, want CacheRead=0 with default In=5", r)
	}
}

// A brand-new model id (not in defaults) takes only the fields given; the rest
// are 0, since there's no default to fall back to.
func TestNewModelOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACHO_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.json"),
		[]byte(`{"my-model":{"input":5,"output":10}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := Load().For("my-model-x")
	if !ok || r.In != 5 || r.Out != 10 || r.CacheRead != 0 {
		t.Errorf("new model override = %+v %v, want In=5 Out=10 CacheRead=0", r, ok)
	}
}

func TestCost(t *testing.T) {
	r := Rate{In: 15, Out: 75, CacheRead: 1.5, CacheWrite: 18.75}
	// (1_000_000*15 + 0 + 0 + 1_000_000*75) / 1e6 = 90
	if got := r.Cost(1_000_000, 0, 0, 1_000_000); got != 90 {
		t.Errorf("Cost = %v, want 90", got)
	}
}

// Codex's input includes its cached input: the uncached part is billed at the
// input rate, the cached part at the cache-read rate, and nothing as cache
// writes (#383).
func TestCodexCost(t *testing.T) {
	r := Rate{In: 2, Out: 10, CacheRead: 0.5, CacheWrite: 2.5}
	// (600_000*2 + 400_000*0.5 + 100_000*10) / 1e6 = 1.2 + 0.2 + 1.0
	if got := r.CodexCost(1_000_000, 400_000, 100_000); got != 2.4 {
		t.Errorf("CodexCost = %v, want 2.4", got)
	}
	// A cached count above the input bills no uncached input, never a negative one.
	if got, want := r.CodexCost(100, 300, 0), r.Cost(0, 0, 300, 0); got != want {
		t.Errorf("CodexCost(cached > input) = %v, want the cached part alone %v", got, want)
	}
}

func TestCostByTTL(t *testing.T) {
	r := Rate{In: 10, Out: 50, CacheRead: 1, CacheWrite: 12.5}
	// 5m writes at cache_write, 1h writes at 2x input, reads at cache_read:
	// (100*10 + 200*12.5 + 300*20 + 1000*1 + 10*50) / 1e6
	if got, want := r.CostByTTL(100, 200, 300, 0, 1000, 10), 0.011; got != want {
		t.Errorf("CostByTTL(5m+1h) = %v, want %v", got, want)
	}
	// Writes of unknown TTL are priced like 5-minute ones.
	if got, want := r.CostByTTL(0, 0, 0, 100, 0, 0), r.CostByTTL(0, 100, 0, 0, 0, 0); got != want {
		t.Errorf("CostByTTL(unknown TTL) = %v, want the 5m price %v", got, want)
	}
	// Cost is the no-TTL-split case of the same formula.
	if got, want := r.Cost(100, 200, 1000, 10), r.CostByTTL(100, 200, 0, 0, 1000, 10); got != want {
		t.Errorf("Cost = %v, want CostByTTL without 1h/unknown writes %v", got, want)
	}
}

// Key names the row For prices a model by, whichever way it is found: a row of
// its own, its family's, one behind the Bedrock prefix, or one written for a
// provider's id (#585).
func TestKeyNamesTheRowUsed(t *testing.T) {
	table := Table{
		"claude-opus":     {In: 1},
		"claude-opus-5-6": {In: 2},
		"openai.gpt-5":    {In: 3},
		"gpt-5":           {In: 4},
		"free":            {},
		"":                {In: 9},
	}
	for model, want := range map[string]string{
		"claude-opus-5-6":                            "claude-opus-5-6",
		"claude-opus-5-6-20261101":                   "claude-opus-5-6",
		"claude-opus-5-60":                           "claude-opus",
		"claude-opus-5-7":                            "claude-opus",
		"us.anthropic.claude-opus-5-6-20261101-v1:0": "claude-opus-5-6",
		"openai.gpt-5.5":                             "openai.gpt-5",
		"gpt-5.5":                                    "gpt-5",
		"free-model":                                 "free",
		"gpt-6":                                      "",
		"":                                           "",
	} {
		key, ok := table.Key(model)
		if key != want || ok != (want != "") {
			t.Errorf("Key(%q) = %q, %v; want %q", model, key, ok, want)
		}
		wantRate := table[want]
		if want == "" {
			wantRate = Rate{}
		}
		if r, found := table.For(model); r != wantRate || found != ok {
			t.Errorf("For(%q) = %+v, %v; want the row %q", model, r, found, want)
		}
	}
}
