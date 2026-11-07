// Package cli implements the ripple command line.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/elnaterator/ripple/internal/ripple"
)

const usage = `ripple — run only the CI jobs whose files changed.

Usage:
  ripple hash    [-c ripple.yaml] [-o state.json]
  ripple changed [-c ripple.yaml] -base state.json [-format text|json|github]

Commands:
  hash      Hash every target and print (or write) the state JSON.
            Save it after a successful pipeline run.
  changed   Compare the current tree against a saved state and report
            which targets changed. A missing base file means all changed.

Run 'ripple <command> -h' for flags.
`

// Exit codes.
const (
	exitOK    = 0
	exitErr   = 1
	exitUsage = 2
)

// Run executes ripple with args (excluding the program name) and returns the exit code.
func Run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return exitUsage
	}
	var err error
	switch args[0] {
	case "hash":
		err = runHash(args[1:], stdout, stderr)
	case "changed":
		err = runChanged(args[1:], stdout, stderr, getenv)
	case "-h", "-help", "--help", "help":
		_, _ = fmt.Fprint(stdout, usage)
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.As(err, new(usageError)):
		_, _ = fmt.Fprintln(stderr, "ripple:", err)
		return exitUsage
	default:
		_, _ = fmt.Fprintln(stderr, "ripple:", err)
		return exitErr
	}
}

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func newFlagSet(name string, stderr io.Writer) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfg := fs.String("c", "ripple.yaml", "config file; target paths are relative to its directory")
	return fs, cfg
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err.Error()}
	}
	if fs.NArg() > 0 {
		return usageError{"unexpected arguments: " + strings.Join(fs.Args(), " ")}
	}
	return nil
}

// computeHashes loads the config and hashes targets relative to the config's directory.
func computeHashes(cfgPath string) (map[string]string, error) {
	cfg, err := ripple.LoadConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	return ripple.HashTargets(filepath.Dir(cfgPath), cfg)
}

func runHash(args []string, stdout, stderr io.Writer) error {
	fs, cfgPath := newFlagSet("hash", stderr)
	out := fs.String("o", "", "write state to this file instead of stdout")
	if err := parse(fs, args); err != nil {
		return err
	}
	hashes, err := computeHashes(*cfgPath)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(ripple.NewState(hashes), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if *out == "" {
		_, err = stdout.Write(data)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o750); err != nil {
		return err
	}
	return os.WriteFile(*out, data, 0o600)
}

func runChanged(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs, cfgPath := newFlagSet("changed", stderr)
	base := fs.String("base", "", "state file from the last successful run (required)")
	format := fs.String("format", "text", "output format: text, json, or github")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *base == "" {
		return usageError{"-base is required"}
	}
	hashes, err := computeHashes(*cfgPath)
	if err != nil {
		return err
	}
	state, err := ripple.LoadState(*base)
	if err != nil {
		return err
	}
	if state == nil {
		_, _ = fmt.Fprintf(stderr, "ripple: no base state at %s; treating all targets as changed\n", *base)
	}
	changed := ripple.Changed(state, hashes)

	switch *format {
	case "text":
		for _, name := range changed {
			_, _ = fmt.Fprintln(stdout, name)
		}
		return nil
	case "json":
		return json.NewEncoder(stdout).Encode(changed)
	case "github":
		return writeGitHub(stdout, getenv, hashes, changed)
	default:
		return usageError{fmt.Sprintf("unknown -format %q", *format)}
	}
}

// writeGitHub emits step outputs: one <target>=true|false per target, plus
// any=true|false and changed=<JSON list>. It appends to $GITHUB_OUTPUT when
// set (inside Actions) and prints to stdout otherwise.
func writeGitHub(stdout io.Writer, getenv func(string) string, hashes map[string]string, changed []string) error {
	isChanged := map[string]bool{}
	for _, name := range changed {
		isChanged[name] = true
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(hashes)) {
		fmt.Fprintf(&b, "%s=%t\n", name, isChanged[name])
	}
	list, err := json.Marshal(changed)
	if err != nil {
		return err
	}
	fmt.Fprintf(&b, "any=%t\nchanged=%s\n", len(changed) > 0, list)

	path := getenv("GITHUB_OUTPUT")
	if path == "" {
		_, err := io.WriteString(stdout, b.String())
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // path set by the CI runner
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
