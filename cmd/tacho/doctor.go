package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kosako/tachograph/internal/agentpath"
	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/collector/claude"
	"github.com/kosako/tachograph/internal/collector/codex"
	"github.com/kosako/tachograph/internal/config"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/daily"
	"github.com/kosako/tachograph/internal/pricing"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
	"github.com/kosako/tachograph/internal/setup"
)

func runDoctor(args []string) int {
	// doctor takes no flags; -h used to be ignored and ran the diagnosis.
	if len(args) > 0 && isHelpFlag(args[0]) {
		fmt.Print(usage)
		return 0
	}
	if unexpectedArgs("tacho doctor", args) {
		return 2
	}
	exe := resolveExe()
	onPath := tachoOnPath()
	now := statusClock()

	fmt.Println("tachograph doctor")
	fmt.Println()

	fmt.Println("binary:")
	fmt.Println("  version:   " + buildVersion())
	if exe != "" {
		fmt.Println("  running:   " + exe)
	} else {
		fmt.Println("  running:   (unknown)")
	}
	if onPath {
		if p, err := exec.LookPath("tacho"); err == nil {
			switch {
			case exe == "" || sameExecutable(p, exe):
				fmt.Println("  on PATH:   yes (" + p + ")")
			case sameInstall(p, exe):
				fmt.Println("  on PATH:   yes (" + p + ", the npm launcher for this binary)")
			default:
				fmt.Println("  on PATH:   yes (" + p + ")")
				fmt.Println("  warning:   the `tacho` on PATH is a different binary than the one running")
			}
		} else {
			fmt.Println("  on PATH:   yes")
		}
	} else {
		fmt.Println("  on PATH:   no — `tacho` won't resolve; use an absolute path")
		// Only when `go install` has put a tacho there: for one from an archive
		// or npm, that dir on the PATH changes nothing (#604).
		if gobin := goBin(); gobin != "" && holdsTacho(gobin) {
			fmt.Println("  go bin:    " + gobin + "  (add to PATH, or this is where `go install` put it)")
		}
	}
	fmt.Println()

	reportConfig()
	fmt.Println()

	reportDataSources(statusClock)
	fmt.Println()

	reportCache(now, statusClock)
	fmt.Println()

	reportIntegrations(exe)
	fmt.Println()

	reportCurrentStatus(now, statusClock)
	fmt.Println()

	reportClaudeStatusLine(claudeSettingsPath(), exe)
	return 0
}

// reportClaudeStatusLine reports the statusLine in Claude Code's settings at
// path ("" when the home directory can't be located), and whether its
// command resolves to this tacho (exe).
func reportClaudeStatusLine(path, exe string) {
	if path == "" {
		fmt.Println("Claude Code statusLine:")
		fmt.Println("  unavailable — cannot locate the home directory (set HOME or CLAUDE_CONFIG_DIR)")
		return
	}
	fmt.Println("Claude Code statusLine (" + path + "):")
	b, err := os.ReadFile(path)
	err = inTheWay(path, err)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Println("  not configured — run `tacho setup claude --write`")
		return
	}
	if err != nil {
		// Unreadable for another reason (permissions, a directory, a link that
		// leads nowhere): not "not configured", and `tacho setup claude --write`
		// would fail on the same, so the error itself is reported (#440).
		fmt.Printf("  settings.json can't be read: %v — fix that, then `tacho setup claude --write`\n", err)
		return
	}
	s := setup.ReadSettings(b)
	switch s.State {
	case setup.SettingsNotJSON:
		fmt.Println("  settings.json is not valid JSON — fix it, then `tacho setup claude`")
	case setup.SettingsNotObject:
		fmt.Println("  settings.json is not a JSON object — fix it, then `tacho setup claude`")
	case setup.SettingsNoStatusLine:
		fmt.Println("  settings.json exists but has no statusLine — run `tacho setup claude --write`")
	case setup.SettingsNoCommand:
		fmt.Println("  settings.json has a statusLine without a command — run `tacho setup claude --write`")
	case setup.SettingsBadStatusLine:
		fmt.Println("  settings.json has a statusLine that isn't an object with a command string — run `tacho setup claude --write`")
	default:
		fmt.Println("  command:   " + s.Command)
		warning, note := statusLineWarning(s.Command, exe)
		if warning != "" {
			fmt.Println("  warning:   " + warning)
		}
		if note != "" {
			fmt.Println("  note:      " + note)
		}
	}
	if s.HooksDisabled {
		// A note, not a warning: which settings win isn't for this file alone to
		// tell (#626).
		fmt.Println("  note:      disableAllHooks is true here, which turns the statusLine off too, unless other settings override it")
	}
}

// reportDataSources reports the trees of logs, each newest log's age by clock
// once the tree has been listed: a log can be written while it is, and isn't from
// the future for that (#604).
func reportDataSources(clock func() time.Time) {
	fmt.Println("data sources:")
	if root, ok := agentpath.ClaudeRoot(""); ok {
		onlyNested := false
		reportJSONLTree("Claude projects", claude.ProjectsDir(root), func(projects string) (time.Time, int, error) {
			newest, count, own, err := listTranscripts(projects)
			onlyNested = err == nil && count > 0 && own == 0
			return newest, count, err
		}, clock, "run Claude Code once, or set CLAUDE_CONFIG_DIR")
		if onlyNested {
			fmt.Println("    note:     all of them are nested under a session (subagents, workflows): the daily totals count them, but they don't tell which session is the current one; run Claude Code to see it")
		}
	} else {
		fmt.Println("  Claude projects: unavailable — cannot locate the home directory")
	}
	if root, ok := agentpath.CodexRoot(""); ok {
		hint := "run Codex once, or set CODEX_HOME"
		// The hint is for a tree without plain rollouts: any there are
		// compressed or archived.
		archived := codex.ArchivedDir(root)
		_, err := codex.ListDir(archived)
		unlistable := err != nil
		if stored, _ := codex.ListAllRollouts(root, true); len(stored) > 0 {
			hint = fmt.Sprintf("compressed or archived rollouts (%d) count only in the daily totals; run Codex to see its session and limits", len(stored))
		} else if unlistable {
			hint = "any archived ones can't be listed"
		}
		reportJSONLTree("Codex sessions", codex.SessionsDir(root), newestRollout, clock, hint)
		if unlistable {
			fmt.Printf("  %-16s unreadable (%s): %v — the daily totals are unknown\n", "Codex archive:", archived, err)
		}
	} else {
		fmt.Println("  Codex sessions:  unavailable — cannot locate the home directory")
	}
}

