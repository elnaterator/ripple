// ripple GitHub Action: installs ripple and exports the Actions cache
// credentials (ACTIONS_RUNTIME_TOKEN, ACTIONS_RESULTS_URL) to later steps.
// The runner only hands those to JavaScript actions, not to run: steps, and
// ripple's gha store needs them. Uses Node built-ins only (no npm install).
"use strict";

const crypto = require("node:crypto");
const fs = require("node:fs");
const https = require("node:https");
const os = require("node:os");
const path = require("node:path");
const { execFileSync } = require("node:child_process");

const DEFAULT_REPO = "elnaterator/ripple";
const TRUSTED_TOKEN_HOSTS = new Set(["api.github.com"]);

function input(name) {
  return (process.env[`INPUT_${name.replace(/ /g, "_").toUpperCase()}`] || "").trim();
}

function appendFileCommand(envVar, name, value) {
  const file = process.env[envVar];
  if (!file) throw new Error(`${envVar} is not set (not running in GitHub Actions?)`);
  if (name === undefined) {
    fs.appendFileSync(file, `${value}${os.EOL}`);
    return;
  }
  const delim = `ripple_${crypto.randomUUID()}`;
  fs.appendFileSync(file, `${name}<<${delim}${os.EOL}${value}${os.EOL}${delim}${os.EOL}`);
}

function info(msg) {
  process.stdout.write(`${msg}${os.EOL}`);
}

function warn(msg) {
  process.stdout.write(`::warning::${msg}${os.EOL}`);
}

// get fetches a URL, following redirects. The token is only sent to the
// GitHub API host, never to redirect targets.
function get(url, { token, accept, redirects = 5 } = {}) {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    if (u.protocol !== "https:") return reject(new Error(`refusing non-https URL ${url}`));
    const headers = { "User-Agent": "ripple-action", Accept: accept || "*/*" };
    if (token && TRUSTED_TOKEN_HOSTS.has(u.host)) headers.Authorization = `Bearer ${token}`;
    https
      .get(u, { headers, timeout: 60_000 }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          res.resume();
          if (redirects <= 0) return reject(new Error(`too many redirects for ${url}`));
          const next = new URL(res.headers.location, u).toString();
          return resolve(get(next, { token, accept, redirects: redirects - 1 }));
        }
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => {
          const body = Buffer.concat(chunks);
          if (res.statusCode !== 200) {
            return reject(new Error(`GET ${url}: HTTP ${res.statusCode}: ${body.toString().slice(0, 200)}`));
          }
          resolve(body);
        });
        res.on("error", reject);
      })
      .on("timeout", function () {
        this.destroy(new Error(`GET ${url}: timed out`));
      })
      .on("error", reject);
  });
}

function platform() {
  const goos = { linux: "linux", darwin: "darwin", win32: "windows" }[process.platform];
  const goarch = { x64: "amd64", arm64: "arm64" }[process.arch];
  if (!goos || !goarch) throw new Error(`unsupported runner platform ${process.platform}/${process.arch}`);
  return { goos, goarch, exe: goos === "windows" ? ".exe" : "" };
}

const FULL_TAG = /^v\d+\.\d+\.\d+$/;
const MAJOR_TAG = /^v(\d+)$/;

function semverKey(tag) {
  return tag.slice(1).split(".").map(Number);
}

function compareTags(a, b) {
  const ka = semverKey(a);
  const kb = semverKey(b);
  for (let i = 0; i < 3; i++) if (ka[i] !== kb[i]) return ka[i] - kb[i];
  return 0;
}

// resolveVersion turns the version input (or the action's own ref) into a
// concrete release tag.
async function resolveVersion(repo, token) {
  let want = input("version") || process.env.GITHUB_ACTION_REF || "latest";
  if (FULL_TAG.test(want)) return want;
  const major = MAJOR_TAG.exec(want);
  if (!major && want !== "latest") {
    info(`ref ${want} is not a release tag; installing the latest release`);
    want = "latest";
  }
  const body = await get(`https://api.github.com/repos/${repo}/releases?per_page=100`, {
    token,
    accept: "application/vnd.github+json",
  });
  const tags = JSON.parse(body.toString())
    .filter((r) => !r.draft && !r.prerelease && FULL_TAG.test(r.tag_name))
    .map((r) => r.tag_name)
    .filter((t) => !major || t.startsWith(`v${major[1]}.`))
    .sort(compareTags);
  if (tags.length === 0) throw new Error(`no ${major ? `v${major[1]}.x.y ` : ""}release found in ${repo}`);
  return tags[tags.length - 1];
}

async function installRelease(repo, token) {
  const { goos, goarch, exe } = platform();
  const version = await resolveVersion(repo, token);
  const asset = `ripple_${goos}_${goarch}${exe}`;
  const base = `https://github.com/${repo}/releases/download/${version}`;
  info(`Installing ripple ${version} (${asset})`);

  const [bin, sums] = await Promise.all([get(`${base}/${asset}`), get(`${base}/checksums.txt`)]);
  const line = sums
    .toString()
    .split(/\r?\n/)
    .map((l) => l.trim().split(/\s+/))
    .find((parts) => parts[1] === asset || parts[1] === `*${asset}`);
  if (!line) throw new Error(`${asset} missing from checksums.txt`);
  const got = crypto.createHash("sha256").update(bin).digest("hex");
  if (got !== line[0]) throw new Error(`checksum mismatch for ${asset}: got ${got}, want ${line[0]}`);

  const dir = path.join(process.env.RUNNER_TOOL_CACHE || process.env.RUNNER_TEMP || os.tmpdir(), "ripple", version, goarch);
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, `ripple${exe}`), bin, { mode: 0o755 });
  return { dir, version };
}

function installFromSource() {
  const { exe } = platform();
  const src = process.env.GITHUB_ACTION_PATH || path.resolve(__dirname, "..");
  const dir = path.join(process.env.RUNNER_TEMP || os.tmpdir(), "ripple-src-bin");
  fs.mkdirSync(dir, { recursive: true });
  info(`Building ripple from ${src}`);
  execFileSync("go", ["build", "-trimpath", "-o", path.join(dir, `ripple${exe}`), "."], {
    cwd: src,
    stdio: "inherit",
    env: { ...process.env, CGO_ENABLED: "0" },
  });
  return { dir, version: "source" };
}

function exportCacheEnv() {
  const token = process.env.ACTIONS_RUNTIME_TOKEN;
  const url = process.env.ACTIONS_RESULTS_URL;
  if (!token || !url) {
    warn("ACTIONS_RUNTIME_TOKEN / ACTIONS_RESULTS_URL not available; the gha store will fall back to running every step");
    return;
  }
  info(`::add-mask::${token}`);
  appendFileCommand("GITHUB_ENV", "ACTIONS_RUNTIME_TOKEN", token);
  appendFileCommand("GITHUB_ENV", "ACTIONS_RESULTS_URL", url);
}

async function main() {
  const repo = process.env.GITHUB_ACTION_REPOSITORY || DEFAULT_REPO;
  const token = input("github-token");
  const { dir, version } = input("from-source") === "true" ? installFromSource() : await installRelease(repo, token);
  appendFileCommand("GITHUB_PATH", undefined, dir);
  appendFileCommand("GITHUB_OUTPUT", "version", version);
  exportCacheEnv();
  info(`ripple ${version} installed to ${dir}`);
}

if (require.main === module) {
  main().catch((err) => {
    process.stdout.write(`::error::${err.message}${os.EOL}`);
    process.exitCode = 1;
  });
}

module.exports = { compareTags, platform, resolveVersion };
