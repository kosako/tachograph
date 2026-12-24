package render

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kosako/tachograph/internal/schema"
)

func TestPresetTemplate(t *testing.T) {
	if _, ok := PresetTemplate("nope"); ok {
		t.Error("unknown preset reported as found")
	}
	tmpl, ok := PresetTemplate("bar")
	if !ok || tmpl != DefaultTemplate {
		t.Errorf("bar preset = %q (ok=%v), want DefaultTemplate", tmpl, ok)
	}
}

// Every preset must render a value for every field it uses, or a typo'd field
// or tool name slipped into the catalog. Template expands every well-formed
// {tool.field}, an unknown one included (as Missing), so a typo only shows
// as "--" against a status that has a value for each field the presets use.
// Rendering through resolve itself, rather than checking the placeholders
// against a list of known fields kept here, leaves nothing to drift: a field
// resolve learns is accepted at once, and a preset using a field this status
// leaves empty fails until the status gets a value for it. A brace left in
// the output is a malformed placeholder the pattern didn't match.
func TestPresetsRender(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	// testStatus fills every Claude field; its Codex is unavailable, so
	// give Codex both windows too.
	codex := limitsTool()
	codex.Tool = schema.ToolCodex
	s := schema.Status{Tools: []schema.Tool{testStatus().Tools[0], codex}}
	for _, p := range Presets {
		out := Template(p.Template, s, now, plain)
		if strings.ContainsAny(out, "{}") {
			t.Errorf("preset %q left an unexpanded placeholder: %q", p.Name, out)
		}
		if strings.Contains(out, Missing) {
			t.Errorf("preset %q rendered %q for a field the status fills (a typo'd field or tool name?): %q", p.Name, Missing, out)
		}
	}
}

// PresetNames lists each preset's name in catalog order, and no two presets
// share a name: PresetTemplate takes the first match, so a duplicate would
// shadow the later preset.
func TestPresetNamesMatchCatalog(t *testing.T) {
	names := PresetNames()
	if len(names) != len(Presets) {
		t.Fatalf("PresetNames len %d != Presets len %d", len(names), len(Presets))
	}
	seen := map[string]bool{}
	for i, p := range Presets {
		if names[i] != p.Name {
			t.Errorf("PresetNames()[%d] = %q, want %q", i, names[i], p.Name)
		}
		if seen[p.Name] {
			t.Errorf("preset name %q is used twice", p.Name)
		}
		seen[p.Name] = true
	}
}

// With current values in both windows, the presets render what they did when
// each named its two windows: the default bar and the others letter for letter, colors and the
// marks of old readings included. Only dial's and moon's Codex dials gained
// the windows' names, without which one dial alone couldn't be told (#587).
func TestPresetsWithBothWindowsUnchanged(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	recent, old := now.Add(-time.Minute).Format(time.RFC3339), now.Add(-6*time.Hour).Format(time.RFC3339)
	before := map[string]string{
		"bar":     "{claude.model} {claude.effort}{claude.stale}ctx {claude.ctx} · 5h {claude.5h.bar:6} {claude.5h.pct} {claude.5h.resets} · wk {claude.wk.pct} · codex {codex.stale}5h {codex.5h.pct} wk {codex.wk.pct}",
		"minimal": "{claude.model} {claude.effort}5h {claude.5h.pct} · wk {claude.wk.pct}",
		"dial":    "{claude.model} {claude.effort}ctx {claude.ctx} · 5h {claude.5h.dial} {claude.5h.pct} {claude.5h.resets} · wk {claude.wk.dial} · codex 5h {codex.5h.dial} wk {codex.wk.dial}",
		"moon":    "{claude.model} {claude.effort}5h {claude.5h.moon} {claude.5h.pct} · wk {claude.wk.moon} · codex 5h {codex.5h.moon} wk {codex.wk.moon}",
		"cost":    "{claude.model} {claude.effort}ctx {claude.ctx} · 5h {claude.5h.pct} · {claude.tokens} {claude.cost}",
		"cwd":     "{claude.cwd} · {claude.model} {claude.effort}ctx {claude.ctx} · 5h {claude.5h.bar:6} {claude.5h.pct}",
	}
	for i := 0; i < 1<<6; i++ {
		bit := func(n int) bool { return i>>n&1 == 1 }
		codex := limitsTool()
		codex.Tool = schema.ToolCodex
		s := schema.Status{Tools: []schema.Tool{testStatus().Tools[0], codex}}
		for j := range s.Tools {
			tool := &s.Tools[j]
			tool.Stale, tool.CollectedAt = bit(3*j), &recent
			if tool.Stale {
				tool.CollectedAt = &old
			}
			for k := range tool.Limits {
				tool.Limits[k].ObservedAt = &recent
				if bit(3*j + 1 + k) {
					tool.Limits[k].ObservedAt = &old
				}
			}
		}
		for _, st := range []Style{plain, {Color: true}, {Limits: LimitUsed}} {
			for _, p := range Presets {
				if got, want := Template(p.Template, s, now, st), Template(before[p.Name], s, now, st); got != want {
					t.Errorf("preset %s, case %06b: %q, want %q", p.Name, i, got, want)
				}
			}
		}
	}
}