func reportJSONLTree(label, path string, newestOf func(string) (time.Time, int, error), clock func() time.Time, hint string) {
	newest, count, err := newestOf(path)
	key := fmt.Sprintf("%s:", label)
	switch {
	case err != nil:
		if os.IsNotExist(err) {
			fmt.Printf("  %-16s missing (%s) — %s\n", key, path, hint)
			return
		}
		fmt.Printf("  %-16s unreadable (%s): %v\n", key, path, err)
	case count == 0:
		fmt.Printf("  %-16s present (%s), but no .jsonl files — %s\n", key, path, hint)
	default:
		fmt.Printf("  %-16s present (%d .jsonl, newest %s)\n", key, count, doctorAge(newest, clock()))
	}
}

// newestRollout counts the plain rollouts under sessions, those the session and
// the limits come from, and gives the newest one's time: another .jsonl there
// isn't one.
func newestRollout(sessions string) (newest time.Time, count int, err error) {
	if _, err := os.Lstat(sessions); err != nil {
		return newest, 0, err
	}
	files, err := codex.ListRollouts(sessions)
	for _, f := range files {
		if f.Mod.After(newest) {
			newest = f.Mod
		}
	}
	return newest, len(files), err
}

// listTranscripts counts the transcripts under projects where the readers look
// for them (claude.WalkTranscripts), so a .jsonl anywhere else isn't one, and
// gives the newest one's time, a link's being that of the file it leads to
// (#626). own is how many of the count are a session's own, the ones Claude's row
// is read from; the others are nested under a session.
func listTranscripts(projects string) (newest time.Time, count, own int, err error) {
	info, err := os.Stat(projects)
	switch {
	case errors.Is(err, fs.ErrNotExist) && agentpath.Absent(projects):
		// No transcripts to WalkTranscripts, which isn't an error there.
		return newest, 0, 0, err
	case err == nil && !info.IsDir():
		// A file (or a link to one) where the tree should be: the collectors
		// can't list it, so it isn't a data source with one log (#440).
		return newest, 0, 0, fmt.Errorf("%s is not a directory", projects)
	}
	err = claude.WalkTranscripts(projects, func(path string, f fs.DirEntry) error {
		info, err := claude.TranscriptInfo(path, f)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed while listing
		}
		if err != nil {
			return err
		}
		count++
		if claude.IsSessionTranscript(projects, path) {
			own++
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest, count, own, err
}

// stillMissing goes with a cache file that isn't there: the runs that write it
// say nothing when they can't, and running one again wouldn't help (#604).
const stillMissing = "if it stays missing, check that the cache dir can be written to (permissions, free space)"

// reportCache reports the cache dir's files as the readers judge them: at now,
// the time doctor started at, and, for whether one is from the future, by clock
// as it is read (#595).
func reportCache(now time.Time, clock func() time.Time) {
	fmt.Println("cache:")
	dir, err := cache.Dir()
	if err != nil {
		fmt.Println("  dir:       unavailable — " + err.Error())
		return
	}
	fmt.Println("  dir:       " + dir)
	reportStatusCache(now, clock)
	reportSnapshot(now, clock)
}

// reportStatusCache reports status.json as the reader judges it, by the same
// checks (cache.InspectStatus): a file just modified but not valid, written
// for another schema version, or assembled for another profile's config
// dirs is there but never used, which its modification time can't tell
// (#446). A file modified in the future (the clock was set back since) isn't
// used however recent it looks (#415), nor is one generated on another day:
// its daily totals are that day's (#552).
func reportStatusCache(now time.Time, clock func() time.Time) {
	const key = "status.json:"
	const rewrite = "the next `tacho` run rewrites it"
	roots := core.Roots(core.Options{}) // the roots core.Status reads (#321)
	r := cache.InspectStatus(cache.StatusTTL, now, clock, roots)
	age := doctorAge(r.ModTime, now)
	if r.State == cache.StatusFileFuture || r.ModTime.After(now) {
		age = doctorAge(r.ModTime, r.ReadAt) // the clock was set back, or the file written, since doctor started
	}
	switch r.State {
	case cache.StatusFileMissing:
		fmt.Printf("  %-16s missing — run `tacho` or `tacho status --json` once; %s\n", key, stillMissing)
	case cache.StatusFileUnreadable:
		fmt.Printf("  %-16s unreadable: %v\n", key, r.Err)
	case cache.StatusFileExpired:
		fmt.Printf("  %-16s present (modified %s, expired)\n", key, age)
	case cache.StatusFileFuture:
		fmt.Printf("  %-16s present (modified %s, not used)\n", key, age)
	case cache.StatusFileInvalid:
		fmt.Printf("  %-16s present (modified %s) but not used — not valid JSON; %s\n", key, age, rewrite)
	case cache.StatusFileOldSchema:
		written := fmt.Sprintf("written for schema %q", r.SchemaVersion)
		if r.SchemaVersion == "" {
			written = "it records no schema version"
		}
		fmt.Printf("  %-16s present (modified %s) but not used — %s, this tacho reads %s; %s\n",
			key, age, written, schema.Version, rewrite)
	case cache.StatusFileOtherDay:
		why := "it records no day its daily totals are for"
		start, errStart := time.Parse(time.RFC3339, r.DayStart)
		// The date is shown as stored only once it reads as one, so a damaged
		// file can't put control characters on the line.
		if _, errDay := time.Parse(time.DateOnly, r.Day); errStart == nil && errDay == nil {
			why = "its daily totals are for " + r.Day + ", which began " + start.Format(time.RFC3339) + ", not today, " + daily.DayKey(now) + ", which began " + daily.DayStart(now).Format(time.RFC3339)
		}
		fmt.Printf("  %-16s present (modified %s) but not used — %s; %s\n", key, age, why, rewrite)
	case cache.StatusFileOtherRoot:
		// A roots mismatch covers three cases, told apart as for the
		// snapshot: a set with no roots matches nothing, so a run that
		// resolves none never uses the file it writes either.
		why := "assembled for other Claude Code / Codex config dirs (another profile?); " + rewrite
		switch {
		case len(roots) == 0:
			why = "this run's Claude Code and Codex config dirs can't be resolved, so no status cache is used"
		case len(r.Roots) == 0:
			why = "it records no config dirs (written by a tacho before v0.9.0, or by a run that couldn't resolve them); " + rewrite
		}
		fmt.Printf("  %-16s present (modified %s) but not used — %s\n", key, age, why)
	default:
		fmt.Printf("  %-16s present (modified %s, fresh)\n", key, age)
	}
}

// reportSnapshot reports the Claude snapshot as the readers judge it, by the
// same checks (cache.InspectSnapshot): a snapshot written for another config
// dir or schema version is there but never used, which its modification
// time can't tell (#379). Its age is its collected_at, as the readers use.
func reportSnapshot(now time.Time, clock func() time.Time) {
	const key = "Claude snapshot:"
	const rewrite = "the next `tacho statusline` run rewrites it"
	root := core.Roots(core.Options{})[schema.ToolClaudeCode] // the root the readers use (#321)
	r := cache.InspectSnapshot(schema.ToolClaudeCode, cache.SnapshotMaxAge, now, clock, root)
	age := doctorAge(r.CollectedAt, now)
	if r.CollectedAt.After(now) {
		age = doctorAge(r.CollectedAt, r.ReadAt)
	}
	switch r.State {
	case cache.SnapshotMissing:
		fmt.Printf("  %-16s missing — run Claude Code with `tacho statusline` configured; %s\n", key, stillMissing)
	case cache.SnapshotUnreadable:
		fmt.Printf("  %-16s unreadable: %v\n", key, r.Err)
	case cache.SnapshotInvalid:
		fmt.Printf("  %-16s present but not used — not a valid snapshot; %s\n", key, rewrite)
	case cache.SnapshotOldSchema:
		fmt.Printf("  %-16s present but not used — written for schema %q, this tacho reads %s; %s\n",
			key, r.SchemaVersion, schema.Version, rewrite)
	case cache.SnapshotOtherRoot:
		// Root mismatch covers three cases, told apart so the line doesn't
		// claim another config dir when one side has none to compare.
		switch here, ok := cache.NormalizeRoot(root); {
		case !ok:
			fmt.Printf("  %-16s present but not used — this run's Claude config dir can't be resolved\n", key)
		case r.Root == "":
			fmt.Printf("  %-16s present but not used — it records no Claude config dir (written by a tacho before v0.9.0, or one that couldn't resolve it)\n", key)
		default:
			fmt.Printf("  %-16s present but not used — observed from another Claude config dir (%s, not %s)\n", key, r.Root, here)
		}
	case cache.SnapshotFuture:
		fmt.Printf("  %-16s present but not used — collected in the future (%s; the clock was set back?); %s\n",
			key, r.CollectedAt.Local().Format(time.RFC3339), rewrite)
	case cache.SnapshotExpired:
		fmt.Printf("  %-16s present (collected %s, expired)\n", key, age)
	case cache.SnapshotStale:
		fmt.Printf("  %-16s present (collected %s, stale but usable)\n", key, age)
	default:
		fmt.Printf("  %-16s present (collected %s, fresh)\n", key, age)
	}
}

func reportIntegrations(exe string) {
	fmt.Println("integrations:")
	reportSwiftBarPlugin(exe)
}

// reportSwiftBarPlugin reports the tacho plugin doctor finds, and whether
// the program its exec line runs is there and is this tacho (exe), as the
// statusLine's check does (#482): a plugin left pointing at a tacho since
// moved or removed (an npm install's path after switching Node) fails on
// every run while its file is still found.
func reportSwiftBarPlugin(exe string) {
	setupDir := joinable(swiftBarPluginDirectory())
	found, err := scanPluginDir(setupDir, true) // as setup reads it
	blocked := found.blocked(err)
	dir, plugins := findSwiftBarPlugins(setupDir, found)
	if blocked != "" {
		// setup stops on it until it's mended, so pointing to setup would send
		// the user round in a circle (#556).
		fmt.Println("  SwiftBar:   warning: " + blocked + " (`tacho setup swiftbar --write` stops until then)")
	}
	if len(plugins) == 0 {
		if blocked != "" {
			return
		}
		fmt.Println("  SwiftBar:   plugin not found in the SwiftBar / xbar plugin folders — run `tacho setup swiftbar --write` (ignore this if you don't use SwiftBar)")
		return
	}
	if len(plugins) > 1 {
		fmt.Println("  SwiftBar:   warning: multiple tacho plugins found in " + dir)
	}
	toMove, stops := found.toMove()
	leaves := setupLeaves(setupDir, found, dir)
	for _, plugin := range plugins {
		if !reportSwiftBarPluginFile(plugin, exe, len(plugins) > 1) {
			continue
		}
		// What setup does with this one: nothing, in another folder, or stop on
		// something first, unless that is said above (#607).
		switch {
		case leaves(plugin):
			fmt.Println("    note:     that writes only in " + setupDir + " and leaves this file as it is; edit its exec line yourself, or remove it")
		case stops:
			first := moveUpAdvice(toMove, setupDir)
			if !sameFolder(plugin, toMove) {
				first = "see to " + toMove + ": " + first
			}
			fmt.Println("    note:     first " + first + ", as `tacho setup swiftbar --write` writes only there")
		case len(plugins) == 1 && len(found.plugins)+len(found.nested) > 1:
			fmt.Println("    note:     first leave one tacho plugin in " + setupDir + ", directly there, as `tacho setup swiftbar --write` stops on several")
		}
	}
}

// setupLeaves returns what reports whether setup, which writes in setupDir
// (scanned as found), surely leaves a plugin found in dir as it is.
func setupLeaves(setupDir string, found pluginDir, dir string) func(plugin string) bool {
	if setupDir == "" || dir == setupDir {
		return func(string) bool { return false }
	}
	var written []fs.FileInfo
	for _, p := range slices.Concat(found.plugins, found.nested) {
		if info, err := os.Stat(p); err == nil {
			written = append(written, info)
		}
	}
	return func(plugin string) bool {
		info, err := os.Stat(plugin)
		return err == nil && !slices.ContainsFunc(written, func(w fs.FileInfo) bool { return os.SameFile(w, info) })
	}
}

// reportSwiftBarPluginFile prints doctor's lines on one plugin, and reports
// whether they send the user to setup.
func reportSwiftBarPluginFile(plugin, exe string, showOK bool) (pointsToSetup bool) {
	fmt.Println("  SwiftBar:   plugin found (" + plugin + ")")
	var warning, note string
	if script, err := readPluginScript(plugin); err != nil {
		note = "not checked — can't read it: " + err.Error()
	} else {
		warning, note = swiftBarPluginWarning(script, exe)
	}
	if warning != "" {
		fmt.Println("    warning:  " + warning)
	}
	if note != "" {
		fmt.Println("    note:     " + note)
	}
	if showOK && warning == "" && note == "" {
		fmt.Println("    exec:     ok")
	}
	return strings.Contains(warning+note, "`tacho setup swiftbar --write`")
}

// moveUpAdvice says how to get plugin, in a folder below dir, into dir itself. A
// link is made anew there: moved, a relative one would lead elsewhere.
func moveUpAdvice(plugin, dir string) string {
	if info, err := os.Lstat(plugin); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "replace it with a link to its file in " + dir + " itself, or remove it"
	}
	return "move it into " + dir + " itself, or remove it"
}

// maxPluginScript bounds how much of a plugin doctor reads. The one tacho
// writes is under 1 KiB; a larger file is left unchecked (see
// pluginExecCommand).
const maxPluginScript = 64 << 10

// readPluginScript reads the plugin at path, up to one byte past
// maxPluginScript so that a larger file shows as one.
func readPluginScript(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPluginScript+1))
	return string(b), err
}

