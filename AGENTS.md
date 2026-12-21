# AGENTS.md

Guidance for AI agents (Claude Code and others) working in this repository. This is the single source
of truth. `CLAUDE.md` points here.

## Overview

ripple is a small Go CLI that speeds up CI/CD pipelines. It hashes the files covered by each target
defined in `ripple.yaml` and wraps CI steps (`ripple run <target>:<step> -- <cmd>`). When a step
goes green it writes a write-once marker keyed `<prefix>/<target>/<step>/<hash>` to a store; later
runs with the same content skip that step.

## Project structure

```
ripple/
├── main.go                  # thin entrypoint → cli.Run
├── internal/
│   ├── cli/                 # subcommands (init, run, status, changed, hash), flags, prompts, output formats
│   └── ripple/
│       ├── config.go        # ripple.yaml parsing + validation (store, deps, global, cycle check)
│       ├── glob.go          # glob → regexp matcher (*, ?, **, !exclude)
│       ├── hash.go          # file listing (git ls-files / walk) + effective target hashes
│       ├── store.go         # Store interface, marker keys, store specs + resolution, dir backend
│       ├── store_cloud.go   # s3 / gcs backends (shell out to aws / gcloud)
│       ├── store_gha.go     # gha backend (GitHub Actions cache v2 twirp API, net/http)
│       ├── init.go          # target suggestions + config rendering for `ripple init`
│       └── run.go           # run/skip/mark logic, exec + signal forwarding, marker lookup
├── action.yml               # GitHub Action: install ripple + export cache env (gha store)
├── action/index.js          # the action's code (Node built-ins only, no npm deps)
├── examples/                # example workflows
├── Makefile
└── .github/workflows/
    ├── ci.yml               # make check, action script tests, gha-smoke against the real cache
    └── release.yml          # v*.*.* tag → binaries + checksums.txt, moves the major tag
```

## Common commands

Everything runs through Make (`make help` lists all targets):

| Command | What it does |
|---------|--------------|
| `make run` | Run the CLI (`go run .`) |
| `make test` | Run the test suite |
| `make coverage` | Tests + 80% coverage gate over `./internal/...` |
| `make build` | Build `bin/ripple` |
| `make lint` | golangci-lint (includes gosec) |
| `make security` | govulncheck |
| `make check` | Format + lint + security + build + coverage (run before committing) |

## Conventions

- **Language / toolchain:** Go 1.27, golangci-lint v2 (gofumpt + goimports, gosec, revive),
  govulncheck. The only third-party dependency is `gopkg.in/yaml.v3`. Keep it that way unless
  there's a strong reason.
- Business logic lives in `internal/ripple`. `internal/cli` only parses flags and formats output.
  `main.go` stays a one-liner.
- File access under the repo root goes through `os.Root` (gosec-safe, can't escape the root).
- Follow the existing code style. Run `make lint` and `make format` before finishing.
- Add or update tests for every behavior change. `make test` must pass.
- Conventional Commits, atomic commits. See [CONTRIBUTING.md](CONTRIBUTING.md).
- Never commit secrets. Machine-specific config stays out of the repo.

## Gotchas

- **Changing what goes into a hash** (file ordering, separators, symlink handling, pattern encoding,
  dep/global folding) must bump `StateVersion` in `internal/ripple/hash.go`. It's part of every
  hash, so old markers stop matching instead of causing wrong skips.
- The step is in the marker *path*, not the hash, so a marker's file name equals the hash
  `ripple hash` prints. The wrapped command is not hashed.
- Store errors fail safe: a failed lookup runs the step, a failed write only warns. Never make a
  store error fail the build or cause a skip.
- The `gha` store needs `ACTIONS_RUNTIME_TOKEN` / `ACTIONS_RESULTS_URL`, which only JS actions
  receive; `action.yml` exports them. Missing env is reported by `Has`/`Put` (fail safe), never by
  `OpenStore`. The twirp API is internal to GitHub: keep every detail of it in `store_gha.go`.
  Entries carry a fixed `version` hash so they never match `actions/cache` entries. Tests fake the
  service with `httptest` (`fakeCache`); real coverage is the `gha-smoke` CI job.
- The action downloads release assets named `ripple_<goos>_<goarch>[.exe]` and checks them against
  `checksums.txt`. Renaming assets in `release.yml` breaks every pinned action version.
- Store choice: `-store` flag > `RIPPLE_STORE` > config `store:` > `dir:.ripple/markers`. The
  `-store` flag has no default so "unset" is detectable. The store's `prefix` goes into
  `MarkerKey`, not into `OpenStore`. Store config is never part of a hash.
- Cloud stores shell out to `aws` / `gcloud` (argv only, no shell) to keep the yaml-only dependency
  rule. "Not found" is detected from the CLI's stderr (`404`, `not found`, `NoSuchKey`); anything
  else, including a missing binary or timeout, is an error (so it fails safe). Tests fake the CLI
  via the `cliStore.run` field or fake scripts on `PATH`.
- `.ripple/` (the default store dir) is always excluded from file listing so writing a marker
  can't change a hash.
- Output keys `any` and `changed` are reserved target names (they're used for summary outputs).
