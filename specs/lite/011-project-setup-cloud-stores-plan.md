---
roadmap_id: 011
issue: n/a
branch: feat/011-project-setup-cloud-stores
---

# Plan: 011 Project setup and cloud stores

## Overview

Make ripple easy to adopt in any CI. 010 shipped the marker model with only a `dir` store chosen
by a `-store` flag. Real pipelines need markers that survive across runners (object storage) and
a quick way to write `ripple.yaml`. See `research/markers.md`.

In scope:

- `store:` block in `ripple.yaml` (`type`, `path`, `bucket`, `prefix`).
- `RIPPLE_STORE=<type>:<arg>` env override (forks, local testing).
- `s3` backend shelling out to `aws s3api`; `gcs` backend shelling out to `gcloud storage`.
  No new Go dependencies (yaml-only rule).
- `ripple init`: writes `ripple.yaml`, interactive (suggest targets from top-level dirs, pick a
  store) or non-interactive via flags.

## Acceptance criteria

- [x] `store:` block parses and validates: `type` ∈ `dir|s3|gcs`; `dir` needs `path` (defaults to
      `.ripple/markers`); `s3`/`gcs` need `bucket`; `prefix` optional for all; unknown `type` or
      missing required field → config error naming the field.
- [x] Store resolution precedence: `-store` flag (when explicitly set) > `RIPPLE_STORE` >
      config `store:` > default `dir:.ripple/markers`. Same for `run`, `status`, `changed`.
- [x] Spec syntax shared by flag and env: `dir:<path>`, `s3:<bucket>[/<prefix>]`,
      `gcs:<bucket>[/<prefix>]`. Bad spec → usage error (exit 2).
- [x] Prefix (from config or spec) lands in marker keys: `<prefix>/<target>/<step>/<hash>`.
- [x] `s3` store: `Has` runs `aws s3api head-object --bucket B --key K`; exit 0 → hit, not-found
      (404 / `Not Found` on stderr) → miss, anything else → error. `Put` runs
      `aws s3api put-object --bucket B --key K` with an empty body.
- [x] `gcs` store: `Has` runs `gcloud storage objects describe gs://B/K`; exit 0 → hit,
      not-found → miss, else error. `Put` uploads an empty object to `gs://B/K`.
- [x] Cloud store errors stay fail safe (existing `run` / `Lookup` behavior): missing CLI binary,
      auth failure or timeout → warn + run on `Has`, warn only on `Put`. Each CLI call has a
      timeout (default 30s).
- [x] `ripple init -target api=services/api,go.mod -target web=web [-global .github/workflows]
      [-store s3:bucket/prefix]` writes a valid `ripple.yaml` without prompting.
- [x] `ripple init` with a TTY stdin and no `-target` prompts: one y/n per non-hidden top-level
      dir (suggested as a target with that dir as its path), then store type (+ bucket/prefix).
      Non-TTY and no `-target` → usage error explaining the flags.
- [x] `ripple init` refuses to overwrite an existing file unless `-force`; output always passes
      `ParseConfig` before it is written.
- [x] `make check` passes (lint, govulncheck, ≥80% coverage). No new third-party deps.
- [x] README and AGENTS.md cover `init`, `store:`, `RIPPLE_STORE`, s3/gcs setup (required CLI +
      IAM permissions).

## Open questions

All resolved 2026-12-17: user accepted the proposed defaults below.

- [x] **`store:` schema** (public config API). — _proposed:_
      ```yaml
      store:
        type: s3          # dir | s3 | gcs
        bucket: ci-ripple # s3 / gcs
        prefix: myrepo/   # optional, any type
        path: .ripple/markers  # dir only, relative to config dir
      ```
- [x] **Does `-store` flag stay?** — _proposed: yes, highest precedence, no default value in the
      flag itself (so "unset" is detectable)._
- [x] **Put semantics on S3** — _proposed: plain `put-object` (idempotent, empty body). Skip
      `--if-none-match` conditional writes; markers are identical so overwrite is harmless._
- [x] **Interactive init depth** — _proposed: top-level dirs only (from `git ls-files`, falling back
      to a dir walk), no language detection, no `deps` inference. Users edit the file after._

## Design

**Config** (`config.go`):

```go
type StoreConfig struct {
    Type   string `yaml:"type"`
    Path   string `yaml:"path"`
    Bucket string `yaml:"bucket"`
    Prefix string `yaml:"prefix"`
}
type Config struct {
    Store   *StoreConfig      `yaml:"store"`
    Global  []string          `yaml:"global"`
    Targets map[string]Target `yaml:"targets"`
}
```

Validation in `ParseConfig`. `StoreConfig` is not part of any hash (store location doesn't change
content), so no `StateVersion` bump.

**Store resolution** (`store.go`):

```go
type StoreSpec struct{ Type, Path, Bucket, Prefix string }
func ParseStoreSpec(s string) (StoreSpec, error)          // "s3:bucket/prefix" etc.
func ResolveStore(flag, env string, cfg *StoreConfig) (StoreSpec, error) // precedence
func OpenStore(spec StoreSpec, baseDir string) (Store, error)
```

