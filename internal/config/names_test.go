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
