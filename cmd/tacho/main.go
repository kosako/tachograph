package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kosako/tachograph/internal/atomicfile"
	"github.com/kosako/tachograph/internal/cache"
	"github.com/kosako/tachograph/internal/config"
	"github.com/kosako/tachograph/internal/core"
	"github.com/kosako/tachograph/internal/daily"
	"github.com/kosako/tachograph/internal/notify"
	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
	"github.com/kosako/tachograph/internal/swiftbar"
)

// version is injected at release-build time via -ldflags "-X main.version=…"
// (GoReleaser), so `tacho version` shows the tag as is. Other builds leave it
// empty and fall back to build info, where the Go toolchain records the main
// module version: the tag for `go install ...@vX.Y.Z` or a build from a clean
// checkout of a tag, a pseudo-version for a build from an untagged commit,
// with "+dirty" appended when the checkout has uncommitted changes (Go 1.24
// and later), and none for builds without VCS information.
var version string

// fallbackVersion is reported when neither an injected version nor a build-info
// module version is available — builds without VCS information (`go run`,
// `-buildvcs=false`, or outside a repository).
const fallbackVersion = "dev"

// buildVersion resolves the version to display, preferring the injected value,
// then the module version the Go toolchain embeds at build time (so
// `go install ...@v0.1.0` reports "v0.1.0"), then the fallback.
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		return normalizeVersion(info.Main.Version)
	}
	return fallbackVersion
}

// normalizeVersion maps the build-info main module version to what we print:
// an empty or "(devel)" value (a build without VCS information) becomes
// fallbackVersion.
func normalizeVersion(v string) string {
	if v == "" || v == "(devel)" {
		return fallbackVersion
	}
	return v
}

const usage = `usage:
  tacho                 one-shot compact status (-no-color, -no-cache)
  tacho watch [-n sec]  refresh continuously, every 1 to 86400 seconds (default 5)
  tacho status --json   unified schema JSON (see docs/schema.md)
  tacho daily [-days N] per-day cost / tokens for the last N days, 1 to 3660 (default 30)
  tacho statusline      Claude Code statusLine adapter (reads stdin JSON)
  tacho version         print the installed version (also --version)
  tacho swiftbar        SwiftBar/xbar plugin output (see contrib/tacho.30s.sh)
  tacho config show     print the current configuration
  tacho config path     print the config file path
  tacho config set K V  set a config value (e.g. menubar.metric cost)
  tacho config statusline-preset NAME  write a statusline preset (--list lists them)
  tacho setup claude    print/install the Claude Code statusLine config
  tacho setup swiftbar  print/install the SwiftBar plugin (runs this tacho by absolute path)
  tacho doctor          diagnose install path, data sources, cache, and integrations
  tacho help            show this help (also -h / --help)
`

func main() {
	os.Exit(run(os.Args[1:]))
}

// run dispatches a command line (without the program name) and returns the
// exit code.
func run(args []string) int {
	cmd := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "version":
		// version takes no argument: one left over used to be dropped with
		// exit 0, unlike the other commands people type (#441, #502).
		if len(args) > 0 {
			fmt.Fprint(os.Stderr, usage)
			return 2
		}
		fmt.Println("tacho " + buildVersion())
		return 0
	case "status":
		return runStatus(args)
	case "daily":
		return runDaily(args)
	case "watch":
		return runWatch(args)
	case "statusline":
		return runStatusline(args)
	case "swiftbar":
		return runSwiftbar(args)
	case "config":
		return runConfig(args)
	case "setup":
		return runSetup(args)
	case "doctor":
		return runDoctor(args)
	case "help":
		// What follows help is not checked: `tacho help daily` shows this
		// usage, which lists the command too, and help writes nothing (#502).
		fmt.Print(usage)
		return 0
	case "":
		// The one-shot FlagSet would reject -version (#269). Like -h, the
		// flag answers without looking at what follows it (#502).
		if len(args) > 0 && (args[0] == "--version" || args[0] == "-version") {
			fmt.Println("tacho " + buildVersion())
			return 0
		}
		return runOnce(args)
	default:
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
}

