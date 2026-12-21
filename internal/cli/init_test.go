package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/elnaterator/ripple/internal/ripple"
)

// fakeTerminal makes init think stdin is (or isn't) a terminal reading input.
func fakeTerminal(t *testing.T, tty bool, input string) {
	t.Helper()
	oldTTY, oldIn := isTerminal, stdin
	isTerminal = func() bool { return tty }
	stdin = strings.NewReader(input)
	t.Cleanup(func() { isTerminal, stdin = oldTTY, oldIn })
}

func readConfig(t *testing.T, path string) *ripple.Config {
	t.Helper()
	cfg, err := ripple.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestInitFlags(t *testing.T) {
	fakeTerminal(t, false, "")
	cfgPath := filepath.Join(t.TempDir(), "ripple.yaml")
	code, out, errOut := run(t, nil, "init", "-c", cfgPath,
		"-target", "api=services/api, go.mod", "-target", "web=web",
		"-global", ".github/workflows,.tool-versions", "-store", "s3:ci-ripple/myrepo")
	if code != 0 || !strings.Contains(out, "wrote "+cfgPath+" with 2 target(s)") {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	cfg := readConfig(t, cfgPath)
	if got := cfg.Targets["api"].Paths; len(got) != 2 || got[1] != "go.mod" {
		t.Errorf("api paths = %q", got)
	}
	if len(cfg.Global) != 2 || cfg.Store == nil || cfg.Store.Bucket != "ci-ripple" || cfg.Store.Prefix != "myrepo" {
		t.Errorf("cfg = %+v store %+v", cfg, cfg.Store)
	}

	// Existing file is kept unless -force.
	if code, _, _ := run(t, nil, "init", "-c", cfgPath, "-target", "x=x"); code != exitUsage {
		t.Errorf("overwrite without -force: exit %d", code)
	}
	if readConfig(t, cfgPath).Targets["x"].Paths != nil {
		t.Error("file was overwritten")
	}
	if code, _, errOut := run(t, nil, "init", "-c", cfgPath, "-target", "x=x", "-force"); code != 0 {
		t.Errorf("-force: exit %d %s", code, errOut)
	}
	if cfg := readConfig(t, cfgPath); len(cfg.Targets) != 1 || cfg.Store != nil {
		t.Errorf("after -force: %+v", cfg)
	}
}

func TestInitErrors(t *testing.T) {
	fakeTerminal(t, false, "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ripple.yaml")
	for name, args := range map[string][]string{
		"no targets, no tty": {},
		"bad target flag":    {"-target", "api"},
		"empty target paths": {"-target", "api=,"},
		"bad target name":    {"-target", "a b=x"},
		"duplicate target":   {"-target", "a=x", "-target", "a=y"},
		"bad store":          {"-target", "a=x", "-store", "s3:"},
		"extra args":         {"-target", "a=x", "extra"},
	} {
		if code, _, errOut := run(t, nil, append([]string{"init", "-c", cfgPath}, args...)...); code != exitUsage {
			t.Errorf("%s: exit %d (%s)", name, code, errOut)
		}
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Errorf("failed init wrote a file: %v", err)
	}
	// A config path inside a missing directory fails to write.
	if code, _, _ := run(t, nil, "init", "-c", filepath.Join(dir, "no", "ripple.yaml"), "-target", "a=x"); code != exitErr {
		t.Errorf("unwritable: exit %d", code)
	}
}

func TestInitInteractive(t *testing.T) {
	dir := repo(t) // api/ and web/ exist
	write(t, dir, "docs/a.md", "x")
	cfgPath := filepath.Join(dir, "new.yaml")

	// api: default yes; docs: no; web: junk then yes; store: gcs with a bad
	// bucket first, then a good one.
	fakeTerminal(t, true, "\nn\nmaybe\ny\ngcs\nB!\n\ngcs\nci-ripple\nrepo/\n")
	code, out, errOut := run(t, nil, "init", "-c", cfgPath)
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if !strings.Contains(out, `target "docs"`) || !strings.Contains(out, "please answer y or n") ||
		!strings.Contains(out, "invalid store") {
		t.Errorf("prompts:\n%s", out)
	}
	cfg := readConfig(t, cfgPath)
	if names := cfg.Names(); len(names) != 2 || names[0] != "api" || names[1] != "web" {
		t.Errorf("targets = %v", names)
	}
	if cfg.Store == nil || *cfg.Store != (ripple.StoreConfig{Type: "gcs", Bucket: "ci-ripple", Prefix: "repo/"}) {
		t.Errorf("store = %+v", cfg.Store)
	}

	// dir store writes no store: block; -store skips the store question.
	fakeTerminal(t, true, "y\ny\ny\ndir\n")
	if code, _, errOut := run(t, nil, "init", "-c", cfgPath, "-force"); code != 0 || readConfig(t, cfgPath).Store != nil {
		t.Errorf("dir store: exit %d %s", code, errOut)
	}
	fakeTerminal(t, true, "y\ny\ny\ngha\nrepo\n")
	if code, _, errOut := run(t, nil, "init", "-c", cfgPath, "-force"); code != 0 ||
		*readConfig(t, cfgPath).Store != (ripple.StoreConfig{Type: "gha", Prefix: "repo"}) {
		t.Errorf("gha store: exit %d %s", code, errOut)
	}
	fakeTerminal(t, true, "y\nn\nn\n")
	if code, _, errOut := run(t, nil, "init", "-c", cfgPath, "-force", "-store", "dir:m"); code != 0 || readConfig(t, cfgPath).Store.Path != "m" {
		t.Errorf("-store: exit %d %s", code, errOut)
	}

	for name, input := range map[string]string{
		"none picked": "n\nn\nn\n",
		"input ends":  "y\n",
	} {
		fakeTerminal(t, true, input)
		if code, _, _ := run(t, nil, "init", "-c", cfgPath, "-force"); code != exitUsage {
			t.Errorf("%s: exit %d", name, code)
		}
	}

	// Nothing to suggest.
	empty := t.TempDir()
	fakeTerminal(t, true, "")
	if code, _, _ := run(t, nil, "init", "-c", filepath.Join(empty, "ripple.yaml")); code != exitUsage {
		t.Errorf("empty dir: exit %d", code)
	}
}

func TestStoreResolution(t *testing.T) {
	dir := repo(t)
	cfgPath := filepath.Join(dir, "ripple.yaml")
	cfgStore := t.TempDir()
	envStore := t.TempDir()
	write(t, dir, "ripple.yaml", config+"store:\n  type: dir\n  path: "+cfgStore+"\n  prefix: myrepo\n")

	// Config store + prefix.
	if code, _, errOut := run(t, nil, "run", "-c", cfgPath, "api:test", "--", "true"); code != 0 {
		t.Fatalf("run: %d %s", code, errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(cfgStore, "myrepo", "api", "test", "*")); len(m) != 1 {
		t.Errorf("marker under config store + prefix: %v", m)
	}
	if _, out, _ := run(t, nil, "changed", "-c", cfgPath, "-step", "test"); out != "web\n" {
		t.Errorf("changed with config store: %q", out)
	}

	// gha store outside Actions: warns that the action is missing, runs
	// the command anyway, and exits 0 (fail safe).
	gha := map[string]string{"RIPPLE_STORE": "gha:p"}
	if code, _, errOut := run(t, gha, "run", "-c", cfgPath, "api:test", "--", "true"); code != 0 ||
		!strings.Contains(errOut, "ACTIONS_RUNTIME_TOKEN") {
		t.Errorf("gha without env: exit %d %s", code, errOut)
	}

	// RIPPLE_STORE beats config; -store beats RIPPLE_STORE.
	env := map[string]string{"RIPPLE_STORE": "dir:" + envStore}
	if _, out, _ := run(t, env, "changed", "-c", cfgPath, "-step", "test"); out != "api\nweb\n" {
		t.Errorf("env store should be empty: %q", out)
	}
	if code, _, _ := run(t, env, "run", "-c", cfgPath, "web:test", "--", "true"); code != 0 {
		t.Error("run with env store")
	}
	if _, out, _ := run(t, env, "status", "-c", cfgPath, "-step", "test"); !strings.Contains(out, "web     test  hit") {
		t.Errorf("status with env store:\n%s", out)
	}
	if _, out, _ := run(t, env, "changed", "-c", cfgPath, "-store", "dir:"+cfgStore, "-step", "test"); out != "api\nweb\n" {
		t.Errorf("flag store has no prefix, so nothing hits: %q", out)
	}

	if code, _, _ := run(t, map[string]string{"RIPPLE_STORE": "nope"}, "status", "-c", cfgPath, "-step", "test"); code != exitUsage {
		t.Errorf("bad RIPPLE_STORE: exit %d", code)
	}
	write(t, dir, "ripple.yaml", config+"store: {type: s3}\n")
	if code, _, _ := run(t, nil, "status", "-c", cfgPath, "-step", "test"); code != exitErr {
		t.Errorf("bad config store: exit %d", code)
	}
}
