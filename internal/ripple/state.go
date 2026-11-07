package ripple

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
)

// StateVersion is bumped whenever the hash scheme changes, which marks every
// target in an older state file as changed.
const StateVersion = 1

// State is the snapshot ripple saves after a successful pipeline run.
type State struct {
	Version int               `json:"version"`
	Targets map[string]string `json:"targets"`
}

// NewState wraps target hashes in a State.
func NewState(hashes map[string]string) State {
	return State{Version: StateVersion, Targets: hashes}
}

// LoadState reads a state file. A missing file yields (nil, nil): with no
// baseline, everything counts as changed.
func LoadState(path string) (*State, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is supplied by the user
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	return &s, nil
}

// Changed returns the sorted names of targets in current whose hash differs
// from base. Targets new since base, or any target when base is nil or from
// another StateVersion, count as changed.
func Changed(base *State, current map[string]string) []string {
	changed := []string{}
	for name, hash := range current {
		if base == nil || base.Version != StateVersion || base.Targets[name] != hash {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	return changed
}