// swiftBarPluginWarning is doctor's diagnosis of a tacho plugin's script
// (both "" when fine), with statusLineWarning's verdicts: a warning when the
// program its exec line runs is missing or not executable — a shell exits
// when exec fails, so the plugin fails on every run — or is a different
// tacho than this one (exe). The program is told only for an absolute path
// in a script shaped like the one `tacho setup swiftbar` writes (see
// pluginExecCommand); any other gets a note instead, as a statusLine whose
// program can't be told does (#362): a warning would be a guess, and its
// advice to re-run setup would replace the user's own plugin.
func swiftBarPluginWarning(script, exe string) (warning, note string) {
	const unknown = "not checked — tacho can't tell which program this plugin runs"
	command, ok := pluginExecCommand(script)
	if !ok {
		return "", unknown
	}
	// The plugin is a bash or sh script, whichever OS doctor runs on.
	bin, ok := firstTokenFor(command, "darwin")
	switch {
	case !ok || bin == "" || strings.HasPrefix(bin, "-"):
		// "" is an empty word ("" or ''); -a, -c, -l are exec's options.
		return "", unknown
	case !strings.Contains(bin, "/"):
		return "", "not checked — the plugin looks `" + bin + "` up on the PATH SwiftBar gives it, not your shell's; `tacho setup swiftbar --write` writes an absolute path instead"
	case !strings.HasPrefix(bin, "/"):
		return "", unknown // relative to SwiftBar's working directory, not doctor's
	}
	// LookPath runs a path as is and checks the file is executable.
	if _, err := exec.LookPath(bin); err != nil {
		return "the plugin runs " + bin + ", which is missing or not executable — re-run `tacho setup swiftbar --write`", ""
	}
	if runsAnotherTacho(bin, exe) {
		return "it runs a different tacho (" + bin + ") than this one — re-run `tacho setup swiftbar --write` to point it here", ""
	}
	return "", ""
}

