---
roadmap_id: 012
issue: n/a
branch: feat/012-github-actions-integration
---

# Plan: 012 GitHub Actions integration

## Overview

011 made ripple portable (`dir`, `s3`, `gcs`), but GitHub Actions users still need a bucket and
credentials, or an `actions/cache` step around a `dir` store. Most repos already have the Actions
cache for free. This item makes it a first-class marker store. See `research/markers.md` (`gha`
row).

The catch: the cache API needs `ACTIONS_RUNTIME_TOKEN` and `ACTIONS_RESULTS_URL`, which the runner
gives only to JavaScript actions, not to `run:` steps. So we ship a tiny action that installs
ripple and exports those two variables to later steps.

In scope:

- `gha` store on the Actions cache service (v2 twirp API), isolated behind `Store` so API churn
  stays in one file.
- `gha` in `store:` config (`type: gha`, optional `prefix`) and spec syntax (`gha`, `gha:<prefix>`).
- `ripple-action`: `action.yml` at repo root (`uses: elnaterator/ripple@v1`), installs ripple and
  exports the cache env vars.
- Release workflow so the action has binaries to download.
- Example workflow + docs.

## Acceptance criteria

- [x] Spec `gha` and `gha:<prefix>` parse; config `store: {type: gha, prefix: ...}` validates;
      `bucket` / `path` on a gha store → error naming the field.
- [x] `gha` store `Has`: POST `GetCacheEntryDownloadURL` with the exact key, no restore keys, and a
      fixed ripple `version`; `ok: true` → hit, `ok: false` → miss, any other response → error.
- [x] `gha` store `Put`: `CreateCacheEntry` → PUT empty blob to the signed URL
      (`x-ms-blob-type: BlockBlob`) → `FinalizeCacheEntryUpload`. An "already exists" answer from
      `CreateCacheEntry` counts as success (markers are write-once and identical).
- [x] Requests send `Authorization: Bearer $ACTIONS_RUNTIME_TOKEN` and hit
      `$ACTIONS_RESULTS_URL/twirp/github.actions.results.api.v1.CacheService/<Method>`. Each call
      has a timeout (reuse the 30s cloud default).
- [x] Fail safe: missing env vars, HTTP errors, bad JSON, timeouts → error from `Has`/`Put` (warn +
      run / warn only), never a usage error at `OpenStore` and never a skip.
- [x] Marker keys map to cache keys `ripple-marker:<marker key>` (stays under the 512-char limit;
      keys never contain commas — already guaranteed by name validation).
- [x] `action.yml` (JS action, `node24`, zero npm deps) downloads the release binary for the
      runner OS/arch, puts it on `PATH`, and appends `ACTIONS_RUNTIME_TOKEN` and
      `ACTIONS_RESULTS_URL` to `$GITHUB_ENV`. Input `version` (default: the action's own ref, or
      `latest` when that is not a tag).
- [ ] Release workflow: on `v*` tag, builds `ripple_<os>_<arch>` for linux/darwin/windows ×
      amd64/arm64 with `go build`, uploads to a GitHub Release with a `checksums.txt`; the action
      verifies the checksum. The workflow also moves the major tag (`v1`) to the new release so
      `uses: elnaterator/ripple@v1` tracks the latest `v1.x.y`. Assets download without a token
      (public repo); private forks use `from-source: true`. _Unverified until the first tag is
      pushed; actionlint passes and the build loop runs locally._
- [ ] CI exercises the real cache: a job uses the local action (`uses: ./`, building from source
      instead of downloading) and runs `ripple run` twice with `RIPPLE_STORE=gha:ci-<run id>` —
      first runs, second skips. _Job written; runs on first push._
- [x] `make check` passes (lint, govulncheck, ≥80% coverage). No new Go deps (stdlib `net/http`).
- [x] README (gha store, action usage, example workflow, branch-scope caveat) and AGENTS.md
      (structure, gotchas) updated.

## Open questions

All resolved 2026-12-19: user accepted the proposed defaults below (release binaries on GitHub
Releases).

- [x] **Action install source** — no releases exist yet. — _proposed: add the tag-triggered release
      workflow in this item and have the action download release binaries (fast, no Go needed on
      the runner). Fallback input `from-source: true` runs `go install` (used by our own CI job)._
- [x] **Action location** — _proposed: `action.yml` at repo root, so users write
      `uses: elnaterator/ripple@v1`. No separate `ripple-action` repo._
- [x] **Spec syntax** — _proposed: `gha` (no prefix) and `gha:<prefix>`; `ParseStoreSpec` accepts a
      bare `gha` as the one type with no required arg._
- [x] **Exporting the runtime token to all later steps** — _proposed: accept it (same as
      `crazy-max/ghaction-github-runtime`); the token is job-scoped and masked in logs. Document it._

## Design

**Cache API** (twirp JSON over HTTP, `CacheService`):

| Method | Request | Response |
|--------|---------|----------|
| `GetCacheEntryDownloadURL` | `{key, restore_keys: [], version}` | `{ok, signed_download_url, matched_key}` |
| `CreateCacheEntry` | `{key, version}` | `{ok, signed_upload_url}` |
| `FinalizeCacheEntryUpload` | `{key, size_bytes, version}` | `{ok, entry_id}` |

