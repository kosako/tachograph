// Tests for the npm wrapper: the platform→asset mapping, and the postinstall
// (install.js) run as npm runs it with the network and tar stubbed. Run:
// node test.js
const assert = require("node:assert");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawnSync } = require("node:child_process");
const { test } = require("node:test");
const { assetFor, allAssets, downloadURL, checksumsURL, checksumFor, PLATFORMS, ARCHES } = require("./asset");

test("assetFor maps known platforms", () => {
  // Full platform × arch matrix: macOS, Linux, and Windows on amd64 + arm64.
  assert.deepStrictEqual(assetFor("darwin", "arm64"), {
    asset: "tachograph_darwin_arm64.tar.gz",
    binary: "tacho",
  });
  assert.deepStrictEqual(assetFor("darwin", "x64"), {
    asset: "tachograph_darwin_amd64.tar.gz",
    binary: "tacho",
  });
  assert.deepStrictEqual(assetFor("linux", "x64"), {
    asset: "tachograph_linux_amd64.tar.gz",
    binary: "tacho",
  });
  assert.deepStrictEqual(assetFor("linux", "arm64"), {
    asset: "tachograph_linux_arm64.tar.gz",
    binary: "tacho",
  });
  assert.deepStrictEqual(assetFor("win32", "x64"), {
    asset: "tachograph_windows_amd64.zip",
    binary: "tacho.exe",
  });
  assert.deepStrictEqual(assetFor("win32", "arm64"), {
    asset: "tachograph_windows_arm64.zip",
    binary: "tacho.exe",
  });
});

test("assetFor rejects unsupported combos", () => {
  assert.throws(() => assetFor("freebsd", "arm64"), /no prebuilt binary/);
  assert.throws(() => assetFor("linux", "ia32"), /no prebuilt binary/);
});

test("downloadURL normalizes the tag", () => {
  const want =
    "https://github.com/kosako/tachograph/releases/download/v0.1.1/tachograph_linux_amd64.tar.gz";
  assert.strictEqual(downloadURL("0.1.1", "tachograph_linux_amd64.tar.gz"), want);
  assert.strictEqual(downloadURL("v0.1.1", "tachograph_linux_amd64.tar.gz"), want);
});

test("checksumsURL points at the release checksums.txt", () => {
  const want =
    "https://github.com/kosako/tachograph/releases/download/v0.1.1/checksums.txt";
  assert.strictEqual(checksumsURL("0.1.1"), want);
  assert.strictEqual(checksumsURL("v0.1.1"), want);
});

// allAssets lists every archive the wrapper downloads, one per platform ×
// arch; CI compares it with the release check's platforms (#447).
test("allAssets lists every supported platform's archive", () => {
  const all = allAssets();
  assert.strictEqual(all.length, Object.keys(PLATFORMS).length * Object.keys(ARCHES).length);
  assert.deepStrictEqual(all[0], assetFor("darwin", "x64"));
  assert.deepStrictEqual(
    all.map((a) => a.asset).sort(),
    [
      "tachograph_darwin_amd64.tar.gz",
      "tachograph_darwin_arm64.tar.gz",
      "tachograph_linux_amd64.tar.gz",
      "tachograph_linux_arm64.tar.gz",
      "tachograph_windows_amd64.zip",
      "tachograph_windows_arm64.zip",
    ],
  );
});

test("checksumFor parses GoReleaser checksums.txt", () => {
  const a = "a".repeat(64);
  const b = "b".repeat(64);
  const text = `${a}  tachograph_darwin_arm64.tar.gz\n${b}  tachograph_linux_amd64.tar.gz\n`;
  assert.strictEqual(checksumFor(text, "tachograph_linux_amd64.tar.gz"), b);
  assert.strictEqual(checksumFor(text, "tachograph_windows_amd64.zip"), null);
});

