# AGENTS.md

Guidance for AI agents (Claude Code and others) working in this repository. This is the single source
of truth. `CLAUDE.md` points here.

## Overview

ripple is a small Go CLI that speeds up CI/CD pipelines. It hashes the files covered by each target
defined in `ripple.yaml`, saves those hashes as a state snapshot after a green run, and on later runs
reports which targets changed, so pipelines can skip jobs for the parts that didn't.

## Project structure

```
ripple/
├── main.go                  # thin entrypoint → cli.Run
├── internal/
│   ├── cli/                 # subcommands (hash, changed), flags, output formats
│   └── ripple/
│       ├── config.go        # ripple.yaml parsing + validation
│       ├── glob.go          # glob → regexp matcher (*, ?, **, !exclude)
│       ├── hash.go          # file listing (git ls-files / walk) + per-target hashing
│       └── state.go         # state snapshot load + Changed() comparison
├── Makefile
└── .github/workflows/ci.yml # runs make check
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

- **Changing what goes into a hash** (file ordering, separators, symlink handling, pattern encoding)
  invalidates every saved snapshot. Bump `StateVersion` in `internal/ripple/state.go` when you do,
  so old snapshots are treated as "everything changed" instead of being compared wrongly.
- Output keys `any` and `changed` are reserved target names (they're used for summary outputs).
- Missing base state means *everything changed*. That's deliberate: it fails safe.
