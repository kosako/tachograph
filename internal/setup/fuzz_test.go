package setup

import (
	"bytes"
	"testing"
)

// FuzzMergeSettings feeds MergeSettings the settings file Claude Code and the
// user write (#549). Whatever the file, it must return without panicking, as
// a null file once did (#319), and what it returns without an error is a JSON
// object whose statusLine runs tacho's command and keeps its other fields, and
// whose other keys keep their values (#557). What that leaves out is told as
// something to back up, and merging the result again changes nothing (#586).
// The command is tacho's own, not read from anyone, so only the file is fuzzed. The seeds are the tests' files, so every go test runs them;
// the scheduled fuzz workflow mutates them.
func FuzzMergeSettings(f *testing.F) {
	for _, seed := range []string{
		"",
		`{"theme":"dark","statusLine":{"type":"command","command":"old","padding":1}}`,
		`{"statusLine":{"command":"tacho statusline --no-color","type":"command","padding":2,"refreshInterval":30,"x":[{}]}}`,
		`{"statusLine":{"Command":"a","command":"b","command":"c"}}`,
		mixedSettings,
		`{"statusLine":{"command":"my-line.sh"},"statusLine":{"command":"tacho statusline"}}`,
		`["not","an","object"]`,
		"null",
		" null\n",
	} {
		f.Add([]byte(seed))
	}
	const command = "tacho statusline"
	f.Fuzz(func(t *testing.T, existing []byte) {
		out, backup, err := MergeSettings(existing, command)
		if err != nil {
			return
		}
		assertMerged(t, existing, out, command)
		// Whatever has no backup is all in out, a member written twice too,
		// which the maps assertMerged compares don't show.
		names := map[string]bool{}
		members, _ := objectFields(existing)
		for _, m := range members {
			if names[m.name] && backup != BackupDropped {
				t.Fatalf("MergeSettings(%q) drops the first %q and tells no backup", existing, m.name)
			}
			names[m.name] = true
		}
		// The next run finds setup's own statusLine and changes nothing.
		if again, backup, err := MergeSettings(out, command); err != nil || backup != BackupNone || !bytes.Equal(again, out) {
			t.Fatalf("MergeSettings of its own %q = %q, %v, %v; want it unchanged and no backup", out, again, backup, err)
		}
	})
}