// pluginExecCommand returns what follows exec in a plugin script shaped like
// the one `tacho setup swiftbar` writes, which the shell runs straight
// through to its exec line and then runs exec: a bash or sh shebang, then
// only comments, blank lines, and export lines that each set one variable
// (the PATH line, and the display settings the README has users add), then
// exec with plain words (see isPlainWords) as the last command. ok is false
// for any other script: another command, a branch, a line continuation, or
// an export whose value runs or expands anything but $NAME could exit or
// reach another exec first, and on the exec line an operator, a
// redirection, or an unterminated quote can keep the shell from running it
// (a syntax error, or a redirection that fails). (The environment SwiftBar
// starts the plugin with, which doctor can't see, could still change the
// shell, as a BASH_ENV that redefines exec or a SHELLOPTS would; tacho
// doesn't second-guess that.)
func pluginExecCommand(script string) (command string, ok bool) {
	if len(script) > maxPluginScript || strings.ContainsRune(script, '\r') {
		return "", false
	}
	lines := strings.Split(script, "\n")
	if !isShShebang(lines[0]) {
		return "", false
	}
	found := false
	for _, line := range lines[1:] {
		line = strings.TrimLeft(line, " \t")
		// A comment ends at the newline, even after a backslash. Elsewhere a
		// backslash ending the line is unquoted or in a quote left open,
		// neither of them plain (see plainWordLen), so a line that continues
		// on the next one is refused below.
		switch {
		case line == "" || line[0] == '#':
			continue
		case found:
			return "", false // a command after exec
		}
		if rest, isExec := cutWord(line, "exec"); isExec {
			if !isPlainWords(rest) {
				return "", false
			}
			command, found = rest, true
			continue
		}
		if rest, isExport := cutWord(line, "export"); !isExport || !isPlainAssignment(rest) {
			return "", false
		}
	}
	return command, found
}