// The release check (readChecksums in scripts/check-release-assets) reads the
// same cases from the same file: whatever checksums.txt it passes, the
// installer reads the same digest from, and a line one would skip or pick is
// refused by both (#442).
test("checksumFor reads the shared checksums.txt cases as the release check does", () => {
  const file = path.join(__dirname, "..", "scripts", "check-release-assets", "testdata", "checksums-cases.json");
  const { cases } = JSON.parse(fs.readFileSync(file, "utf8"));
  assert.ok(cases.length > 0);
  for (const c of cases) {
    if (c.error) {
      assert.throws(() => checksumFor(c.text, c.asset), /^Error: checksums\.txt /, c.name);
    } else {
      assert.strictEqual(checksumFor(c.text, c.asset), c.want, c.name);
    }
  }
});

// INSTALL_STUB is preloaded (node --require) into the postinstall run: it
// replaces fetch with the scenario's responses for this platform's asset and
// checksums.txt, and tar (child_process.execFileSync, which install.js takes
// once it loads) with a stub that records the call and then writes the
// binary, writes nothing, or fails. install.js itself runs unchanged. Each
// request is logged with its answer's status, and each wait with its length
// when it ends, which is at once. A list of statuses answers one request each,
// the last one every request after it too; "timeout" for one waits until the
// time is up. With timeoutWaiting, the time is up before a wait ends. A
// network failure is thrown the way Node's fetch throws it: a TypeError
// "fetch failed" (or "terminated" for a body cut off) whose cause is the
// socket's error, an AggregateError of one per address tried, or a proxy's
// connection error whose own cause is the TLS error.
const INSTALL_STUB = `
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const cp = require("child_process");
const s = JSON.parse(process.env.TACHO_INSTALL_STUB);
const { asset, binary } = require(s.assetModule).assetFor(process.platform, process.arch);
const archive = Buffer.from("archive bytes");
const sha = crypto.createHash("sha256").update(archive).digest("hex");
const sums = {
  listed: sha + "  " + asset + "\\n",
  mismatch: "0".repeat(64) + "  " + asset + "\\n",
  missing: sha + "  tachograph_other_asset.tar.gz\\n",
  duplicated: sha + "  " + asset + "\\n" + "0".repeat(64) + "  " + asset + "\\n",
}[s.sums];
const socketError = (message, code) => Object.assign(new Error(message), { code });
const causes = {
  refused: () => socketError("connect ECONNREFUSED 192.0.2.1:443", "ECONNREFUSED"),
  dns: () => socketError("getaddrinfo ENOTFOUND github.com", "ENOTFOUND"),
  tls: () => socketError("certificate has expired", "CERT_HAS_EXPIRED"),
  addresses: () => Object.assign(new AggregateError([
    socketError("connect ECONNREFUSED 192.0.2.1:443", "ECONNREFUSED"),
    socketError("connect ECONNREFUSED 2001:db8::1:443", "ECONNREFUSED"),
  ], ""), { code: "ECONNREFUSED" }),
  proxy: () => Object.assign(new Error("Secure Proxy Connection failed"), {
    code: "UND_ERR_PRX_TLS",
    cause: socketError("Hostname/IP does not match certificate's altnames", "ERR_TLS_CERT_ALTNAME_INVALID"),
  }),
  loop: () => {
    const e = socketError("connect ECONNRESET", "ECONNRESET");
    e.cause = e;
    return e;
  },
  none: () => undefined,
};
// AbortSignal.timeout is replaced so a timeout needn't take 120 seconds: it
// records the time asked for, and the signal aborts as a real one does once
// its stub timer fires. Only timedOut fires it, so a timeout scenario fails
// the install only through the signal install.js hands fetch (#444).
const timers = new Map();
let lastTimer;
AbortSignal.timeout = (ms) => {
  const c = new AbortController();
  const fire = () => c.abort(new DOMException("The operation was aborted due to timeout", "TimeoutError"));
  lastTimer = { ms, fire };
  timers.set(c.signal, lastTimer);
  return c.signal;
};
// timedOut waits on fetch's signal as fetch does, and fires its timer.
function timedOut(signal) {
  const timer = timers.get(signal);
  if (!timer) throw new Error("stub: fetch was given no timeout signal");
  if (timer.ms !== 120000) throw new Error("stub: a " + timer.ms + "ms timeout, want 120000");
  return new Promise((_, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    setImmediate(timer.fire);
  });
}
const log = (line) => fs.appendFileSync(s.log, line + "\\n");
globalThis.setTimeout = (fn, ms) => setImmediate(() => {
  if (s.timeoutWaiting) {
    log("time up in the wait of " + ms);
    return lastTimer.fire();
  }
  log("wait " + ms);
  fn();
});
const statuses = { sums: [s.sumsStatus || 200].flat(), download: [s.downloadStatus || 200].flat() };
const signals = new Map();
let unread = false;
globalThis.fetch = async (url, options = {}) => {
  const which = url.endsWith("/checksums.txt") ? "sums" : "download";
  // Every try of a file is under the file's own time limit, and the answer
  // before it isn't left open (#615).
  if (!signals.has(which)) {
    if ([...signals.values()].includes(options.signal)) throw new Error("stub: one time limit for two files");
    signals.set(which, options.signal);
  }
  if (signals.get(which) !== options.signal) throw new Error("stub: a new time limit for another try");
  if (unread) throw new Error("stub: the last answer's body is still open");
  if (options.signal?.aborted) throw options.signal.reason; // as fetch does
  if (s.timeout === which) return timedOut(options.signal); // waiting for the headers
  if (s.bodyTimeout === which) {
    return { ok: true, status: 200, arrayBuffer: () => timedOut(options.signal) }; // reading the body
  }
  if (s.network === which) {
    const cause = causes[s.cause]();
    throw new TypeError("fetch failed", cause ? { cause } : undefined);
  }
  if (s.dropped === which) {
    return {
      ok: true,
      status: 200,
      arrayBuffer: async () => {
        throw new TypeError("terminated", { cause: socketError("other side closed", "UND_ERR_SOCKET") });
      },
    };
  }
  const status = statuses[which].length > 1 ? statuses[which].shift() : statuses[which][0];
  log(which + " " + status);
  if (status === "timeout") return timedOut(options.signal);
  if (status !== 200) {
    unread = true;
    const body = new ReadableStream({ cancel() { unread = false; } });
    return new Response(body, { status, statusText: "Stub Error" });
  }
  return new Response(which === "sums" ? sums : archive);
};
cp.execFileSync = (cmd, args, opts) => {
  fs.writeFileSync(s.extractMarker, "");
  if (s.extract === "fail") throw new Error("stub tar failed");
  if (s.extract === "ok") fs.writeFileSync(path.join(opts.cwd, binary), "binary");
};
`;

