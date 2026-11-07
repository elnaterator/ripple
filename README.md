# ripple

> Run only the CI jobs whose files actually changed.

ripple splits a repo into named **targets** (a service, a frontend, the docs, ...) and computes a
content hash for each one. Save the hashes after a successful pipeline run. On the next run, ripple
compares the current tree against that snapshot and tells your pipeline which targets changed, so
the rest can be skipped.

## Why ripple?

- **Faster, cheaper pipelines.** A docs typo doesn't need to rebuild and redeploy every service in
  your monorepo.
- **Compares against the last *green* build, not the last commit.** If a build fails, its target
  stays "changed" until it passes. A git-diff filter would see no diff on the next push and skip it.
- **Doesn't need git history.** Hashes come from file contents, so shallow clones (`fetch-depth: 1`)
  work fine. You don't have to work out which base commit to diff against.
- **Works with any CI.** It's one static binary with no runtime. Output is plain text, JSON, or
  GitHub Actions step outputs.

## Quick Start

```bash
go install github.com/elnaterator/ripple@latest

cat > ripple.yaml <<'EOF'
targets:
  api:
    paths: [services/api, go.mod, go.sum]
  web:
    paths: [web, "!web/**/*.md"]
EOF

ripple hash -o .ripple/state.json   # after a successful build: save the snapshot
# ...edit some files...
ripple changed -base .ripple/state.json   # prints the targets that changed, e.g. "api"
```

## Configuration

`ripple.yaml` (pick a different file with `-c`) lists the targets. Target paths are relative to the
directory the config file is in.

```yaml
targets:
  api:
    paths:
      - services/api        # a plain path matches a file, or a directory and everything under it
      - go.mod
      - "libs/shared/**"    # ** matches any number of directories
      - "!**/*_test.go"     # a leading ! excludes
  docs:
    paths: ["**/*.md"]
```

| Syntax | Matches |
|--------|---------|
| `dir` or `file` | that file, or everything under that directory |
| `*` | any characters except `/` |
| `?` | exactly one character except `/` |
| `**` | any number of path segments, including none |
| `!pattern` | removes matches from the target |

Target names may only use letters, digits, `_` and `-`. `any` and `changed` are reserved.

### What goes into a hash

A target's hash covers its patterns plus the path and contents of every file they match. Adding,
removing, renaming or editing a matched file changes the hash, and so does editing the patterns
themselves. Inside a git work tree ripple lists files through git: tracked files plus untracked files
that aren't ignored. That keeps `node_modules/`, build output and other `.gitignore`d files out of
the hash. Outside git, it walks the directory and skips `.git/`.

## Usage

```
ripple hash    [-c ripple.yaml] [-o state.json]
ripple changed [-c ripple.yaml] -base state.json [-format text|json|github]
```

- `hash` prints the current state JSON, or writes it to `-o`.
- `changed` prints the targets whose hash differs from `-base`. Targets added since the snapshot
  count as changed. If the base file is missing, **every** target counts as changed, so the first
  run builds everything.

Output formats for `changed`:

| `-format` | Output |
|-----------|--------|
| `text` (default) | one changed target per line |
| `json` | `["api","web"]` |
| `github` | `api=true`, `web=false`, ..., `any=true`, `changed=["api"]`. Appended to `$GITHUB_OUTPUT` when that's set, printed to stdout otherwise. |

### GitHub Actions example

A `detect` job compares the tree against the snapshot from the last green run on `main`. Downstream
jobs gate on its outputs. After everything passes on `main`, a final job saves a new snapshot.

```yaml
jobs:
  detect:
    runs-on: ubuntu-latest
    outputs:
      api: ${{ steps.ripple.outputs.api }}
      web: ${{ steps.ripple.outputs.web }}
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with: { go-version: stable }
      - run: go install github.com/elnaterator/ripple@latest
      - uses: actions/cache/restore@v5
        with:
          path: .ripple/state.json
          key: ripple-${{ github.sha }}
          restore-keys: ripple-          # newest snapshot saved from main
      - id: ripple
        run: ripple changed -base .ripple/state.json -format github

  api:
    needs: detect
    if: needs.detect.outputs.api == 'true'
    runs-on: ubuntu-latest
    steps: [ { run: make -C services/api check } ]

  web:
    needs: detect
    if: needs.detect.outputs.web == 'true'
    runs-on: ubuntu-latest
    steps: [ { run: make -C web check } ]

  snapshot:
    # Only after a fully green run on main. A skipped job still counts as success.
    needs: [api, web]
    if: github.ref == 'refs/heads/main' && !failure() && !cancelled()
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with: { go-version: stable }
      - run: go install github.com/elnaterator/ripple@latest
      - run: ripple hash -o .ripple/state.json
      - uses: actions/cache/save@v5
        with:
          path: .ripple/state.json
          key: ripple-${{ github.sha }}
```

Save a snapshot only after the **whole** pipeline is green. The snapshot records every target, so
saving one after a partial failure would mark the failed target as done.

Other CI systems work the same way. Persist `state.json` with whatever cache or artifact store you
have, run `ripple changed -format json` (or `text`), and branch on the result.

## Development

Common tasks live in the `Makefile`. Run `make help` to list them. See
[CONTRIBUTING.md](CONTRIBUTING.md) for the full dev workflow.
