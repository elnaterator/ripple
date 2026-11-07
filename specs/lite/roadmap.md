# Roadmap

Ordered list of work items. Each item has a stable id `<NNN>` (zero-padded, 3 digits,
sequential, never reused).

Status is encoded in the title suffix:

| Suffix | Meaning |
|--------|---------|
| _(none)_ | backlog — not started |
| ` - PLANNED` | a plan exists in `specs/lite/` |
| ` - WIP` | implementation started (branch checked out) |
| ` - BUILT` | code complete, ready to commit |
| ` - SHIPPED` | committed, pushed, PR open |

<!-- Add items below. Example:

## 001 Example feature title

Issue: PROJ-123   (optional, when pulled from an issue store)

Short description of the work. Acceptance criteria, constraints, links.

-->

## 001 Store interface and dir store

Add a `Store` (`Has`/`Put` on string keys) abstraction for write-once green markers keyed
`<prefix>/<target>/<step>/<hash>`, plus a `dir` backend built on `os.Root`. Foundation for
replacing the single mutable snapshot, which breaks on partial failures, branches and races.

Notes: research/markers.md

## 002 ripple run wraps commands

`ripple run <target>:<step> -- <cmd>` hashes before running, skips with exit 0 on a marker hit,
otherwise runs the command (stdio passthrough, signal forwarding), writes the marker on exit 0
and exits with the command's code. Step name and command string go into the key. `-force` /
`RIPPLE_FORCE=1` always runs; store errors fail safe (read error → run, write error → warn).

Notes: research/markers.md

## 003 ripple status dry run

`ripple status` prints a hit/miss table per `target:step` without running anything.

Notes: research/markers.md

## 004 Target deps and global paths

Add `deps:` to targets (dependency hashes fold into the dependent's hash, cycles rejected) and a
top-level `global:` path list folded into every target hash. Bump `StateVersion`.

Notes: research/markers.md

## 005 ripple init

`ripple init` writes `ripple.yaml`: interactive (suggest targets from top-level dirs, pick a
store) or non-interactive via flags. Adds the `store:` config block and `RIPPLE_STORE` env
override.

Notes: research/markers.md

## 006 S3 and GCS stores

`s3` and `gcs` backends that shell out to `aws` / `gcloud` so ripple keeps `gopkg.in/yaml.v3` as
its only dependency and inherits the CLIs' credential chains.

Notes: research/markers.md

## 007 GitHub Actions cache store

`gha` backend on the Actions cache API, plus a small `ripple-action` that exports
`ACTIONS_RUNTIME_TOKEN` / `ACTIONS_RESULTS_URL` to `run:` steps. The API is internal, so keep it
isolated behind `Store`.

Notes: research/markers.md

## 008 Move hash/changed onto markers

Keep `hash` and `changed` for matrix pipelines, but answer `changed` from the store's markers
instead of a snapshot file.

Notes: research/markers.md

## 009 Output artifacts for skipped builds

Optional `outputs:` per target: tar declared outputs into the store on a miss and restore them on
a hit, so skipped builds still produce artifacts. Deferred until markers prove out.

Notes: research/markers.md