// runInstall runs a copy of the package's install.js the way npm's
// postinstall does (node install.js) with INSTALL_STUB preloaded and the
// temp dir (os.tmpdir) pointed at a fresh directory, and reports what it
// left behind.
function runInstall(scenario) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "tacho-install-test-"));
  try {
    const pkg = path.join(root, "pkg");
    fs.mkdirSync(pkg);
    for (const f of ["install.js", "asset.js", "package.json"]) {
      fs.copyFileSync(path.join(__dirname, f), path.join(pkg, f));
    }
    const tmp = path.join(root, "tmp");
    fs.mkdirSync(tmp);
    const stub = path.join(root, "stub.js");
    fs.writeFileSync(stub, INSTALL_STUB);
    const marker = path.join(root, "extract-called");
    const log = path.join(root, "log");
    fs.writeFileSync(log, "");
    const res = spawnSync(process.execPath, ["--require", stub, path.join(pkg, "install.js")], {
      encoding: "utf8",
      env: {
        ...process.env,
        TMPDIR: tmp,
        TMP: tmp,
        TEMP: tmp,
        TACHO_INSTALL_STUB: JSON.stringify({
          ...scenario,
          assetModule: path.join(pkg, "asset.js"),
          extractMarker: marker,
          log,
        }),
      },
    });
    const binPath = path.join(pkg, "bin", assetFor(process.platform, process.arch).binary);
    const installed = fs.existsSync(binPath);
    return {
      status: res.status,
      stdout: res.stdout,
      stderr: res.stderr,
      installed: installed ? fs.readFileSync(binPath, "utf8") : null,
      mode: installed ? fs.statSync(binPath).mode & 0o777 : null,
      extracted: fs.existsSync(marker),
      log: fs.readFileSync(log, "utf8").split("\n").slice(0, -1),
      leftovers: fs.readdirSync(tmp),
    };
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
}

