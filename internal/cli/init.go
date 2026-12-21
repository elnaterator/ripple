package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/elnaterator/ripple/internal/ripple"
)

// isTerminal reports whether stdin is interactive. A var so tests can
// pretend.
var isTerminal = func() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// targetFlags collects repeated -target name=path1,path2 values.
type targetFlags []ripple.InitTarget

func (t *targetFlags) String() string { return "" }

func (t *targetFlags) Set(v string) error {
	name, paths, ok := strings.Cut(v, "=")
	if !ok || name == "" || len(splitList(paths)) == 0 {
		return fmt.Errorf("%q: want name=path[,path...]", v)
	}
	*t = append(*t, ripple.InitTarget{Name: name, Paths: splitList(paths)})
	return nil
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runInit(args []string, stdout, stderr io.Writer) error {
	flags, cfgPath := newFlagSet("init", stderr)
	var targets targetFlags
	flags.Var(&targets, "target", "add a target as name=path[,path...] (repeatable); skips the prompts")
	global := flags.String("global", "", "comma-separated paths folded into every target's hash")
	storeSpec := flags.String("store", "", "store as dir:<path>, s3:<bucket>[/<prefix>], gcs:<bucket>[/<prefix>] or gha[:<prefix>]\n(default: none written, so markers go to dir:"+ripple.DefaultStorePath+")")
	force := flags.Bool("force", false, "overwrite an existing config file")
	if err := parse(flags, args); err != nil {
		return err
	}

	switch _, err := os.Stat(*cfgPath); {
	case err == nil && !*force:
		return usageError{*cfgPath + " already exists (use -force to overwrite)"}
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}

	opts := ripple.InitOptions{Targets: targets, Global: splitList(*global)}
	if *storeSpec != "" {
		spec, err := ripple.ParseStoreSpec(*storeSpec)
		if err != nil {
			return usageError{err.Error()}
		}
		opts.Store = &spec
	}
	if len(opts.Targets) == 0 {
		if !isTerminal() {
			return usageError{"init: stdin is not a terminal; pass -target name=path[,path...] (repeatable)"}
		}
		if err := promptInit(&opts, filepath.Dir(*cfgPath), stdin, stdout); err != nil {
			return err
		}
	}

	data, err := ripple.RenderConfig(opts)
	if err != nil {
		return usageError{"init: " + err.Error()}
	}
	if err := os.WriteFile(*cfgPath, data, 0o644); err != nil { //nolint:gosec // the config is meant to be committed and shared
		return err
	}
	_, _ = fmt.Fprintf(stdout, "wrote %s with %d target(s). Next: ripple run <target>:<step> -- <command>\n",
		*cfgPath, len(opts.Targets))
	return nil
}

// promptInit asks which top-level directories become targets and, unless
// -store was given, which store to use.
func promptInit(opts *ripple.InitOptions, root string, in io.Reader, out io.Writer) error {
	dirs, err := ripple.SuggestTargets(root)
	if err != nil {
		return err
	}
	if len(dirs) == 0 {
		return usageError{"init: no top-level directories to suggest; pass -target name=path[,path...]"}
	}
	p := prompter{bufio.NewScanner(in), out}
	_, _ = fmt.Fprintln(out, "Pick targets (one per top-level directory). Edit ripple.yaml later to add deps, globs or more paths.")
	for _, dir := range dirs {
		yes, err := p.yesNo(fmt.Sprintf("  target %q (paths: [%s])?", dir, dir), true)
		if err != nil {
			return err
		}
		if yes {
			opts.Targets = append(opts.Targets, ripple.InitTarget{Name: dir, Paths: []string{dir}})
		}
	}
	if len(opts.Targets) == 0 {
		return usageError{"init: no targets picked"}
	}
	if opts.Store != nil {
		return nil
	}
	for {
		kind, err := p.ask("Store for green markers: dir, s3, gcs or gha", "dir")
		if err != nil {
			return err
		}
		spec := ripple.StoreSpec{Type: kind}
		switch kind {
		case "dir":
			return nil // the default: no store: block
		case "s3", "gcs":
			if spec.Bucket, err = p.ask("  bucket", ""); err != nil {
				return err
			}
			if spec.Prefix, err = p.ask("  key prefix (optional, e.g. myrepo/)", ""); err != nil {
				return err
			}
		case "gha":
			if spec.Prefix, err = p.ask("  key prefix (optional)", ""); err != nil {
				return err
			}
		}
		if err := spec.Validate(); err != nil {
			_, _ = fmt.Fprintln(out, "  invalid store:", err)
			continue
		}
		opts.Store = &spec
		return nil
	}
}

type prompter struct {
	in  *bufio.Scanner
	out io.Writer
}

// ask prints a question and returns the trimmed answer, or def if empty.
func (p prompter) ask(q, def string) (string, error) {
	if def != "" {
		q += " [" + def + "]"
	}
	_, _ = fmt.Fprint(p.out, q+": ")
	if !p.in.Scan() {
		if err := p.in.Err(); err != nil {
			return "", err
		}
		return "", usageError{"init: input ended before all questions were answered"}
	}
	if a := strings.TrimSpace(p.in.Text()); a != "" {
		return a, nil
	}
	return def, nil
}

func (p prompter) yesNo(q string, def bool) (bool, error) {
	d := "n"
	if def {
		d = "y"
	}
	for {
		a, err := p.ask(q+" y/n", d)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(a) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		_, _ = fmt.Fprintln(p.out, "  please answer y or n")
	}
}
