package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const config = `targets:
  api:
    paths: [api]
  web:
    paths: [web]
`

// repo builds a temp git repo with a config and two targets.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "ripple.yaml", config)
	write(t, dir, "api/main.go", "package main")
	write(t, dir, "web/index.html", "<html>")
	write(t, dir, ".gitignore", "web/dist/\n")
	git := exec.Command("git", "init", "-q")
	git.Dir = dir
	if out, err := git.CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	return dir
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, env map[string]string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(args, &out, &errOut, func(k string) string { return env[k] })
	return code, out.String(), errOut.String()
}

func TestHashThenChanged(t *testing.T) {
	dir := repo(t)
	cfg := filepath.Join(dir, "ripple.yaml")
	state := filepath.Join(dir, ".ripple", "state.json")

	if code, _, errOut := run(t, nil, "hash", "-c", cfg, "-o", state); code != 0 {
		t.Fatalf("hash: exit %d: %s", code, errOut)
	}

	// Nothing changed yet. Ignored files must not count.
	write(t, dir, "web/dist/bundle.js", "built")
	if code, out, _ := run(t, nil, "changed", "-c", cfg, "-base", state); code != 0 || out != "" {
		t.Errorf("unchanged: exit %d, out %q", code, out)
	}

	write(t, dir, "api/main.go", "package main // edit")

	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-base", state); out != "api\n" {
		t.Errorf("text: %q", out)
	}
	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-base", state, "-format", "json"); out != "[\"api\"]\n" {
		t.Errorf("json: %q", out)
	}
	want := "api=true\nweb=false\nany=true\nchanged=[\"api\"]\n"
	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-base", state, "-format", "github"); out != want {
		t.Errorf("github stdout: %q", out)
	}

	ghOut := filepath.Join(t.TempDir(), "gh_output")
	env := map[string]string{"GITHUB_OUTPUT": ghOut}
	if code, out, _ := run(t, env, "changed", "-c", cfg, "-base", state, "-format", "github"); code != 0 || out != "" {
		t.Errorf("github file: exit %d, stdout %q", code, out)
	}
	if data, _ := os.ReadFile(ghOut); string(data) != want { //nolint:gosec // test temp file
		t.Errorf("GITHUB_OUTPUT: %q", data)
	}
}

func TestHashStdout(t *testing.T) {
	dir := repo(t)
	code, out, _ := run(t, nil, "hash", "-c", filepath.Join(dir, "ripple.yaml"))
	if code != 0 || !strings.Contains(out, `"version": 1`) || !strings.Contains(out, `"api": "sha256:`) {
		t.Errorf("exit %d, out %q", code, out)
	}
}

func TestChangedMissingBase(t *testing.T) {
	dir := repo(t)
	code, out, errOut := run(t, nil, "changed", "-c", filepath.Join(dir, "ripple.yaml"), "-base", filepath.Join(dir, "nope.json"))
	if code != 0 || out != "api\nweb\n" || !strings.Contains(errOut, "no base state") {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
}

func TestErrors(t *testing.T) {
	dir := repo(t)
	cfg := filepath.Join(dir, "ripple.yaml")
	badState := filepath.Join(dir, "bad.json")
	write(t, dir, "bad.json", "{")

	tests := []struct {
		name string
		args []string
		code int
	}{
		{"no args", nil, exitUsage},
		{"unknown command", []string{"nope"}, exitUsage},
		{"unknown flag", []string{"hash", "-x"}, exitUsage},
		{"extra args", []string{"hash", "extra"}, exitUsage},
		{"missing base flag", []string{"changed", "-c", cfg}, exitUsage},
		{"bad format", []string{"changed", "-c", cfg, "-base", badState + "x", "-format", "xml"}, exitUsage},
		{"missing config", []string{"hash", "-c", filepath.Join(dir, "none.yaml")}, exitErr},
		{"missing config changed", []string{"changed", "-c", filepath.Join(dir, "none.yaml"), "-base", "x"}, exitErr},
		{"bad state", []string{"changed", "-c", cfg, "-base", badState}, exitErr},
		{"unwritable out", []string{"hash", "-c", cfg, "-o", filepath.Join(cfg, "state.json")}, exitErr},
		{"help", []string{"help"}, exitOK},
		{"subcommand help", []string{"hash", "-h"}, exitOK},
	}
	for _, tt := range tests {
		if code, _, _ := run(t, nil, tt.args...); code != tt.code {
			t.Errorf("%s: exit %d, want %d", tt.name, code, tt.code)
		}
	}
}