test("install places the binary when the checksum matches", () => {
  const r = runInstall({ sums: "listed", extract: "ok" });
  assert.strictEqual(r.status, 0, r.stderr);
  assert.match(r.stdout, /tachograph: installed tacho(\.exe)? /);
  assert.strictEqual(r.installed, "binary");
  if (process.platform !== "win32") {
    assert.strictEqual(r.mode, 0o755);
  }
  assert.deepStrictEqual(r.leftovers, []);
});

// Every failure exits 1 with the go install hint and leaves neither a binary
// nor a temp dir; a checksum that is missing or doesn't match stops before
// the archive is extracted at all (#352).
for (const [name, scenario, want, extracted] of [
  ["a checksum mismatch", { sums: "mismatch", extract: "ok" }, /checksum mismatch for tachograph_/, false],
  ["a missing checksum", { sums: "missing", extract: "ok" }, /no checksum listed for tachograph_/, false],
  ["a checksum listed twice", { sums: "duplicated", extract: "ok" }, /checksums\.txt lists tachograph_\S+ more than once/, false],
  ["a failed download", { sums: "listed", extract: "ok", downloadStatus: 404 }, /^download failed: 404 Stub Error/m, false],
  ["a failed checksums download", { sums: "listed", extract: "ok", sumsStatus: 500 }, /^checksums download failed: 500 Stub Error/m, false],
  ["a download timeout", { sums: "listed", extract: "ok", timeout: "download" }, /^download timed out after 120s/m, false],
  ["a checksums timeout", { sums: "listed", extract: "ok", timeout: "sums" }, /^checksums download timed out after 120s/m, false],
  ["a timeout reading the download", { sums: "listed", extract: "ok", bodyTimeout: "download" }, /^download timed out after 120s/m, false],
  ["a timeout reading the checksums", { sums: "listed", extract: "ok", bodyTimeout: "sums" }, /^checksums download timed out after 120s/m, false],
  ["a failed extraction", { sums: "listed", extract: "fail" }, /stub tar failed/, true],
  ["an archive without the binary", { sums: "listed", extract: "empty" }, /extracted archive but tacho(\.exe)? not found in it/, true],
]) {
  test(`install fails on ${name}`, () => {
    const r = runInstall(scenario);
    assert.strictEqual(r.status, 1, r.stdout);
    assert.match(r.stderr, want);
    assert.match(r.stderr, /go install github\.com\/kosako\/tachograph\/cmd\/tacho@latest/);
    assert.strictEqual(r.extracted, extracted);
    assert.strictEqual(r.installed, null);
    assert.deepStrictEqual(r.leftovers, []);
  });
}

// A file of a release just published can be missing for a while, and go missing
// again after it was there: a 404 is tried again, three times at most and
// within the file's one time limit, and nothing else is (#615).
for (const [name, scenario, installed, want, error] of [
  ["installs without a wait when every file is there", {}, true,
    ["download 200", "sums 200"]],
  ["tries a missing archive again", { downloadStatus: [404, 200] }, true,
    ["download 404", "wait 2000", "download 200", "sums 200"]],
  ["tries a missing checksums.txt again, up to three times", { sumsStatus: [404, 404, 404, 200] }, true,
    ["download 200", "sums 404", "wait 2000", "sums 404", "wait 5000", "sums 404", "wait 10000", "sums 200"]],
  ["gives up on an archive that stays missing", { downloadStatus: 404 }, false,
    ["download 404", "wait 2000", "download 404", "wait 5000", "download 404", "wait 10000", "download 404"]],
  ["doesn't try another status again", { downloadStatus: [500, 200] }, false,
    ["download 500"]],
  ["doesn't try another status after a 404 again", { sumsStatus: [404, 503, 200] }, false,
    ["download 200", "sums 404", "wait 2000", "sums 503"], /^checksums download failed: 503 /m],
  ["runs out of time on a later try", { downloadStatus: [404, "timeout"] }, false,
    ["download 404", "wait 2000", "download timeout"], /^download timed out after 120s/m],
  ["runs out of time between two tries", { sumsStatus: [404, 200], timeoutWaiting: true }, false,
    ["download 200", "sums 404", "time up in the wait of 2000"], /^checksums download timed out after 120s/m],
]) {
  test(`install ${name}`, () => {
    const r = runInstall({ sums: "listed", extract: "ok", ...scenario });
    assert.deepStrictEqual(r.log, want);
    assert.strictEqual(r.status, installed ? 0 : 1, r.stderr);
    assert.strictEqual(r.installed, installed ? "binary" : null);
    if (error) assert.match(r.stderr, error);
    const waits = want.map((l) => /wait (?:of )?(\d+)$/.exec(l)).filter(Boolean).map((m) => m[1] / 1000);
    assert.deepStrictEqual([...r.stderr.matchAll(/^tachograph: 404 for \S+; trying again in (\d+)s$/gm)].map((m) => +m[1]), waits);
  });
}

