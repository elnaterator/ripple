# ripple

> Run only the CI jobs whose files actually changed.

ripple splits a repo into named **targets** (a service, a frontend, the docs, ...) and computes a
content hash for each one. Wrap a CI step in `ripple run`: if that exact content already passed that
step, ripple skips it. Otherwise it runs the command and, when it goes green, writes a small
write-once **marker** so the next run with the same content can skip.

## Why ripple?

- **Faster, cheaper pipelines.** A docs typo doesn't need to rebuild and redeploy every service in
  your monorepo.
- **Skips only what already passed.** A marker is written only when a step goes green, per target
  and per step. If `web:test` fails, it keeps running until it passes, while `api:test` stays
  skipped. A git-diff filter would see no diff on the next push and skip the broken step.
- **Branches and reverts just work.** Markers are keyed by content, not by branch or commit. Any
  branch that already built that content green counts, and reverting to an old tree hits the old
  marker.
- **No races.** Markers never change once written, so a slow old run can't overwrite a newer result.
- **Doesn't need git history.** Hashes come from file contents, so shallow clones (`fetch-depth: 1`)
  work fine.
- **Works with any CI.** It's one static binary with no runtime.

## Quick Start

```bash
go install github.com/elnaterator/ripple@latest

ripple init        # asks which top-level directories become targets, and where markers go
# or, without prompts:
ripple init -target api=services/api,go.mod,go.sum -target web=web

ripple run api:test -- go test ./services/api/...   # runs, then writes a green marker
ripple run api:test -- go test ./services/api/...   # skip api:test (hit 1df94517bc42)
```

## Configuration

`ripple.yaml` (pick a different file with `-c`) lists the targets. Target paths are relative to the
directory the config file is in.

```yaml
global: [.github/workflows, .tool-versions]   # folded into every target's hash
targets:
  lib:
    paths: [libs/shared]
  api:
    paths:
      - services/api        # a plain path matches a file, or a directory and everything under it
      - go.mod
      - "!**/*_test.go"     # a leading ! excludes
    deps: [lib]             # a change to lib also changes api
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

- `deps` lists other targets this one depends on. Changes ripple through transitively. Unknown
  names, self-dependencies and cycles are rejected.
- `global` lists paths that affect every result: workflow files, toolchain versions, the root
  build config. Changing one re-runs everything.

Target and step names may only use letters, digits, `_` and `-`. `any` and `changed` are reserved
target names.

### What goes into a hash

A target's hash covers:

- its patterns plus the path and contents of every file they match
- the `global` patterns and files
- the hashes of its `deps`
- ripple's hash scheme version

Adding, removing, renaming or editing a matched file changes the hash, and so does editing the
patterns. The wrapped command is **not** part of the hash. If you change what a step runs, keep
that change in a `global` file (usually the workflow file), or re-run with `-force`.

Inside a git work tree ripple lists files through git: tracked files plus untracked files that
aren't ignored. That keeps `node_modules/`, build output and other `.gitignore`d files out of the
hash. Outside git, it walks the directory and skips `.git/`. The `.ripple/` directory is always
skipped.

## Usage

```
ripple init    [-c ripple.yaml] [-target name=path[,path...]]... [-global paths] [-store spec] [-force]
ripple run     [-c ripple.yaml] [-store spec] [-force] <target>:<step> -- <command...>
ripple status  [-c ripple.yaml] [-store spec] -step <step>[,<step>...]
ripple changed [-c ripple.yaml] [-store spec] -step <step> [-format text|json|github]
ripple hash    [-c ripple.yaml]
```

### `ripple init`

Writes `ripple.yaml`. In a terminal with no `-target` flags, it asks about each non-hidden
top-level directory (one target per directory, with that directory as its path), then which store
to use. Otherwise it builds the file from flags:

```bash
ripple init -target api=services/api,go.mod -target web=web \
  -global .github/workflows -store s3:ci-ripple/myrepo