// parseFlags parses args with fs, made with flag.ContinueOnError, and
// reports whether the command goes on; when it doesn't, code is the exit code
// flag.ExitOnError would have exited with: 0 for -h / -help, 2 for a bad flag.
// The flag package has already printed the error and the flag list on
// stderr either way. Returning the code instead of exiting leaves os.Exit to
// main, so a command's parse errors can be tested through run (#494).
func parseFlags(fs *flag.FlagSet, args []string) (code int, ok bool) {
	err := fs.Parse(args)
	switch {
	case err == nil:
		return 0, true
	case errors.Is(err, flag.ErrHelp):
		return 0, false
	default:
		return 2, false
	}
}

// unexpectedArgs reports, on stderr, positional arguments left after the
// flags of a command that takes none (rest is the FlagSet's Args), and
// whether there were any. The flag package stops at the first non-flag, so
// `tacho daily 7 --days 1` would otherwise run with the defaults and exit 0;
// the caller exits 2 before doing anything, as config set does on a wrong
// argument count (#441).
func unexpectedArgs(name string, rest []string) bool {
	if len(rest) == 0 {
		return false
	}
	fmt.Fprintf(os.Stderr, "%s: unexpected argument %q (flags come before arguments; run `tacho help` for usage)\n", name, rest[0])
	return true
}

// ignoredArgs warns, on stderr, about positional arguments a command run by
// another program (Claude Code's statusLine, SwiftBar's plugin) was given and
// goes on: failing there would blank the status line or the menu bar (#441).
func ignoredArgs(name string, rest []string) {
	if len(rest) > 0 {
		fmt.Fprintf(os.Stderr, "%s: ignoring unexpected argument %q\n", name, rest[0])
	}
}

// isHelpFlag reports whether arg asks for help in one of the spellings the
// flag package treats as help: -h, --h, -help, --help.
func isHelpFlag(arg string) bool {
	switch arg {
	case "-h", "--h", "-help", "--help":
		return true
	}
	return false
}

func style(noColor bool, cfg config.Config) render.Style {
	return render.Style{
		Color:  !noColor && os.Getenv("NO_COLOR") == "",
		Limits: render.LimitDisplay(cfg.Limits.Display),
	}
}

func runSwiftbar(args []string) int {
	fs := flag.NewFlagSet("swiftbar", flag.ContinueOnError)
	pngOut := fs.String("png", "", "write the menu bar gauge image to this PNG file (preview)")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	ignoredArgs("tacho swiftbar", fs.Args())

	now := statusClock()
	dark := appearanceDark()
	cfg := config.Load()
	// The dropdown follows the system appearance; its settings click the
	// running binary, or `tacho` on PATH when the executable can't be found.
	r := swiftbar.Renderer{MenuDark: systemDark(), BinPath: "tacho"}
	// SwiftBar picks the menu bar's appearance where it can, unless one is set.
	r.BothBars = os.Getenv("TACHO_APPEARANCE") == "" && picksImage(os.Getenv("SWIFTBAR_VERSION"))
	// The history cache is keyed by the binary: its version plus the
	// executable's own stamp, so a rebuilt dev binary (version "dev" or a
	// pseudo-version) also starts the cache over rather than serving figures
	// an older accounting produced.
	build := buildVersion()
	if exe, err := os.Executable(); err == nil {
		r.BinPath = exe // so dropdown settings click the same binary
		if info, err := os.Stat(exe); err == nil {
			build += "@" + fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
		}
	}
	s := core.Status(core.Options{Now: now, Clock: statusClock})
	shown := cfg.FilterStatus(s)
	if *pngOut != "" {
		b64, ok := swiftbar.MenubarImage(s, now, dark, cfg)
		if !ok {
			fmt.Fprintln(os.Stderr, "tacho: nothing to render")
			return 1
		}
		data, _ := base64.StdEncoding.DecodeString(b64)
		if err := os.WriteFile(*pngOut, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "tacho:", err)
			return 1
		}
		return 0
	}
	// With the history hidden the pass is skipped entirely — no transcript
	// scan for closed days, no daily-history.json read or write — and the
	// empty history renders as no section (#302).
	var hist core.DailyHistory
	if !cfg.HistoryHidden() {
		hist = core.RecentHistory(core.Options{Now: now}, s, swiftbar.HistoryDays, build)
	}
	fmt.Print(r.Render(s, now, dark, cfg, hist))
	notifyLimits(shown, cfg, now, cache.LockNotifyState, sendNotification)
	return 0
}

