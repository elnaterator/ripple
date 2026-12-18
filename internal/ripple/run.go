package ripple

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
)

// Step names one CI step of one target, written "<target>:<step>".
type Step struct{ Target, Name string }

func (s Step) String() string { return s.Target + ":" + s.Name }

// ParseStep parses "<target>:<step>" and validates both names.
func ParseStep(s string) (Step, error) {
	target, name, ok := strings.Cut(s, ":")
	if !ok || !ValidName(target) || !ValidName(name) {
		return Step{}, fmt.Errorf("%q: want <target>:<step>, names matching %s", s, validName)
	}
	return Step{target, name}, nil
}

// StepStatus is one row of a marker lookup.
type StepStatus struct {
	Step Step
	Hash string
	Hit  bool
}

// Lookup checks the marker for each target in hashes and each step. A store
// error is reported to warn and counts as a miss (fails safe: run it).
func Lookup(ctx context.Context, s Store, prefix string, hashes map[string]string, steps []string, warn io.Writer) []StepStatus {
	var out []StepStatus
	for _, target := range sortedKeys(hashes) {
		for _, step := range steps {
			st := StepStatus{Step: Step{target, step}, Hash: hashes[target]}
			hit, err := s.Has(ctx, MarkerKey(prefix, target, step, st.Hash))
			if err != nil {
				_, _ = fmt.Fprintf(warn, "ripple: warning: store lookup for %s failed, counting as miss: %v\n", st.Step, err)
			}
			st.Hit = hit && err == nil
			out = append(out, st)
		}
	}
	return out
}

// RunOptions configure RunStep.
type RunOptions struct {
	Store  Store
	Prefix string
	// Force runs the command even on a marker hit.
	Force bool
	Stdin io.Reader
	// Stdout and Stderr receive the command's output; Stderr also gets
	// ripple's own skip/warning lines.
	Stdout, Stderr io.Writer
	// Signals received here are forwarded to the command.
	Signals <-chan os.Signal
}

// RunStep runs args for step unless a marker for hash exists. hash must be
// computed before calling, so a command that edits files can't change its own
// key. On exit 0 (and no forwarded signal) the marker is written. Store errors
// only warn: a failed lookup runs the command, a failed write keeps its exit
// code. It returns the exit code ripple should exit with.
func RunStep(ctx context.Context, step Step, hash string, args []string, o RunOptions) int {
	key := MarkerKey(o.Prefix, step.Target, step.Name, hash)
	if !o.Force {
		hit, err := o.Store.Has(ctx, key)
		switch {
		case err != nil:
			_, _ = fmt.Fprintf(o.Stderr, "ripple: warning: store lookup failed, running %s: %v\n", step, err)
		case hit:
			_, _ = fmt.Fprintf(o.Stderr, "ripple: skip %s (hit %s)\n", step, ShortHash(hash))
			return 0
		}
	}
	code, interrupted, err := Execute(args, o.Stdin, o.Stdout, o.Stderr, o.Signals)
	if err != nil {
		_, _ = fmt.Fprintf(o.Stderr, "ripple: %s: %v\n", step, err)
		return 1
	}
	if code != 0 || interrupted {
		return code
	}
	if err := o.Store.Put(ctx, key); err != nil {
		_, _ = fmt.Fprintf(o.Stderr, "ripple: warning: %s passed but its marker was not written: %v\n", step, err)
	}
	return 0
}

// Execute runs args with the given stdio, forwarding signals from sigs to the
// child until it exits. It returns the child's exit code (128+signal if a
// signal killed it), whether any signal was forwarded, and an error only if
// the command could not be run.
func Execute(args []string, stdin io.Reader, stdout, stderr io.Writer, sigs <-chan os.Signal) (code int, interrupted bool, err error) {
	if len(args) == 0 {
		return 0, false, errors.New("no command")
	}
	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // running the user's command is the point
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Start(); err != nil {
		return 0, false, err
	}
	var forwarded atomic.Bool
	done := make(chan struct{})
	go func() {
		for {
			select {
			case sig, ok := <-sigs:
				if !ok {
					return
				}
				forwarded.Store(true)
				_ = cmd.Process.Signal(sig)
			case <-done:
				return
			}
		}
	}()
	waitErr := cmd.Wait()
	close(done)

	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
		return 0, forwarded.Load(), nil
	case errors.As(waitErr, &exitErr):
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), forwarded.Load(), nil
		}
		return exitErr.ExitCode(), forwarded.Load(), nil
	default:
		return 0, forwarded.Load(), waitErr
	}
}

func sortedKeys(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}