// isShShebang reports whether line is a shebang that runs bash or sh, as
// tacho's plugin does, with no option (-n, -u, and others change what runs).
func isShShebang(line string) bool {
	interp, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return false
	}
	isSh := func(name string) bool { return name == "bash" || name == "sh" }
	switch f := strings.Fields(interp); {
	case len(f) == 1 && strings.HasPrefix(f[0], "/"):
		return isSh(f[0][strings.LastIndexByte(f[0], '/')+1:])
	case len(f) == 2 && f[0] == "/usr/bin/env":
		return isSh(f[1])
	}
	return false
}

// cutWord returns the rest of line after its first word, when that word is
// word followed by a blank.
func cutWord(line, word string) (rest string, ok bool) {
	rest, ok = strings.CutPrefix(line, word)
	if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return "", false
	}
	return strings.TrimLeft(rest, " \t"), true
}

// isPlainAssignment reports whether s, an export's arguments, sets one
// variable (NAME=value, then at most a comment) that isPluginExportName
// allows to a plain word (see plainWordLen), or to nothing.
func isPlainAssignment(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq < 0 || !isPluginExportName(s[:eq]) {
		return false
	}
	n := plainWordLen(s[eq+1:])
	if n < 0 {
		return false
	}
	rest := strings.TrimLeft(s[eq+1+n:], " \t")
	return rest == "" || rest[0] == '#'
}

// isPlainWords reports whether s is plain words (see plainWordLen) separated
// by blanks, then at most a comment: no operator, redirection, or
// unterminated quote.
func isPlainWords(s string) bool {
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" || s[0] == '#' {
			return true
		}
		n := plainWordLen(s)
		if n <= 0 {
			return false
		}
		s = s[n:]
	}
}

// plainWordLen returns the length of the plain word s starts with, which
// ends at a blank or the end of s, or -1 when s doesn't start with one. A
// plain word runs and expands nothing but $NAME: unquoted inert characters,
// single quotes, and plain double quotes (see plainQuotedLen), each closed
// on this line. An unquoted $NAME is refused too: some shells (dash, which
// /bin/sh can be) split it into words in export's arguments, and a word
// that isn't a name makes export fail.
func plainWordLen(s string) int {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == ' ' || c == '\t':
			return i
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return -1
			}
			i += j + 1
		case c == '"':
			n := plainQuotedLen(s[i:])
			if n < 0 {
				return -1
			}
			i += n - 1
		case !isInertShellByte(c):
			return -1
		}
	}
	return len(s)
}

// plainQuotedLen returns the length of the double-quoted string s starts
// with, through its closing quote, or -1 when it isn't closed on this line
// or expands anything but $NAME. As in the shell, a backslash escapes " $ `
// and \ (the escapes setup's quoting writes, #482) and is literal before
// anything else.
func plainQuotedLen(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			return i + 1
		case '`':
			return -1
		case '\\':
			if i+1 < len(s) && strings.IndexByte("\"$`\\", s[i+1]) >= 0 {
				i++
			}
		case '$':
			n := shellNameLen(s[i+1:])
			if n == 0 {
				return -1 // ${…}, $(…), $1, $?, …
			}
			i += n
		}
	}
	return -1
}

// isPluginExportName reports whether name is a variable a plugin of tacho's
// shape may export and stay checkable: PATH (the line setup writes), the
// TACHO_ ones (the display settings and tacho's own dirs), and the agents'
// config dirs (CLAUDE_CONFIG_DIR, CODEX_HOME), which tacho reads. Other
// names are refused, since the shell gives many a meaning of its own: HOME
// changes what a ~ on the exec line expands to, a readonly one (UID) ends
// sh at the export, and assigning one bash evaluates as arithmetic
// (RANDOM=HOME=0) sets another (#482).
func isPluginExportName(name string) bool {
	switch name {
	case "PATH", "CLAUDE_CONFIG_DIR", "CODEX_HOME":
		return true
	}
	rest, ok := strings.CutPrefix(name, "TACHO_")
	return ok && rest != "" && isShellName(name)
}

// shellNameLen returns the length of the shell variable name s starts with,
// or 0 when it starts with none.
func shellNameLen(s string) int {
	n := 0
	for ; n < len(s); n++ {
		c := s[n]
		if c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (n == 0 || c < '0' || c > '9') {
			break
		}
	}
	return n
}

// isInertShellByte reports whether c, unquoted in a variable's value, is a
// character the shell takes literally (or, for ~, expands to a home).
func isInertShellByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		strings.IndexByte("_./:,@%+=-~", c) >= 0
}

// findSwiftBarPlugins returns the tacho plugin files in the first plugin
// folder that has any (#265), and that folder. A plugin is any tacho.*.sh: the
// README invites renaming the interval (tacho.1m.sh). SWIFTBAR_PLUGIN_PATH is
// the running plugin file itself, set only when doctor runs from inside a
// plugin. inSetup is what setupDir holds, the folder setup writes to (SwiftBar's
// PluginDirectory setting). What can't be read or resolved in another folder is
// passed over, as setup doesn't look there.
func findSwiftBarPlugins(setupDir string, inSetup pluginDir) (dir string, plugins []string) {
	if p := os.Getenv("SWIFTBAR_PLUGIN_PATH"); p != "" && isTachoPluginName(filepath.Base(p)) && isRegularFile(p) {
		return filepath.Dir(p), []string{p}
	}
	for _, dir := range swiftBarPluginDirs(setupDir) {
		found := inSetup
		if dir.path != setupDir {
			found, _ = scanPluginDir(dir.path, dir.below)
		}
		if plugins := slices.Concat(found.plugins, found.nested); len(plugins) > 0 {
			return dir.path, plugins
		}
	}
	return "", nil
}

