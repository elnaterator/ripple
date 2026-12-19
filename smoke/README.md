# Smoke tests

End-to-end checks of the real `ripple` binary against each store: `local` (a temp dir), `s3`
and `gcs` (real buckets). Each run builds `bin/ripple`, makes a throwaway git repo with
`ripple init`, and checks run/skip, a fresh clone hitting the same marker, `-force`, exit codes,
dep and global invalidation, `RIPPLE_STORE`, and (cloud) fail-safe on a missing bucket. A failed
check is reported and the run continues; the exit code is non-zero if any failed.

## Prereqs

- `local`: Go, git.
- `s3`: `aws` CLI with credentials that can create and delete buckets (`aws sts get-caller-identity`).
- `gcs`: `gcloud` CLI, logged in with a default project (`gcloud config get project`).

## Run

```bash
make smoke                     # local only, no cloud, no setup
make smoke-setup B=all         # create buckets (s3, gcs, or all)
make smoke B=all               # test local + s3 + gcs
make smoke-teardown B=all      # delete the buckets and every object in them
```

Or call `smoke/smoke.sh setup|test|teardown [local|s3|gcs|all]` directly.

## Try things by hand

```bash
make smoke-shell B=s3          # subshell in a fixture repo, store set, ripple on PATH
```

Exit the shell to delete the fixture repo. Objects stay in the bucket until teardown.

## Notes

- Setup only creates new buckets: it refuses any name that already exists. It records each one
  in `smoke/.state` (gitignored) as soon as it's created; teardown deletes only those, and setup
  reuses them until then.
- Each test run writes under its own prefix (`smoke/run-<id>/`), so runs never share markers.
- Buckets cost almost nothing but are real: run teardown when you're done.
- Env overrides: `RIPPLE_SMOKE_S3_BUCKET`, `RIPPLE_SMOKE_GCS_BUCKET` (name for the new bucket),
  `AWS_REGION` (default: the aws CLI's region, else `us-east-1`), `RIPPLE_SMOKE_GCS_LOCATION` (default `US`),
  `RIPPLE_SMOKE_GCP_PROJECT`.