// A network-level failure says what was fetched, from where, and why — the
// cause Node keeps behind its bare "fetch failed" — so a proxy, DNS, or TLS
// problem on the user's side can be told apart (#382).
{
  const { version } = require("./package.json");
  const download = downloadURL(version, assetFor(process.platform, process.arch).asset);
  const sums = checksumsURL(version);
  for (const [name, scenario, want] of [
    ["a refused connection", { network: "download", cause: "refused" },
      `download failed: fetch failed (connect ECONNREFUSED 192.0.2.1:443) for ${download}`],
    ["an unresolved host", { network: "sums", cause: "dns" },
      `checksums download failed: fetch failed (getaddrinfo ENOTFOUND github.com) for ${sums}`],
    ["a TLS error", { network: "download", cause: "tls" },
      `download failed: fetch failed (CERT_HAS_EXPIRED: certificate has expired) for ${download}`],
    ["every address refused", { network: "download", cause: "addresses" },
      `download failed: fetch failed (connect ECONNREFUSED 192.0.2.1:443; connect ECONNREFUSED 2001:db8::1:443) for ${download}`],
    ["a proxy's TLS error", { network: "download", cause: "proxy" },
      `download failed: fetch failed (UND_ERR_PRX_TLS: Secure Proxy Connection failed; caused by ERR_TLS_CERT_ALTNAME_INVALID: Hostname/IP does not match certificate's altnames) for ${download}`],
    ["a cause that refers to itself", { network: "download", cause: "loop" },
      `download failed: fetch failed (connect ECONNRESET) for ${download}`],
    ["a failure without a cause", { network: "download", cause: "none" },
      `download failed: fetch failed for ${download}`],
    ["a download cut off", { dropped: "download" },
      `download failed: terminated (UND_ERR_SOCKET: other side closed) for ${download}`],
  ]) {
    test(`install names the cause of ${name}`, () => {
      const r = runInstall({ sums: "listed", extract: "ok", ...scenario });
      assert.strictEqual(r.status, 1, r.stdout);
      assert.ok(r.stderr.split("\n").includes(want), `stderr:\n${r.stderr}\nwant the line:\n${want}`);
      assert.match(r.stderr, /go install github\.com\/kosako\/tachograph\/cmd\/tacho@latest/);
      assert.strictEqual(r.extracted, false);
      assert.strictEqual(r.installed, null);
      assert.deepStrictEqual(r.leftovers, []);
    });
  }
}

// stepScript is the script of a workflow's step, the one step key matches, as
// GitHub hands it to bash.
function stepScript(workflow, key) {
  const yml = fs.readFileSync(path.join(__dirname, "..", ".github", "workflows", workflow), "utf8");
  const steps = yml.split(/^      - /m).filter((s) => key.test(s));
  assert.strictEqual(steps.length, 1, `${workflow}: steps matching ${key}`);
  // A line of spaces alone is part of the script, however few they are.
  const [, body] = /^        run: \|\n((?: {10}.*\n| *\n)+)/m.exec(steps[0]);
  assert.match(body, /\S/, `${workflow}: an empty script for ${key}`);
  return body.replace(/^ {1,10}/gm, "");
}