// sendNotification sends a tick's notification. It's a var so that a test can
// run a whole tick under SwiftBar without sending a real one (#592).
var sendNotification = notify.Open

// notifyLimits raises the headroom notifications (#244) for the tools on
// display. It only runs under SwiftBar — SWIFTBAR_PLUGIN_PATH is the
// running plugin file — and only when thresholds are configured. A failed
// `open` is not fatal to the tick; the window is retried next time. The
// announcements are recorded per config root, the ones core.Status read
// (#364).
//
// The plugin is identified to swiftbar://notify by its full, symlink-resolved
// path: that is the plugin id SwiftBar matches first in every version. The
// bare file name the README suggests only matches from SwiftBar 2.1.2 on;
// 2.1.1 drops such a notification silently (without ever asking macOS for
// notification permission).
//
// lock and send are handed to notify.Notify: cache.LockNotifyState and
// sendNotification in the tick, stand-ins in tests, which must not send a real
// notification.
func notifyLimits(shown schema.Status, cfg config.Config, now time.Time, lock func() (func(), error), send func(string) error) {
	plugin := os.Getenv("SWIFTBAR_PLUGIN_PATH")
	if plugin == "" || len(cfg.Notify.Thresholds) == 0 {
		return
	}
	if resolved, err := filepath.EvalSymlinks(plugin); err == nil {
		plugin = resolved
	}
	notify.Notify(shown, cfg.Notify.Thresholds, core.Roots(core.Options{}), plugin, now, lock, send)
}

const configUsage = `usage:
  tacho config show              print the current configuration
  tacho config path              print the config file path
  tacho config set <key> <val>   set a value and save
  tacho config statusline-preset <name>  write a preset to statusline.tmpl
  tacho config statusline-preset --list  list available presets

keys:
  tools           comma-separated: claude-code,codex  (which tools to show)
  menubar.style   meter | number
  menubar.metric  ` + "limit_5h | limit_weekly | cost | tokens" + `
  menubar.limits  show | hide  (SwiftBar: the 5h / weekly rows and controls; hide
                  them for Bedrock / Vertex / API-key backends without windows)
  menubar.history show | hide  (SwiftBar: the last-7-days rows; hide also skips
                  computing them)
  limits.display  remaining | used  (what 5h / weekly percentages show)
  notify.thresholds  comma-separated "% left" values, e.g. 50,30,10 (SwiftBar
                  notifies when a 5h / weekly window drops to one; empty = off)
`

func runConfig(args []string) int {
	sub := "show"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "show":
		// show and path take no argument: one left over used to be dropped
		// with exit 0, unlike the other commands people type (#441, #499).
		if len(args) > 0 {
			fmt.Fprint(os.Stderr, configUsage)
			return 2
		}
		c, err := config.LoadStrict()
		if err != nil {
			fmt.Fprintln(os.Stderr, "tacho: invalid config, showing defaults:", err)
		}
		b, _ := json.MarshalIndent(c, "", "  ")
		fmt.Println(string(b))
		if err != nil {
			return 1
		}
		// Values no renderer understands are kept in the JSON as written;
		// say what tacho does with them instead (#230).
		for _, w := range c.Warnings() {
			fmt.Fprintln(os.Stderr, "tacho: config warning:", w)
		}
		return 0
	case "path":
		if len(args) > 0 {
			fmt.Fprint(os.Stderr, configUsage)
			return 2
		}
		fmt.Println(config.Path())
		return 0
	case "set":
		if len(args) != 2 {
			fmt.Fprint(os.Stderr, configUsage)
			return 2
		}
		return configSet(args[0], args[1])
	case "toggle-tool":
		if len(args) != 1 {
			fmt.Fprint(os.Stderr, configUsage)
			return 2
		}
		return configToggleTool(args[0])
	case "statusline-preset":
		// One preset name, or --list / -l, or nothing (the list): a name
		// with more after it (`moon --list`) would otherwise write the
		// preset and drop the rest (#441).
		if len(args) > 1 {
			fmt.Fprint(os.Stderr, configUsage)
			return 2
		}
		return configStatuslinePreset(args)
	default:
		fmt.Fprint(os.Stderr, configUsage)
		return 2
	}
}

