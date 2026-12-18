---
roadmap_id: 010
issue: n/a
branch: feat/010-marker-change-detection
---

# Plan: 010 Marker-based change detection core

## Overview

Replace the single mutable `state.json` snapshot with write-once **green markers** keyed
`<prefix>/<target>/<step>/<hash>`, and let ripple wrap CI commands directly. The snapshot model
breaks on partial failure, branches, and races (see `research/markers.md`); immutable
per-target/per-step markers fix all three and remove the "missing base" concept.

In scope:

- `Store` interface (`Has` / `Put`) with a `dir` backend built on `os.Root`.
- `ripple run <target>:<step> [-force] -- <cmd...>`: hash first, skip on hit, run and mark on
  miss, pass through stdio and exit code, forward SIGINT/SIGTERM, fail safe on store errors.
- `ripple status`: dry-run hit/miss table per `target:step`.
- Config: per-target `deps:` (cycle-checked) and top-level `global:` paths, folded into hashes.
- `hash` / `changed` answered from markers instead of a snapshot file.
- `StateVersion` bump (hash inputs change).

## Acceptance criteria

- [x] `ripple run api:test -- <cmd>` on a miss runs `<cmd>` with stdio passed through, writes
      the marker on exit 0, writes nothing on non-zero, and exits with the command's code.
- [x] A second `ripple run api:test -- <cmd>` with unchanged inputs prints
      `skip api:test (hit <short-hash>)` to stderr, does not run `<cmd>`, exits 0.
- [x] `-force` (or `RIPPLE_FORCE=1`) always runs the command, and still writes the marker on success.
- [x] Hash is computed **before** the command runs; a command that edits target files still
      writes the pre-run key.
- [x] Store `Has` error → warn on stderr, treat as miss, run. Store `Put` error → warn, exit with
      the command's code (not 1).
- [x] SIGINT/SIGTERM received by ripple are forwarded to the child; no marker is written.
- [x] Editing a file under a `deps:` target changes the hash of every dependent target
      (transitively). Editing a `global:` path changes every target's hash.
- [x] Config validation rejects: unknown dep names, self-deps, dep cycles (error names the cycle),
      invalid `global` patterns.
- [x] `ripple status -step test` prints a `target  step  hit|miss  hash` table; exits 0.
- [x] `ripple changed -step test [-format text|json|github]` lists targets with no marker for
      that step; `github` format output keys unchanged (`<target>`, `any`, `changed`).
- [x] `ripple hash` prints per-target hashes (JSON) without writing anything; `-o` / `-base`
      snapshot flags are removed.
- [x] `StateVersion` is 2 and is part of every hash.
- [x] `make check` passes (lint, govulncheck, ≥80% coverage). No new third-party deps.
- [x] README and AGENTS.md describe the marker model; snapshot docs removed.

## Open questions

All resolved 2026-12-17: user accepted the proposed defaults below.

- [x] **Does the wrapped command string go into the hash?** Research says yes, but then
      `status` / `changed` can't compute keys without knowing each step's command. —
      _proposed: no. Hash = target files + patterns + deps + global + StateVersion. Step is in the key path, not the hash.
      Command changes usually live in workflow files, which `global:` covers. `-force` handles the
      rest._
- [x] **How is the store chosen before 011 lands** (011 owns the `store:` block and
      `RIPPLE_STORE`)? — _proposed: a `-store` flag on `run` / `status` / `changed`, default
      `dir:.ripple/markers` (relative to config dir). Accepts only `dir:<path>` for now, using the
      same `type:arg` syntax 011 will reuse for `RIPPLE_STORE`._
- [x] **What does `status` / `changed` check when steps aren't declared in config?** —
      _proposed: a required `-step <name>` flag (comma-separated list allowed for `status`).
      Declaring steps in `ripple.yaml` is out of scope._
- [x] **Break `hash -o` / `changed -base` outright, or deprecate?** Pre-1.0, single user. —
      _proposed: remove outright; `changed -base` errors with a message pointing at `-step`._

## Design

**Hashing** (`internal/ripple/hash.go`):

- Keep the per-target file hash (patterns + matched files). Call it the *own* hash.
- `global:` is hashed once the same way (patterns + matched files).
- Effective target hash = sha256 of `v<StateVersion>\n` + `global:<hash>\n` + `own:<hash>\n` +
  `dep:<name>:<effective hash>\n` for each direct dep, sorted. Computed in topological order, memoized.
- Marker key = `<prefix>/<target>/<step>/<effective hash hex>`. The step lives only in the path,
  not in the hash, so `ripple hash` output maps 1:1 to marker filenames
  (`ls .ripple/markers/api/test/` shows the hash `ripple hash` printed for `api`). `HashTargets`
  stays step-agnostic, useful for matrix fan-out.

**Config** (`config.go`):

```go
type Target struct {
    Paths []string `yaml:"paths"`
    Deps  []string `yaml:"deps"`
}
type Config struct {
    Global  []string          `yaml:"global"`
    Targets map[string]Target `yaml:"targets"`
}
```

Cycle detection via DFS with an on-stack set; error message like `dep cycle: a -> b -> a`.