`OpenStore` keeps returning `Store`; the prefix is threaded into `RunOptions.Prefix` /
`Lookup(prefix)` (already supported, currently always `""`). `MarkerKey` already handles prefix
via `path.Join`, which also normalizes a trailing `/`.

**Cloud stores** (`store_cloud.go`, new): both backends share one exec helper:

```go
type cmdRunner func(ctx context.Context, name string, args []string, stdin io.Reader) (stderr string, exitCode int, err error)
```

Injected as a field so unit tests use a fake runner (assert argv, simulate 404 / auth errors /
missing binary). One integration-style test puts fake `aws` / `gcloud` shell scripts on `PATH`
(skipped on Windows) to cover the real `exec` path. Not-found detection matches stderr
case-insensitively for `404`, `not found`, `NoSuchKey`. Each call wrapped in
`context.WithTimeout`. Keys are already validated name segments (no shell involved; argv only),
and bucket/prefix are validated against a conservative charset.

**Init** (`internal/ripple/init.go` for suggestion + rendering logic, `internal/cli` for flags and
prompts):

- `SuggestTargets(root) []string` — non-hidden top-level dirs, excluding `.ripple`, sorted,
  sanitized to valid names (skip ones that can't be).
- `RenderConfig(InitOptions) ([]byte, error)` — text template with a short comment header, then
  `ParseConfig` round-trip check.
- CLI: `-target name=p1,p2` (repeatable), `-global p1,p2`, `-store spec`, `-force`, `-c path`.
  Prompts read from the `stdin` var (already swappable in tests); TTY check via
  `os.ModeCharDevice` on `os.Stdin`, behind a var for tests.

**Touches:**

- `internal/ripple/config.go` (mod) — `StoreConfig` + validation
- `internal/ripple/store.go` (mod) — `StoreSpec`, `ParseStoreSpec`, `ResolveStore`, `OpenStore`
- `internal/ripple/store_cloud.go` (new) — `s3Store`, `gcsStore`, exec helper
- `internal/ripple/init.go` (new) — target suggestion, config rendering
- `internal/ripple/*_test.go` (mod/new) — config, spec, resolution, cloud stores, init
- `internal/cli/cli.go` (mod) — `init` subcommand, store resolution wired into run/status/changed,
  prefix plumbing, usage text
- `internal/cli/cli_test.go` (mod)
- `README.md`, `AGENTS.md` (mod)

## As built

Differences from the design above, decided during the build:

- `init` CLI code lives in its own file, `internal/cli/init.go` (flags, prompts, overwrite guard).
- The cloud exec helper returns only stderr + error. Not-found is decided from stderr alone, so a
  missing binary or a timeout (stderr dropped) is always an error, never a miss.
- `OpenStore` takes a `StoreSpec` (was a string); `-store` no longer has a flag default.
- `dir` stores accept `prefix` too (config or none via spec), since `MarkerKey` already supports it.
- Interactive `init` re-asks on invalid y/n answers and invalid store input; choosing `dir` writes
  no `store:` block. Rendering uses `yaml.v3` with flow-style path lists plus a short comment header.
- README documents S3 needing `s3:ListBucket` so missing markers read as 404, not 403.

## Steps

- [x] Config: `StoreConfig` parse + validation + tests.
- [x] Spec parsing + precedence resolution + tests (flag > env > config > default; bad specs).
- [x] Thread prefix through CLI → `RunOptions.Prefix` / `Lookup`; test keys land under prefix.
- [x] Exec helper + `s3Store` + tests (fake runner: hit, 404 miss, auth error, missing binary,
      timeout; argv shape).
- [x] `gcsStore` + tests (same matrix).
- [x] Fake-CLI-on-PATH test covering real exec for both backends.
- [x] `ripple init`: suggestion + render + flags path + tests.
- [x] `ripple init` interactive prompts + overwrite guard + tests (scripted stdin).
- [x] Usage text, README, AGENTS.md (structure, gotchas: store precedence, CLI deps for s3/gcs).
- [x] `make check` green.

## Testing

```bash
make test
make check
```

Manual smoke:

```bash
cd "$(mktemp -d)" && git init -q && mkdir -p api web && touch api/a web/b && git add -A
ripple init -target api=api -target web=web -store dir:.ripple/markers
cat ripple.yaml
ripple run api:test -- true && ripple run api:test -- true      # second skips
RIPPLE_STORE=dir:/tmp/rs ripple status -step test                # miss: different store
RIPPLE_STORE=s3:no-such-bucket-xyz/p ripple run api:test -- true # warns, runs, exit 0
```

Optional real-cloud check if credentials are available: `RIPPLE_STORE=s3:<bucket>/ripple-test`
run twice → second skips; `aws s3 ls s3://<bucket>/ripple-test/ --recursive` shows the marker.

## Out of scope

- `gha` store and `ripple-action` (012).
- `outputs:` / artifact restore (013).
- Native SDK / hand-rolled SigV4 clients; Azure or other backends.
- `deps` inference or language detection in `init`.
- Marker expiry / lifecycle policies (document bucket lifecycle rules instead).
