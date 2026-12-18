package setup

import (
	"encoding/json"
	"testing"
	"unicode/utf8"
)

// FuzzMergeSettings feeds MergeSettings the settings file Claude Code and the
// user write (#549). Whatever the file, it must return without panicking, as
// a null file once did (#319), and what it returns without an error is a JSON
// object whose statusLine runs the command. The seeds are the tests' files,
// so every go test runs them; the scheduled fuzz workflow mutates them.
func FuzzMergeSettings(f *testing.F) {
	for _, seed := range []struct{ existing, command string }{
		{"", "tacho statusline"},
		{`{"theme":"dark","statusLine":{"type":"command","command":"old","padding":1}}`, "/abs/tacho statusline"},
		{`["not","an","object"]`, "tacho statusline"},
		{"null", "tacho statusline"},
		{" null\n", "tacho statusline"},
	} {
		f.Add([]byte(seed.existing), seed.command)
	}
	f.Fuzz(func(t *testing.T, existing []byte, command string) {
		out, err := MergeSettings(existing, command)
		if err != nil {
			return
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(out, &obj); err != nil || obj == nil {
			t.Fatalf("MergeSettings(%q) = %q, not a JSON object: %v", existing, out, err)
		}
		var sl statusLine
		if err := json.Unmarshal(obj["statusLine"], &sl); err != nil {
			t.Fatalf("MergeSettings(%q) = %q, statusLine unreadable: %v", existing, out, err)
		}
		// encoding/json writes invalid UTF-8 as U+FFFD, so only a valid
		// command reads back as given.
		if utf8.ValidString(command) && sl.Command != command {
			t.Fatalf("statusLine.command = %q, want %q", sl.Command, command)
		}
	})
}
