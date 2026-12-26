package setup

import "testing"

// ReadSettings tells what a settings.json holds for its statusLine apart, with
// names matched as written and the last of a repeated one counting, and refuses
// the files MergeSettings refuses (#626).
func TestReadSettings(t *testing.T) {
	for _, c := range []struct {
		content string
		want    Settings
	}{
		{`{"statusLine":{"type":"command","command":"a b"}}`, Settings{Command: "a b"}},
		{`{"statusLine":{"command":"a"},"statusline":{"command":"b"}}`, Settings{Command: "a"}},
		{`{"statusline":{"command":"b"},"StatusLine":{"command":"c"}}`, Settings{State: SettingsNoStatusLine}},
		{`{"statusLine":{"command":"a","Command":"b"}}`, Settings{Command: "a"}},
		{`{"statusLine":{"Command":"b"}}`, Settings{State: SettingsNoCommand}},
		{`{"statusLine":{"command":"a","command":"b"}}`, Settings{Command: "b"}},
		{`{"statusLine":{"command":"a"},"statusLine":{"command":"b"}}`, Settings{Command: "b"}},
		{``, Settings{State: SettingsNoStatusLine}},
		{" \n", Settings{State: SettingsNoStatusLine}},
		{`{}`, Settings{State: SettingsNoStatusLine}},
		{`{"statusLine":{}}`, Settings{State: SettingsNoCommand}},
		{`{"statusLine":{"command":""}}`, Settings{State: SettingsNoCommand}},
		{`{"statusLine":{"command":null}}`, Settings{State: SettingsBadStatusLine}},
		{`{"statusLine":{"command":["a"]}}`, Settings{State: SettingsBadStatusLine}},
		{`{"statusLine":"a"}`, Settings{State: SettingsBadStatusLine}},
		{`{"statusLine":["a"]}`, Settings{State: SettingsBadStatusLine}},
		{`{"statusLine":null}`, Settings{State: SettingsBadStatusLine}},
		{`null`, Settings{State: SettingsNotObject}},
		{`[]`, Settings{State: SettingsNotObject}},
		{`"a"`, Settings{State: SettingsNotObject}},
		{`{"statusLine":{"command":"a"}`, Settings{State: SettingsNotJSON}},
		{`{} {}`, Settings{State: SettingsNotJSON}},
		{`{"disableAllHooks":true,"statusLine":{"command":"a"}}`, Settings{Command: "a", HooksDisabled: true}},
		{`{"disableAllHooks" : true }`, Settings{State: SettingsNoStatusLine, HooksDisabled: true}},
		{`{"disableAllHooks":false,"disableallhooks":true,"statusLine":{"command":"a"}}`, Settings{Command: "a"}},
		{`{"disableAllHooks":"true","statusLine":{"command":"a"}}`, Settings{Command: "a"}},
	} {
		got := ReadSettings([]byte(c.content))
		if got != c.want {
			t.Errorf("ReadSettings(%s) = %+v, want %+v", c.content, got, c.want)
		}
		_, _, err := MergeSettings([]byte(c.content), "tacho statusline")
		if refused := got.State == SettingsNotJSON || got.State == SettingsNotObject; refused != (err != nil) {
			t.Errorf("ReadSettings(%s) says it has to be fixed first: %v; MergeSettings: %v", c.content, refused, err)
		}
	}
}
