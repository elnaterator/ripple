# Content-addressed green markers

Design notes from the 2026-11-06 discussion on where ripple stores hashes and how it wraps CI
commands.

## Problem with the single-snapshot model

Today `ripple hash -o state.json` saves one "last green" snapshot and `ripple changed` diffs
against it. That breaks down in real pipelines:

- **Partial failure.** `api` passes, `web` fails. Saving the whole snapshot makes `web` skip next
  time; saving nothing rebuilds `api`. State has to be per target.
- **Branches.** A feature branch has no base, so it builds everything. PRs should read main's
  state but never write it.
- **Races.** An older run that finishes late overwrites a newer snapshot and causes wrong skips.
- **Mutable "latest" blob** needs locking or accepts last-write-wins.

## Markers

Store write-once markers keyed by content instead of a mutable snapshot:

```
<prefix>/<target>/<step>/<hash>
```

- Marker exists → that exact content already passed that step → skip.
- After a step goes green → write its marker.
- Miss (or store read error) → run. Fails safe.

This fixes partial failure (per target and step), branches (any branch that built hash X green
counts; a revert hits the old marker), and races (keys are immutable and writes idempotent).
There is no "base" concept left to go missing.

The hash covers: the target's own files and patterns, the hashes of its `deps`, the `global`
paths, the step name, the wrapped command string, and `StateVersion`.

## Store interface

```go
type Store interface {
    Has(ctx context.Context, key string) (bool, error)
    Put(ctx context.Context, key string) error
}
```

| Store | Implementation | Notes |
|-------|----------------|-------|
| `dir` | `os.Root`, touch a file | tests, self-hosted runners, any CI cache step |
| `s3` | shell out to `aws s3api head-object` / `put-object` | free credential chain (env, OIDC, IMDS); keeps the yaml-only dependency rule. Hand-rolled SigV4 later if needed |
| `gcs` | shell out to `gcloud storage`, or HTTP JSON API + `gcloud auth print-access-token` | same idea |
| `gha` | GitHub Actions cache API | needs `ACTIONS_RUNTIME_TOKEN` + `ACTIONS_RESULTS_URL`, which only JS actions get, not `run:` steps. Ship a small `ripple-action` that exports them. The API is internal (v2 twirp) and can change, so isolate it behind the interface |

Store write failures warn but don't fail (fork PRs have no write creds, so they run read-only).
`RIPPLE_STORE=dir:/tmp/x` overrides config for local testing and forks.

Rejected: git notes / orphan branch (push perms, extra fetches, history noise).

## `ripple run`

```
ripple run api:test  -- go test ./services/api/...
ripple run web:build -- npm run build
```

1. Hash the target **before** running, so a command that edits files can't poison the key.
2. Marker exists → print `skip api:test (hit abc123)`, exit 0.
3. Miss → exec the command with stdio passed through, forward SIGINT/SIGTERM.
4. Exit 0 → write the marker. Always exit with the command's code.

`-force` / `RIPPLE_FORCE=1` always runs. Flaky tests that passed once stay skipped for that hash;
`-force` is the escape hatch.

`ripple status` is the dry run: a hit/miss table per `target:step`.

## Config additions

```yaml
store:
  type: s3            # gha | s3 | gcs | dir
  bucket: ci-ripple
  prefix: myrepo/
global: [.github/workflows, .tool-versions]   # folded into every target hash
targets:
  lib: { paths: [libs/shared] }
  api: { paths: [services/api, go.mod, go.sum], deps: [lib] }
```

`deps` makes a library change ripple into its consumers; validation must reject cycles.
`global` covers things that affect every result (workflow files, toolchain versions).

`ripple init` writes this file: interactive (detect top-level dirs, suggest targets, pick a
store) or non-interactive via flags.

## Known gap: skipped builds produce no artifacts

A hit on `api:build` means no binary for later steps. Markers fit pure pass/fail steps (test,
scan, lint) cleanly. For v1, document that builds feeding deploys shouldn't be wrapped, or the
deploy is wrapped too (skipping an unchanged deploy is correct anyway). A later `outputs:` field
could tar declared outputs into the store on miss and restore on hit, which turns ripple into a
build cache — bigger scope, deferred.

## Existing `hash` / `changed`

Keep them for matrix pipelines (compute the changed list once, fan out jobs), but answer them
from markers instead of a snapshot file. Hash inputs change, so bump `StateVersion`.
