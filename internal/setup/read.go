package setup

import (
	"bytes"
	"encoding/json"
)

// SettingsState is what a settings.json holds for its statusLine.
type SettingsState int

const (
	// SettingsReady: a command, for Claude Code to run.
	SettingsReady SettingsState = iota
	// SettingsNoStatusLine: no statusLine, or nothing at all in the file.
	SettingsNoStatusLine
	// SettingsNoCommand: a statusLine whose command is absent or empty.
	SettingsNoCommand
	// SettingsBadStatusLine: a statusLine that isn't an object, or whose command
	// isn't a string.
	SettingsBadStatusLine
	// SettingsNotJSON and SettingsNotObject are what MergeSettings refuses to
	// write into: the file has to be fixed first.
	SettingsNotJSON
	SettingsNotObject
)

// Settings is what doctor reports of a settings.json.
type Settings struct {
	State   SettingsState
	Command string // the statusLine's, when State is SettingsReady
	// HooksDisabled is disableAllHooks, which turns the statusLine off as well.
	HooksDisabled bool
}

// ReadSettings reads the content of a settings.json as Claude Code and
// MergeSettings do: a name matches only as it is written, and the last of a
// repeated one counts. Decoding into a struct would take "statusline" for
// "statusLine" as well (#626).
func ReadSettings(b []byte) Settings {
	if len(bytes.TrimSpace(b)) == 0 {
		return Settings{State: SettingsNoStatusLine}
	}
	if !json.Valid(b) {
		return Settings{State: SettingsNotJSON}
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || obj == nil {
		return Settings{State: SettingsNotObject}
	}
	s := Settings{HooksDisabled: string(obj["disableAllHooks"]) == "true"}
	raw, ok := obj["statusLine"]
	if !ok {
		s.State = SettingsNoStatusLine
		return s
	}
	var line map[string]json.RawMessage
	if json.Unmarshal(raw, &line) != nil || line == nil {
		s.State = SettingsBadStatusLine
		return s
	}
	command, ok := line["command"]
	if !ok {
		s.State = SettingsNoCommand
		return s
	}
	var text *string
	if json.Unmarshal(command, &text) != nil || text == nil {
		s.State = SettingsBadStatusLine
		return s
	}
	if s.Command = *text; s.Command == "" {
		s.State = SettingsNoCommand
	}
	return s
}