// pluginDir is what a plugin folder holds of tacho's plugins (tacho.*.sh): the
// regular files, links to one included, directly in the folder (plugins) or in
// those below (nested), and the links whose target can't be resolved (they lead
// nowhere or round in a loop). setup and doctor both read a folder through
// scanPluginDir, so they agree on what is installed (#556).
type pluginDir struct {
	plugins    []string
	nested     []string
	unresolved []string
}

// toMove is the plugin setup stops on until it is moved: the only one, in a
// folder below. Of several, setup names them all.
func (d pluginDir) toMove() (plugin string, ok bool) {
	if len(d.plugins) == 0 && len(d.nested) == 1 {
		return d.nested[0], true
	}
	return "", false
}

// blocked says what in the folder, scanned with err, stops setup whatever plugins
// it holds: a folder that can't be read or, with no plugin, a link whose target
// can't be resolved; "" for nothing. doctor reports it wherever it finds a
// plugin, rather than send the user to setup (#556, #607).
func (d pluginDir) blocked(err error) string {
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist): // a missing folder just has no plugin
		return "can't read all of SwiftBar's plugin folder: " + err.Error()
	case len(d.plugins)+len(d.nested) == 0 && len(d.unresolved) > 0:
		return d.unresolved[0] + " is a symlink whose target can't be resolved; fix or remove it"
	}
	return ""
}

// scanPluginDir sorts the tacho plugins in dir and, with below, in the folders
// below it, which SwiftBar runs too (#607): links to a folder are followed,
// hidden folders and .swiftbar packages, a plugin each, aren't. One below that is
// the same file as one directly in dir, with a link for either, is that plugin,
// which setup replaces through the link; with none, they are hard links, and
// setup would replace only the one. The error is the first that kept a folder or
// a possible plugin from being read; the rest is returned all the same.
func scanPluginDir(dir string, below bool) (pluginDir, error) {
	var found pluginDir
	var unread error
	failed := func(err error) {
		if unread == nil {
			unread = err
		}
	}
	type folder struct {
		path   string
		info   fs.FileInfo
		linked bool // reached through a link, so perhaps met already
	}
	type file struct {
		info fs.FileInfo
		link bool
	}
	top, _ := os.Stat(dir)
	var met []fs.FileInfo
	var direct []file
	// The folders a link leads to come last, so one that is also there without it
	// is read, and its plugin named, by its own path.
	for folders, links := []folder{{dir, top, false}}, []folder(nil); len(folders)+len(links) > 0; {
		var at folder
		if len(folders) > 0 {
			at, folders = folders[0], folders[1:]
		} else {
			at, links = links[0], links[1:]
		}
		if at.linked && slices.ContainsFunc(met, func(info fs.FileInfo) bool { return os.SameFile(info, at.info) }) {
			continue
		}
		met = append(met, at.info)
		in := at.path
		entries, err := os.ReadDir(in)
		if err != nil {
			failed(err)
		}
		for _, e := range entries {
			plugin := isTachoPluginName(e.Name())
			if !plugin && !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
				continue
			}
			p := filepath.Join(in, e.Name())
			info, err := os.Stat(p)
			if err != nil {
				if _, itself := os.Lstat(p); itself != nil || !leadsNowhere(p, err) {
					failed(err) // its folder can be listed but not entered, say
				} else if plugin {
					found.unresolved = append(found.unresolved, p)
				}
				continue
			}
			is := file{info, e.Type()&os.ModeSymlink != 0}
			switch {
			case info.IsDir():
				if !below || strings.HasPrefix(e.Name(), ".") || filepath.Ext(e.Name()) == ".swiftbar" {
					continue
				}
				if e.IsDir() {
					folders = append(folders, folder{p, info, at.linked})
				} else {
					links = append(links, folder{p, info, true})
				}
			case !plugin || !info.Mode().IsRegular():
			case in == dir:
				found.plugins = append(found.plugins, p)
				direct = append(direct, is)
			case !slices.ContainsFunc(direct, func(d file) bool { return (d.link || is.link) && os.SameFile(d.info, is.info) }):
				found.nested = append(found.nested, p)
			}
		}
		if in == dir && err == nil && len(direct) == 0 {
			// setup replaces this one too, though the folder lists it in another case.
			p := filepath.Join(dir, newPluginName)
			info, err := os.Stat(p)
			if itself, lerr := os.Lstat(p); err == nil && lerr == nil && info.Mode().IsRegular() {
				found.plugins = append(found.plugins, p)
				direct = append(direct, file{info, itself.Mode()&os.ModeSymlink != 0})
			}
		}
	}
	return found, unread
}

// joinable is dir as filepath.Join can add a name to it: Join drops the ".."
// after a link, and the link with it, without looking where the link leads.
func joinable(dir string) string {
	if _, err := os.Stat(dir); err != nil {
		return dir // unset, or not to be read by another path either
	}
	if real := resolved(dir); real != resolved(filepath.Clean(dir)) {
		return real
	}
	return dir
}

