package pricing

import (
	"testing"
)

// FuzzParseOverrides feeds parseOverrides the pricing.json the user writes
// (#549). Whatever the file, it must return without panicking, and what it
// accepts has no negative rate. The seeds are the tests' files, so every go
// test runs them; the scheduled fuzz workflow mutates them.
func FuzzParseOverrides(f *testing.F) {
	for _, seed := range []string{
		`{"claude-opus":{"input":99}}`,
		`{"claude-opus":{"input":0,"output":0,"cache_read":0,"cache_write":0}}`,
		`{"claude-opus":{"input":null}}`,
		`{}`,
		`{"claude-fable":{"input":"10"}}`,
		`{"claude-fable":10}`,
		`[1,2]`,
		`{bad`,
		`{"claude-opus":{"input":99},"claude-fable":{"cache_write":-1}}`,
		`{"claude-fable":{"input":"10"},"claude-opus":{"input":99}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		over, err := parseOverrides(b)
		if err != nil {
			return
		}
		for model, r := range over {
			for _, v := range []*float64{r.In, r.Out, r.CacheRead, r.CacheWrite} {
				if v != nil && *v < 0 {
					t.Fatalf("parseOverrides(%q) accepted a negative rate for %q", b, model)
				}
			}
		}
	})
}
