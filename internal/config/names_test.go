package config

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

// UnknownNames lists what decoding leaves out, and nothing it takes in: json's
// own decoder, told to refuse the names it doesn't know, agrees (#605).
func TestUnknownNames(t *testing.T) {
	for _, c := range []struct {
		content string
		want    []string
	}{
		{`{}`, nil},
		{`{"tools":["codex"],"menubar":{"style":"meter","metric":"cost","limits":"show","history":"hide"},"limits":{"display":"used"},"notify":{"thresholds":[20]}}`, nil},
		{`{"Tools":[],"MENUBAR":{"Style":"meter"}}`, nil},  // still read
		{`{"menubar":null,"limits":{},"tools":null}`, nil}, // absent, as far as Load goes
		{`{"toolz":["codex"],"limitz":{"display":"used"}}`, []string{"limitz", "toolz"}},
		{`{"menubar":{"styl":"number","history":"hide"},"notify":{"threshold":20}}`, []string{"menubar.styl", "notify.threshold"}},
		{`{"Menubar":{"styl":"number"}}`, []string{"Menubar.styl"}},
		{`{"warnings":["x"]}`, []string{"warnings"}}, // the struct's own, which json doesn't read
		{`{"":1}`, []string{""}},
		// The objects under a repeated name are all read, into the same struct.
		{`{"menubar":{"style":"number","histroy":"hide"},"menubar":{"metric":"cost"}}`, []string{"menubar.histroy"}},
		{`{"menubar":{"histroy":"hide"},"menubar":null}`, []string{"menubar.histroy"}},
		{`{"menubar":{"histroy":"hide"},"menubar":{"histroy":"show"},"x":1,"x":2}`, []string{"menubar.histroy", "x"}},
	} {
		if got := UnknownNames([]byte(c.content), Config{}); !slices.Equal(got, c.want) {
			t.Errorf("UnknownNames(%s) = %q, want %q", c.content, got, c.want)
		}
		d := json.NewDecoder(bytes.NewReader([]byte(c.content)))
		d.DisallowUnknownFields()
		if err := d.Decode(&Config{}); (err != nil) != (c.want != nil) {
			t.Errorf("json's decoder on %s: %v; want an error: %v", c.content, err, c.want != nil)
		}
	}
}

// A loaded config warns about a name that isn't a setting, after the values that
// aren't valid, and is otherwise read as before (#605).
func TestWarningsNameUnknownSettings(t *testing.T) {
	c, err := Decode([]byte(`{"tools":["codex"],"menubar":{"style":"big","styl":"number"},"limitz":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`menubar.style: "big" is not meter or number — shown as meter`,
		`"limitz" is not a setting — ignored`,
		`"menubar.styl" is not a setting — ignored`,
	}
	if got := c.Warnings(); !slices.Equal(got, want) {
		t.Errorf("warnings = %q, want %q", got, want)
	}
	if !slices.Equal(c.Tools, []string{"codex"}) || c.Menubar.Metric != DefaultMetric {
		t.Errorf("the rest is read as %+v", c)
	}
}

// Members gives what an object holds as it is written; there is nothing in what
// isn't one, or isn't JSON (#605).
func TestMembers(t *testing.T) {
	for _, c := range []struct {
		content string
		want    []string
	}{
		{`{"b":1,"a":{"c":[2]},"b":null}`, []string{"b=1", `a={"c":[2]}`, "b=null"}},
		{`{}`, nil},
		{`["a",1]`, nil},
		{`null`, nil},
		{`{"a":1,`, nil},
		{`{"a":1} {"b":2}`, nil},
		{``, nil},
	} {
		var got []string
		for name, value := range Members([]byte(c.content)) {
			got = append(got, name+"="+string(value))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("Members(%s) = %q, want %q", c.content, got, c.want)
		}
		for range Members([]byte(c.content)) {
			break // which it takes
		}
	}
}
