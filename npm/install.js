// postinstall: download the tacho binary matching this platform from the
// GitHub release for this package's version, and extract it into bin/.
//
// Archives are produced by GoReleaser (tar.gz everywhere except Windows zip).
// We extract via the system `tar`, which is bsdtar on macOS/Windows (handles
// both formats) and GNU tar on Linux (handles our tar.gz). This keeps the
// package dependency-free.

const fs = require("fs");
const os = require("os");
const path = require("path");
const crypto = require("crypto");
const { execFileSync } = require("child_process");
const { assetFor, downloadURL, checksumsURL, checksumFor } = require("./asset");

const { version } = require("./package.json");
const binDir = path.join(__dirname, "bin");

// Abort hung downloads instead of letting `npm install` block forever; the
// timeout covers headers and body, and every try of a file with the waits
// between them, and the catch at the bottom points users at the go-install
// fallback.
const FETCH_TIMEOUT_MS = 120_000;

// How long to wait before each new try of a file GitHub says isn't there. For
// a while after a release is published its files can be missing, and one that
// was there can go missing again: a file answered 200, and 404 four seconds
// later (#615). A 404 that outlasts the tries is the answer.
const RETRY_404_MS = [2_000, 5_000, 10_000];

// fetchBuffer downloads url fully and maps failures (HTTP errors, timeouts,
// network errors) to messages that name what was being fetched and why. Only
// a 404 is tried again.
async function fetchBuffer(url, what) {
  const signal = AbortSignal.timeout(FETCH_TIMEOUT_MS);
  let res;
  try {
    for (let tries = 0; ; tries++) {
      res = await fetch(url, { redirect: "follow", signal });
      if (res.ok) {
        return Buffer.from(await res.arrayBuffer());
      }
      if (res.status !== 404 || tries === RETRY_404_MS.length) break;
      res.body?.cancel().catch(() => {}); // don't keep its connection over the next try
      const ms = RETRY_404_MS[tries];
      console.error(`tachograph: 404 for ${url}; trying again in ${ms / 1000}s`);
      await new Promise((resolve) => {
        setTimeout(resolve, ms);
        // Out of time: the next fetch fails at once, for the timeout.
        signal.addEventListener("abort", resolve, { once: true });
      });
    }
  } catch (err) {
    if (err.name === "TimeoutError") {
      throw new Error(`${what} timed out after ${FETCH_TIMEOUT_MS / 1000}s for ${url}`);
    }
    const reason = causeOf(err);
    throw new Error(`${what} failed: ${err.message}${reason ? ` (${reason})` : ""} for ${url}`);
  }
  throw new Error(`${what} failed: ${res.status} ${res.statusText} for ${url}`);
}

// causeOf is why fetch failed at the network level (DNS, a refused
// connection, TLS, a proxy): fetch itself only says "fetch failed" and keeps
// the reason in err.cause — an error with a code, an AggregateError of one per
// address tried with an empty message, or a wrapper (a proxy's connection
// error) whose own cause holds the specifics. Every level of that chain is
// named, outermost first (#382). Empty when there is none.
function causeOf(err) {
  const parts = [];
  const seen = new Set();
  for (let c = err.cause, depth = 0; c != null && depth < 5 && !seen.has(c); c = c.cause, depth++) {
    if (typeof c !== "object") {
      parts.push(String(c));
      break;
    }
    seen.add(c);
    const part = describeError(c);
    if (part) parts.push(part);
  }
  return parts.join("; caused by ");
}

// describeError names one error of a cause chain: its message (an
// AggregateError's is empty, so its errors' messages), with its code in front
// unless the message already says it.
function describeError(e) {
  let msg = e.message;
  if (!msg && Array.isArray(e.errors)) {
    msg = e.errors.map((x) => x && x.message).filter(Boolean).join("; ");
  }
  if (e.code && !String(msg).includes(e.code)) {
    msg = msg ? `${e.code}: ${msg}` : e.code;
  }
  return msg || "";
}

// tarBin picks the extractor. On Windows the zip asset needs bsdtar, but PATH
// can resolve Git for Windows' GNU tar, which cannot read zip archives
// ("This does not look like a tar archive"). System32's tar.exe is bsdtar on
// Windows 10 1803+, so prefer it explicitly; elsewhere the system tar handles
// our tar.gz (bsdtar on macOS, GNU tar on Linux).
function tarBin() {
  if (process.platform !== "win32") return "tar";
  const sys = path.join(
    process.env.SystemRoot || "C:\\Windows",
    "System32",
    "tar.exe",
  );
  return fs.existsSync(sys) ? sys : "tar";
}

async function main() {
  const { asset, binary } = assetFor(process.platform, process.arch);

  const buf = await fetchBuffer(downloadURL(version, asset), "download");

  // Verify the archive against GoReleaser's published checksums.txt before
  // extracting and running it, so a corrupted/tampered/partial download is
  // caught rather than executed.
  const sums = await fetchBuffer(checksumsURL(version), "checksums download");
  const want = checksumFor(sums.toString("utf8"), asset);
  if (!want) {
    throw new Error(`no checksum listed for ${asset}`);
  }
  const got = crypto.createHash("sha256").update(buf).digest("hex");
  if (got !== want) {
    throw new Error(`checksum mismatch for ${asset}: expected ${want}, got ${got}`);
  }

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "tacho-"));
  const binPath = path.join(binDir, binary);
  try {
    fs.writeFileSync(path.join(tmp, asset), buf);

    // Run inside tmp with relative names only: GNU tar (which can shadow
    // bsdtar in PATH, e.g. Git for Windows' usr/bin) parses the colon in
    // absolute Windows paths ("C:\...") as a remote host:path spec and fails
    // with "Cannot connect to C:".
    execFileSync(tarBin(), ["-xf", asset], { cwd: tmp, stdio: "inherit" });

    const extracted = path.join(tmp, binary);
    if (!fs.existsSync(extracted)) {
      throw new Error(`extracted archive but ${binary} not found in it`);
    }
    // Copy just the binary; the archive also carries LICENSE/README, which
    // don't belong in bin/.
    fs.mkdirSync(binDir, { recursive: true });
    fs.copyFileSync(extracted, binPath);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
  if (process.platform !== "win32") {
    fs.chmodSync(binPath, 0o755);
  }
  console.log(`tachograph: installed ${binary} ${version}`);
}

main().catch((err) => {
  console.error(`\n${err.message}\n`);
  console.error(
    "You can install from source instead:\n" +
      "  go install github.com/kosako/tachograph/cmd/tacho@latest\n",
  );
  process.exit(1);
});
