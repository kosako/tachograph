package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	cases := []struct {
		name       string
		bareIsSelf bool
		exe        string
		want       string
	}{
		{"bare tacho is this binary", true, "/Users/x/go/bin/tacho", "tacho statusline"},
		{"different or no PATH tacho: absolute", false, "/Users/x/go/bin/tacho", "/Users/x/go/bin/tacho statusline"},
		{"absolute path with spaces", false, "/Users/My Name/go/bin/tacho", `"/Users/My Name/go/bin/tacho" statusline`},
		{"double quote escaped", false, `/Users/x/my"dir/tacho`, `"/Users/x/my\"dir/tacho" statusline`},
		{"dollar escaped", false, "/Users/x/$HOME-ish/tacho", `"/Users/x/\$HOME-ish/tacho" statusline`},
		{"backtick escaped", false, "/Users/x/back`tick/tacho", "\"/Users/x/back\\`tick/tacho\" statusline"},
		{"windows path quoted, separators unescaped", false, `C:\Users\x\tacho.exe`, `"C:\Users\x\tacho.exe" statusline`},
		{"windows path with spaces keeps separators", false, `C:\Program Files\tacho.exe`, `"C:\Program Files\tacho.exe" statusline`},
		{"semicolon quoted", false, "/Users/x/semi;colon/tacho", `"/Users/x/semi;colon/tacho" statusline`},
		{"backslash before dollar escaped", false, `/Users/x/back\$lash/tacho`, `"/Users/x/back\\\$lash/tacho" statusline`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Command(c.bareIsSelf, c.exe); got != c.want {
				t.Errorf("Command(%v, %q) = %q, want %q", c.bareIsSelf, c.exe, got, c.want)
			}
		})
	}
}

func TestMergeSettingsFresh(t *testing.T) {
	out, _, err := MergeSettings(nil, "tacho statusline")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	sl, ok := got["statusLine"].(map[string]any)
	if !ok {
		t.Fatalf("statusLine missing: %s", out)
	}
	if sl["command"] != "tacho statusline" || sl["type"] != "command" {
		t.Errorf("unexpected statusLine: %v", sl)
	}
}

func TestMergeSettingsPreservesOtherKeys(t *testing.T) {
	existing := []byte(`{"theme":"dark","statusLine":{"type":"command","command":"old","padding":1}}`)
	out, _, err := MergeSettings(existing, "/abs/tacho statusline")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["theme"] != "dark" {
		t.Errorf("theme not preserved: %v", got)
	}
	sl := got["statusLine"].(map[string]any)
	if sl["command"] != "/abs/tacho statusline" {
		t.Errorf("command not updated: %v", sl)
	}
}

// mixedSettings holds a value of every JSON kind beside statusLine: a number
// past float64's precision, nested arrays and objects, an empty object, and a
// string with characters json escapes. A merge that drops or rewrites any of
// them shows (#557).
const mixedSettings = `{"n":12345678901234567890.5,"a":[1,{"b":null}],"o":{"x":true,"y":false},"e":{},"s":"<a&b> é","statusLine":"old"}`

func TestMergeSettingsPreservesEveryValue(t *testing.T) {
	out, _, err := MergeSettings([]byte(mixedSettings), "tacho statusline")
	if err != nil {
		t.Fatal(err)
	}
	assertMerged(t, []byte(mixedSettings), out, "tacho statusline")
}

// assertMerged checks what MergeSettings returned for existing: a JSON object
// whose statusLine runs command and whose other keys are existing's, each with
// the same value. Values are compared decoded, with numbers kept as their text,
// so json's re-escaping of strings passes and a rounded number does not.
func assertMerged(t *testing.T, existing, out []byte, command string) {
	t.Helper()
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out, &got); err != nil || got == nil {
		t.Fatalf("MergeSettings(%q) = %q, not a JSON object: %v", existing, out, err)
	}
	// Decoded into maps: names that differ only in case are different ones, to
	// Claude Code too.
	var sl map[string]json.RawMessage
	if err := json.Unmarshal(got["statusLine"], &sl); err != nil ||
		!sameJSON(sl["type"], []byte(`"command"`)) || !sameJSON(sl["command"], jsonString(command)) {
		t.Fatalf("MergeSettings(%q) = %q, want statusLine to run %q: %v", existing, out, command, err)
	}
	want := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &want); err != nil {
			t.Fatalf("MergeSettings accepted %q, which is not a JSON object: %v", existing, err)
		}
	}
	var old map[string]json.RawMessage
	if json.Unmarshal(want["statusLine"], &old) != nil || old == nil {
		old = map[string]json.RawMessage{"padding": json.RawMessage("0")}
	}
	old["type"], old["command"] = sl["type"], sl["command"]
	if len(sl) != len(old) {
		t.Fatalf("MergeSettings(%q) = %q, want the statusLine's other fields kept and no more", existing, out)
	}
	for k, w := range old {
		if !sameJSON(w, sl[k]) {
			t.Fatalf("MergeSettings(%q) = %q, dropped or changed the statusLine's %q", existing, out, k)
		}
	}
	delete(want, "statusLine")
	if len(got) != len(want)+1 {
		t.Fatalf("MergeSettings(%q) = %q, want the input's %d other keys and statusLine", existing, out, len(want))
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok || !sameJSON(w, g) {
			t.Fatalf("MergeSettings(%q) = %q, dropped or changed %q", existing, out, k)
		}
	}
}