```

It never overwrites an existing file unless you pass `-force`. Add `deps`, globs and excludes by
editing the file afterwards.

### `ripple run`

```bash
ripple run api:test  -- go test ./services/api/...
ripple run web:build -- npm run build
```

1. Hashes the target **before** running, so a command that edits files can't change its own key.
2. If a marker exists for that target, step and hash, prints `skip api:test (hit <hash>)` and
   exits 0.
3. Otherwise runs the command in the current directory, with stdin, stdout and stderr passed
   through. SIGINT and SIGTERM are forwarded to it.
4. If it exits 0, writes the marker. ripple always exits with the command's exit code.

`-force` or `RIPPLE_FORCE=1` runs the command even on a hit. A flaky test that passed once stays
skipped for that content, and `-force` is the way out.

Store errors never fail a build. If ripple can't read the store, it warns and runs the command. If
it can't write the marker, it warns and keeps the command's exit code. That way, read-only
credentials (fork PRs, for example) just mean nothing gets skipped next time.

### `ripple status`

A dry run. Prints a hit/miss table for each target and step:

```
TARGET  STEP  STATUS  HASH
api     test  hit     4b5fe76f5958
web     test  miss    adcd852501d7
```

### `ripple changed`

For matrix pipelines: compute the list once, then fan out jobs. Prints the targets that have no
green marker for `-step`.

| `-format` | Output |
|-----------|--------|
| `text` (default) | one changed target per line |
| `json` | `["api","web"]` |
| `github` | `api=true`, `web=false`, ..., `any=true`, `changed=["api"]`. Appended to `$GITHUB_OUTPUT` when that's set, printed to stdout otherwise. |

### `ripple hash`

Prints every target's hash as JSON. A marker's file name is the hash printed here.

## Markers and stores

A marker is an empty object stored at:

```
<prefix>/<target>/<step>/<hash>
```

- `step` keeps steps apart. `api:lint` going green says nothing about `api:test`.
- `prefix` namespaces a shared store, for example one bucket used by many repos.

### Choosing a store

ripple uses the first of these that is set:

1. the `-store` flag on `run`, `status` and `changed`
2. the `RIPPLE_STORE` environment variable (handy for forks and local testing)
3. the `store:` block in `ripple.yaml`
4. the default, `dir:.ripple/markers` next to the config file

`-store` and `RIPPLE_STORE` take a spec:

| Spec | Store |
|------|-------|
| `dir:<path>` | a local directory, relative to the config file |
| `s3:<bucket>[/<prefix>]` | an S3 bucket, through the `aws` CLI |
| `gcs:<bucket>[/<prefix>]` | a Google Cloud Storage bucket, through the `gcloud` CLI |
| `gha[:<prefix>]` | the GitHub Actions cache (needs the ripple action, see below) |

The same thing in `ripple.yaml`:

```yaml
store:
  type: s3              # dir | s3 | gcs | gha
  bucket: ci-ripple     # s3 and gcs
  prefix: myrepo/       # optional, any type
  # path: .ripple/markers   # dir only, the default
