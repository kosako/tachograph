# tachograph

[日本語](README.md) | English

[![npm](https://img.shields.io/npm/v/tachograph)](https://www.npmjs.com/package/tachograph)
[![release](https://img.shields.io/github/v/release/kosako/tachograph)](https://github.com/kosako/tachograph/releases)
[![license](https://img.shields.io/github/license/kosako/tachograph)](LICENSE)

> A compact instrument cluster for your coding agents.

`tacho` shows, at a glance, what your AI coding agents are doing and how much
headroom you have left:

- current model per session
- rate-limit headroom (what's left of the 5-hour / weekly windows) and reset times
- context-window usage
- estimated cost / tokens (current session and today's total; `tacho daily`
  lists them per day)

Supported agents: **Claude Code** and **Codex CLI**.

## Quick start

```sh
npm install -g --allow-scripts=tachograph tachograph
```

The next command sets up Claude Code's `statusLine`. If you only use Codex,
skip both the setup and the restart and go straight to `tacho`.

```sh
tacho setup claude --write
```

Restart Claude Code. If you're on a subscription plan, you'll see Claude's
rate-limit headroom once it replies to your first message.

```sh
tacho
```

## Why "tachograph"?

A tachograph is the legally mandated instrument in trucks that records driving
time, mandatory rest periods, and when the driver may resume. That is exactly
what this tool does for coding agents: it tracks how much of your rate-limit
window you have burned, when it resets, and what is currently running.

## Design principles

1. **An instrument, not an observability platform.** No log accumulation, no
   dashboards. Optimized for the quick glance (the exceptions are today's cost /
   token totals and two per-day listings recomputed from the existing logs:
   `tacho daily` and SwiftBar's last-7-days rows. tacho itself stores no
   history; the `daily-history.json` behind the SwiftBar rows is a derived
   cache that can be rebuilt from the logs).
2. **Collectors and renderers are separate.** The core emits a single unified
   JSON schema (`tacho status --json`); display targets are pluggable.
3. **No resident daemon.** On-demand collection with a file cache.
4. **Thin by design.** Reads the data your agents already write to disk.

## Install

The easiest way is **npm** (no Go required; it downloads the prebuilt binary
for your platform and puts `tacho` on your PATH automatically):

```sh
npm install -g --allow-scripts=tachograph tachograph
```

It fetches the matching binary (macOS / Linux / Windows on x64 or arm64) from
the GitHub release in its postinstall step. `--allow-scripts=tachograph` allows
that step to run: since npm 12, a postinstall that isn't allowed is skipped, so
without the option npm reports success but installs no binary, and `tacho`
doesn't run.

Behind a proxy, set the environment variables `HTTPS_PROXY` and
`NODE_USE_ENV_PROXY=1` for `npm install` ([example](npm/README.md)).
Setting only `https-proxy` in `.npmrc` isn't enough to download the binary.
`NODE_USE_ENV_PROXY` requires Node.js 22.x (starting with 22.21.0) or 24+.
On older versions, install manually from GitHub Releases as shown below.

If no prebuilt binary fits your platform, or you prefer Go, use `go install`:

```sh
go install github.com/kosako/tachograph/cmd/tacho@latest
```

If you use neither npm nor Go, download the archive for your platform
(`tachograph_<os>_<arch>.tar.gz`, `.zip` on Windows) from
[GitHub Releases](https://github.com/kosako/tachograph/releases) and put the
`tacho` binary somewhere on your PATH.

### Put it on your PATH (go install only)

> Not needed when installed via npm — `tacho` is already on your PATH.

`go install` drops the binary in `$(go env GOPATH)/bin` (`~/go/bin` by
default), or in `GOBIN` when that is set (version managers such as mise may
set it; if `go env GOBIN` prints a path, read `$(go env GOPATH)/bin` below as
that directory). If that directory isn't on your PATH you can't run `tacho`
(and Claude Code's statusLine can't launch it — it fails silently).

```sh
command -v tacho            # prints a path if it's on PATH; nothing means it isn't
go env GOPATH               # where it landed (install dir is /bin under this)
```

If it isn't on your PATH, add it in your shell config:

```sh
# zsh (macOS default)
echo 'export PATH="$(go env GOPATH)/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc
# for bash, append the same line to ~/.bashrc / ~/.bash_profile
```

If you'd rather not touch your PATH, call `tacho` by absolute path (e.g.
`~/go/bin/tacho`) — including in the Claude Code settings below. `tacho
setup claude` prints a snippet with the correct absolute path baked in.

### Updating

If you installed via **npm**, reinstall to pull the latest version. It
overwrites the same location, so your statusLine / SwiftBar config keeps
working unchanged (after switching Node versions the location changes, so
re-run `tacho setup claude --write`, and `tacho setup swiftbar --write` too if
you installed the SwiftBar plugin with it):

```sh
npm install -g --allow-scripts=tachograph tachograph@latest
tacho version    # check the current version (also shown at the top of tacho doctor)
```

If you installed via `go install`, re-run the same command (it overwrites the
same path under `$GOPATH/bin`):

```sh
go install github.com/kosako/tachograph/cmd/tacho@latest
```

To pin a specific version, use `tachograph@0.11.5` with npm or a tag like
`@v0.11.5` with go. `tacho version` reports the version embedded at install time
(the tag) — an untagged local build shows a commit-based pseudo-version.

### Uninstall

Follow these steps in order so Claude Code and SwiftBar don't try to run
`tacho` after you've removed it.

1. In Claude Code's `~/.claude/settings.json` (or `settings.json` under
   `CLAUDE_CONFIG_DIR` if set), remove only the `statusLine` entry that calls
   `tacho`. To restore your previous `statusLine`, copy just that entry from
   `settings.json.bak` in the same folder. The backup contains all your
   settings from just before tacho first wrote the file. Restoring the
   entire file would erase any settings you added since then. If running
   `tacho setup claude --write` again left more backups
   (`settings.json.<time>.bak`), copy from the one that holds the
   `statusLine` you want back.
2. If you use SwiftBar, delete `tacho.30s.sh` from your plugin folder (or
   the file under its new name if you renamed it).
3. If you also want to remove your settings, run `tacho config path` first
   and note the path to `config.json`. Then remove tacho according to how
   you installed it.
   - For npm, run `npm uninstall -g tachograph`.
   - For `go install`, delete `tacho` from `$(go env GOPATH)/bin` (default
     `~/go/bin`). If `go env GOBIN` prints a path, use that directory instead.
   - For an archive, delete the `tacho` binary from wherever you put it.
4. Optionally, check the contents of the config and cache directories and
   delete them if you no longer need them.
   - The config directory contains the `config.json` file from step 3.
     Along with your settings and templates, it may contain SwiftBar plugin
     backups (`swiftbar-plugin.bak` and `swiftbar-plugin.<timestamp>.bak`).
   - The cache directory depends on your OS.
     - macOS: `~/Library/Caches/tachograph`
     - Linux: `~/.cache/tachograph` (or `$XDG_CACHE_HOME/tachograph` if
       `XDG_CACHE_HOME` is set)
     - Windows: `%LocalAppData%\tachograph`

## Usage

```sh
tacho                  # one-shot compact status, one line per agent (cached for 30 s; --no-cache to bypass)
tacho watch -n 5       # refresh continuously
tacho status --json    # unified schema JSON (see docs/schema.md)
tacho daily -days 30   # per-day estimated cost / tokens (default 30 days, recomputed from the logs)
tacho statusline       # Claude Code statusLine adapter (reads stdin JSON)
tacho setup claude     # print/install the Claude Code statusLine config (--write)
tacho setup swiftbar   # print/install the SwiftBar plugin (--write)
tacho doctor           # diagnose install path, data sources, cache, integrations (and names or values the config files get wrong)
tacho version          # print the installed version (also tacho --version)
tacho config show|set  # show / change settings (~/.config/tachograph/config.json; show also warns about unknown names and values; statusline-preset and more below)
tacho help             # list the commands (also tacho -h / --help)
```

```
claude Fable 5              ctx 32%  5h ███░░░░░ 37% ↻10:30  wk █████░░░ 68% ↻17:00
codex  gpt-5.5        ⚠6h   ctx 13%  5h --%  wk ░░░░░░░░  2% ↻06/17
```

`⚠6h` marks stale data with its age, and the whole line is dimmed — a stale
value is the headroom as last observed; it does not reflect a reset since then
(which raises it) or consumption elsewhere (which lowers it).
The threshold is per tool: Claude is 60 minutes (about an hour); Codex is 5
hours, since it has no live feed and its limit windows stay valid for hours.
A line is also stale, with a bare `⚠`, when the only logs are dated in the
future, written while the clock ran ahead.
On a line that isn't stale, a 5h / weekly window observed longer ago than that
threshold is dimmed on its own and shows its age (e.g. `⚠3h`); on a stale
line the mark at its head covers it. A window whose reset time has passed
shows `--%`: its value belongs to a cycle that has ended, and the current
cycle's use is unknown until the next observation.
When no rate-limit windows are known, the line falls back to session tokens
and, when known, estimated cost — on a backend without them (e.g. Claude Code
on Bedrock), and also for Claude on a subscription until its limits arrive.
Claude's rate limits and context % only come through the statusLine, so while
the statusLine hasn't run in Claude Code in the last 30 days (e.g. before you
set it up), the Claude line shows just the session tokens counted from the
transcript, with `ctx --%`. Set it up with `tacho setup claude` (below). Once
the last response with usage data in the transcript is more than 60 minutes
old, the line is stale and shows no session tokens either.

### Claude Code status line

The easiest way is to let tacho do it:

```sh
tacho setup claude --write   # merge into ~/.claude/settings.json (sets only statusLine's type and command, keeps the rest; backs up as described below)
tacho setup claude           # just print the snippet to paste (no file edits)
```

In a `statusLine` you already have, `--write` sets only `type` and `command`;
its other fields, such as `padding` and `refreshInterval`, stay as they are.
Arguments you added to `command`, or a script of your own there, are not
carried over.

A non-empty `settings.json` is first backed up to `settings.json.bak`, which
later runs never overwrite; one whose `statusLine` is already in the form tacho
writes needs no such backup, and gets none. When a later run replaces a
`statusLine` that isn't in that form (arguments added to `command`, another
program, a relative path, and so on), or drops one of two entries of the same
name, it first keeps `settings.json` as it was, and prints where that is: in
`settings.json.bak` if there is none yet, and in
`settings.json.<UTC YYYYmmddTHHMMSSZ>.bak` in the same folder if there is one
with other content. Copy your arguments back from there. No new backup is made
when only tacho's path changes, or when `settings.json.bak` already holds the
same content. If the backup can't be written, or a file by that name exists,
`--write` stops without touching `settings.json`.

When `--write` replaces a non-empty `settings.json` and its backup
`settings.json.bak` isn't a regular file (a symlink, wherever it points, or a
directory), it stops without touching `settings.json`: a
link meant as the backup that points at `settings.json` itself would keep
nothing of the original. Move it aside and run it again. It also stops when
`settings.json` is itself a link to `settings.json.bak`, which writing would
overwrite.

It uses a bare `tacho statusline` when the `tacho` on your PATH is this very
binary, or bakes in the resolved absolute path otherwise (not on PATH, or a
different install shadows it). An npm install also gets the real binary's
absolute path, so the status line doesn't start Node on every refresh; that
path sits under your Node version's directory, so re-run
`tacho setup claude --write` after switching Node versions or reinstalling
(`tacho doctor` warns when the status line points at a different tacho). To
edit by hand, add to
`~/.claude/settings.json` (or `settings.json` under `CLAUDE_CONFIG_DIR` if you
set it — `--write` targets the same file):

```json
{
  "statusLine": {
    "type": "command",
    "command": "tacho statusline",
    "padding": 0
  }
}
```

If something isn't working, `tacho doctor` reports the real binary path, PATH
status, config files, data-source freshness, cache state, SwiftBar
integration, each tool's current collection state (ok / stale / an error with
a hint), the models used today with their price table rows, and whether the
statusLine is configured.

Claude Code pipes its session JSON (model, context, rate limits) to
`tacho statusline`, which prints one line combining it with Codex usage.
As a side effect it saves the Claude rate limits to a snapshot, so bare
`tacho` / `tacho watch` in other terminals can show them too (kept as a
last-known value for up to 30 days, shown as stale after 60 minutes; ctx and
the session's tokens / cost describe the session used last (the one with the
latest response or start), so they turn into `--` once stale. With several
sessions open, an idle one redrawing its status line doesn't replace them until
then). While you use Claude outside the status line (IDE, desktop, `claude -p`),
the snapshot is still shown until it goes stale; after that a fresher transcript
supplies the model and session instead, and if both are a subscription's, the
limit windows that haven't reset yet are carried over. When `ANTHROPIC_API_KEY`
is the only sign of the provider and no limit windows were received, nothing is
saved while the input's `context_window` has no `current_usage` (or a null one),
as before the session's first response or right after a `/compact`: whether it is
a subscription's can't be told yet (`backend` in [docs/schema.md](docs/schema.md)
has the details).
The snapshot (and the 30-second cache) is tied to the config directories
(`CLAUDE_CONFIG_DIR` / `CODEX_HOME`, `~/.claude` / `~/.codex` by default) it was
observed from; a tacho run against other directories does not use it.

**Current limitation (freshness of Claude's limits, #331)**: the only Claude
5h / weekly figures tacho can read are the ones Claude Code passes to the
statusLine — what Claude Code received with its API responses. So they don't
update while Claude Code on this Mac isn't calling the API, and use on
Claude.ai, in the desktop app's chat, or on another machine shows up only once
Claude Code on this Mac calls the API again. Even in use they can lag behind
the official figures (Claude Code's `/usage`, the desktop app's settings): in
one case a one-point gap lasted about 20 minutes. Old readings get the `⚠` in
SwiftBar.

### Customizing the status line

Put a one-line template in `~/.config/tachograph/statusline.tmpl` (or pass the
template string itself, not a file path, with
`tacho statusline --template '…'`).

#### Presets (start here)

Pick a **preset** that matches what you want, no placeholder assembly required:

```sh
tacho config statusline-preset --list   # list presets (name, description, template)
tacho config statusline-preset moon      # pick one; writes statusline.tmpl (replacing any existing one)
```

| Preset | For | Example |
|---|---|---|
| `bar` | default — context + rate limits (a gauge for the shortest window), plus Codex's | `Fable 5 ctx 8% · 5h █░░░░░ 24% ↻02:00 · wk 41% · codex 5h 24% wk 41%` |
| `minimal` | model + rate-limit percentages only | `Fable 5 5h 24% · wk 41%` |
| `dial` | compact single-char dials (`○◔◑◕●`) | `Fable 5 ctx 8% · 5h ◔ 24% ↻02:00 · wk ◑ · codex 5h ◔ wk ◑` |
| `moon` | moon-phase dials (`🌑🌒🌓🌔🌕`) | `Fable 5 5h 🌒 24% · wk 🌓 · codex 5h 🌒 wk 🌓` |
| `cost` | model + context + the shortest rate limit + this session's tokens/cost | `Fable 5 ctx 8% · 5h 24% · 989k $0.05` |
| `cwd` | working dir + model + context + the shortest rate limit's gauge | `myproj · Fable 5 ctx 8% · 5h █░░░░░ 24%` |

Every preset shows only the windows the tool reports; the examples are for both
5h and weekly. With weekly alone, `minimal` reads `Fable 5 wk 41%`, and 5h shows
up again once the tool reports it. A `statusline.tmpl` written by an earlier
version is left as it is; pick the preset again with
`tacho config statusline-preset` to get the new form.

To hand-roll one, copy [`contrib/statusline.tmpl.example`](contrib/statusline.tmpl.example)
to `~/.config/tachograph/statusline.tmpl` and uncomment the line you want
(lines starting with `#` and blank lines are ignored; the first usable line
becomes the template).

#### Placeholders

Placeholders are `{tool.field}` with `tool` = `claude` | `codex`:

| field | renders |
|---|---|
| `model` | model display name (`Fable 5`, `gpt-5.5`) |
| `effort` | reasoning effort, `⚡xhi ` (`low`/`med`/`high`/`xhi`/`max`, marker + trailing space; Claude only, empty when the model doesn't support it) |
| `ctx` | Context usage, e.g. `8%`. In local sessions with auto-compact enabled, Claude Code 2.1.336 and later report input tokens as a percentage of the auto-compact window (with auto-compact off or on older versions, the denominator is `context_window_size`). For Codex, tacho divides the latest turn's input and output tokens by the model's context window size, so the percentage can differ slightly from Codex's own calculation. |
| `5h.pct` / `wk.pct` | rate-limit **headroom** (percent left) for the 5-hour / weekly window, `76%`; usage with `limits.display: used` |
| `5h.bar:8` / `wk.bar:8` | headroom gauge of the given width (8 when `:width` is omitted; drains as you use it; fills with `used`; with no data it keeps its width as a broken line, `┄┄┄┄┄┄┄┄`, distinct from the empty `░░░░░░░░` of 0% left), `██████░░` |
| `5h.dial` / `wk.dial` | single-character headroom dial, `○◔◑◕●` (● = all left, or used up with `used`; `◌` when no data) |
| `5h.moon` / `wk.moon` | larger moon-phase headroom dial, `🌑🌒🌓🌔🌕` (🌕 = all left, or used up with `used`; emoji, so not colored; `◌` when no data) |
| `5h.resets` / `wk.resets` | reset time, `↻02:00` (within the next 24 hours) or `↻06/15` (otherwise) |
| `limits` / `limits.first` / `limits.rest` | only the windows the tool reports, shortest first, each under its name, `5h 76% wk 59%` (see "Only the windows there are" below) |
| `tokens` / `tokens.session` | **current session** tokens, `989k` (for Claude, including that session's subagents / workflows) |
| `tokens.session.today` | **current session, today only** tokens (Claude only), `68k` |
| `tokens.all` | **today's all-session total** tokens, `12.7M/d` (`/d`=daily total) |
| `cost` / `cost.session` | **current session** estimated cost, `$0.05` (Claude: the estimate Claude Code passes to the status line; Codex: tacho's price-table estimate, pricing the session's cumulative tokens at the current model's rate) |
| `cost.session.today` | **current session, today only** estimated cost (Claude only), `$1.84` |
| `cost.all` | **today's all-session** estimated cost (price-table based, approximate), `$1.20/d` |
| `plan` | plan name (`prolite`, …; from Codex's `rate_limits.plan_type`, so always `--` for Claude) |
| `credits` | credit balance (the `balance` in Codex's `rate_limits.credits`; `--` for Claude, plans without credits, and unlimited credits), `23.5` |
| `cwd` | session working directory (basename) |
| `stale` | `⚠1h ` (marker + data age) when older than 60 minutes, else empty (Codex has no live feed and its limit windows stay valid for hours, so it goes stale after 5 hours; in the status line Claude's data comes fresh from Claude Code on every call, so `{claude.stale}` is normally empty) |
| `age` | age of the data, `42s` / `5m` / `1h` / `3d` |

A name in lowercase letters, digits, and dots that tacho doesn't know, such as
`{claude.week.pct}`, reads `--`, as one without data does; `tacho doctor` points
out such names in `statusline.tmpl`. One with an uppercase letter or a `_` isn't
taken for a placeholder: it is shown as written, and `tacho doctor` leaves it at
that.

Only the windows there are: `5h.pct` and `wk.pct` read `--` while the tool
doesn't report that window. `limits` leaves such a window out, and shows it
again once the tool reports it.

| Placeholder | Both windows | Weekly only | No window |
|---|---|---|---|
| `{claude.limits}` | `5h 76% wk 59%` | `wk 59%` | `--` |
| `{claude.limits.bar.pct:4}` | `5h ███░ 76% wk ██░░ 59%` | `wk ██░░ 59%` | `--` |
| `{claude.limits.first}` (the shortest one) | `5h 76%` | `wk 59%` | `--` |
| `{claude.limits.rest}` (the others) | ` · wk 59%` | (empty) | (empty) |

- Append `pct` / `bar` / `dial` / `moon` / `resets`, joined by `.`, to show
  those of each window in that order (e.g. `{claude.limits.dial.pct.resets}`);
  `pct` is the default. `:width` applies to `bar`.
- `limits.rest` puts ` · ` before each window, so write it right after what
  precedes it, as in `{claude.limits.first.bar.pct:6}{claude.limits.rest}`.
- A window with no value, or whose reset time has passed, reads just its name
  and `--`, as in `5h --`.
- In the status line, Claude's windows include the ones an earlier call
  received: one Claude Code no longer sends stays, with its last value, until
  its reset time, as long as both the session and the saved values are a
  subscription's.

Every `tokens` scope counts **billable tokens** (input + cache writes + cache
reads + output), the same denominator as `cost` (since v0.5.0; before that,
`tokens.all` / `tokens.session.today` counted "new" tokens without cache reads).
`*.session.today` is Claude only — tacho doesn't compute the current
session's today-only share for Codex, so it renders `--`.

In the status line, `*.session.today` is counted on every draw, while
`tokens.all` / `cost.all` come from the cache it shares with SwiftBar and
`tacho`, which is reused for up to 30 seconds after it is saved. While
nothing happens, Claude Code seldom redraws the status line (it does when a
limit resets or the prompt cache expires, for example), so those values stay on
screen until the next draw. With both in one template, the session's share of
today can therefore read higher than the all-session total. `daily` in
`tacho status --json --no-cache` is the up-to-date total.

Missing values render as `--`. So does a 5h / weekly window whose reset time
has passed (its value belongs to a cycle that has ended): its percentage and
reset time read `--`, its gauges and dials show no data. An old reading — the
window was observed longer ago than the tool's stale threshold, or the tool's
row is stale — is dimmed and carries one `⚠` per window (e.g. `41%⚠`): after
the window's first percentage in the template, or after its first gauge or
dial when the template shows no percentage for it. On a stale row whose
template shows the tool's `stale` (`{claude.stale}` / `{codex.stale}`), that
mark covers the values: they get no `⚠` and keep their usual usage colors. The 5h / weekly percentages and bars show
**headroom** (percent left) by default while their color still follows usage
(<50% used green, ≥50% yellow, ≥80% red); `tacho config set limits.display used`
switches them to **usage** (the gauges then fill as you use them; colors are
unchanged; `remaining` switches back to the default). `ctx` stays a usage
figure. Disable colors with `--no-color` or `NO_COLOR`.

### macOS menu bar (SwiftBar)

For an always-visible gauge regardless of which agent is running, a
[SwiftBar](https://github.com/swiftbar/SwiftBar) plugin is bundled. The menu
bar shows a tachometer per tool — the logo ringed by a fuel-gauge-style ring
showing the 5-hour headroom by default (the Metric setting below can switch it
to weekly), which drains clockwise as you use it (or fills up, with the usage
display); clicking reveals per-tool details. The ring is colored by usage
(green/yellow/red, gray for an old reading). When the 5h / weekly value shown
is an old reading — the window was observed longer ago than the tool's stale
threshold (Claude 60 minutes / Codex 5 hours), or the tool's row is stale —
the ring turns gray and the number and moon-text displays get a `⚠` (e.g.
`C 8%⚠`). Once the shown window's reset time has passed, its value belongs to
a cycle that has ended: the ring shows no value, the number reads `--`, and
the moon text `◌` (without switching to another window); the window's
dropdown row reads `--` too. In the dropdown, besides each tool's header (`⚠` + age when the row
is stale), a limit window's row whose observation is old is dimmed and shows its
age (e.g. `⚠3h`). The logo and track are
white by default (for Dark mode or a wallpaper-darkened menu bar); set
`TACHO_APPEARANCE=light` if your menu bar is light. Set
`TACHO_SWIFTBAR_TEXT=1` to fall back to the moon-dial text (`C🌔 X🌑`; with the
default headroom display a full moon = all left, with the usage display a full
moon = used up).

| Number display · Headroom | Meter display · Usage |
| --- | --- |
| <img src="assets/screenshots/swiftbar-number.png" alt="SwiftBar number display (headroom) and dropdown" height="720"> | <img src="assets/screenshots/swiftbar-meter.png" alt="SwiftBar meter display (usage) and dropdown" height="720"> |

```sh
brew install swiftbar          # if you don't have it (launch it and pick a plugin folder)
tacho setup swiftbar --write   # put tacho.30s.sh in that plugin folder
```

`tacho setup swiftbar` builds a plugin that runs this tacho by absolute path
(plugins launched by SwiftBar don't see your shell's PATH). With `--write` it
reads the plugin folder from SwiftBar's settings and writes the plugin there;
without it, it just prints the plugin. If the folder already has a tacho
plugin (`tacho.*.sh`), it is replaced under the same name. If the folder has
multiple tacho plugins, `--write` stops without writing; leave only one,
directly in the folder, and run it again. SwiftBar also runs the plugins in
the folders below its plugin folder: with a tacho plugin there, `--write` stops
without writing and names it; move it into the plugin folder itself (a symlink:
make it anew there), or remove it, and run it again. A plugin directly in the
plugin folder and one below it that lead to the same file, with a symlink for
at least one, are a single plugin: that file is replaced, as before. When the
replaced file isn't empty and differs from the new plugin, it is first
saved as `swiftbar-plugin.bak` in the config directory
(the one the CLI settings below use: the directory of the `config.json` that
`tacho config path` prints). On later
runs, no
new backup is made if the replaced plugin matches that backup. Otherwise it
is saved in the same folder as `swiftbar-plugin.<UTC YYYYmmddTHHMMSSZ>.bak`.
Existing backups are never overwritten. When a backup is needed (the
existing plugin isn't empty and differs from the new one) and
`swiftbar-plugin.bak` isn't a regular file (a symlink, wherever it points, or
a directory), `--write` stops before comparing, without touching the plugin;
move it aside and run it again. Run it again after moving
or reinstalling tacho (for an npm install, also after switching Node
versions). `tacho doctor` warns when the tacho the plugin's `exec` line runs
is missing, isn't executable, or is a different install than this one. It
checks only a plugin of the shape tacho writes, and notes so for others: one
that looks tacho up on the PATH (`exec tacho swiftbar`), one with commands
besides `export` lines, or one that exports anything but `PATH`, `TACHO_`
variables, `CLAUDE_CONFIG_DIR`, and `CODEX_HOME`. To install by hand, copy `contrib/tacho.30s.sh` into the plugin
folder and `chmod +x` it — but that script adds only `/opt/homebrew/bin` and
`~/go/bin` to PATH, so it won't find a tacho installed elsewhere (`GOBIN`, an
npm global under nvm / mise, …).

The `30s` in the filename is the refresh interval (rename to change). The
cache also lasts 30 seconds, so if nothing else runs tacho, the values used
for display and notification checks can be up to about 60 seconds old.
The script just execs `tacho swiftbar`, so display changes belong in the tacho
renderer.

Plugins launched by SwiftBar may not see your shell config (e.g.
`~/.zshrc`), so set `TACHO_APPEARANCE` / `TACHO_SWIFTBAR_TEXT` in this file,
before the `exec` line (e.g. `export TACHO_APPEARANCE=light`). If you set
`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, or `TACHO_CONFIG_DIR` in your shell, export
the same values here. If you use `XDG_CONFIG_HOME`, export `TACHO_CONFIG_DIR`
with the full path including `tachograph` instead, since exporting
`XDG_CONFIG_HOME` makes `tacho doctor` skip the plugin check. Re-running
`tacho setup swiftbar --write` drops these settings, so copy them back from
the saved file.

#### Configuring what's shown

The dropdown lists every metric per tool (limit windows / context / cost /
tokens); the menu bar shows the one you select. If a tool doesn't report the
selected 5h / weekly window (e.g. Codex temporarily without a 5h window), the
menu bar shows a window it does report instead (tagged like `X wk85%` in the
number style). The moon-dial text (`TACHO_SWIFTBAR_TEXT=1`) also draws the
selected window and falls back the same way. Likewise, the
dropdown lists only the windows a tool reports, shortest first. A window of
another length than 5h or weekly is named by it, like `720h` (30 days); one
whose length is unknown is named `unknown` and comes last. A window without a
value or past its reset time reads `--`, and a tool reporting no window at all
(e.g. on Bedrock) shows both 5h and weekly as `--`. Once Claude's row has switched to a fresher transcript (see above),
windows past their reset aren't carried over: if only one window is left,
only its row is shown, and if neither is, both read `--`.

Below them, the **last 7 days of cost/tokens** appear one row per day
(`09/17  C $150.76/179M  X $0.13/27k`). The figures are defined exactly like
`tacho daily`, and today's row equals the cost / tokens rows above (both read
`$0.00` / `0` on a day with no usage yet); they differ only when today's total
is unknown and the rows above fall back to the current session's value. A tool
whose logs aren't there (one you haven't used) counts as `$0.00` / `0` on every
day, so the totals below still show when you use only one of the tools. Each
tool's three costliest days are shown in blue so the heavy days stand out
(days with a zero or unknown cost don't compete). The last row
(`7日計  C $812.40  X $31.07  計 $843.47`) totals each tool's cost over those
days and, when more than one tool is shown, all of them (`計`). A total reads
`--` when any of its days is unknown or has tokens but an unknown cost — the
same rule as the `tacho daily` total row. Tokens are not totalled. Earlier days are computed
only when the cache lacks them — normally just yesterday, after midnight; the
6 days up to yesterday at once on the first run or when the cache is rebuilt —
and kept in `daily-history.json` in the cache directory (`tacho doctor`
prints where); anything older than 7 days is dropped. For 10 minutes after
midnight, yesterday is recomputed on every refresh and not cached. That picks
up logs still being written. A day left unknown because its logs couldn't be
read is retried hourly. The retry computes that day through yesterday at once.
It is a derived cache
that can always be rebuilt from the logs: it is rebuilt when the tacho binary
(version), `pricing.json`, or the config directories it reads
(`CLAUDE_CONFIG_DIR` / `CODEX_HOME`) change, days whose midnights move with a
change of timezone are recomputed, and it can be deleted freely (the next
refresh recreates it).

The **Settings** submenu at the bottom picks values from a list (the current
choice is check-marked):

- **Display**: meter (gauge) or number (cost / tokens have no gauge, so they show as a number even with meter)
- **Metric**: 5h limit / weekly limit / cost / tokens (radio; context is excluded — it churns per session and isn't a useful at-a-glance menu-bar figure. Any other value written into config.json by hand, `context` included, shows `--` in the menu bar, and `tacho doctor` / `tacho config show` warn about it). cost / tokens show today's total (marked `/d`) and fall back to the current session's value (no `/d`) when the daily total is unknown, with a `⚠` if the tool's row is stale
- **Limit display**: remaining / used (what the percentages, gauges, and ring of every limit window show, 5h / weekly and any other; the same setting drives the status line and `tacho`; colors still follow usage)
- **Tools**: Claude / Codex (checkboxes). Besides the menu bar, dropdown, and notifications, this also filters `tacho`, `tacho watch`, and `tacho daily` (listed in `tools` order; with both unchecked, these three say why there is nothing to show, and how to undo it, on stderr). The status line is not filtered: it shows whichever tools its template names (the default template includes Codex), and `tacho status --json` always lists both tools
- **Sections**: limits (5h / weekly) / last 7 days (checkboxes). With limits unchecked, the dropdown drops each tool's window rows (5h / weekly and any other), the limit display submenu, and the 5h / weekly metrics; a menu bar still set to a limit window shows cost instead (the stored choice is kept and comes back when you check it again). Meant for backends without subscription windows — Bedrock / Vertex / an API key. The status line, `tacho`, `tacho status --json`, and the headroom notifications are unaffected. With the last 7 days unchecked, that section is gone and the history is neither computed nor read from / written to `daily-history.json` (`tacho daily` is unaffected)

These submenu labels are shown in Japanese: Display = 表示形式 (meter / number =
メーター / 数字), Metric = 指標, Limit display = リミット表示 (remaining / used =
残量 / 使用率), Tools = 表示するツール, Sections = 表示する項目 (limits =
リミット, last 7 days = 直近 7 日). The last-7-days heading
(直近 7 日の cost/tokens), its total row (7日計 = 7-day total, 計 = all tools),
and the `/d` note (当日合計 = today's total across all sessions) are in
Japanese too.

Or via the CLI (config lives in `~/.config/tachograph/config.json` — or in
`TACHO_CONFIG_DIR`, used as given, when that is set, or else under
`$XDG_CONFIG_HOME/tachograph/` when `XDG_CONFIG_HOME` is set, along with
`statusline.tmpl` and `pricing.json`; `tacho config path` prints the actual
location. `tacho config` edits take turns through `config.json.lock` beside
`config.json` (when `config.json` is a link, beside its target and named
after it with `.lock` added), so two that run at once don't lose either
change):

```sh
tacho config show
tacho config set menubar.style number   # meter → number (meter | number)
tacho config set menubar.metric cost    # show spent cost instead of limits (limit_5h | limit_weekly | cost | tokens)
tacho config set limits.display used    # 5h / weekly as usage instead of headroom (remaining | used)
tacho config set menubar.limits hide    # drop 5h / weekly from the dropdown (show | hide; for Bedrock etc. without windows)
tacho config set menubar.history hide   # drop the last 7 days from the dropdown (show | hide; skips the history pass too)
tacho config set tools codex            # show only Codex (comma-separated claude-code / codex, shown in the order you list them)
```

If you run tacho in parallel with different values of `CLAUDE_CONFIG_DIR`,
tacho keeps a single Claude rate-limit snapshot. It belongs to the
configuration directory used when tacho last saved a snapshot. With the
other configuration, tacho doesn't display Claude's headroom until Claude
Code next responds there. When you switch `CLAUDE_CONFIG_DIR` or `CODEX_HOME`,
tacho recalculates history from the selected directory's logs, so SwiftBar
shows the last 7 days with either configuration.

If `config.json`, Claude Code's `settings.json`, or the SwiftBar plugin is a
symlink (from a dotfiles repository, say), tacho — `tacho config set`, the
dropdown's Settings, `tacho setup ... --write` — rewrites the file the link
leads to and leaves the link in place. When the link leads nowhere, or the
place it leads to can't be written (a read-only location, say), it reports
an error and leaves the link and that file as they are.

#### Headroom notifications (off by default)

When a 5h / weekly window's headroom drops to a percentage you set, tacho
raises a macOS notification. There is no daemon: the check rides on
each SwiftBar run of the plugin (every 30 seconds with the bundled
`tacho.30s.sh`), so notifications only happen **while the SwiftBar plugin is
running** (the status line and `tacho` never notify). Notifications are
posted by SwiftBar, so allow SwiftBar in the macOS Notifications settings.

```sh
tacho config set notify.thresholds 50,30,10   # notify at 50% / 30% / 10% left
tacho config set notify.thresholds ""         # off (the default)
```

- Thresholds are "% left" (whole numbers 1–99, several allowed). They stay
  headroom figures even when `limits.display` shows usage, and so does the
  notification text.
- One list applies to every shown tool (`tools`) × 5h / weekly. The text names
  both, e.g. `Claude weekly: 28% left · resets ↻09/20`.
- Each (tool, window, threshold) fires **once per reset cycle**; it re-arms
  when the headroom rises back above the threshold or a new cycle changes the
  reset time (Codex can record one cycle's reset time a few seconds apart, so a
  reset time within 5 minutes of the recorded one counts as the same cycle).
  Dropping past several thresholds at once fires only the deepest one.
- Stale values never fire — not only when the whole tool is stale but also
  for a 5h / weekly window whose observation is old (the ones SwiftBar marks
  with ⚠), and such a reading leaves the announcement record as it is. The
  same goes for a window whose reset time has passed (a reading from a cycle
  that is over), however recent the observation. A notification that fails
  to send is retried on the next refresh.
- What has been announced is kept in `notify-state.json` in the cache
  directory; deleting it only means one more notification. The record is
  kept per config directory (`CLAUDE_CONFIG_DIR` / `CODEX_HOME`), so
  switching config directories, or running a plugin per config directory
  over the same cache directory, keeps each one's record.

### Cost price table (approximate, overridable)

In the menu bar and dropdown, `cost` and `tokens` (`cost.all` / `tokens.all` in
the status line) are **today's totals across all sessions** (`tokens` counts
billable tokens, cache reads included — the same denominator as `cost`). For
Claude Code, this includes regular sessions plus subagents / workflows
transcripts under those sessions, and the advisor calls a response makes (the
advisor tool consults another model), priced at the advisor model's standard
rate.

tacho uses a per-model price table (tokens × rate) to estimate today's cost,
per-day costs, and Codex session costs. Claude Code calculates its own
session costs. You can override or extend the approximate rates in
`~/.config/tachograph/pricing.json` (USD per million tokens):

```json
{
  "claude-fable": { "input": 10, "output": 50, "cache_read": 1, "cache_write": 12.5 },
  "gpt-5":        { "input": 1.25, "output": 10, "cache_read": 0.125, "cache_write": 1.25 }
}
```

tacho counts zero cache write tokens for Codex, so setting `cache_write` for
an OpenAI model such as `gpt-5` above has no effect on cost.

Only the fields you set override the built-in defaults (e.g. set just `input`
and the other rates stay at their defaults — partial overrides merge). A **new
model id** not in the table has no defaults, so any rate you leave out is `0` —
even when the key extends a built-in one (`claude-fable-5-3` does not inherit
`claude-fable`'s rates). A day with usage whose estimated cost comes to 0
shows its daily cost as `--`. Keys match model ids by prefix (`claude-fable` matches
`claude-fable-5`), except that a key ending in a digit doesn't match where the
id goes on with another digit (`claude-fable-5-2` doesn't match
`claude-fable-5-20260801`, which prices as `claude-fable`), and the **longest
matching key wins**: to override a tier
that has its own built-in entry (`claude-fable-5-2`, `claude-mythos-5-2`,
`claude-fable-5-1`, `claude-mythos-5-1`, `claude-opus-5-6`, `claude-opus-5-5`,
`claude-sonnet-5-6`, `claude-sonnet-5-5`, `claude-sonnet-5`, `claude-haiku-5-5`,
…), use that exact
key — an override on `claude-fable` does not reach `claude-fable-5-1` or
`claude-fable-5-2`, and one on `gpt-5` does not reach `gpt-5-mini`,
`gpt-5-nano`, `gpt-5-pro`, `gpt-5.2`, or the other OpenAI tiers with their
own entry.
A Bedrock-style id such as `us.anthropic.claude-…` that
matches no key as written is retried without its `[region.]anthropic.` /
`openai.` prefix, so a key that keeps the prefix, e.g.
`us.anthropic.claude-fable-5`, applies only to Bedrock ids starting with it —
it is a new key with no built-in defaults, so set all four rates. When a Claude
transcript records 1-hour cache writes, they are priced at 2x the input rate
(`cache_write` is the 5-minute rate and does not apply to them).

tacho ignores long-prompt premiums. Claude Haiku 5.5, for example, bills every
category at 5x for prompts over 100K tokens, but tacho counts them at the
standard rate, so those come out low.

On Claude 4.6 and later, responses with `inference_geo` set to `us` (US-only
inference) cost 1.1 times the default `global` rates for input, output, cache
writes, and cache reads. Web search costs an extra $10 per 1,000 searches.
tacho omits both the surcharge and the search fee, so using either makes
the estimate too low. Search result tokens count as input.

A response served in Claude's fast mode (Fable 5.2 /
Mythos 5.2 / Opus 5.6 / Opus 5.5 / Opus 5 / Opus 4.8; the transcript's usage
reports `speed` as `fast`) is priced
at twice that model's rate — its `pricing.json` override, if any — in all four
categories, matching the published fast-mode prices. A response that ran at
standard speed is priced at the standard rate even with `/fast` on, and a
`fast` speed on any other model keeps the standard rate rather than a guessed
premium. Models not in the price table still count toward the
token total, but are excluded from the cost calculation and the cost total (if
a day with usage has an estimated cost of 0, because no priced model ran or
every rate it used is 0, its cost shows as unknown, `--`). `tacho doctor` lists
the models used today and the row each was priced by under `models used today`,
as in `claude-opus-5-6 → claude-opus-5-6`: one with `no row` isn't in the cost,
and a new model priced by an older generation's row of its family shows there
too (tacho doesn't judge whether the row is the right one). If `pricing.json`
can't be parsed (bad JSON, a value of the wrong type, or a negative rate), the
whole file is ignored and the built-in prices stand; `tacho doctor` flags syntax
errors, wrongly typed values, and negative rates. A mistyped price name, such as
`inputs`, is ignored by itself, and `tacho doctor` flags that too.

### Per-day cost / tokens (`tacho daily`)

"How much did I use yesterday?" and "what did the last month look like?",
as a table in the terminal.

```sh
tacho daily            # last 30 days
tacho daily -days 7    # last 7 days (1 to 3660)
```

```
day         claude $  claude tokens  codex $  codex tokens  total $
2026-09-16   $138.28         126.9M    $0.14           21k  $138.42
2026-09-17   $150.76           179M    $0.13           27k  $150.89
2026-09-18    $46.08          23.9M    $0.00             0   $46.08
-------------------------------------------------------------------
total        $335.13         329.8M    $0.27           48k  $335.40

note: recomputed from the logs still on disk; days past Claude Code's transcript retention are under-reported.
```

- The figures are defined exactly like the daily totals (`cost.all` /
  `tokens.all`, the `/d` values in SwiftBar): today's row equals `daily` in
  `tacho status`, and yesterday's row is yesterday's "today" figure,
  recomputed from the logs. When a tool isn't found (`available: false`) or
  fails to collect (`error` set), `daily` in `tacho status` is null, while
  today's row still shows what the logs add up to when they can be read (0
  with no logs) and `--` when they can't. The tools shown follow the `tools`
  setting.
- `tacho daily` stores no history. It rereads the relevant Claude Code
  transcripts and Codex session logs on every run, so the time it takes
  depends on the volume of logs. The table only
  ever shows what is still on disk: a day whose transcripts
  Claude Code has deleted past its retention period reads smaller than it
  was (that is what the footnote warns about). For long-term retention or
  analysis, use a dedicated tool.
- Logs that Codex has compressed (`.jsonl.zst`, about 7 days after the last
  write) and those of archived threads (`archived_sessions`) count too. Both
  go into the daily totals, this table, and `models used today` in
  `tacho doctor`, but not into the limits, the current session, or that
  session's model.
- `--` means that tool's logs could not be read (unknown); 0 means the logs
  hold no usage. Cost is `--` on a day with usage whose estimated cost is 0
  (no priced model, or every rate it used is 0), and
  `$0.00` on a day with no usage. In the `total` row, a tool reads `--` if any
  of its days is unknown, and its cost reads `--` if any day's cost does.

### Codex TUI

Codex's own status line is configured natively — run `/statusline` in the
TUI and pick e.g. `model + five-hour-limit + weekly-limit`. tachograph
does not (and cannot) draw inside the Codex TUI; it reads Codex session
logs non-invasively for display everywhere else.

## Which variants are covered?

tachograph reads local logs (`~/.claude/projects`, `~/.codex/sessions`, and
`~/.codex/archived_sessions`, or the directories of the same names under
`CLAUDE_CONFIG_DIR` / `CODEX_HOME` when set). Anything that writes there —
terminal, desktop, or IDE — is counted.

| | Tokens / cost (today) | Rate limits / context |
|---|---|---|
| **Codex** (TUI / Desktop) | ✅ | ✅ |
| **Claude Code** (CLI / IDE) | ✅ | ✅ |
| **Claude Desktop** | ✅ | ⚠️ needs the terminal too |

- **Codex Desktop** writes to `~/.codex/sessions`, so everything (including
  rate limits) is reflected.
- **Claude Desktop** usage is recorded in the transcripts, so its tokens/cost
  are included in the daily totals. But the 5-hour/weekly limits and context %
  come **only from the terminal statusLine** (transcripts carry no limit data).
  Rate limits are account-wide, so as long as you use terminal Claude Code now
  and then, the displayed headroom reflects desktop usage too. With no terminal
  use at all, limits show `--` (consumed but invisible to tacho).

## License

[MIT](LICENSE)