// configToggleTool adds or removes a tool, keeping canonical order.
func configToggleTool(name string) int {
	if !config.ValidTool(name) {
		fmt.Fprintf(os.Stderr, "tacho: unknown tool %q\n", name)
		return 2
	}
	err := config.Update(lockConfig, func(c *config.Config) error {
		enabled := map[string]bool{}
		for _, t := range c.Tools {
			enabled[t] = true
		}
		enabled[name] = !enabled[name]
		// Non-nil empty slice so an all-off selection persists as "tools": [] (an
		// explicit "show nothing"), not "tools": null (which reloads as defaults).
		c.Tools = []string{}
		for _, t := range []string{schema.ToolClaudeCode, schema.ToolCodex} {
			if enabled[t] {
				c.Tools = append(c.Tools, t)
			}
		}
		return nil
	})
	return configUpdateExit(err, 0)
}

// lockConfig locks the config file config.Update is about to rewrite.
func lockConfig() (func(), error) { return cache.LockConfig(config.Path()) }

// errConfigRefused stops a config.Update whose edit was refused, and already
// reported, with the exit code alongside.
var errConfigRefused = errors.New("config edit refused")

// configUpdateExit reports a config.Update's error and maps it to the exit
// code: refused's code for a refused edit, 1 when the config can't be read
// or saved (the lock not held in time included).
func configUpdateExit(err error, refused int) int {
	var loadErr *config.LoadError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errConfigRefused):
		return refused
	case errors.As(err, &loadErr):
		fmt.Fprintln(os.Stderr, "tacho: refusing to overwrite an unreadable config, fix or remove it first:", loadErr.Err)
		return 1
	default:
		fmt.Fprintln(os.Stderr, "tacho:", err)
		return 1
	}
}

// configStatuslinePreset lists the preset catalog or writes a chosen preset to
// ~/.config/tachograph/statusline.tmpl so `tacho statusline` picks it up.
func configStatuslinePreset(args []string) int {
	if len(args) == 0 || args[0] == "--list" || args[0] == "-l" {
		for _, p := range render.Presets {
			fmt.Printf("%-9s %s\n", p.Name, p.Desc)
			fmt.Printf("          %s\n", p.Template)
		}
		return 0
	}
	name := args[0]
	tmpl, ok := render.PresetTemplate(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "tacho: unknown preset %q (want one of: %s)\n", name, strings.Join(render.PresetNames(), ", "))
		return 2
	}
	dir := config.Dir()
	if dir == "" {
		fmt.Fprintln(os.Stderr, "tacho: cannot locate the config directory")
		return 1
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "tacho:", err)
		return 1
	}
	// Replaced through a temp file, like config.json, so a statusline
	// reading it meanwhile never sees it empty, and a failed write leaves the
	// old template (#440). A linked template is written through the link.
	path := filepath.Join(dir, "statusline.tmpl")
	if err := atomicfile.WriteThrough(path, []byte(tmpl+"\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "tacho:", err)
		return 1
	}
	fmt.Println("Wrote preset " + name + " to " + path)
	fmt.Println(tmpl)
	return 0
}

// configSet sets one key under the config file's lock (config.Update, #439).
func configSet(key, val string) int {
	code := 0
	err := config.Update(lockConfig, func(c *config.Config) error {
		if code = setConfigValue(c, key, val); code != 0 {
			return errConfigRefused
		}
		return nil
	})
	return configUpdateExit(err, code)
}

