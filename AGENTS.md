# Repository Instructions

## Language

- Use Japanese for day-to-day discussion and project documentation unless a
  user explicitly asks otherwise.

## Project

- `tachograph` provides the `tacho` CLI, a compact instrument panel for Claude
  Code and Codex usage, rate-limit, context, and cost signals.
- Keep the CLI dependency-light and fast. Prefer the Go standard library unless
  a dependency clearly pays for itself.

## Source Of Truth

- Tracked docs in this repo cover public usage and schema details:
  - `README.md` (Japanese) / `README.en.md` (English) for user-facing usage.
    Update both languages in the same change.
  - `npm/README.md` and the `description` in `npm/package.json` for the npm
    package page (a short English summary linking to the full README); keep
    them in step with the README intro.
  - `docs/schema.md` for the emitted JSON schema.
- Planning dashboards, progress logs, and private reference URLs live outside
  the repository. Their local pointers belong in `.agent-context.local.md`.
- `.agent-context.local.md` is untracked, user-owned, and read-only for agents.
  Do not edit it or copy its private references into tracked files.

## Development

- Keep changes small and issue-scoped. Avoid unrelated refactors.
- Preserve existing CLI output, JSON schema fields, config keys, and documented
  behavior unless the task explicitly changes that contract.
- Use existing package boundaries:
  - `internal/collector/*` reads agent data sources; `internal/agentpath`
    resolves the agents' data directories (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`).
  - `internal/jsonl` goes through a log line by line without holding it in
    memory (#580); the aggregates read every transcript and rollout with it.
  - `internal/zst` decompresses the rollouts Codex has compressed, with the
    standard library's Zstandard reader, which only `debug/elf` gives access
    to (#583). Its test fails if a Go release changes that. The aggregates
    read those rollouts; the session and the limits come from the plain ones.
    `internal/zst/zsttest` is test-only.
  - `internal/day` computes local calendar day boundaries and keys shared by
    the daily aggregates and the cache.
  - `internal/daily` computes daily aggregates; `internal/pricing` holds the
    approximate price table and its `pricing.json` override.
  - `internal/core` assembles schema output, the statusline's too (from
    Claude Code's payload, with the snapshot merge); `internal/schema`
    defines its Go types (keep `docs/schema.md`, the authoritative spec, in
    sync), the per-tool stale threshold and limit-window judgements
    (`ObservedStale`, `ResetPassed`) that every view and the notifications
    share, the one that tells a record from the future (`FromFuture`),
    which the collectors and the cache share, and the order of the limit
    windows (`SortLimits`).
  - `internal/config` owns `config.json`; `internal/cache` owns tacho's state
    in the cache dir: the short-lived status cache (`status.json`), the
    Claude snapshot, derived caches (daily history, session trees), the
    notification record, and the cross-process locks.
  - `internal/atomicfile` replaces a file through a temp file and a rename
    (retried on Windows while another process has the file open). The cache,
    `config.json`, `statusline.tmpl`, and the files `tacho setup --write`
    writes all use it; all but the cache write through a symlink to the file
    it leads to, the cache never does.
  - `internal/render`, `internal/swiftbar`, and `internal/menubar` (the menu
    bar gauge image) render views. The preset catalog in
    `internal/render/presets.go` is mirrored by hand in the preset tables of
    both READMEs (name, description, sample output) and in
    `contrib/statusline.tmpl.example` (full templates); update them together.
  - `internal/notify` raises macOS notifications; `internal/setup` generates
    the Claude Code statusLine config and the SwiftBar plugin and computes
    the `settings.json` merge, without I/O. Applying them (finding the
    targets, the backup, the write) lives in `cmd/tacho`.
  - `cmd/tacho` owns CLI wiring, including `tacho doctor`.
  - `internal/testhome` is test-only: the `TestMain` of each package whose
    code under test can write to the home, config, or cache directories
    runs its tests under a throwaway home.
  - `scripts/check-release-assets` checks a release's archives (checksums,
    the binary's place, platform, and version) for the release workflow,
    and a GoReleaser snapshot's (version aside) for CI on every PR.
- Do not add tracked local paths, secrets, private URLs, or user-specific
  machine data.

## Verification

- For Go changes, run:

```sh
gofmt -l .   # must print nothing; CI fails otherwise
GOCACHE="$(mktemp -d)" go vet ./...
GOCACHE="$(mktemp -d)" go test ./...
```

- For npm wrapper changes, run from `npm/`:

```sh
node test.js
npm_config_cache="$(mktemp -d)" npm pack --dry-run
```

- CI runs `node test.js` on the Node floor that `engines.node` in
  `npm/package.json` declares (`>=N`, read from the file and run as exactly
  `N.0.0`) and on the current LTS, in `npm-install-smoke.yml`'s ubuntu job.
  When raising the floor, update the Node version in `npm/README.md` too.
- The same workflow installs the packed wrapper with the LTS's npm and again
  with a pinned npm 12 (`12.2.3`; on ubuntu in CI, on every OS in the release
  gate), which skips install scripts that aren't allowed. The install commands
  in the READMEs, `npm/README.md`, and the launcher's hint all pass
  `--allow-scripts=tachograph`; keep them in step (#578).
- `.github/repo-baseline.json` lists, by check-run name, the PR checks the
  default branch requires (`required_checks`). When renaming or removing a CI
  job listed there, update the list in the same change.
- Fuzzing (#549): the `Fuzz*` targets in `internal/collector/claude`,
  `internal/collector/codex`, `internal/setup`, `internal/config`, and
  `internal/pricing` cover the functions that read other programs' and
  people's files. Their seeds (the tests' own inputs) run in every
  `go test`. `fuzz.yml` fuzzes each target for 5 minutes once a week and on
  `workflow_dispatch`, starting from the seeds each time; a job whose target
  is no longer in its package fails before fuzzing (#557). It is not a PR
  check; keep it out of `required_checks`. To fuzz one locally, use a fresh
  `GOCACHE`, since the generated inputs are kept under it and the next run
  starts from them:

```sh
GOCACHE="$(mktemp -d)" go test -run='^$' -fuzz='^FuzzParseEvent$' -fuzztime=1m ./internal/collector/codex
```

- When `fuzz.yml` fails on a finding, the failing input is the job's artifact
  `fuzz-<target>`. Download it into the package's `testdata/fuzz/<target>/`,
  where it then runs as a seed, open an Issue for the fix, and commit it with
  the fix. The `&&` keeps a failed download from passing on the seeds already
  there:

```sh
gh run download <run-id> -n fuzz-FuzzParseEvent -D internal/collector/codex/testdata/fuzz/FuzzParseEvent &&
  go test -run='^FuzzParseEvent$' ./internal/collector/codex
```

- CI's Go jobs (`test`, `test-windows`, `release-snapshot`) carry the Go build
  cache from main's pushes: only a push to main saves it, a PR restores the
  newest one main saved, and `release.yml` restores no cache. If CI fails to
  build in a way a clean local build doesn't reproduce, raise
  `GO_BUILD_CACHE_VERSION` in `ci.yml` to start the caches over (#533).

## Release Notes

- The latest published release may lag behind `main`. Summarize unreleased
  changes from `git log vX.Y.Z..HEAD` after confirming the latest GitHub
  Release and npm version.
- Release prep is a `chore: prepare vX.Y.Z release` PR that bumps
  `npm/package.json` and the version-pin examples in `README.md` /
  `README.en.md`. The `vX.Y.Z` tag push then runs GoReleaser and npm publish;
  the release workflow fails if the tag and `npm/package.json` disagree, or
  if the tag's commit isn't on `main` (#617).
- GoReleaser builds the GitHub Release changelog from commit subjects and
  drops those starting with exactly `docs:` / `test:` / `chore:`; scoped
  prefixes such as `chore(pricing):` are kept.
- `release.yml` publishes to npm only after two gates pass on the published
  GitHub Release: an install through the npm wrapper on ubuntu / macOS /
  Windows (`npm-install-smoke.yml`) and a static check of all six archives
  (`scripts/check-release-assets`). GoReleaser is pinned (`v2.20.7`) in both
  workflows, and so is the npm CLI that publishes (`11.21.0`, the
  `npm-publish` job); raise them on purpose. A test in
  `scripts/check-release-assets` fails unless every GoReleaser step's pin and
  this line agree. CI builds a GoReleaser snapshot on every PR and runs the
  same archive check (`-skip-version`), which also compares the check's
  platforms with `npm/asset.js`'s archives (`-npm-assets`), and runs
  `go test ./...` on Windows too. A release target is added in
  `.goreleaser.yaml`, `npm/asset.js`, and the check's `platforms` together.
- When a release run fails: never move or reuse a published tag (the Go
  module proxy caches it); for a tag whose commit isn't on `main`, keep the
  tag and release the next patch from `main`; re-run the failed jobs for a
  transient network error; for a broken asset, delete the GitHub Release,
  keep the tag, fix, and release the next patch; if only npm publish failed,
  re-run that job. Once the gates pass, never delete or replace that
  version's assets — the published npm version downloads them on every
  install.
