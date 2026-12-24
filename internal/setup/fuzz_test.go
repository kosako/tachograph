package setup

import "testing"

// FuzzMergeSettings feeds MergeSettings the settings file Claude Code and the
// user write (#549). Whatever the file, it must return without panicking, as
// a null file once did (#319), and what it returns without an error is a JSON
// object whose statusLine runs tacho's command and keeps its other fields (#586),
// and whose other keys keep their values (#557). The command is tacho's own, not read from anyone, so only the
// file is fuzzed. The seeds are the tests' files, so every go test runs them;
// the scheduled fuzz workflow mutates them.
func FuzzMergeSettings(f *testing.F) {
	for _, seed := range []string{
		"",
		`{"theme":"dark","statusLine":{"type":"command","command":"old","padding":1}}`,
		`{"statusLine":{"command":"tacho statusline --no-color","type":"command","padding":2,"refreshInterval":30,"x":[{}]}}`,
		`{"statusLine":{"Command":"a","command":"b","command":"c"}}`,
		mixedSettings,
		`["not","an","object"]`,
		"null",
		" null\n",
	} {
		f.Add([]byte(seed))
	}
	const command = "tacho statusline"
	f.Fuzz(func(t *testing.T, existing []byte) {
		out, _, err := MergeSettings(existing, command)
		if err != nil {
			return
		}
		assertMerged(t, existing, out, command)
	})
}