// setConfigValue applies one `config set` to c: 0, or the exit code after
// reporting a key or value it refuses.
func setConfigValue(c *config.Config, key, val string) int {
	switch key {
	case "tools":
		tools := []string{} // non-nil so an empty selection persists as [] (not null → defaults)
		for _, t := range strings.Split(val, ",") {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			if !config.ValidTool(t) {
				fmt.Fprintf(os.Stderr, "tacho: unknown tool %q (want claude-code or codex)\n", t)
				return 2
			}
			tools = append(tools, t)
		}
		c.Tools = config.NormalizeTools(tools)
	case "menubar.style":
		if !config.ValidStyle(val) {
			fmt.Fprintf(os.Stderr, "tacho: invalid style %q (want meter or number)\n", val)
			return 2
		}
		c.Menubar.Style = val
	case "menubar.metric":
		if !render.ValidMenubarMetric(val) {
			fmt.Fprintf(os.Stderr, "tacho: invalid menu bar metric %q (want one of: %s)\n", val, strings.Join(render.MenubarMetrics, ", "))
			return 2
		}
		c.Menubar.Metric = val
	case "menubar.limits":
		if !config.ValidVisibility(val) {
			fmt.Fprintf(os.Stderr, "tacho: invalid menubar.limits %q (want show or hide)\n", val)
			return 2
		}
		c.Menubar.Limits = val
	case "menubar.history":
		if !config.ValidVisibility(val) {
			fmt.Fprintf(os.Stderr, "tacho: invalid menubar.history %q (want show or hide)\n", val)
			return 2
		}
		c.Menubar.History = val
	case "limits.display":
		if !render.ValidLimitDisplay(val) {
			fmt.Fprintf(os.Stderr, "tacho: invalid limits display %q (want remaining or used)\n", val)
			return 2
		}
		c.Limits.Display = val
	case "notify.thresholds":
		thresholds := []int{} // non-nil so "off" persists as [] rather than null
		for _, f := range strings.Split(val, ",") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			n, err := strconv.Atoi(f)
			if err != nil || !config.ValidThreshold(n) {
				fmt.Fprintf(os.Stderr, "tacho: invalid threshold %q (want whole percentages from 1 to 99, e.g. 50,30,10)\n", f)
				return 2
			}
			thresholds = append(thresholds, n)
		}
		c.Notify.Thresholds = config.NormalizeThresholds(thresholds)
	default:
		fmt.Fprintf(os.Stderr, "tacho: unknown key %q\n", key)
		fmt.Fprint(os.Stderr, configUsage)
		return 2
	}
	return 0
}

// appearanceDark decides the logo/track ink for the colored menu bar gauge.
// The menu bar's light/dark look follows the wallpaper, not the Light/Dark
// mode setting, and there's no reliable CLI signal for it — so where SwiftBar
// can't pick the image itself (picksImage) we default to a dark menu bar
// (white ink), which is correct for Dark mode and for the common case of a
// wallpaper-tinted bar. Users with a light menu bar set TACHO_APPEARANCE=light
// there.
func appearanceDark() bool {
	return os.Getenv("TACHO_APPEARANCE") != "light"
}

// picksImage reports whether a SwiftBar of this version (SWIFTBAR_VERSION)
// picks the image for a light or a dark menu bar by the look its own item has.
// It does from 2.1.1 on. 2.0 goes by the look of a new item instead, and 1.4
// knows of one image only, so an older version, or one that can't be told,
// gets a single image (#614).
func picksImage(version string) bool {
	release, _, pre := strings.Cut(version, "-")
	parts := strings.Split(release, ".")
	got := make([]uint64, 3)
	if len(parts) > len(got) {
		return false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64) // no sign, unlike Atoi
		if err != nil {
			return false
		}
		got[i] = n
	}
	c := slices.Compare(got, []uint64{2, 1, 1})
	return c > 0 || c == 0 && !pre
}

// systemDark reports macOS dark mode. Unlike the menu bar (which follows the
// wallpaper), the dropdown menu follows the system appearance, so this is the
// right signal for the dropdown text color. It's a var so tests don't read
// the machine's real preferences.
var systemDark = func() bool {
	out, _ := exec.Command("defaults", "read", "-g", "AppleInterfaceStyle").Output()
	return strings.Contains(string(out), "Dark")
}

