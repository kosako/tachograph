package render

// Preset is a named, ready-to-use statusline template. Presets are a catalog
// of common "I want it to look like X" choices so users don't have to assemble
// the {tool.field} placeholders themselves.
type Preset struct {
	Name     string
	Desc     string
	Template string
}

// Presets is the ordered catalog surfaced by `tacho config statusline-preset`
// and documented in the README. "bar" is the built-in default.
var Presets = []Preset{
	{
		Name:     "bar",
		Desc:     "default — context + rate limits (a gauge for the shortest window), both tools",
		Template: DefaultTemplate,
	},
	{
		Name:     "minimal",
		Desc:     "model + rate-limit percentages only",
		Template: "{claude.model} {claude.effort}{claude.limits.first}{claude.limits.rest}",
	},
	{
		Name:     "dial",
		Desc:     "compact single-character dials (○◔◑◕●)",
		Template: "{claude.model} {claude.effort}ctx {claude.ctx} · {claude.limits.first.dial.pct.resets}{claude.limits.rest.dial} · codex {codex.limits.dial}",
	},
	{
		Name:     "moon",
		Desc:     "moon-phase dials (🌑🌒🌓🌔🌕)",
		Template: "{claude.model} {claude.effort}{claude.limits.first.moon.pct}{claude.limits.rest.moon} · codex {codex.limits.moon}",
	},
	{
		Name:     "cost",
		Desc:     "model + context + the shortest rate limit + this session's tokens/cost",
		Template: "{claude.model} {claude.effort}ctx {claude.ctx} · {claude.limits.first} · {claude.tokens} {claude.cost}",
	},
	{
		Name:     "cwd",
		Desc:     "working directory + model + context + the shortest rate limit's gauge",
		Template: "{claude.cwd} · {claude.model} {claude.effort}ctx {claude.ctx} · {claude.limits.first.bar.pct:6}",
	},
}

// PresetTemplate returns the template for a named preset.
func PresetTemplate(name string) (string, bool) {
	for _, p := range Presets {
		if p.Name == name {
			return p.Template, true
		}
	}
	return "", false
}

// PresetNames lists the preset names in catalog order.
func PresetNames() []string {
	names := make([]string, len(Presets))
	for i, p := range Presets {
		names[i] = p.Name
	}
	return names
}
