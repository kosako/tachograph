package setup

import (
	"strings"
	"testing"
)

// MergeSettings writes the characters of a settings.json as they were: the
// && and the > of a hook's command used to come out as \u0026\u0026 and \u003e
// (#606). What the file itself writes escaped stays escaped. The whole output is
// compared, so its indent and its one newline at the end are too.
func TestMergeSettingsKeepsTheText(t *testing.T) {
	const command = `"/Users/a&b/<go>/tacho" statusline`
	const others = `  "env": {
    "A&B": "\u0026 \u003c \u003e",
    "EMPTY": {}
  },
  "hooks": {
    "Stop": [
      {
        "command": "cd \"$DIR\" && make <in.txt >out.txt 2>&1",
        "matcher": []
      }
    ]
  },
  "n": 1.50,
`
	for _, c := range []struct{ name, statusLine, want string }{
		{"no statusLine", "", `  "statusLine": {
    "type": "command",
    "command": "\"/Users/a&b/<go>/tacho\" statusline",
    "padding": 0
  }
`},
		{"a statusLine with fields of its own", `"statusLine":{"padding":2,"x<&>":"a && b","command":"tacho statusline"},`, `  "statusLine": {
    "padding": 2,
    "x<&>": "a && b",
    "command": "\"/Users/a&b/<go>/tacho\" statusline",
    "type": "command"
  }
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			existing := "{\n" + c.statusLine + strings.TrimSuffix(others, ",\n") + "\n}\n"
			out, _, err := MergeSettings([]byte(existing), command)
			if err != nil {
				t.Fatal(err)
			}
			if want := "{\n" + others + c.want + "}\n"; string(out) != want {
				t.Errorf("MergeSettings(%s) =\n%s\nwant\n%s", existing, out, want)
			}
			again, _, err := MergeSettings(out, command)
			if err != nil || string(again) != string(out) {
				t.Errorf("merged again:\n%s\n(%v), want no change from\n%s", again, err, out)
			}
		})
	}
}

// The snippet to paste shows the command the way --write writes it (#606).
func TestSnippetKeepsTheText(t *testing.T) {
	want := `{
  "statusLine": {
    "type": "command",
    "command": "\"/Users/a&b/<go>/tacho\" statusline",
    "padding": 0
  }
}`
	if got := Snippet(`"/Users/a&b/<go>/tacho" statusline`); got != want {
		t.Errorf("Snippet =\n%s\nwant\n%s", got, want)
	}
}
