package ripple

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// ListFiles returns repo-relative, slash-separated file paths under root.
// Inside a git work tree it uses git so .gitignore'd files (build output,
// node_modules, ...) never affect hashes; otherwise it walks the filesystem.
// The default marker directory (StoreDir) is always skipped.
func ListFiles(root string) ([]string, error) {
	files, err := gitFiles(root)
	if err != nil {
		if files, err = walkFiles(root); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(files, func(f string) bool {
		return f == StoreDir || strings.HasPrefix(f, StoreDir+"/")
	}), nil
}

func gitFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, nil
}

func walkFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(files)
	return files, err
}

// StateVersion is part of every hash. Bump it whenever the hash scheme changes
// so markers written under the old scheme stop matching.
const StateVersion = 2

// StoreDir is the default marker directory, relative to the config file. File
// listing always skips it so writing a marker can't change a hash.
const StoreDir = ".ripple"

// HashTargets computes one effective hash per target. It covers the target's
// own patterns plus the path and content of every file they match, the global
// patterns and files, the effective hashes of its deps (transitively), and
// StateVersion. Adding, removing, renaming or editing a matched file, or
// editing the patterns, changes it. cfg must be validated (no dep cycles).
func HashTargets(root string, cfg *Config) (map[string]string, error) {
	files, err := ListFiles(root)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()

	fh := &fileHasher{root: r, cache: map[string]string{}}
	global := "-"
	if len(cfg.Global) > 0 {
		if global, err = fh.hashPatterns(cfg.Global, files); err != nil {
			return nil, err
		}
	}
	own := make(map[string]string, len(cfg.Targets))
	for _, name := range cfg.Names() {
		if own[name], err = fh.hashPatterns(cfg.Targets[name].Paths, files); err != nil {
			return nil, err
		}
	}

	result := make(map[string]string, len(cfg.Targets))
	var effective func(name string) string
	effective = func(name string) string {
		if h, ok := result[name]; ok {
			return h
		}
		h := sha256.New()
		_, _ = fmt.Fprintf(h, "v%d\nglobal %s\nown %s\n", StateVersion, global, own[name])
		deps := slices.Sorted(slices.Values(cfg.Targets[name].Deps))
		for _, dep := range slices.Compact(deps) {
			_, _ = fmt.Fprintf(h, "dep %s %s\n", dep, effective(dep))
		}
		result[name] = "sha256:" + hex.EncodeToString(h.Sum(nil))
		return result[name]
	}
	for _, name := range cfg.Names() {
		effective(name)
	}
	return result, nil
}

// fileHasher hashes pattern sets, reading each file at most once.
type fileHasher struct {
	root  *os.Root
	cache map[string]string
}

// hashPatterns hashes patterns plus the path and content of every file in
// files they match.
func (fh *fileHasher) hashPatterns(patterns, files []string) (string, error) {
	m, err := NewMatcher(patterns)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = io.WriteString(h, strings.Join(patterns, "\x00")+"\n")
	for _, f := range files {
		if !m.Match(f) {
			continue
		}
		sum, ok := fh.cache[f]
		if !ok {
			sum, err = hashFile(fh.root, f)
			if errors.Is(err, fs.ErrNotExist) {
				continue // tracked by git but deleted in the work tree
			}
			if err != nil {
				return "", err
			}
			fh.cache[f] = sum
		}
		_, _ = io.WriteString(h, f+"\x00"+sum+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFile(r *os.Root, name string) (string, error) {
	info, err := r.Lstat(name)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if info.Mode()&fs.ModeSymlink != 0 {
		// Hash the link itself, not what it points to.
		target, err := r.Readlink(name)
		if err != nil {
			return "", err
		}
		h.Write([]byte("symlink:" + target))
	} else {
		data, err := r.ReadFile(name)
		if err != nil {
			return "", err
		}
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
