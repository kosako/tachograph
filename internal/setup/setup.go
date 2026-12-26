// Package setup generates the Claude Code statusLine configuration and the
// SwiftBar plugin and computes the settings.json merge, without touching the
// filesystem; cmd/tacho applies them (finds the targets, backs up, writes).
// It exists so first-time users don't have to hand-edit
// ~/.claude/settings.json or guess the absolute path to the tacho binary when
// it isn't on their PATH.
package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Command builds the shell command Claude Code runs for the status line.
// When the bare `tacho` on the PATH is the running binary itself, the short
// form is safe; otherwise the absolute path is baked in so the snippet runs
// the binary that generated it — never a different install shadowing it on
// the PATH (#193). Callers must pass a non-empty exe. Only paths made of
// known-inert characters are emitted bare; anything else is serialized as
// one double-quoted POSIX shell argument so no character can split or
// rewrite the command (#194 L-01).
func Command(bareIsSelf bool, exe string) string {
	if bareIsSelf {
		return "tacho statusline"
	}
	return shellWord(exe) + " statusline"
}

// shellWord serializes exe as one POSIX-shell word: bare when it is made of
// known-inert characters, double-quoted otherwise.
func shellWord(exe string) string {
	if safeExe.MatchString(exe) {
		return exe
	}
	return quoteExe(exe)
}

// SwiftBarPlugin renders the SwiftBar / xbar plugin script for the tacho
// binary at exe (#270). It is contrib/tacho.30s.sh with the binary's
// absolute path on the exec line in place of a PATH lookup — SwiftBar starts
// plugins with launchd's minimal PATH, which misses GOBIN, nvm / mise, and
// most other install locations — and the PATH note rewritten to match.
// Everything else stays as in contrib, including the PATH line, so the
// plugin's environment is the same. Callers must pass a non-empty exe.
func SwiftBarPlugin(exe string) string {
	return `#!/bin/bash
# <xbar.title>tachograph</xbar.title>
# <xbar.desc>Rate-limit / context gauges for Claude Code and Codex CLI.</xbar.desc>
# <xbar.dependencies>tacho</xbar.dependencies>
# <xbar.abouturl>https://github.com/kosako/tachograph</xbar.abouturl>
# Written by ` + "`tacho setup swiftbar`" + `. SwiftBar doesn't see your shell's
# PATH, so the exec line runs tacho by absolute path: re-run it after moving
# or reinstalling tacho (for an npm install, also after switching Node).
export PATH="/opt/homebrew/bin:$HOME/go/bin:$PATH"
# Optional display tweaks (see the README's SwiftBar section):
# export TACHO_APPEARANCE=light   # near-black logo/track for a light menu bar
# export TACHO_SWIFTBAR_TEXT=1    # moon-dial text instead of the gauge image
exec ` + shellWord(exe) + ` swiftbar
`
}

// safeExe matches paths that no shell reinterprets when unquoted: letters,
// digits, and the inert punctuation real install paths use. Backslash is
// deliberately excluded — a bare backslash is an escape in POSIX shells —
// so Windows paths get double-quoted, which both cmd-style interpreters and
// POSIX shells read as the literal path (quoteExe leaves backslashes before
// ordinary characters unescaped).
var safeExe = regexp.MustCompile(`^[A-Za-z0-9_./:-]+$`)

