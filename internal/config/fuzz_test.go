package config

import (
	"encoding/json"
	"reflect"
	"testing"
)

// FuzzParse feeds parse the config.json that tacho's commands and the user
// write (#549). Whatever the file, it must return without panicking, and on
// an error with the defaults, which Load falls back to. The seeds are the
// tests' files and the defaults as Save writes them, so every go test runs
// them; the scheduled fuzz workflow mutates them.
func FuzzParse(f *testing.F) {
	defaults, err := json.Marshal(Default())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(defaults)
	for _, seed := range []string{
		`{"tools":["codex"],"menubar":{"metric":"cost"}}`,
		`{"menubar":{"style":"bogus"}}`,
		`{"tools":"codex"}`,
		`{"notify":{"thresholds":["50"]}}`,
		`{bad`,
		`{"tools":[]}`,
		`{"tools":null}`,
		`{"tools": ["codex"], INVALID`,
		`{"tools":["codex","claude-code","codex","cursor","cursor","claude-code"]}`,
		`{"tools":["claude-code","cursor"],"menubar":{"style":"big","metric":"ctx","limits":"always","history":"never"},"limits":{"display":"usage"},"notify":{"thresholds":[50,0,100]}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := parse(b)
		if err != nil && !reflect.DeepEqual(c, Default()) {
			t.Fatalf("parse(%q) = %+v with error %v, want the defaults", b, c, err)
		}
	})
}