func sameJSON(a, b []byte) bool {
	va, errA := decodeKeepingNumbers(a)
	vb, errB := decodeKeepingNumbers(b)
	return errA == nil && errB == nil && reflect.DeepEqual(va, vb)
}

func decodeKeepingNumbers(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

func TestMergeSettingsRejectsNonObject(t *testing.T) {
	if _, _, err := MergeSettings([]byte(`["not","an","object"]`), "tacho statusline"); err == nil {
		t.Error("expected error for non-object settings")
	}
}

// A file holding just `null` decodes into a nil map rather than failing, so
// it needs its own check: without one, setting the key panics (#319).
func TestMergeSettingsRejectsNull(t *testing.T) {
	for _, in := range []string{"null", " null\n"} {
		if _, _, err := MergeSettings([]byte(in), "tacho statusline"); err == nil {
			t.Errorf("MergeSettings(%q) error = nil, want a non-object error", in)
		}
	}
}

// The merge tells what to back up: nothing of settings setup wrote, the ones
// from before it once, and always what the merge drops. The command it writes
// itself is setup's even when the running binary has another name, so that a
// second run makes no backup (#586).
func TestMergeSettingsBackup(t *testing.T) {
	const own = "/x/tacho-next statusline"
	for _, c := range []struct {
		existing string
		want     Backup
	}{
		{"", BackupFirst},
		{"{}", BackupFirst},
		{`{"theme":"dark"}`, BackupFirst},
		{`{"statusLine":{"type":"command","command":"/x/tacho-next statusline"}}`, BackupNone},
		{`{"statusLine":{"type":"command","command":"tacho statusline","padding":2},"theme":"dark"}`, BackupNone},
		{`{"statusLine":{"type":"command","command":"/y/tacho-next statusline"}}`, BackupDropped},
		{`{"statusLine":{"command":"my-line.sh"},"statusLine":{"command":"tacho statusline"}}`, BackupDropped},
		{`{"statusLine":{"command":"tacho statusline"},"statusLine":{"command":"tacho statusline","padding":1}}`, BackupDropped},
		{`{"theme":"dark","theme":"light"}`, BackupDropped},
		{`{"theme":"dark","statusLine":{"command":"tacho statusline"},"theme":"light"}`, BackupDropped},
		{`{"statusLine":{"command":"my-line.sh","command":"tacho statusline"}}`, BackupDropped},
		{`{"theme":"dark","Theme":"light"}`, BackupFirst},
	} {
		if _, backup, err := MergeSettings([]byte(c.existing), own); err != nil || backup != c.want {
			t.Errorf("MergeSettings(%s) backup = %v, %v; want %v", c.existing, backup, err, c.want)
		}
	}
}

// isCommand knows every command Command writes for a tacho, and nothing
// written another way: a command with more in it, or that a shell reads in
// other words, is the user's (#586).
func TestIsCommand(t *testing.T) {
	yes := []string{"tacho statusline"}
	root := "" // of an absolute path
	if runtime.GOOS == "windows" {
		root = "C:"
	}
	dirs := []string{"/usr/bin", "/Users/My Name/go/bin", `/x/my"dir`, "/x/$HOME-ish", "/x/back`tick", "/x/semi;colon",
		`/x/back\$lash`, `/x/double\\slash$x`, `/x/back\slash`, `/x/end\`, "/x/new\nline", "/x/\\\nline", "/x/日本"}
	if runtime.GOOS == "windows" {
		dirs = append(dirs, `C:\Users\x`, `C:\Program Files\x`, `\\server\share`)
		yes = append(yes, `"C:\Users\x\tacho.exe" statusline`)
	}
	for _, dir := range dirs {
		if strings.HasPrefix(dir, "/") {
			dir = root + dir
		}
		yes = append(yes, Command(false, dir+"/tacho"), Command(false, dir+"/tacho.exe"))
	}
	for _, s := range yes {
		if !isCommand(s) {
			t.Errorf("isCommand(%q) = false, want true: setup writes it", s)
		}
	}
	for _, s := range []string{
		"", "statusline", " statusline", "tacho", "/x/tacho", "tacho status", "tacho statusline ", " tacho statusline", "tacho  statusline",
		"tacho statusline --no-color", "tacho statusline; rm x", "tacho statusline\n", "tacho statusline statusline",
		"FOO=1 tacho statusline", "exec tacho statusline", "a && tacho statusline", "~/go/bin/tacho statusline", "$HOME/bin/tacho statusline",
		"'/x/tacho' statusline", `"/x/tacho" statusline`, `"/x y/tacho statusline`, `/x y/tacho" statusline`, `"$HOME/x/tacho" statusline`,
		`"/x y/"tacho statusline`, `"/x y" "/tacho" statusline`, "\"/x \\\ny/tacho\" statusline", `" statusline`, `"" statusline`,
		"./tools/tacho statusline", "tools/tacho statusline", "../tacho statusline", `"./my tools/tacho" statusline`, `"my tools/tacho" statusline`,
		" " + root + "/x/tacho statusline", root + "/x/tacho statusline\n", root + "/x/tacho statusline --no-color", root + "/x/tacho  statusline",
		"tacho.exe statusline", root + "/x/TACHO statusline", root + "/x/Tacho.exe statusline", root + "/x/mytacho statusline", root + "/x/tacho/run statusline", root + "/x/tacho.sh statusline", "node /x/tacho.js statusline",
	} {
		if isCommand(s) {
			t.Errorf("isCommand(%q) = true, want false: setup doesn't write it", s)
		}
	}
}

func TestSnippet(t *testing.T) {
	s := Snippet("tacho statusline")
	if !strings.Contains(s, `"statusLine"`) || !strings.Contains(s, `"tacho statusline"`) {
		t.Errorf("snippet missing pieces: %s", s)
	}
}

// The quoted command must survive an actual POSIX shell: the first argv the
// shell reconstructs is exactly the original path, whatever it contains
// (#194 L-01). This is the property the escaping exists for.
func TestCommandShellRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises a POSIX shell")
	}
	paths := []string{
		"/Users/My Name/go/bin/tacho",
		`/Users/x/my"dir/tacho`,
		"/Users/x/$HOME-ish/tacho",
		"/Users/x/back`tick/tacho",
		"/Users/x/semi;colon and|pipe&amp/tacho",
		`/Users/x/back\$lash/tacho`,
		`/Users/x/double\\slash$x/tacho`,
		"/Users/x/paren(sub)>redir/tacho",
		"/Users/x/tilde~and*glob?/tacho",
		`/tmp/back\slash/tacho`,
		`C:\Users\x\tacho.exe`,
	}
	for _, p := range paths {
		cmd := Command(false, p)
		quoted := strings.TrimSuffix(cmd, " statusline")
		out, err := exec.Command("sh", "-c", "printf %s "+quoted).Output()
		if err != nil {
			t.Fatalf("%q: sh failed: %v", p, err)
		}
		if string(out) != p {
			t.Errorf("shell round trip: %q became %q (command %q)", p, string(out), cmd)
		}
	}
}

