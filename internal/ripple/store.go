package ripple

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Store holds write-once green markers. A marker's existence means that exact
// content already passed that step. Keys are immutable and Put is idempotent,
// so concurrent writers can't conflict.
type Store interface {
	Has(ctx context.Context, key string) (bool, error)
	Put(ctx context.Context, key string) error
}

// MarkerKey builds the key "<prefix>/<target>/<step>/<hash hex>". The step is
// part of the path, not the hash, so the file name matches the hash `ripple
// hash` prints for the target. An empty prefix is omitted.
func MarkerKey(prefix, target, step, hash string) string {
	return path.Join(prefix, target, step, strings.TrimPrefix(hash, "sha256:"))
}

// ShortHash returns the first 12 hex digits of a hash, for log lines.
func ShortHash(hash string) string {
	h := strings.TrimPrefix(hash, "sha256:")
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// OpenStore opens a store from a "type:arg" spec. Only "dir:<path>" exists so
// far; a relative path is resolved against baseDir (the config's directory).
func OpenStore(spec, baseDir string) (Store, error) {
	kind, arg, ok := strings.Cut(spec, ":")
	if !ok || arg == "" {
		return nil, fmt.Errorf("store %q: want type:arg, e.g. dir:.ripple/markers", spec)
	}
	switch kind {
	case "dir":
		if !filepath.IsAbs(arg) {
			arg = filepath.Join(baseDir, arg)
		}
		return &dirStore{dir: arg}, nil
	default:
		return nil, fmt.Errorf("store %q: unknown type %q (supported: dir)", spec, kind)
	}
}

// dirStore keeps one empty file per marker under dir. All access goes
// through os.Root, so a key can't escape dir.
type dirStore struct{ dir string }

func (s *dirStore) Has(_ context.Context, key string) (bool, error) {
	r, err := os.OpenRoot(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // nothing written yet
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = r.Close() }()
	_, err = r.Lstat(key)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

func (s *dirStore) Put(_ context.Context, key string) error {
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return err
	}
	r, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := r.MkdirAll(path.Dir(key), 0o750); err != nil {
		return err
	}
	f, err := r.OpenFile(key, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}
