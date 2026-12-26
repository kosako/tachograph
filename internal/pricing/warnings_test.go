package pricing

import (
	"slices"
	"testing"
)

// A price mistyped in pricing.json, and a built-in model in another case, change
// no price; a model tacho doesn't know is one the user adds (#605).
func TestWarnings(t *testing.T) {
	for _, c := range []struct {
		content string
		want    []string
	}{
		{`{}`, nil},
		{`{"claude-opus":{"input":1,"output":2,"cache_read":3,"cache_write":4},"claude-opus-9":{"Input":1},"my-model":{"output":2},"x":null}`, nil},
		{`{"claude-opus-5-6":{"inputs":99,"output":1},"a":{"cache-read":1}}`, []string{
			`model "a": "cache-read" is not a price (input, output, cache_read, cache_write) — ignored`,
			`model "claude-opus-5-6": "inputs" is not a price (input, output, cache_read, cache_write) — ignored`,
		}},
		{`{"gpt-5":{"inputs":1},"gpt-5":{"output":2}}`, []string{`model "gpt-5": "inputs" is not a price (input, output, cache_read, cache_write) — ignored`}},
		{`{"a":{"inputs":1},"a":{"inputs":2}}`, []string{`model "a": "inputs" is not a price (input, output, cache_read, cache_write) — ignored`}},
		{`{"Claude-Opus":{"input":1}}`, []string{`model "Claude-Opus" doesn't replace the built-in "claude-opus": the case counts`}},
	} {
		if err := Validate([]byte(c.content)); err != nil {
			t.Fatalf("%s: %v", c.content, err)
		}
		if got := Warnings([]byte(c.content)); !slices.Equal(got, c.want) {
			t.Errorf("Warnings(%s) = %q, want %q", c.content, got, c.want)
		}
	}
}