// sameFolder reports whether two files are in one folder, whichever way their
// paths lead there.
func sameFolder(a, b string) bool {
	inA, _ := filepath.Split(a) // Dir would drop a ".." after a link
	inB, _ := filepath.Split(b)
	infoA, errA := os.Stat(inA)
	infoB, errB := os.Stat(inB)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// resolved is path with the links in it followed, or path as it is when they
// can't be.
func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// leadsNowhere reports whether err, from following the link at path, says that
// there is nothing at its end, rather than that the end couldn't be reached.
// ELOOP says either: a loop, or more links than the system follows. EvalSymlinks
// follows those too, and for a loop its error has no path. Windows, which SwiftBar
// doesn't run on, has errors of its own for a loop.
func leadsNowhere(path string, err error) bool {
	if errors.Is(err, syscall.ELOOP) || runtime.GOOS == "windows" {
		_, err = filepath.EvalSymlinks(path)
		var at *fs.PathError
		if err != nil && (runtime.GOOS == "windows" || !errors.As(err, &at)) {
			return true
		}
	}
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// searchedDir is a plugin folder to search, and whether the folders below it
// hold plugins too.
type searchedDir struct {
	path  string
	below bool
}

// swiftBarPluginDirs lists the plugin folders to search: SwiftBar's
// SWIFTBAR_PLUGINS_PATH (set for plugins), its user-chosen PluginDirectory
// setting (configured, as setup writes to it), then the SwiftBar
// and xbar defaults. xbar passes plugins no folder variable of its own, and
// doesn't look below its folder.
func swiftBarPluginDirs(configured string) []searchedDir {
	var out []searchedDir
	seen := map[string]bool{}
	add := func(dir string, below bool) {
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, searchedDir{dir, below})
	}
	add(joinable(os.Getenv("SWIFTBAR_PLUGINS_PATH")), true)
	add(configured, true)
	if home, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(home, "Library", "Application Support", "SwiftBar", "Plugins"), true)
		add(filepath.Join(home, "Library", "Application Support", "xbar", "plugins"), false)
	}
	return out
}