// quoteExe serializes a path as one POSIX-shell double-quoted argument.
// Inside double quotes only " $ ` and \ keep meaning — and \ only when it
// precedes one of those, a newline, or the end of the string (the closing
// quote) — so backslashes are escaped exactly there and stay literal
// elsewhere, keeping Windows separators (backslash before a letter) intact.
func quoteExe(exe string) string {
	var b strings.Builder
	b.WriteByte('"')
	rs := []rune(exe)
	for i, r := range rs {
		switch r {
		case '"', '$', '`':
			b.WriteByte('\\')
		case '\\':
			if i+1 == len(rs) {
				b.WriteByte('\\')
			} else if n := rs[i+1]; n == '"' || n == '$' || n == '`' || n == '\\' || n == '\n' {
				b.WriteByte('\\')
			}
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

// statusLine mirrors the Claude Code settings block we manage.
type statusLine struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Padding int    `json:"padding"`
}

// Snippet renders the JSON block to paste into ~/.claude/settings.json.
func Snippet(command string) string {
	b, _ := marshalJSON(map[string]statusLine{
		"statusLine": {Type: "command", Command: command, Padding: 0},
	}, "  ")
	return string(b)
}

// marshalJSON is json.MarshalIndent with this indent ("" for none), except that
// &, <, and > stay as they are: people read and edit the commands in
// settings.json, and json.Marshal writes the && of one as \u0026\u0026 (#606).
func marshalJSON(v any, indent string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil // Encode ends the value with a newline
}

// Backup is what to keep of the settings a merge replaces, in ascending order
// of what tells it.
type Backup int

const (
	// BackupFirst: they have no statusLine, so setup hasn't written them and
	// nothing is dropped. They are worth keeping as the ones from before setup,
	// unless an earlier run kept its own.
	BackupFirst Backup = iota
	// BackupNone: their statusLine is setup's own, and all that was added to
	// them since is in the merge.
	BackupNone
	// BackupDropped: the merge drops something of them that setup didn't write
	// (a command with arguments of its own, another program's, a statusLine of
	// another shape, a member written twice), so it has to be kept somewhere.
	BackupDropped
)

// MergeSettings returns existing settings with the statusLine pointed at
// command, preserving every other top-level key. A statusLine that is an
// object keeps the rest of its fields (padding, refreshInterval, …) as they
// are; only type and command are set (#586). existing may be empty (a fresh
// file). An existing file that isn't a JSON object is an error rather than
// something we silently overwrite.
//
// backup is what the caller keeps of existing before it writes merged.
func MergeSettings(existing []byte, command string) (merged []byte, backup Backup, err error) {
	obj := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &obj); err != nil {
			return nil, 0, fmt.Errorf("existing settings is not valid JSON: %w", err)
		}
		// A JSON null decodes into a nil map without an error; it is no more
		// an object than an array is, and writing into it would panic (#319).
		if obj == nil {
			return nil, 0, fmt.Errorf("existing settings is not a JSON object (null)")
		}
		// The map holds the last of the members of one name, as Claude Code
		// reads them; the merge drops the ones before it.
		if members, _ := objectFields(existing); len(members) > len(obj) {
			backup = BackupDropped
		}
	}
	old, ok := obj["statusLine"]
	switch {
	case !ok:
	case dropsFrom(old, command):
		backup = BackupDropped
	default:
		backup = max(backup, BackupNone)
	}
	obj["statusLine"] = mergeStatusLine(old, command)
	out, err := marshalJSON(obj, "  ")
	if err != nil {
		return nil, 0, err
	}
	return append(out, '\n'), backup, nil
}

// mergeStatusLine is old with its type and command set to run command and its
// other fields kept, in their order; the whole block Snippet shows when old
// isn't an object.
func mergeStatusLine(old json.RawMessage, command string) json.RawMessage {
	fields, ok := objectFields(old)
	if !ok {
		b, _ := marshalJSON(statusLine{Type: "command", Command: command, Padding: 0}, "")
		return b
	}
	for _, set := range []field{{"type", jsonString("command")}, {"command", jsonString(command)}} {
		found := false
		for i := range fields {
			if fields[i].name == set.name {
				fields[i].value, found = set.value, true
			}
		}
		if !found {
			fields = append(fields, set)
		}
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(jsonString(f.name))
		b.WriteByte(':')
		b.Write(f.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// field is one member of a JSON object.
type field struct {
	name  string
	value json.RawMessage
}

// objectFields lists the members of the JSON object raw in their order; ok is
// false when raw isn't one.
func objectFields(raw json.RawMessage) (fields []field, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, false
		}
		f := field{name: name.(string)} // an object's member names are strings
		if err := dec.Decode(&f.value); err != nil {
			return nil, false
		}
		fields = append(fields, f)
	}
	return fields, true
}

func jsonString(s string) json.RawMessage {
	b, _ := marshalJSON(s, "")
	return b
}

// dropsFrom reports whether mergeStatusLine(old, command) loses something of
// old that setup didn't write. What can't be told to be setup's counts as the
// user's.
func dropsFrom(old json.RawMessage, command string) bool {
	fields, ok := objectFields(old)
	if !ok {
		return true
	}
	for _, f := range fields {
		var s string
		switch f.name {
		case "type":
			if json.Unmarshal(f.value, &s) != nil || s != "command" {
				return true
			}
		case "command":
			if json.Unmarshal(f.value, &s) != nil || s != command && !isCommand(s) {
				return true
			}
		}
	}
	return false
}

// isCommand reports whether s is a command as Command writes it: the bare one,
// or that of a tacho at any absolute path (a relative one is somebody's own).
// It undoes Command and takes only what Command would write back letter for
// letter, so nothing of s is read as a shell would: a command with anything
// more or anything written another way isn't one.
func isCommand(s string) bool {
	if s == Command(true, "") {
		return true
	}
	word, ok := strings.CutSuffix(s, " statusline")
	if !ok {
		return false
	}
	exe := unquoteExe(word)
	if shellWord(exe) != word || !filepath.IsAbs(exe) {
		return false
	}
	name := filepath.Base(exe)
	return name == "tacho" || name == "tacho.exe"
}

// unquoteExe undoes quoteExe. A word quoteExe didn't write comes back as some
// path that it doesn't turn into that word.
func unquoteExe(word string) string {
	if len(word) < 2 || word[0] != '"' || word[len(word)-1] != '"' {
		return word
	}
	word = word[1 : len(word)-1]
	var b strings.Builder
	for i := 0; i < len(word); i++ {
		if word[i] == '\\' && i+1 < len(word) && strings.IndexByte("\"$`\\\n", word[i+1]) >= 0 {
			i++
		}
		b.WriteByte(word[i])
	}
	return b.String()
}