// The presets show the windows each tool reports and nothing for the ones it
// doesn't: no empty gauge, and "--" only when there is none at all, or after
// the name of one without a current value (#587).
func TestPresetsShowReportedWindows(t *testing.T) {
	setLocal(t, resetZone)
	now, _ := time.Parse(time.RFC3339, "2026-06-12T21:00:00+09:00")
	both := limitsTool().Limits
	passed := both[0]
	passedAt := now.Add(-time.Minute).Format(time.RFC3339)
	passed.ResetsAt = &passedAt
	for _, c := range []struct {
		name          string
		claude, codex []schema.Limit
		want          map[string]string
	}{
		{"both", both, both, map[string]string{
			"bar":     "Fable 5 ⚡xhi ctx 8% · 5h █████░ 76% ↻10:00 · wk 59% · codex 5h 76% wk 59%",
			"minimal": "Fable 5 ⚡xhi 5h 76% · wk 59%",
			"dial":    "Fable 5 ⚡xhi ctx 8% · 5h ◕ 76% ↻10:00 · wk ◑ · codex 5h ◕ wk ◑",
			"moon":    "Fable 5 ⚡xhi 5h 🌔 76% · wk 🌓 · codex 5h 🌔 wk 🌓",
			"cost":    "Fable 5 ⚡xhi ctx 8% · 5h 76% · 989k $0.05",
			"cwd":     "project · Fable 5 ⚡xhi ctx 8% · 5h █████░ 76%",
		}},
		{"weekly only", both[1:], both[1:], map[string]string{
			"bar":     "Fable 5 ⚡xhi ctx 8% · wk ████░░ 59% ↻06/14 · codex wk 59%",
			"minimal": "Fable 5 ⚡xhi wk 59%",
			"dial":    "Fable 5 ⚡xhi ctx 8% · wk ◑ 59% ↻06/14 · codex wk ◑",
			"moon":    "Fable 5 ⚡xhi wk 🌓 59% · codex wk 🌓",
			"cost":    "Fable 5 ⚡xhi ctx 8% · wk 59% · 989k $0.05",
			"cwd":     "project · Fable 5 ⚡xhi ctx 8% · wk ████░░ 59%",
		}},
		{"5h only, no Codex", both[:1], nil, map[string]string{
			"bar":     "Fable 5 ⚡xhi ctx 8% · 5h █████░ 76% ↻10:00 · codex --",
			"minimal": "Fable 5 ⚡xhi 5h 76%",
			"dial":    "Fable 5 ⚡xhi ctx 8% · 5h ◕ 76% ↻10:00 · codex --",
			"moon":    "Fable 5 ⚡xhi 5h 🌔 76% · codex --",
			"cost":    "Fable 5 ⚡xhi ctx 8% · 5h 76% · 989k $0.05",
			"cwd":     "project · Fable 5 ⚡xhi ctx 8% · 5h █████░ 76%",
		}},
		{"5h past its reset", []schema.Limit{passed, both[1]}, []schema.Limit{passed, both[1]}, map[string]string{
			"bar":     "Fable 5 ⚡xhi ctx 8% · 5h -- · wk 59% · codex 5h -- wk 59%",
			"minimal": "Fable 5 ⚡xhi 5h -- · wk 59%",
			"dial":    "Fable 5 ⚡xhi ctx 8% · 5h -- · wk ◑ · codex 5h -- wk ◑",
			"moon":    "Fable 5 ⚡xhi 5h -- · wk 🌓 · codex 5h -- wk 🌓",
			"cost":    "Fable 5 ⚡xhi ctx 8% · 5h -- · 989k $0.05",
			"cwd":     "project · Fable 5 ⚡xhi ctx 8% · 5h --",
		}},
		{"none", nil, nil, map[string]string{
			"bar":     "Fable 5 ⚡xhi ctx 8% · -- · codex --",
			"minimal": "Fable 5 ⚡xhi --",
			"dial":    "Fable 5 ⚡xhi ctx 8% · -- · codex --",
			"moon":    "Fable 5 ⚡xhi -- · codex --",
			"cost":    "Fable 5 ⚡xhi ctx 8% · -- · 989k $0.05",
			"cwd":     "project · Fable 5 ⚡xhi ctx 8% · --",
		}},
	} {
		s := testStatus() // its Codex is unavailable, with no window
		s.Tools[0].Limits, s.Tools[1].Limits = c.claude, c.codex
		for _, p := range Presets {
			if got, want := Template(p.Template, s, now, plain), c.want[p.Name]; got != want {
				t.Errorf("%s, %s: %q, want %q", p.Name, c.name, got, want)
			}
		}
	}
}

// contrib's example file lists the presets' templates as they are, commented
// out for people to pick one.
func TestExampleFileListsPresets(t *testing.T) {
	b, err := os.ReadFile("../../contrib/statusline.tmpl.example")
	if err != nil {
		t.Fatal(err)
	}
	var got, want []string
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if tmpl, ok := strings.CutPrefix(line, "# {claude."); ok {
			got = append(got, "{claude."+tmpl)
		}
	}
	for _, p := range Presets {
		want = append(want, p.Template)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("example templates:\n%s\nwant the presets':\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