`version` is a fixed string (`sha256("ripple-marker-v1")` hex), so ripple entries never collide
with `actions/cache` entries sharing a key. `Has` checks `ok` and that `matched_key == key`
(defensive against prefix matching). Never downloads the blob.

**Store** (`internal/ripple/store_gha.go`, new):

```go
type ghaStore struct {
    baseURL, token string        // from env at OpenStore time; empty → Has/Put error
    client  *http.Client         // injectable; tests use httptest.Server
    timeout time.Duration
}
```

`OpenStore` reads `ACTIONS_RESULTS_URL` / `ACTIONS_RUNTIME_TOKEN` through a `getenv` passed in
(keeps tests hermetic). Missing vars are reported lazily by `Has`/`Put` with a hint to add
`elnaterator/ripple` action. Responses capped with `io.LimitReader`. `StoreSpec.Validate` gains
the `gha` case; `String()` prints `gha` / `gha:<prefix>`.

Scope note for docs: cache entries are branch-scoped. A PR reads its own branch's and the base
branch's entries; main's markers help every PR, a feature branch's markers don't help siblings.

**Action** (`action.yml` + `action/index.js`, new): Node script using only built-ins
(`fs`, `https`, `crypto`, `child_process`). Steps: resolve version → download
`ripple_<os>_<arch>[.exe]` + `checksums.txt` from the release → verify sha256 → install to
`$RUNNER_TOOL_CACHE/ripple/<version>` → append to `$GITHUB_PATH` → append the two vars to
`$GITHUB_ENV`. `from-source: true` instead runs `go install github.com/elnaterator/ripple@<ref>`
(or `go build` in `$GITHUB_ACTION_PATH`).

**Touches:**

- `internal/ripple/store.go` (mod) — `gha` type in spec/validate/open
- `internal/ripple/store_gha.go` (new) — cache API client store
- `internal/ripple/store_gha_test.go` (new) — httptest fake of the 3 endpoints + blob PUT
- `internal/ripple/config.go` (mod) — accept `type: gha`
- `internal/ripple/store_test.go`, `config_test.go` (mod)
- `internal/cli/cli.go` (mod) — pass getenv into `OpenStore`, usage text
- `action.yml`, `action/index.js` (new)
- `.github/workflows/release.yml` (new), `.github/workflows/ci.yml` (mod — gha smoke job)
- `examples/github-actions.yml` (new)
- `README.md`, `AGENTS.md` (mod)

## As built

Differences from the design above, decided during the build:

- `OpenStore(spec, baseDir, getenv)` gained a `getenv` parameter; the CLI passes its own.
- `Has`: HTTP 404 also counts as a miss; an `ok: true` answer with no `matched_key` counts as a hit.
  Responses decode both snake_case and camelCase field names (protobuf JSON servers emit either).
- `Put`: whole Has/Put sequence shares one 30s timeout; `CreateCacheEntry` 409 → success,
  `ok: false` → error ("another job may be writing it"). Upload is a bare `PUT` with
  `x-ms-blob-type: BlockBlob`, no token.
- `github-token` is only used for the release lookup on the GitHub API (rate limits). Asset downloads
  are anonymous, so private forks need `from-source: true`.
- Major-tag refs (`@v1`) resolve to the newest `v1.x.y` via the releases API; non-tag refs
  (`@main`, sha) install the latest release.
- `ripple init` interactive prompt offers `gha` (with optional prefix).
- Action script has `node:test` unit tests (`action/index.test.js`), run in the CI `check` job.

## Steps

- [x] Spec/config: `gha` type, bare `gha` spec, validation + tests.
- [x] `ghaStore` Has/Put against an httptest fake: hit, miss, already-exists, 401, 500, bad JSON,
      timeout, missing env; assert URLs, headers, bodies.
- [x] Wire into `OpenStore` + CLI getenv; usage text.
- [x] Release workflow (`go build` matrix, checksums, `gh release create`).
- [x] `action.yml` + `action/index.js` (download, verify, PATH, env export, from-source mode).
- [x] CI job using `uses: ./` with `from-source: true`; run twice, assert second skips.
- [x] Example workflow, README, AGENTS.md.
- [x] `make check` green.

## Testing

```bash
make test
make check
```

Real API check: push the branch and confirm the CI `gha-smoke` job logs a run then a skip. Release
workflow: dry-run by pushing a `v0.0.0-test` tag on a fork or verifying the build matrix locally:

```bash
GOOS=linux GOARCH=arm64 go build -o /tmp/ripple_linux_arm64 .
```

## Out of scope

- `outputs:` / artifact restore (013).
- Native JS action logic beyond install + env export (no wrapping of `ripple run` in the action).
- Cache cleanup / eviction tooling (GitHub evicts after 7 days unused / 10 GB).
- Homebrew / other distribution channels.
- Legacy v1 cache API (`ACTIONS_CACHE_URL`); v2 only.
