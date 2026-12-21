// Package cli implements the ripple command line.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/elnaterator/ripple/internal/ripple"
)

const usage = `ripple — run only the CI jobs whose files changed.

Usage:
  ripple init    [-c ripple.yaml] [-target name=path[,path...]]... [-global paths] [-store spec] [-force]
  ripple run     [-c ripple.yaml] [-store spec] [-force] <target>:<step> -- <command...>
  ripple status  [-c ripple.yaml] [-store spec] -step <step>[,<step>...]
  ripple changed [-c ripple.yaml] [-store spec] -step <step> [-format text|json|github]
  ripple hash    [-c ripple.yaml]

Commands:
  init      Write ripple.yaml: from -target flags, or by asking about each
            top-level directory when run in a terminal.
  run       Run a command for one target and step, unless that exact content
            already passed it. Writes a green marker when the command exits 0.
  status    Dry run: show hit/miss per target and step.
  changed   List targets with no green marker for a step (for matrix jobs).
  hash      Print each target's hash as JSON.

Markers live in a store: the -store flag, else $RIPPLE_STORE, else the
config's store: block, else dir:.ripple/markers (relative to the config).
Specs: dir:<path>, s3:<bucket>[/<prefix>], gcs:<bucket>[/<prefix>], gha[:<prefix>].
Run 'ripple <command> -h' for flags.
`

// Exit codes.
const (
	exitOK    = 0
	exitErr   = 1
	exitUsage = 2
)

// stdin is the command's stdin for 'ripple run'. A var so tests can replace it.
var stdin io.Reader = os.Stdin

// Run executes ripple with args (excluding the program name) and returns the exit code.
func Run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return exitUsage
	}
	var (
		code = exitOK
		err  error
	)
	switch args[0] {
	case "init":
		err = runInit(args[1:], stdout, stderr)
	case "run":
		code, err = runRun(args[1:], stdout, stderr, getenv)
	case "status":
		err = runStatus(args[1:], stdout, stderr, getenv)
	case "changed":
		err = runChanged(args[1:], stdout, stderr, getenv)
	case "hash":
		err = runHash(args[1:], stdout, stderr)
	case "-h", "-help", "--help", "help":
		_, _ = fmt.Fprint(stdout, usage)
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	switch {
	case err == nil:
		return code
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

func storeFlag(fs *flag.FlagSet) *string {
	return fs.String("store", "", "marker store: dir:<path>, s3:<bucket>[/<prefix>], gcs:<bucket>[/<prefix>] or gha[:<prefix>]\n"+
		"(overrides RIPPLE_STORE and the config's store: block; default dir:"+ripple.DefaultStorePath+")")
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err.Error()}
	}
	return nil
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageError{"unexpected arguments: " + strings.Join(fs.Args(), " ")}
	}
	return nil
}

// computeHashes loads the config and hashes targets relative to the config's directory.
func computeHashes(cfgPath string) (*ripple.Config, map[string]string, error) {
	cfg, err := ripple.LoadConfig(cfgPath)
	if err != nil {
		return nil, nil, err
	}
	hashes, err := ripple.HashTargets(filepath.Dir(cfgPath), cfg)
	return cfg, hashes, err
}

// loaded is what run / status / changed need: target hashes and the store.
type loaded struct {
	hashes map[string]string
	store  ripple.Store
	prefix string
}

// load hashes every target and opens the store chosen by the -store flag,
// RIPPLE_STORE or the config, in that order.
func load(cfgPath, storeFlag string, getenv func(string) string) (*loaded, error) {
	cfg, hashes, err := computeHashes(cfgPath)
	if err != nil {
		return nil, err
	}
	spec, err := ripple.ResolveStore(storeFlag, getenv("RIPPLE_STORE"), cfg.Store)
	if err != nil {
		return nil, usageError{err.Error()}
	}
	store, err := ripple.OpenStore(spec, filepath.Dir(cfgPath), getenv)
	if err != nil {
		return nil, usageError{err.Error()}
	}
	return &loaded{hashes, store, spec.Prefix}, nil
}

