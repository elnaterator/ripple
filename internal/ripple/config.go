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

	"gopkg.in/yaml.v3"
)

// Target is a named slice of the repo (a service, a package, the docs, ...).
type Target struct {
	// Paths are glob patterns relative to the repo root. A leading "!" excludes.
	Paths []string `yaml:"paths"`
}

// Config is the parsed ripple.yaml.
type Config struct {
	Targets map[string]Target `yaml:"targets"`
}

// Names that collide with the summary keys ripple writes alongside targets.
var reservedNames = map[string]bool{"any": true, "changed": true}

// Target names double as CI output keys, so keep them shell/YAML friendly.
var validName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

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
	for _, name := range cfg.Names() {
		switch {
		case !validName.MatchString(name):
			return nil, fmt.Errorf("target %q: name must match %s", name, validName)
		case reservedNames[name]:
			return nil, fmt.Errorf("target %q: name is reserved", name)
		case len(cfg.Targets[name].Paths) == 0:
			return nil, fmt.Errorf("target %q: no paths", name)
		}
		if _, err := NewMatcher(cfg.Targets[name].Paths); err != nil {
			return nil, fmt.Errorf("target %q: %w", name, err)
		}
	}
	return &cfg, nil
}

// Names returns the target names, sorted.
func (c *Config) Names() []string {
	return slices.Sorted(maps.Keys(c.Targets))
}
