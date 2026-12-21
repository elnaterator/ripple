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

## 010 Marker-based change detection core - SHIPPED

Replace the single mutable snapshot with write-once green markers keyed
`<prefix>/<target>/<step>/<hash>`, and make ripple wrap CI commands directly. Covers: the
`Store` interface with a `dir` backend; `ripple run <target>:<step> -- <cmd>` (skip on hit, run
and mark on miss, fail safe on store errors, `-force`); `ripple status` dry run; target `deps:`
and top-level `global:` paths folded into hashes; `hash`/`changed` answered from markers; and a
`StateVersion` bump. Replaces 001, 002, 003, 004, 008.

Notes: research/markers.md

## 011 Project setup and cloud stores - SHIPPED

Make ripple easy to adopt in any CI. Covers: `ripple init` writing `ripple.yaml` (interactive
target suggestions or flags), the `store:` config block and `RIPPLE_STORE` override, and `s3` /
`gcs` backends that shell out to `aws` / `gcloud` to keep the yaml-only dependency rule.
Replaces 005, 006.

Notes: research/markers.md

## 012 GitHub Actions integration - SHIPPED

First-class GitHub Actions support. Covers: a `gha` store on the Actions cache API isolated
behind `Store`, and a `ripple-action` that installs ripple and exports
`ACTIONS_RUNTIME_TOKEN` / `ACTIONS_RESULTS_URL` to `run:` steps, plus an example workflow.
Replaces 007.

Notes: research/markers.md

## 013 Output artifacts for skipped builds

Let skipped builds still produce artifacts: optional `outputs:` per target, tarred into the store
on a miss and restored on a hit. Deferred until markers prove out. Replaces 009.

Notes: research/markers.md
