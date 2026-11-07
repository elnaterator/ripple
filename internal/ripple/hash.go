package ripple

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// ListFiles returns repo-relative, slash-separated file paths under root.
// Inside a git work tree it uses git so .gitignore'd files (build output,
// node_modules, ...) never affect hashes; otherwise it walks the filesystem.
func ListFiles(root string) ([]string, error) {
	if files, err := gitFiles(root); err == nil {
		return files, nil
	}
	return walkFiles(root)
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

// HashTargets computes one hash per target. A target's hash covers its patterns
// plus the path and content of every file it matches, so adding, removing,
// renaming or editing a matched file (or editing the patterns) changes it.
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

	fileHashes := map[string]string{} // shared across targets; each file is read once
	result := make(map[string]string, len(cfg.Targets))
	for _, name := range cfg.Names() {
		patterns := cfg.Targets[name].Paths
		m, err := NewMatcher(patterns)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, _ = io.WriteString(h, strings.Join(patterns, "\x00")+"\n")
		for _, f := range files {
			if !m.Match(f) {
				continue
			}
			fh, ok := fileHashes[f]
			if !ok {
				fh, err = hashFile(r, f)
				if errors.Is(err, fs.ErrNotExist) {
					continue // tracked by git but deleted in the work tree
				}
				if err != nil {
					return nil, err
				}
				fileHashes[f] = fh
			}
			_, _ = io.WriteString(h, f+"\x00"+fh+"\n")
		}
		result[name] = "sha256:" + hex.EncodeToString(h.Sum(nil))
	}
	return result, nil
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