```

### `dir`

Markers are empty files under the directory. To share them between CI runs, persist the directory
with your CI's cache (see the example below). If you put it inside the repo somewhere other than
`.ripple/`, add it to `.gitignore`, or writing a marker changes the hash of any target that
covers it.

### `s3` and `gcs`

ripple shells out to the cloud CLI, so it picks up that CLI's usual credentials (environment
variables, profiles, OIDC, instance metadata) and adds no dependencies to ripple itself. The CLI
must be on `PATH` in the CI job.

| Store | CLI | Lookup | Write | Permissions |
|-------|-----|--------|-------|-------------|
| `s3` | `aws` | `s3api head-object` | `s3api put-object` (empty body) | `s3:GetObject` (and `s3:ListBucket`, so a missing marker shows as 404 rather than 403), `s3:PutObject` |
| `gcs` | `gcloud` | `storage objects describe` | `storage cp -` (empty object) | `storage.objects.get`, `storage.objects.create` |

Each CLI call times out after 30 seconds. A missing CLI, bad credentials or a timeout follow the
usual store-error rule: a lookup counts as a miss and the step runs, and a failed write only
warns. Jobs with read-only credentials (fork PRs) still skip what's already green; they just
don't add markers.

Markers are tiny and never change, so a bucket lifecycle rule (for example, expire after 30 days)
is enough to keep the store small.

### `gha`

On GitHub Actions, markers can live in the repo's Actions cache: no bucket, no credentials to
manage. Each marker is an empty cache entry keyed `ripple-marker:<prefix>/<target>/<step>/<hash>`.

The cache API needs `ACTIONS_RUNTIME_TOKEN` and `ACTIONS_RESULTS_URL`, which the runner only gives
to JavaScript actions, not to `run:` steps. The ripple action installs ripple and exports both to
the rest of the job:

```yaml
- uses: elnaterator/ripple@v1   # installs ripple, exposes the cache to later steps
- run: ripple run api:test -- make -C services/api test
  env:
    RIPPLE_STORE: gha           # or `store: {type: gha}` in ripple.yaml
```

Action inputs: `version` (a release tag like `v1.2.0`, or `latest`; default is the tag you
referenced, and a major tag like `v1` picks the newest `v1.x.y`), `from-source` (`true` builds
ripple with `go build` instead of downloading a release; needs Go), and `github-token` (used only
to look up releases). Release binaries are checked against the release's `checksums.txt`.

Things to know:

- **Branch scope.** Cache entries are scoped to the branch that wrote them. A PR reads its own
  entries and its base branch's, so markers written on `main` help every PR, but a feature branch's
  markers don't help its siblings. Run ripple on pushes to `main` to seed the cache.
- **Eviction.** GitHub evicts entries unused for 7 days and trims repos over the cache size limit.
  An evicted marker is just a miss: the step runs and writes it again.
- **Token exposure.** The action writes the runtime token into `$GITHUB_ENV`, so every later step
  in the job can read it (it's masked in logs and expires with the job). This is the same trade-off
  other cache-exposing actions make.
- **Store errors** follow the usual rule: a lookup that fails (no token, API error, 30-second
  timeout) runs the step, and a failed write only warns. Without the action, ripple warns and runs
  everything.
- The cache API is internal to GitHub and can change; ripple keeps it behind the `Store` interface.

### Known gap: skipped builds produce no artifacts

A hit on `api:build` means no binary for later steps. Markers fit pure pass/fail steps (test, lint,
scan) best. Don't wrap a build whose output feeds a later step, or wrap that later step too:
skipping a deploy of unchanged content is correct anyway.

### GitHub Actions example

With the `gha` store (see [`examples/github-actions.yml`](examples/github-actions.yml)):

```yaml
jobs:
  check:
    runs-on: ubuntu-latest
    env:
      RIPPLE_STORE: gha
    steps:
      - uses: actions/checkout@v7
      - uses: elnaterator/ripple@v1
      - run: ripple run api:test -- make -C services/api test
      - run: ripple run web:test -- make -C web test
```

Or with a `dir` store persisted by `actions/cache`:

```yaml
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with: { go-version: stable }
      - run: go install github.com/elnaterator/ripple@latest
      - uses: actions/cache@v5
        with:
          path: .ripple/markers
          key: ripple-${{ github.run_id }}
          restore-keys: ripple-
      - run: ripple run api:test -- make -C services/api test
      - run: ripple run web:test -- make -C web test
```

The cache is restored from the newest earlier run and saved under a new key at the end, so markers
build up across runs. Other CI systems work the same way: persist `.ripple/markers` with whatever
cache you have.

## Development

Common tasks live in the `Makefile`. Run `make help` to list them. See
[CONTRIBUTING.md](CONTRIBUTING.md) for the full dev workflow.