func runOnce(args []string) int {
	fs := flag.NewFlagSet("tacho", flag.ContinueOnError)
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	noCache := fs.Bool("no-cache", false, "bypass the TTL cache")
	// A help flag wherever the flag package sees one (`tacho -no-color -h`)
	// prints the full usage on stdout; it used to list only these flags on
	// stderr (#269). Other parse errors keep what flag.ExitOnError did: the
	// message and the flag list on stderr, exit 2.
	var parseOut strings.Builder
	fs.SetOutput(&parseOut)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(usage)
			return 0
		}
		fmt.Fprint(os.Stderr, parseOut.String())
		return 2
	}
	if unexpectedArgs("tacho", fs.Args()) {
		return 2
	}

	now := statusClock()
	cfg := config.Load()
	if !cfg.ShowsATool() {
		noteNoTools()
		return 0
	}
	s := cfg.FilterStatus(core.Status(core.Options{Now: now, Clock: statusClock, NoCache: *noCache}))
	fmt.Println(render.StatusLines(s, now, style(*noColor, cfg)))
	return 0
}

// runDaily prints the per-day table for the last N days ending today. The
// figures are recomputed from the logs on every call — nothing is cached or
// stored — so the table only ever shows what is still on disk (#242).
func runDaily(args []string) int {
	fs := flag.NewFlagSet("daily", flag.ContinueOnError)
	days := fs.Int("days", 30, "number of days to show, ending today (1 to 3660)")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if unexpectedArgs("tacho daily", fs.Args()) {
		return 2
	}
	if *days < 1 {
		fmt.Fprintln(os.Stderr, "tacho: -days must be at least 1")
		return 2
	}
	if *days > maxDailyDays {
		fmt.Fprintf(os.Stderr, "tacho: -days must be at most %d (about 10 years)\n", maxDailyDays)
		return 2
	}

	now := time.Now()
	cfg := config.Load()
	if !cfg.ShowsATool() {
		noteNoTools()
		return 0
	}
	from, to := dailyRange(now, *days)
	h := core.History(core.Options{Now: now}, from, to)
	fmt.Print(render.DailyTable(h.Days, cfg.Tools, h.Tools))
	return 0
}

// maxDailyDays is the most days `tacho daily -days` accepts, about ten years:
// neither Claude Code nor Codex is that old, so no log is left out. The days are
// worked out one by one and the table is printed at the end, so a mistyped
// number in the millions used to show nothing until it was stopped (#608).
const maxDailyDays = 3660

// dailyRange is the window of the last days local days ending today, from
// the first one's start to tomorrow's, counted back from today so today is
// always in it (#346).
func dailyRange(now time.Time, days int) (from, to time.Time) {
	return daily.DayStartFrom(now, -(days - 1)), daily.DayStartFrom(now, 1)
}

func runWatch(args []string) int {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	interval := fs.Int("n", 5, "refresh interval in seconds (1 to 86400; less is taken as 1)")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if unexpectedArgs("tacho watch", fs.Args()) {
		return 2
	}
	every, err := watchInterval(*interval)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tacho:", err)
		return 2
	}

	for {
		drawWatch(every, *noColor)
		time.Sleep(every)
	}
}

// drawWatch draws one refresh of `tacho watch`.
func drawWatch(every time.Duration, noColor bool) {
	now := time.Now()
	s, cfg := watchStatus(now, time.Now)
	// Clear screen and home the cursor between refreshes.
	fmt.Print("\x1b[H\x1b[2J")
	fmt.Printf("tachograph  %s  (every %ds, ctrl-c to quit)\n\n", now.Format("15:04:05"), int(every/time.Second))
	if !cfg.ShowsATool() {
		noteNoTools() // again on every refresh: the screen was just cleared
		return
	}
	fmt.Println(render.StatusLines(s, now, style(noColor, cfg)))
}