// The generated plugin runs this binary by absolute path (SwiftBar's
// launchd PATH misses most install locations, #270), quoted when needed, and
// keeps the bundled plugin's metadata and display-tweak lines.
func TestSwiftBarPlugin(t *testing.T) {
	got := SwiftBarPlugin("/Users/me/go/bin/tacho")
	if !strings.HasSuffix(got, "\nexec /Users/me/go/bin/tacho swiftbar\n") {
		t.Errorf("exec line missing:\n%s", got)
	}
	if q := SwiftBarPlugin("/Users/me/My Tools/tacho"); !strings.HasSuffix(q, "\nexec \"/Users/me/My Tools/tacho\" swiftbar\n") {
		t.Errorf("path with a space not quoted:\n%s", q)
	}

	// Apart from the PATH note and the exec line, the plugin is the bundled
	// one line for line (metadata, PATH, display tweaks).
	contrib, err := os.ReadFile(filepath.Join("..", "..", "contrib", "tacho.30s.sh"))
	if err != nil {
		t.Fatal(err)
	}
	strip := func(script, note string) string {
		var keep []string
		inNote := false
		for _, line := range strings.Split(script, "\n") {
			switch {
			case strings.HasPrefix(line, note):
				inNote = true
				continue
			case inNote && strings.HasPrefix(line, "# "):
				continue
			case strings.HasPrefix(line, "exec "):
				line = "exec <tacho> swiftbar"
			}
			inNote = false
			keep = append(keep, line)
		}
		return strings.Join(keep, "\n")
	}
	// A Windows checkout may turn the file's line endings into CRLF. Elsewhere
	// a CR stays a failure: the script runs as is, and a CR in the shebang
	// breaks it.
	script := string(contrib)
	if runtime.GOOS == "windows" {
		script = strings.ReplaceAll(script, "\r\n", "\n")
	}
	want := strip(script, "# SwiftBar may not see your shell's PATH")
	if rest := strip(got, "# Written by `tacho setup swiftbar`"); rest != want {
		t.Errorf("plugin differs from contrib/tacho.30s.sh beyond the PATH note and exec line:\n%s\n--- want ---\n%s", rest, want)
	}
}