// runStep runs a step's script as GitHub runs it.
function runStep(script, options) {
  return spawnSync("bash", ["--noprofile", "--norc", "-eo", "pipefail", script], { encoding: "utf8", ...options });
}

// The release gate waits for a release just published to have its files, for a
// bit over two minutes each; a PR's check of a version that isn't published
// doesn't wait. Anything but a 404 is final (#615). The script runs as GitHub
// runs it, with curl and sleep replaced: curl answers with the next of a file's
// statuses, its last one from then on, or fails as it does for a host it can't
// resolve.
{
  const { version } = require("./package.json");
  const sums = checksumsURL(version);
  const archive = downloadURL(version, assetFor(process.platform, process.arch).asset);
  const waits = [5, 10, 20, 40, 60];
  const stays404 = (file) => [...waits.flatMap((s) => [file, `sleep ${s}`]), file];
  const failed = (status, url) => `::error::HTTP ${status} checking ${url}`;
  const exists = "true", skipped = "false";
  for (const [name, release, answers, status, want, calls] of [
    ["a PR of a published version", false, { sums: [200] }, 0, exists, ["sums"]],
    ["a PR of a version not published yet", false, { sums: [404, 200] }, 0, skipped, ["sums"]],
    ["a PR when GitHub fails", false, { sums: [500] }, 1, failed(500, sums), ["sums"]],
    ["a PR without a network", false, { sums: ["dns"] }, 6, "", ["sums"]],
    ["a release", true, { sums: [200], archive: [200] }, 0, exists, ["sums", "archive"]],
    ["a release whose checksums.txt is late", true, { sums: [404, 404, 200], archive: [200] }, 0, exists,
      ["sums", "sleep 5", "sums", "sleep 10", "sums", "archive"]],
    ["a release whose archive is late", true, { sums: [200], archive: [404, 200] }, 0, exists,
      ["sums", "archive", "sleep 5", "archive"]],
    ["a release that is there at the last look", true, { sums: [404, 404, 404, 404, 404, 200], archive: [200] }, 0, exists,
      [...stays404("sums"), "archive"]],
    ["a release whose checksums.txt never comes", true, { sums: [404] }, 1, failed(404, sums), stays404("sums")],
    ["a release whose archive never comes", true, { sums: [200], archive: [404] }, 1, failed(404, archive),
      ["sums", ...stays404("archive")]],
    ["a release when GitHub fails", true, { sums: [500, 200] }, 1, failed(500, sums), ["sums"]],
    ["a release when GitHub fails after a 404", true, { sums: [404, 503, 200] }, 1, failed(503, sums), ["sums", "sleep 5", "sums"]],
    ["a release without a network", true, { sums: ["dns"] }, 6, "", ["sums"]],
    ["a release without a network after a 404", true, { sums: [404, "dns"] }, 6, "", ["sums", "sleep 5", "sums"]],
    ["a release without a network for the archive", true, { sums: [200], archive: ["dns"] }, 6, "", ["sums", "archive"]],
  ]) {
    test(`the smoke's release check of ${name}`, { skip: process.platform === "win32" && "bash stubs" }, () => {
      const root = fs.mkdtempSync(path.join(os.tmpdir(), "tacho-smoke-test-"));
      try {
        const file = (name, text, mode) => {
          fs.writeFileSync(path.join(root, name), text, { mode });
          return path.join(root, name);
        };
        const log = file("log", ""), output = file("output", "");
        for (const which of ["sums", "archive"]) file(which, (answers[which] || ["unexpected"]).join("\n") + "\n");
        file("curl", `#!/bin/bash
case "\${@: -1}" in "$SUMS") f=sums ;; "$ARCHIVE") f=archive ;; *) echo "curl: \${*}" >> "$LOG"; exit 2 ;; esac
echo "$f" >> "$LOG"
case " $* " in *" --max-time $MAX "*) ;; *) echo "not --max-time $MAX: $*" >> "$LOG" ;; esac
answer="$(head -n 1 "$ROOT/$f")"
if [ "$(wc -l < "$ROOT/$f")" -gt 1 ]; then rest="$(tail -n +2 "$ROOT/$f")"; echo "$rest" > "$ROOT/$f"; fi
if [ "$answer" = dns ]; then exit 6; fi
printf %s "$answer"
`, 0o755);
        file("sleep", '#!/bin/bash\necho "sleep $1" >> "$LOG"\n', 0o755);
        const r = runStep(file("step.sh", stepScript("npm-install-smoke.yml", /^ +id: release$/m)), {
          cwd: path.join(__dirname, ".."),
          env: {
            ...process.env,
            PATH: root + path.delimiter + process.env.PATH,
            ROOT: root,
            LOG: log,
            SUMS: sums,
            ARCHIVE: archive,
            GITHUB_OUTPUT: output,
            REQUIRE_RELEASE: release ? "true" : "false",
            MAX: release ? "30" : "0", // seconds; 0 is no limit
          },
        });
        assert.deepStrictEqual(fs.readFileSync(log, "utf8").split("\n").slice(0, -1), calls, r.stderr);
        assert.strictEqual(r.status, status, r.stderr);
        // What the later steps go by is in the output file; the reason for a
        // failure is on stdout, where GitHub looks for its commands.
        assert.strictEqual(fs.readFileSync(output, "utf8"), `version=${version}\n` + (status === 0 ? `exists=${want}\n` : ""));
        if (status !== 0) assert.strictEqual(r.stdout, want && want + "\n");
      } finally {
        fs.rmSync(root, { recursive: true, force: true });
      }
    });
  }
}

