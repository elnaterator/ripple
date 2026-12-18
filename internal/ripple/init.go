package ripple

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// InitTarget is one target for a generated config.
type InitTarget struct {
	Name  string
	Paths []string
}

// InitOptions describe the ripple.yaml that `ripple init` writes.
type InitOptions struct {
	Targets []InitTarget
	Global  []string
	// Store is nil for the default dir store (no store: block written).
	Store *StoreSpec
}

// SuggestTargets lists the top-level directories under root that can be
// targets: not hidden, named like a valid target, not reserved. Sorted.
func SuggestTargets(root string) ([]string, error) {
	files, err := ListFiles(root)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, f := range files {
		dir, _, ok := strings.Cut(f, "/")
		if !ok || strings.HasPrefix(dir, ".") || !ValidName(dir) || reservedNames[dir] {
			continue
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs, nil
}

// initFile is the on-disk shape of a generated config; field order is the
// order written.
type initFile struct {
	Store   *initStore           `yaml:"store,omitempty"`
	Global  []string             `yaml:"global,flow,omitempty"`
	Targets map[string]initEntry `yaml:"targets"`
}

type initStore struct {
	Type   string `yaml:"type"`
	Path   string `yaml:"path,omitempty"`
	Bucket string `yaml:"bucket,omitempty"`
	Prefix string `yaml:"prefix,omitempty"`
}

type initEntry struct {
	Paths []string `yaml:"paths,flow"`
}

const initHeader = `# ripple config. Docs: https://github.com/elnaterator/ripple#configuration
# Wrap CI steps with: ripple run <target>:<step> -- <command>
`

// RenderConfig renders opts as ripple.yaml. The result is checked with
// ParseConfig, so it is always a valid config.
func RenderConfig(opts InitOptions) ([]byte, error) {
	if len(opts.Targets) == 0 {
		return nil, errors.New("no targets")
	}
	f := initFile{Global: opts.Global, Targets: map[string]initEntry{}}
	for _, t := range opts.Targets {
		if _, dup := f.Targets[t.Name]; dup {
			return nil, fmt.Errorf("target %q given twice", t.Name)
		}
		f.Targets[t.Name] = initEntry{Paths: t.Paths}
	}
	if s := opts.Store; s != nil {
		f.Store = &initStore{Type: s.Type, Path: s.Path, Bucket: s.Bucket, Prefix: s.Prefix}
	}
	var buf bytes.Buffer
	buf.WriteString(initHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	if _, err := ParseConfig(buf.Bytes()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