// noteNoTools says why a view is empty when the tools setting leaves nothing to
// show, as the SwiftBar Settings do with both tools unchecked, and how to undo
// it (#613).
func noteNoTools() {
	fmt.Fprintf(os.Stderr, "tacho: nothing to show — the tools setting names neither %s nor %s; `tacho config set tools %[1]s,%[2]s` shows both\n", schema.ToolClaudeCode, schema.ToolCodex)
}

// maxWatchInterval is the longest `tacho watch -n` accepts, in seconds.
const maxWatchInterval = 24 * 60 * 60

// watchInterval is the refresh interval for `-n sec`: at least a second, and
// an error past a day, which is most likely a mistyped value. Far past it,
// the seconds would overflow time.Duration into a negative sleep that redraws
// without pause (#415).
func watchInterval(sec int) (time.Duration, error) {
	if sec > maxWatchInterval {
		return 0, fmt.Errorf("-n must be at most %d (24 hours)", maxWatchInterval)
	}
	return time.Duration(max(sec, 1)) * time.Second, nil
}

// watchStatus reloads the config each tick, so a display setting changed
// elsewhere (dropdown, `tacho config set`) applies without a restart.
func watchStatus(now time.Time, clock func() time.Time) (schema.Status, config.Config) {
	cfg := config.Load()
	s := core.Status(core.Options{Now: now, Clock: clock, NoCache: true, SkipDailyTotals: true})
	return cfg.FilterStatus(s), cfg
}

// runStatusline is the R1 renderer: it consumes the session JSON Claude
// Code pipes in, snapshots it so other renderers can reuse the rate limits
// (the piggyback design from issue #4), and prints one templated line.
func runStatusline(args []string) int {
	return runStatuslineWithIO(args, os.Stdin, os.Stdout, time.Now)
}

func runStatuslineWithIO(args []string, stdin io.Reader, stdout io.Writer, clock func() time.Time) int {
	now := clock()
	fs := flag.NewFlagSet("statusline", flag.ContinueOnError)
	tmplFlag := fs.String("template", "", "override the statusline template")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	ignoredArgs("tacho statusline", fs.Args())

	input, _ := io.ReadAll(stdin)
	tmpl := *tmplFlag
	if tmpl == "" {
		tmpl = loadTemplate()
	}
	s := core.Statusline(core.Options{Now: now, Clock: clock}, input, core.StatuslineNeeds{
		SessionTree: render.ShowsSessionTree(tmpl),
		DailyTotals: render.ShowsDailyTotals(tmpl),
	})
	cfg := config.Load()
	fmt.Fprintln(stdout, render.Template(tmpl, s, now, style(*noColor, cfg)))
	return 0
}

// loadTemplate reads statusline.tmpl from the config directory (config.Dir,
// where `tacho config statusline-preset` writes it), falling back to the
// built-in default.
func loadTemplate() string {
	if dir := config.Dir(); dir != "" {
		if t, err := readTemplate(dir); err == nil && t != "" {
			return t
		}
	}
	return render.DefaultTemplate
}

// readTemplate is the template in dir's statusline.tmpl, or "" when no line of it
// is one. doctor reads the file with it too, so it reports what the statusline
// does with it (#626).
func readTemplate(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "statusline.tmpl"))
	if err != nil {
		return "", err
	}
	return render.FirstTemplateLine(string(b)), nil
}

// statusClock is the time `tacho status`, the bare `tacho`, a SwiftBar tick, and
// `tacho doctor` read their status at, and the clock that goes on while they do
// (core.Options.Clock); tests fix it, so the status cache they write is the
// day's when it is read (#552).
var statusClock = time.Now

func runStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "emit the unified schema JSON")
	noCache := fs.Bool("no-cache", false, "bypass the TTL cache")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if unexpectedArgs("tacho status", fs.Args()) {
		return 2
	}

	if !*jsonOut {
		fmt.Fprintln(os.Stderr, "tacho status: use --json (or run bare `tacho` for the compact view)")
		return 2
	}
	s := core.Status(core.Options{Now: statusClock(), Clock: statusClock, NoCache: *noCache})
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		fmt.Fprintln(os.Stderr, "tacho:", err)
		return 1
	}
	return 0
}