// A release goes ahead only from a tag whose commit is on main, and stops as
// well when that can't be told (#617). The step's script runs in a repository
// checked out the way the release job's is: HEAD at the tag's commit, and main
// as origin's branch (#701).
for (const [name, head, main, status, want] of [
  ["main's latest commit", "second", "second", 0, ""],
  ["an earlier commit of main", "first", "second", 0, ""],
  ["a commit that isn't on main", "branch", "second", 1, /^::error::the commit of v9\.9\.9 is not on main;/],
  ["a commit main hasn't reached", "second", "first", 1, /^::error::the commit of v9\.9\.9 is not on main;/],
  ["a commit when main isn't there to compare", "second", null, 1,
    /^::error::can't tell whether the commit of v9\.9\.9 is on main \(git merge-base: exit 128\)/],
]) {
  test(`the release's check of a tag on ${name}`, { skip: process.platform === "win32" && "bash" }, () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), "tacho-release-test-"));
    try {
      const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("GIT_")));
      Object.assign(env, {
        GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: os.devNull, // no one's settings or hooks
        GIT_AUTHOR_NAME: "test", GIT_AUTHOR_EMAIL: "test@example.invalid",
        GIT_COMMITTER_NAME: "test", GIT_COMMITTER_EMAIL: "test@example.invalid",
        GITHUB_REF_NAME: "v9.9.9",
      });
      const repo = path.join(root, "repo");
      const git = (...args) => {
        const r = spawnSync("git", args, { cwd: repo, env, encoding: "utf8", input: "" });
        assert.strictEqual(r.status, 0, `git ${args.join(" ")}: ${r.error || r.stderr}`);
        return r.stdout.trim();
      };
      fs.mkdirSync(repo);
      git("init", "--quiet");
      const tree = git("mktree");
      const first = git("commit-tree", "-m", "first", tree);
      const commits = {
        first,
        second: git("commit-tree", "-m", "second", "-p", first, tree),
        branch: git("commit-tree", "-m", "branch", "-p", first, tree),
      };
      git("update-ref", "--no-deref", "HEAD", commits[head]);
      if (main) git("update-ref", "refs/remotes/origin/main", commits[main]);

      const script = path.join(root, "step.sh");
      fs.writeFileSync(script, stepScript("release.yml", /^name: Verify the tag's commit is on main$/m));
      const r = runStep(script, { cwd: repo, env });
      assert.strictEqual(r.status, status, r.stdout + r.stderr);
      if (want) assert.match(r.stdout, want);
      else assert.strictEqual(r.stdout, "");
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });
}