**Store** (`store.go`, `store_dir.go`):

```go
type Store interface {
    Has(ctx context.Context, key string) (bool, error)
    Put(ctx context.Context, key string) error
}
func MarkerKey(prefix, target, step, hash string) string // "<prefix>/<target>/<step>/<hex>"
func OpenStore(spec, baseDir string) (Store, error)       // "dir:<path>"
```

`dirStore` creates its root with `MkdirAll`, opens it with `os.OpenRoot`, `Has` = `Lstat`,
`Put` = `MkdirAll` parent + create-if-absent empty file (idempotent). Step names validated with
the same regexp as target names, so keys can't contain `/` or `..`.

**Run** (`run.go` in `internal/ripple`, flags in `internal/cli`):

1. Parse `<target>:<step>`; validate both names; target must exist.
2. Compute hashes → key. If not forced, `Has(key)`; hit → print skip line, return 0.
3. `exec.CommandContext` with stdio inherited. `signal.Notify` for SIGINT/SIGTERM, forward to
   the child process. Wait.
4. Exit 0 → `Put(key)` (warn on error). Return child's exit code (`ExitError.ExitCode()`; 1 if
   the command couldn't start, with the error printed).

`Run` in `cli` gains `stdin io.Reader` only if needed for tests; real runs use `os.Stdin`.
Signal forwarding lives behind a small function so tests can exercise it with a child that
traps signals (`sh -c 'trap ...'`), skipped on Windows.

**Changed / status** share one helper: for each target, compute key for `step`, `Has` it. Store
errors → warn, count as miss.

**Touches:**

- `internal/ripple/config.go` (mod) — `Deps`, `Global`, dep validation + cycle check
- `internal/ripple/hash.go` (mod) — global + deps folding, step key
- `internal/ripple/state.go` (del) — snapshot logic removed; `StateVersion = 2` moved to `hash.go`
- `internal/ripple/store.go` (new) — interface, key builder, `OpenStore`, `dir` backend (kept in
  one file; it's small)
- `internal/ripple/run.go` (new) — exec + signal forwarding + mark logic
- `internal/ripple/ripple_test.go` (mod), `store_test.go` (new), `run_test.go` (new)
- `internal/cli/cli.go` (mod) — `run`, `status`, reworked `hash` / `changed`, usage text
- `internal/cli/cli_test.go` (mod)
- `README.md` (mod), `AGENTS.md` (mod)

## As built

Differences from the design above, decided during the build:

- The `dir` backend lives in `store.go`, not a separate `store_dir.go`.
- `.ripple/` (`StoreDir`) is always left out of file listing. Without that, writing a marker under
  the default `.ripple/markers` would change the hash of any target or `global` pattern that covers
  it (for example `**`).
- Marker file names are the hash hex without the `sha256:` prefix that `ripple hash` prints.
- The wrapped command runs in ripple's working directory, not the config's directory.
- A command that can't start exits 1. A child killed by a signal exits 128+signal.
- `status` / `changed` lookups go through `ripple.Lookup`; a store read error warns and counts as a miss.

## Steps

- [x] Config: add `Deps` / `Global`, validation (unknown, self, cycle, bad patterns) + tests.
- [x] Hashing: global hash, dep folding in topo order, `StateVersion = 2` + tests
      (dep change ripples transitively; global change hits all; version is in hash).
- [x] Store: interface, `MarkerKey`, `dir` backend, `OpenStore("dir:...")` + tests
      (Has miss/hit, Put idempotent, bad spec, key can't escape root).
- [x] Run core: hit/miss/force, exit-code passthrough, pre-run hashing, Has/Put error handling,
      signal forwarding + tests using a fake `Store` and `sh -c` children.
- [x] CLI: `run` subcommand (`--` separator, `-force`, `RIPPLE_FORCE`, `-store`), `status`,
      `changed -step`, `hash` without snapshot flags; update usage + tests.
- [x] Remove snapshot code paths and their tests.
- [x] Docs: README (quick start with `ripple run`, `deps` / `global`, marker model),
      AGENTS.md (structure, gotchas: markers, `StateVersion`).
- [x] `make check` green.

## Testing

```bash
make test
make check
```

Manual smoke test in a temp git repo:

```bash
cat > ripple.yaml <<'EOF'
global: [ci.sh]
targets:
  lib: { paths: [lib] }
  api: { paths: [api], deps: [lib] }
EOF
ripple run api:test -- sh -c 'echo running; exit 0'   # runs, marks
ripple run api:test -- sh -c 'echo running; exit 0'   # skip api:test (hit ...)
echo x >> lib/a.txt
ripple status -step test                               # api miss, lib miss
ripple run api:test -- false; echo $?                  # 1, no marker
ripple changed -step test -format github
```

## Out of scope

- `store:` config block, `RIPPLE_STORE`, `s3` / `gcs` backends, `ripple init` (011).
- `gha` store and `ripple-action` (012).
- `outputs:` / artifact restore for skipped builds (013).
- Declaring steps or commands in `ripple.yaml`.
- Marker garbage collection / TTL.