// swiftBarPluginDirectory reads SwiftBar's PluginDirectory setting (the
// folder picked in its preferences); "" off macOS or when unset. It's a var so
// tests don't read the machine's real preferences.
var swiftBarPluginDirectory = func() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("defaults", "read", "com.ameba.SwiftBar", "PluginDirectory").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func isTachoPluginName(name string) bool {
	ok, _ := filepath.Match("tacho.*.sh", name)
	return ok
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func reportCurrentStatus(now time.Time, clock func() time.Time) {
	fmt.Println("current status:")
	s, models := core.StatusWithModels(core.Options{Now: now, Clock: clock})
	for _, t := range s.Tools {
		reportToolStatus(t, now)
	}
	fmt.Println()
	reportModels(s.Tools, models)
}

// reportModels lists the models behind today's totals, each with the row of
// the price table its cost comes from: the only place that tells a model the
// table has no row for, or one an older row matches (#585). Whether the row is
// the right one is left to the reader: a family's is right for some. A tool that
// isn't found is left out, unless its logs tell of use today all the same.
func reportModels(tools []schema.Tool, models map[string][]core.ModelRow) {
	fmt.Println("models used today (→ the price table row used for the cost):")
	found := false
	for _, t := range tools {
		rows, known := models[t.Tool]
		if !t.Available && known && len(rows) == 0 {
			continue
		}
		found = true
		label := doctorToolName(t.Tool) + ":"
		switch {
		case !known:
			fmt.Printf("  %-8s unknown — today's totals can't be counted\n", label)
		case len(rows) == 0:
			fmt.Printf("  %-8s none\n", label)
		}
		for _, r := range rows {
			model, row := shownID(r.Model), shownID(r.Row)
			if r.Model == "" {
				model = "(the log names no model)"
			}
			if r.Row == "" {
				row = "no row — its tokens are counted, but not its cost"
			}
			fmt.Printf("  %-8s %s → %s\n", label, model, row)
			label = ""
		}
	}
	if !found {
		fmt.Println("  none")
	}
}

// shownID is an id of a log or pricing.json as it is, or quoted if it doesn't
// show as it is: with a control character or a space, say.
func shownID(id string) string {
	if q := strconv.Quote(id); strings.Contains(id, " ") || q != `"`+id+`"` {
		return q
	}
	return id
}

func reportToolStatus(t schema.Tool, now time.Time) {
	label := doctorToolName(t.Tool) + ":"
	switch {
	case !t.Available:
		fmt.Printf("  %-8s not found — %s\n", label, doctorUnavailableHint(t.Tool))
	case t.Error != nil:
		fmt.Printf("  %-8s error %s — %s\n", label, t.Error.Code, doctorErrorHint(t.Tool, t.Error.Code))
	default:
		status := "ok"
		if t.Stale && t.CollectedAt != nil {
			age := render.Age(*t.CollectedAt, now)
			if age == "" {
				age = "dated in the future; the clock was set back?"
			}
			status = "ok, but stale (" + age + ")"
		}
		fmt.Printf("  %-8s %s\n", label, status)
		if awaitsStatusLineLimits(t, now) {
			fmt.Printf("  %-8s no current rate limits — Claude Code gives them only to its statusLine command (its setup is checked below), after a response, on a subscription plan\n", "")
		}
	}
}

// awaitsStatusLineLimits reports whether t is a Claude row whose limits are all
// unknown, as the views show them (--%), and that its statusLine would bring: the
// logs the row is read from without it hold none, and a snapshot's can all have
// reset since (#604). Whether the statusLine is set up is for its own section to
// say; it can be and have brought none yet. The other backends have no limits to
// bring.
func awaitsStatusLineLimits(t schema.Tool, now time.Time) bool {
	return t.Tool == schema.ToolClaudeCode && t.Backend == schema.BackendSubscription &&
		!slices.ContainsFunc(t.Limits, func(l schema.Limit) bool {
			return l.UsedPct != nil && !schema.ResetPassed(l, now)
		})
}

func doctorToolName(tool string) string {
	if tool == schema.ToolClaudeCode {
		return "Claude"
	}
	if tool == schema.ToolCodex {
		return "Codex"
	}
	return tool
}

func doctorUnavailableHint(tool string) string {
	switch tool {
	case schema.ToolClaudeCode:
		return "run Claude Code once, or check CLAUDE_CONFIG_DIR"
	case schema.ToolCodex:
		return "run Codex once, or check CODEX_HOME"
	default:
		return "check the tool installation and data directory"
	}
}

func doctorErrorHint(tool, code string) string {
	switch code {
	case "home_dir":
		return "check HOME, CLAUDE_CONFIG_DIR, or CODEX_HOME"
	case "read_error":
		return "check log file permissions and retry"
	}
	if tool == schema.ToolClaudeCode {
		switch code {
		case "statusline_parse":
			return "Claude Code sent invalid statusLine JSON; re-run `tacho setup claude --write`"
		case "no_usage":
			return "send one Claude Code message so the transcript has usage entries"
		}
	}
	if tool == schema.ToolCodex {
		switch code {
		case "no_token_count":
			return "run a Codex turn that writes a token_count event under CODEX_HOME/sessions"
		}
	}
	return "run `tacho status --json` for the full error message"
}

// doctorAge says how long before now ts was. One a moment after it, within the
// slack the cache's readers allow (schema.FromFuture), counts as just made (#604).
func doctorAge(ts, now time.Time) string {
	if ts.IsZero() {
		return "unknown"
	}
	if now.IsZero() {
		now = time.Now()
	}
	if schema.FromFuture(ts, now) {
		return "in the future"
	}
	d := max(now.Sub(ts), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// reportConfig reports tacho's own files in the config directory as the
// loaders read them. config.Path, pricing.Load, and the template loader read
// nothing when the directory can't be located, so doctor says so rather than
// check files of the same names in the working directory, which tacho never
// reads (#555). config.json is read once, for its state and its value
// warnings, so both describe the same content.
func reportConfig() {
	dir := config.Dir()
	if dir == "" {
		home := "HOME" // the variable os.UserHomeDir reads
		if runtime.GOOS == "windows" {
			home = "USERPROFILE"
		}
		fmt.Println("config:")
		fmt.Println("  unavailable — cannot locate the config directory (set TACHO_CONFIG_DIR, XDG_CONFIG_HOME, or " + home + "); no config.json, statusline.tmpl, or pricing.json is read, and the defaults apply")
		return
	}
	fmt.Println("config (" + dir + "):")
	read := func(name string) ([]byte, error) {
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		return b, inTheWay(path, err)
	}
	b, err := read("config.json")
	reportConfigFile("config.json", jsonStateOf(b, err, config.Validate), configWarnings(b, err))
	tmpl, err := readTemplate(dir)
	err = inTheWay(filepath.Join(dir, "statusline.tmpl"), err)
	reportConfigFile("statusline.tmpl", templateState(tmpl, err), templateWarnings(tmpl))
	b, err = read("pricing.json")
	reportConfigFile("pricing.json", jsonStateOf(b, err, pricing.Validate), pricingWarnings(b, err))
}

// reportConfigFile prints what became of a config file and, under it, what in it
// tacho ignores.
func reportConfigFile(name, state string, warnings []string) {
	fmt.Println("  " + name + ":  " + state)
	for _, w := range warnings {
		fmt.Println("    warning:  " + w)
	}
}

// inTheWay is err, the error reading path, unless it says that path doesn't exist
// when a link that leads nowhere, or on Windows a file above it, is why: then it is
// an error that says so. What belongs there isn't known, and setup can't write to
// it, so it is neither the default nor yet to be set up (#626).
func inTheWay(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) && !agentpath.Absent(path) {
		return &fs.PathError{Op: "open", Path: path, Err: errors.New("a link that leads nowhere, or a file, is in the way")}
	}
	return err
}

// templateState says what readTemplate found: the template the statusline uses,
// or why it uses the default one (#626).
func templateState(tmpl string, err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "(default)"
	case err != nil:
		return "unreadable (the default is used) — " + err.Error()
	case tmpl == "":
		return "present, but only blank lines and comments (the default is used)"
	}
	return "present"
}

// templateWarnings lists the placeholders in the template that show nothing
// whatever the status holds (#605).
func templateWarnings(tmpl string) []string {
	var w []string
	for _, p := range render.UnknownPlaceholders(tmpl) {
		w = append(w, fmt.Sprintf("%s is not a placeholder — shown as %s", p, render.Missing))
	}
	return w
}

// pricingWarnings lists the names in pricing.json's content b (read with
// readErr) that change no price (#605). Nothing when the file is ignored as a
// whole: its state says so.
func pricingWarnings(b []byte, readErr error) []string {
	if readErr != nil || pricing.Validate(b) != nil {
		return nil
	}
	return pricing.Warnings(b)
}

// configWarnings lists what in config.json's content b (read with readErr) the
// read path ignores: values (unknown tools, styles, metrics, limit displays,
// out-of-range thresholds), with what tacho shows instead (#230), and names that
// aren't settings (#605). Nothing when the file is missing or can't be read or
// decoded: its state says so.
func configWarnings(b []byte, readErr error) []string {
	if readErr != nil {
		return nil
	}
	c, err := config.Decode(b)
	if err != nil {
		return nil
	}
	return c.Warnings()
}

// jsonStateOf classifies a JSON config file for the doctor report, so a broken
// one is visible here instead of being silently ignored by the lenient
// render-path loaders: b is its content, err the error reading it. validate is
// the loader's own decode check (config.Validate / pricing.Validate), which also
// catches a wrongly typed value: the loaders ignore the whole file for that too
// (#260). A nil one checks JSON syntax only.
func jsonStateOf(b []byte, err error, validate func([]byte) error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "(default)"
	}
	if err != nil {
		return "unreadable — " + err.Error()
	}
	// Syntax only: decoding into json.RawMessage checks the JSON grammar
	// without converting values, so a number that overflows float64 in a
	// field the loader skips (e.g. "extra": 1e1000) isn't misreported — the
	// loaders accept such a file, and validate is what decides the rest.
	var raw json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return "present but INVALID JSON (ignored) — " + err.Error()
	}
	if validate != nil {
		if err := validate(b); err != nil {
			return "present but INVALID (ignored) — " + err.Error()
		}
	}
	return "present"
}
