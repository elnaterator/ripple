# Contributing to ripple

Thanks for contributing! This guide covers how to get set up and the conventions we follow.

## Development setup

```bash
# Go 1.27+ required
git clone https://github.com/elnaterator/ripple.git && cd ripple
make tools    # installs golangci-lint + govulncheck
make deps     # go mod tidy
make hooks    # optional: pre-commit hooks (needs `pre-commit`)
```

## Common tasks

All routine tasks run through the `Makefile`:

```bash
make help     # list all targets
make run      # run locally
make test     # run the test suite
make build    # build artifacts
make lint     # static checks
make check    # format + lint + govulncheck + build + test w/ 80% coverage gate (run before committing)
```

## Branching

Branch from `main` using `<type>/<short-description>`:

- `feature/…`, `fix/…`, `refactor/…`, `docs/…`, `chore/…`

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/):

```
<type>: <short imperative summary>

Optional body explaining the why.
```

Types: `feat`, `fix`, `docs`, `style`, `refactor`, `test`, `chore`. Keep commits atomic — one logical
change each.

## Tests

Add or update tests with every behavior change. `make test` must pass before you open a PR, and
`make coverage` enforces 80% coverage over `./internal/...`.

## Pull requests

1. Branch, commit, and push.
2. Open a PR with a clear summary of **what** changed and **why**, plus how to verify it.
3. Ensure CI (lint + tests) is green.
4. Request review; address feedback with follow-up commits.

## Code style

Formatting and linting are enforced via `make lint` / `make format`. Run them before pushing.
