// Package ripple detects which parts of a repository changed by hashing the
// files each configured target covers.
package ripple

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Target is a named slice of the repo (a service, a package, the docs, ...).
type Target struct {
	// Paths are glob patterns relative to the repo root. A leading "!" excludes.
	Paths []string `yaml:"paths"`
	// Deps name other targets whose changes ripple into this one.
	Deps []string `yaml:"deps"`
}

// StoreConfig is the optional store: block. It says where markers live; it
// is not part of any hash.
type StoreConfig struct {
	// Type is dir, s3, gcs or gha.
	Type string `yaml:"type"`
	// Path is the marker directory for dir, relative to the config's
	// directory. Defaults to .ripple/markers.
	Path string `yaml:"path"`
	// Bucket is the s3 / gcs bucket.
	Bucket string `yaml:"bucket"`
	// Prefix is prepended to every marker key.
	Prefix string `yaml:"prefix"`
}

// Config is the parsed ripple.yaml.
type Config struct {
	// Store says where markers live; nil means the default dir store.
	Store *StoreConfig `yaml:"store"`
	// Global are glob patterns folded into every target's hash (workflow
	// files, toolchain versions, ...).
	Global  []string          `yaml:"global"`
	Targets map[string]Target `yaml:"targets"`
}

// Names that collide with the summary keys ripple writes alongside targets.
var reservedNames = map[string]bool{"any": true, "changed": true}

// Target and step names double as CI output keys and marker path segments,
// so keep them shell/YAML/path friendly.
var validName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidName reports whether s may be used as a target or step name.
func ValidName(s string) bool { return validName.MatchString(s) }

// LoadConfig reads and validates a config file.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is the user's own config
	if err != nil {
		return nil, err
	}
	return ParseConfig(data)
}

// ParseConfig parses and validates config YAML.
func ParseConfig(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if len(cfg.Targets) == 0 {
		return nil, errors.New("config defines no targets")
	}
	if cfg.Store != nil {
		if err := cfg.Store.Spec().Validate(); err != nil {
			return nil, fmt.Errorf("store: %w", err)
		}
	}
	if len(cfg.Global) > 0 {
		if _, err := NewMatcher(cfg.Global); err != nil {
			return nil, fmt.Errorf("global: %w", err)
		}
	}
	for _, name := range cfg.Names() {
		t := cfg.Targets[name]
		switch {
		case !ValidName(name):
			return nil, fmt.Errorf("target %q: name must match %s", name, validName)
		case reservedNames[name]:
			return nil, fmt.Errorf("target %q: name is reserved", name)
		case len(t.Paths) == 0:
			return nil, fmt.Errorf("target %q: no paths", name)
		}
		if _, err := NewMatcher(t.Paths); err != nil {
			return nil, fmt.Errorf("target %q: %w", name, err)
		}
		for _, dep := range t.Deps {
			switch {
			case dep == name:
				return nil, fmt.Errorf("target %q: depends on itself", name)
			case !hasTarget(&cfg, dep):
				return nil, fmt.Errorf("target %q: unknown dep %q", name, dep)
			}
		}
	}
	if err := cfg.checkCycles(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func hasTarget(c *Config, name string) bool {
	_, ok := c.Targets[name]
	return ok
}

// Names returns the target names, sorted.
func (c *Config) Names() []string {
	return slices.Sorted(maps.Keys(c.Targets))
}

// checkCycles rejects dependency cycles, naming the first one found.
func (c *Config) checkCycles() error {
	const (
		unvisited = iota
		visiting
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(name string) error
	visit = func(name string) error {
		switch state[name] {
		case done:
			return nil
		case visiting:
			start := slices.Index(stack, name)
			cycle := append(slices.Clone(stack[start:]), name)
			return fmt.Errorf("dep cycle: %s", strings.Join(cycle, " -> "))
		}
		state[name] = visiting
		stack = append(stack, name)
		for _, dep := range slices.Sorted(slices.Values(c.Targets[name].Deps)) {
			if err := visit(dep); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = done
		return nil
	}
	for _, name := range c.Names() {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}
