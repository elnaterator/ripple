package ripple

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// cloudTimeout bounds each CLI call, so a hung network call fails safe (a
// lookup counts as a miss, a write only warns) instead of stalling CI.
const cloudTimeout = 30 * time.Second

// runner runs one CLI command and returns its stderr. err is non-nil when the
// command could not start or exited non-zero. A var-typed field so tests can
// fake the CLI.
type runner func(ctx context.Context, name string, args ...string) (stderr string, err error)

func execRunner(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // name is aws or gcloud; args are argv (no shell), built from validated bucket and key segments
	var stderr bytes.Buffer
	cmd.Stderr = &stderr // stdin is /dev/null: an empty upload body
	err := cmd.Run()
	return stderr.String(), err
}

// notFound matches the CLIs' "no such object" errors, e.g. aws's "An error
// occurred (404) when calling the HeadObject operation: Not Found" and
// gcloud's "gs://b/k not found: 404".
var notFound = regexp.MustCompile(`(?i)\b404\b|not ?found|NoSuchKey`)

// cliStore is a marker store backed by a cloud CLI (aws or gcloud). Shelling
// out keeps ripple dependency-free and gets each CLI's full credential chain
// (env, profiles, OIDC, instance metadata) for free.
type cliStore struct {
	bin     string
	has     func(key string) []string
	put     func(key string) []string
	run     runner
	timeout time.Duration
}

func newS3Store(bucket string) *cliStore {
	return &cliStore{
		bin: "aws",
		has: func(key string) []string {
			return []string{"s3api", "head-object", "--bucket", bucket, "--key", key}
		},
		put: func(key string) []string {
			// No --body: an empty object.
			return []string{"s3api", "put-object", "--bucket", bucket, "--key", key}
		},
		run:     execRunner,
		timeout: cloudTimeout,
	}
}

func newGCSStore(bucket string) *cliStore {
	url := func(key string) string { return "gs://" + bucket + "/" + key }
	return &cliStore{
		bin: "gcloud",
		has: func(key string) []string {
			return []string{"storage", "objects", "describe", url(key)}
		},
		put: func(key string) []string {
			// "-" uploads stdin, which is empty.
			return []string{"storage", "cp", "-", url(key)}
		},
		run:     execRunner,
		timeout: cloudTimeout,
	}
}

func (s *cliStore) call(ctx context.Context, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	stderr, err := s.run(ctx, s.bin, args...)
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s %s: %w", s.bin, args[0], ctx.Err())
	}
	return stderr, err
}

func (s *cliStore) Has(ctx context.Context, key string) (bool, error) {
	stderr, err := s.call(ctx, s.has(key))
	switch {
	case err == nil:
		return true, nil
	case notFound.MatchString(stderr):
		// Only the CLI's own stderr is matched: a missing binary or a
		// timeout leaves it empty and stays an error.
		return false, nil
	default:
		return false, cliError(s.bin, err, stderr)
	}
}

func (s *cliStore) Put(ctx context.Context, key string) error {
	if stderr, err := s.call(ctx, s.put(key)); err != nil {
		return cliError(s.bin, err, stderr)
	}
	return nil
}

func cliError(bin string, err error, stderr string) error {
	if msg := strings.TrimSpace(stderr); msg != "" {
		return fmt.Errorf("%s: %w: %s", bin, err, msg)
	}
	return fmt.Errorf("%s: %w", bin, err)
}
