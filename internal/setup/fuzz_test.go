package setup

import "testing"

// FuzzMergeSettings feeds MergeSettings the settings file Claude Code and the
// user write (#549). Whatever the file, it must return without panicking, as
// a null file once did (#319), and what it returns without an error is a JSON
// object whose statusLine runs tacho's command and whose other keys keep their
// values (#557). The command is tacho's own, not read from anyone, so only the
// file is fuzzed. The seeds are the tests' files, so every go test runs them;
// the scheduled fuzz workflow mutates them.
func FuzzMergeSettings(f *testing.F) {
	for _, seed := range []string{
		"",
		`{"theme":"dark","statusLine":{"type":"command","command":"old","padding":1}}`,
		mixedSettings,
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
		assertMerged(t, existing, out, command)
	})
}