// runRun returns the wrapped command's exit code, or an error before it ran.
func runRun(args []string, stdout, stderr io.Writer, getenv func(string) string) (int, error) {
	fs, cfgPath := newFlagSet("run", stderr)
	storeSpec := storeFlag(fs)
	force := fs.Bool("force", false, "run even if a green marker exists (also RIPPLE_FORCE=1)")

	sep := slices.Index(args, "--")
	if sep < 0 {
		if slices.ContainsFunc(args, isHelp) {
			return 0, parseFlags(fs, args)
		}
		return 0, usageError{"run: missing -- before the command"}
	}
	before, command := args[:sep], args[sep+1:]
	// Flags may sit on either side of <target>:<step>.
	if err := parseFlags(fs, before); err != nil {
		return 0, err
	}
	if fs.NArg() == 0 {
		return 0, usageError{"run: missing <target>:<step>"}
	}
	stepArg := fs.Arg(0)
	if err := parse(fs, fs.Args()[1:]); err != nil {
		return 0, err
	}
	if len(command) == 0 {
		return 0, usageError{"run: missing command after --"}
	}
	step, err := ripple.ParseStep(stepArg)
	if err != nil {
		return 0, usageError{err.Error()}
	}
	if env := getenv("RIPPLE_FORCE"); env != "" {
		v, err := strconv.ParseBool(env)
		if err != nil {
			return 0, usageError{fmt.Sprintf("RIPPLE_FORCE=%q: want true or false", env)}
		}
		*force = *force || v
	}

	// Hash before running so a command that edits files can't change its key.
	l, err := load(*cfgPath, *storeSpec, getenv)
	if err != nil {
		return 0, err
	}
	hash, ok := l.hashes[step.Target]
	if !ok {
		return 0, usageError{fmt.Sprintf("unknown target %q", step.Target)}
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)

	return ripple.RunStep(context.Background(), step, hash, command, ripple.RunOptions{
		Store:   l.store,
		Prefix:  l.prefix,
		Force:   *force,
		Stdin:   stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		Signals: sigs,
	}), nil
}

func isHelp(a string) bool { return a == "-h" || a == "-help" || a == "--help" }

// parseSteps splits a comma-separated -step value and validates each name.
func parseSteps(v string) ([]string, error) {
	if v == "" {
		return nil, usageError{"-step is required"}
	}
	steps := strings.Split(v, ",")
	for _, s := range steps {
		if !ripple.ValidName(s) {
			return nil, usageError{fmt.Sprintf("-step %q: invalid step name", s)}
		}
	}
	return steps, nil
}

func runStatus(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs, cfgPath := newFlagSet("status", stderr)
	storeSpec := storeFlag(fs)
	stepFlag := fs.String("step", "", "step name(s) to check, comma-separated (required)")
	if err := parse(fs, args); err != nil {
		return err
	}
	steps, err := parseSteps(*stepFlag)
	if err != nil {
		return err
	}
	l, err := load(*cfgPath, *storeSpec, getenv)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TARGET\tSTEP\tSTATUS\tHASH")
	for _, st := range ripple.Lookup(context.Background(), l.store, l.prefix, l.hashes, steps, stderr) {
		status := "miss"
		if st.Hit {
			status = "hit"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", st.Step.Target, st.Step.Name, status, ripple.ShortHash(st.Hash))
	}
	return tw.Flush()
}

func runChanged(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	for _, a := range args {
		if a == "-base" || a == "--base" || strings.HasPrefix(a, "-base=") || strings.HasPrefix(a, "--base=") {
			return usageError{"-base was removed: ripple now uses green markers; use -step <name>"}
		}
	}
	fs, cfgPath := newFlagSet("changed", stderr)
	storeSpec := storeFlag(fs)
	stepFlag := fs.String("step", "", "step whose green markers count as unchanged (required)")
	format := fs.String("format", "text", "output format: text, json, or github")
	if err := parse(fs, args); err != nil {
		return err
	}
	if !slices.Contains([]string{"text", "json", "github"}, *format) {
		return usageError{fmt.Sprintf("unknown -format %q", *format)}
	}
	if *stepFlag == "" {
		return usageError{"-step is required"}
	}
	if !ripple.ValidName(*stepFlag) {
		return usageError{fmt.Sprintf("-step %q: invalid step name", *stepFlag)}
	}
	l, err := load(*cfgPath, *storeSpec, getenv)
	if err != nil {
		return err
	}
	changed := []string{}
	for _, st := range ripple.Lookup(context.Background(), l.store, l.prefix, l.hashes, []string{*stepFlag}, stderr) {
		if !st.Hit {
			changed = append(changed, st.Step.Target)
		}
	}

	switch *format {
	case "json":
		return json.NewEncoder(stdout).Encode(changed)
	case "github":
		return writeGitHub(stdout, getenv, l.hashes, changed)
	default:
		for _, name := range changed {
			_, _ = fmt.Fprintln(stdout, name)
		}
		return nil
	}
}

func runHash(args []string, stdout, stderr io.Writer) error {
	fs, cfgPath := newFlagSet("hash", stderr)
	if err := parse(fs, args); err != nil {
		return err
	}
	_, hashes, err := computeHashes(*cfgPath)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		Version int               `json:"version"`
		Targets map[string]string `json:"targets"`
	}{ripple.StateVersion, hashes}, "", "  ")
	if err != nil {
		return err
	}
	_, err = stdout.Write(append(data, '\n'))
	return err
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