// runLauncher runs a copy of bin/tacho.js the way npm's bin shim does, next to
// a stand-in binary: a shell script running script, written with mode (null
// leaves the binary out), with input as its stdin. It reports what the launcher
// exited with (#444).
function runLauncher(script, { mode = 0o755, args = [], input } = {}) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "tacho-launcher-test-"));
  try {
    const bin = path.join(root, "bin");
    fs.mkdirSync(bin);
    fs.copyFileSync(path.join(__dirname, "bin", "tacho.js"), path.join(bin, "tacho.js"));
    if (script !== null) {
      const binPath = path.join(bin, assetFor(process.platform, process.arch).binary);
      fs.writeFileSync(binPath, "#!/bin/sh\n" + script + "\n");
      fs.chmodSync(binPath, mode);
    }
    return spawnSync(process.execPath, [path.join(bin, "tacho.js"), ...args], { encoding: "utf8", input });
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
}

// The stand-in binaries are shell scripts, which Windows can't run.
const noShell = process.platform === "win32" && "the stand-in binary is a shell script";

test("launcher forwards the arguments, the output, and a non-zero exit status", { skip: noShell }, () => {
  // The count, then each argument on its own line, so a split or joined
  // argument shows.
  const r = runLauncher('printf "%s\\n" "$#" "$@"; echo "to stderr" >&2; exit 3', { args: ["a", "b c"] });
  assert.strictEqual(r.status, 3, r.stderr);
  assert.strictEqual(r.stdout, "2\na\nb c\n");
  assert.strictEqual(r.stderr, "to stderr\n");
});

// Claude Code pipes the session's JSON to `tacho statusline`, which is this
// launcher when settings.json names it by hand (#594).
test("launcher forwards stdin", { skip: noShell }, () => {
  const input = '{"session_id":"s","model":{"display_name":"モデル"}}\n';
  const r = runLauncher("cat", { input });
  assert.strictEqual(r.status, 0, r.stderr);
  assert.strictEqual(r.stdout, input);
});

test("launcher exits 0 when the binary does", { skip: noShell }, () => {
  const r = runLauncher("exit 0");
  assert.strictEqual(r.status, 0, r.stderr);
});

test("launcher exits 1 with the reinstall hint when the binary is missing", () => {
  const r = runLauncher(null);
  assert.strictEqual(r.status, 1);
  assert.match(r.stderr, /tachograph: binary not found/);
  // A plain reinstall leaves npm 12 without the binary again (#578).
  assert.match(r.stderr, /^  npm install -g --allow-scripts=tachograph tachograph@latest$/m);
  assert.match(r.stderr, /go install github\.com\/kosako\/tachograph\/cmd\/tacho@latest/);
});

test("launcher exits 1 naming the error when the binary can't be run", { skip: noShell }, () => {
  const r = runLauncher("exit 0", { mode: 0o644 });
  assert.strictEqual(r.status, 1);
  assert.match(r.stderr, /^tachograph: .*EACCES/m);
});

// A binary killed by a signal ends the launcher with the same signal, as
// running the binary directly would, instead of exit 1 (#442).
for (const signal of ["SIGTERM", "SIGHUP", "SIGKILL"]) {
  test(`launcher ends with ${signal} when the binary is killed by it`, { skip: noShell }, () => {
    const r = runLauncher(`kill -${signal.slice(3)} $$`);
    assert.strictEqual(r.signal, signal, `status ${r.status}, stderr ${r.stderr}`);
    assert.strictEqual(r.status, null);
  });
}

// Signals Node doesn't end on (it ignores SIGPIPE and SIGXFSZ) or puts to its
// own use (SIGUSR1 starts the inspector) give the shell's 128 + signal number
// instead, with no inspector started (#442).
for (const signal of ["SIGPIPE", "SIGXFSZ", "SIGUSR1"]) {
  test(`launcher exits 128 + the number of ${signal} when the binary is killed by it`, { skip: noShell }, () => {
    const r = runLauncher(`kill -${signal.slice(3)} $$`);
    assert.strictEqual(r.status, 128 + os.constants.signals[signal], `signal ${r.signal}, stderr ${r.stderr}`);
    assert.strictEqual(r.signal, null);
    assert.doesNotMatch(r.stderr, /Debugger listening/);
  });
}
