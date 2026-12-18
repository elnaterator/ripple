package ripple

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeCLI records calls and answers with a canned stderr and error.
type fakeCLI struct {
	calls  [][]string
	stderr string
	err    error
	block  bool // wait for the context to end, like a hung network call
}

func (f *fakeCLI) run(ctx context.Context, name string, args ...string) (string, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if f.block {
		<-ctx.Done()
		return "partial 404 output", ctx.Err()
	}
	return f.stderr, f.err
}

func TestCLIStoreArgs(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		store    *cliStore
		has, put []string
	}{
		{
			newS3Store("ci-ripple"),
			[]string{"aws", "s3api", "head-object", "--bucket", "ci-ripple", "--key", "repo/api/test/abc"},
			[]string{"aws", "s3api", "put-object", "--bucket", "ci-ripple", "--key", "repo/api/test/abc"},
		},
		{
			newGCSStore("ci-ripple"),
			[]string{"gcloud", "storage", "objects", "describe", "gs://ci-ripple/repo/api/test/abc"},
			[]string{"gcloud", "storage", "cp", "-", "gs://ci-ripple/repo/api/test/abc"},
		},
	}
	for _, tt := range tests {
		f := &fakeCLI{}
		tt.store.run = f.run
		if hit, err := tt.store.Has(ctx, "repo/api/test/abc"); !hit || err != nil {
			t.Errorf("%s: exit 0 should hit: %v %v", tt.store.bin, hit, err)
		}
		if err := tt.store.Put(ctx, "repo/api/test/abc"); err != nil {
			t.Errorf("%s put: %v", tt.store.bin, err)
		}
		if len(f.calls) != 2 || !slices.Equal(f.calls[0], tt.has) || !slices.Equal(f.calls[1], tt.put) {
			t.Errorf("%s calls = %q", tt.store.bin, f.calls)
		}
	}
}

func TestCLIStoreErrors(t *testing.T) {
	ctx := context.Background()
	exitErr := errors.New("exit status 254")
	tests := []struct {
		name    string
		fake    fakeCLI
		hit     bool
		wantErr string
	}{
		{"s3 404", fakeCLI{stderr: "An error occurred (404) when calling the HeadObject operation: Not Found", err: exitErr}, false, ""},
		{"gcs not found", fakeCLI{stderr: "ERROR: (gcloud.storage.objects.describe) gs://b/k not found: 404.", err: exitErr}, false, ""},
		{"no such key", fakeCLI{stderr: "NoSuchKey", err: exitErr}, false, ""},
		{"auth", fakeCLI{stderr: "An error occurred (403) when calling the HeadObject operation: Forbidden", err: exitErr}, false, "Forbidden"},
		{"missing binary", fakeCLI{err: errors.New(`exec: "aws": executable file not found in $PATH`)}, false, "executable file not found"},
	}
	for _, tt := range tests {
		s := newS3Store("bucket")
		s.run = tt.fake.run
		hit, err := s.Has(ctx, "k")
		switch {
		case hit != tt.hit:
			t.Errorf("%s: hit = %v", tt.name, hit)
		case tt.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tt.name, err)
		case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
			t.Errorf("%s: error %v, want %q", tt.name, err, tt.wantErr)
		}
	}

	s := newGCSStore("bucket")
	s.run = (&fakeCLI{stderr: "AccessDenied", err: exitErr}).run
	if err := s.Put(ctx, "k"); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("put error: %v", err)
	}
	s.run = (&fakeCLI{err: exitErr}).run
	if err := s.Put(ctx, "k"); err == nil || err.Error() != "gcloud: exit status 254" {
		t.Errorf("put error without stderr: %v", err)
	}
}

func TestCLIStoreTimeout(t *testing.T) {
	s := newS3Store("bucket")
	s.run = (&fakeCLI{block: true}).run
	s.timeout = 10 * time.Millisecond
	// A timeout is an error, never a miss, even if partial output looks like one.
	if hit, err := s.Has(context.Background(), "k"); hit || err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("timeout: %v %v", hit, err)
	}
}

// TestCLIStoreExec runs fake aws / gcloud scripts through the real exec path.
func TestCLIStoreExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	bin := t.TempDir()
	markers := t.TempDir()
	// Each fake keeps objects as files under $MARKERS, named by the last arg.
	script := `#!/bin/sh
for a; do last=$a; done
obj="$MARKERS/$(echo "$last" | tr '/:' '__')"
case "$*" in
  *head-object*|*describe*) [ -f "$obj" ] && exit 0; echo "An error occurred (404): Not Found" >&2; exit 254 ;;
  *put-object*|*" cp "*) cat > "$obj"; exit 0 ;;
esac
echo "unexpected: $*" >&2; exit 2
`
	for _, name := range []string{"aws", "gcloud"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil { //nolint:gosec // test script must be executable
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MARKERS", markers)

	ctx := context.Background()
	for _, s := range []*cliStore{newS3Store("bucket"), newGCSStore("bucket")} {
		if hit, err := s.Has(ctx, "api/test/abc"); hit || err != nil {
			t.Errorf("%s before put: %v %v", s.bin, hit, err)
		}
		if err := s.Put(ctx, "api/test/abc"); err != nil {
			t.Fatalf("%s put: %v", s.bin, err)
		}
		if hit, err := s.Has(ctx, "api/test/abc"); !hit || err != nil {
			t.Errorf("%s after put: %v %v", s.bin, hit, err)
		}
	}
	entries, _ := os.ReadDir(markers)
	if len(entries) != 2 {
		t.Errorf("want one object per store, got %d", len(entries))
	}
	for _, e := range entries {
		if info, _ := e.Info(); info.Size() != 0 {
			t.Errorf("%s: marker should be empty, %d bytes", e.Name(), info.Size())
		}
	}
}
