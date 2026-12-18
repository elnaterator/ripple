package ripple

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMarkerKey(t *testing.T) {
	if got := MarkerKey("", "api", "test", "sha256:abc"); got != "api/test/abc" {
		t.Errorf("no prefix: %q", got)
	}
	if got := MarkerKey("repo/", "api", "test", "abc"); got != "repo/api/test/abc" {
		t.Errorf("prefix: %q", got)
	}
	if got := ShortHash("sha256:0123456789abcdef"); got != "0123456789ab" {
		t.Errorf("ShortHash: %q", got)
	}
	if got := ShortHash("abc"); got != "abc" {
		t.Errorf("ShortHash short: %q", got)
	}
}

func TestOpenStore(t *testing.T) {
	for _, spec := range []string{"", "dir", "dir:", "s3:bucket"} {
		if _, err := OpenStore(spec, "."); err == nil {
			t.Errorf("OpenStore(%q): want error", spec)
		}
	}
	base := t.TempDir()
	s, err := OpenStore("dir:rel/markers", base)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(*dirStore).dir; got != filepath.Join(base, "rel/markers") {
		t.Errorf("relative dir resolved to %q", got)
	}
	abs := filepath.Join(base, "abs")
	if s, _ := OpenStore("dir:"+abs, "elsewhere"); s.(*dirStore).dir != abs {
		t.Errorf("absolute dir changed")
	}
}

func TestDirStore(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "markers")
	s := &dirStore{dir: dir}

	if hit, err := s.Has(ctx, "api/test/abc"); hit || err != nil {
		t.Errorf("empty store: %v, %v", hit, err)
	}
	for range 2 { // Put is idempotent
		if err := s.Put(ctx, "api/test/abc"); err != nil {
			t.Fatal(err)
		}
	}
	if hit, err := s.Has(ctx, "api/test/abc"); !hit || err != nil {
		t.Errorf("after put: %v, %v", hit, err)
	}
	if hit, _ := s.Has(ctx, "api/lint/abc"); hit {
		t.Error("other step must miss")
	}
	if _, err := os.Stat(filepath.Join(dir, "api/test/abc")); err != nil {
		t.Errorf("marker file: %v", err)
	}

	// Keys can't escape the store dir.
	if err := s.Put(ctx, "../escape"); err == nil {
		t.Error("escaping put: want error")
	}
	if _, err := s.Has(ctx, "../../etc/passwd"); err == nil {
		t.Error("escaping has: want error")
	}

	// A store dir that is a file errors instead of silently missing.
	file := writeFile(t, t.TempDir(), "f", "x")
	if _, err := (&dirStore{dir: file}).Has(ctx, "k"); err == nil {
		t.Error("file as store: want error")
	}
	if err := (&dirStore{dir: file}).Put(ctx, "k"); err == nil {
		t.Error("file as store put: want error")
	}
}
