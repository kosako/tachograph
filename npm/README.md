# tachograph

A compact instrument cluster for your coding agents (**Claude Code** / **Codex**) —
model, rate-limit headroom (what's left of the 5-hour / weekly windows), and
context window, at a glance.

```sh
npm install -g --allow-scripts=tachograph tachograph
tacho                 # one-shot compact status
tacho setup claude    # print the Claude Code statusLine config (--write installs it)
```

Claude Code gives its limits only to its statusLine command, and only on a
subscription plan: run `tacho setup claude --write` and restart Claude Code, and
they show up after its next response. Codex's come from its logs, with nothing
to set up.

`npm install` downloads the prebuilt `tacho` binary for your platform from the
matching [GitHub release](https://github.com/kosako/tachograph/releases)
(macOS / Linux / Windows, x64 or arm64) and verifies it against the release's
`checksums.txt`. The download runs in the package's postinstall script
(Node.js 22+), so installing with `--ignore-scripts`, or with npm 12 or later
without `--allow-scripts=tachograph`, leaves no binary.

Behind a proxy, set both environment variables below, using your proxy's URL.
Setting only `https-proxy` in `.npmrc` isn't enough for Node's `fetch` to
download the binary.

```sh
HTTPS_PROXY=http://proxy.example.com:8080 NODE_USE_ENV_PROXY=1 \
  npm install -g --allow-scripts=tachograph tachograph
```

`NODE_USE_ENV_PROXY` requires Node.js 22.x (starting with 22.21.0) or 24+.
On older versions, download your platform's archive from
[GitHub Releases](https://github.com/kosako/tachograph/releases) and put the
extracted `tacho` binary on your PATH.

If no prebuilt binary fits your platform, install from source instead:

```sh
go install github.com/kosako/tachograph/cmd/tacho@latest
```

Full documentation:
[English](https://github.com/kosako/tachograph/blob/main/README.en.md) /
[日本語](https://github.com/kosako/tachograph#readme).

## License

[MIT](https://github.com/kosako/tachograph/blob/main/LICENSE)
