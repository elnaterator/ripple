package ripple

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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

// DefaultStorePath is the dir store's marker directory when none is given,
// relative to the config file.
const DefaultStorePath = StoreDir + "/markers"

// StoreSpec says which store to open. It comes from a "type:arg" string
// (the -store flag or RIPPLE_STORE) or from the config's store: block.
type StoreSpec struct {
	Type   string // dir, s3, gcs or gha
	Path   string // dir only
	Bucket string // s3 / gcs only
	Prefix string // prepended to marker keys
}

func (s StoreSpec) String() string {
	switch s.Type {
	case "dir":
		return "dir:" + s.Path
	case "gha":
		if p := strings.Trim(s.Prefix, "/"); p != "" {
			return "gha:" + p
		}
		return "gha"
	default:
		return s.Type + ":" + strings.TrimSuffix(path.Join(s.Bucket, s.Prefix), "/")
	}
}

var (
	// Lowercase DNS-style names, valid for both S3 and GCS.
	validBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$`)
	validPrefix = regexp.MustCompile(`^[A-Za-z0-9._/-]*$`)
)

// Validate checks the fields required by the spec's type.
func (s StoreSpec) Validate() error {
	switch s.Type {
	case "dir":
		if s.Path == "" {
			return errors.New("dir store needs a path")
		}
		if s.Bucket != "" {
			return errors.New("bucket is only valid for s3 and gcs stores")
		}
	case "s3", "gcs":
		if s.Bucket == "" {
			return fmt.Errorf("%s store needs a bucket", s.Type)
		}
		if !validBucket.MatchString(s.Bucket) {
			return fmt.Errorf("bucket %q: want %s", s.Bucket, validBucket)
		}
		if s.Path != "" {
			return errors.New("path is only valid for dir stores")
		}
	case "gha":
		if s.Bucket != "" {
			return errors.New("bucket is only valid for s3 and gcs stores")
		}
		if s.Path != "" {
			return errors.New("path is only valid for dir stores")
		}
	case "":
		return errors.New("type is required (dir, s3, gcs or gha)")
	default:
		return fmt.Errorf("unknown type %q (supported: dir, s3, gcs, gha)", s.Type)
	}
	if !validPrefix.MatchString(s.Prefix) || strings.HasPrefix(s.Prefix, "/") ||
		slices.Contains(strings.Split(s.Prefix, "/"), "..") {
		return fmt.Errorf("prefix %q: want a relative path of letters, digits, '.', '_', '-' and '/'", s.Prefix)
	}
	return nil
}

// Spec returns the store spec for a config store: block, filling in the
// default dir path.
func (c *StoreConfig) Spec() StoreSpec {
	s := StoreSpec{Type: c.Type, Path: c.Path, Bucket: c.Bucket, Prefix: c.Prefix}
	if s.Type == "dir" && s.Path == "" {
		s.Path = DefaultStorePath
	}
	return s
}

// ParseStoreSpec parses "dir:<path>", "s3:<bucket>[/<prefix>]",
// "gcs:<bucket>[/<prefix>]" or "gha[:<prefix>]".
func ParseStoreSpec(spec string) (StoreSpec, error) {
	kind, arg, ok := strings.Cut(spec, ":")
	if kind == "gha" {
		s := StoreSpec{Type: "gha", Prefix: arg}
		if ok && arg == "" {
			return StoreSpec{}, fmt.Errorf("store %q: want gha or gha:<prefix>", spec)
		}
		if err := s.Validate(); err != nil {
			return StoreSpec{}, fmt.Errorf("store %q: %w", spec, err)
		}
		return s, nil
	}
	if !ok || arg == "" {
		return StoreSpec{}, fmt.Errorf("store %q: want type:arg, e.g. dir:.ripple/markers, s3:bucket/prefix or gha", spec)
	}
	s := StoreSpec{Type: kind}
	if kind == "dir" {
		s.Path = arg
	} else {
		s.Bucket, s.Prefix, _ = strings.Cut(arg, "/")
	}
	if err := s.Validate(); err != nil {
		return StoreSpec{}, fmt.Errorf("store %q: %w", spec, err)
	}
	return s, nil
}

// ResolveStore picks the store: the -store flag if set, else RIPPLE_STORE,
// else the config's store: block, else the default dir store.
func ResolveStore(flagSpec, envSpec string, cfg *StoreConfig) (StoreSpec, error) {
	switch {
	case flagSpec != "":
		return ParseStoreSpec(flagSpec)
	case envSpec != "":
		s, err := ParseStoreSpec(envSpec)
		if err != nil {
			return StoreSpec{}, fmt.Errorf("RIPPLE_STORE: %w", err)
		}
		return s, nil
	case cfg != nil:
		return cfg.Spec(), nil
	default:
		return StoreSpec{Type: "dir", Path: DefaultStorePath}, nil
	}
}

// OpenStore opens the store a spec names. A relative dir path is resolved
// against baseDir (the config's directory). getenv supplies the gha store's
// runner credentials. The spec's prefix is not applied here: callers pass it
// to MarkerKey.
func OpenStore(spec StoreSpec, baseDir string, getenv func(string) string) (Store, error) {
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("store %s: %w", spec, err)
	}
	switch spec.Type {
	case "s3":
		return newS3Store(spec.Bucket), nil
	case "gcs":
		return newGCSStore(spec.Bucket), nil
	case "gha":
		return newGHAStore(getenv), nil
	default:
		dir := spec.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(baseDir, dir)
		}
		return &dirStore{dir: dir}, nil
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
