package setup

import (
	"encoding/json"
	"testing"
)

// FuzzMergeSettings feeds MergeSettings the settings file Claude Code and the
// user write (#549). Whatever the file, it must return without panicking, as
// a null file once did (#319), and what it returns without an error is a JSON
// object whose statusLine runs tacho's command. The command is tacho's own,
// not read from anyone, so only the file is fuzzed. The seeds are the tests'
// files, so every go test runs them; the scheduled fuzz workflow mutates them.
func FuzzMergeSettings(f *testing.F) {
	for _, seed := range []string{
		"",
		`{"theme":"dark","statusLine":{"type":"command","command":"old","padding":1}}`,
		`["not","an","object"]`,
		"null",
		" null\n",
	} {
		f.Add([]byte(seed))
	}
	const command = "tacho statusline"
	f.Fuzz(func(t *testing.T, existing []byte) {
		out, err := MergeSettings(existing, command)
		if err != nil {
			return
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(out, &obj); err != nil || obj == nil {
			t.Fatalf("MergeSettings(%q) = %q, not a JSON object: %v", existing, out, err)
		}
		var sl statusLine
		if err := json.Unmarshal(obj["statusLine"], &sl); err != nil || sl.Command != command {
			t.Fatalf("MergeSettings(%q) = %q, want statusLine to run %q: %v", existing, out, command, err)
		}
	})
}
