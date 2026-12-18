package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func TestRunSkipsAfterGreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	dir := repo(t)
	cfg := filepath.Join(dir, "ripple.yaml")
	sideEffect := filepath.Join(dir, "api", "side-effect")
	cmd := []string{"--", "sh", "-c", "echo ran; echo x >> " + sideEffect}

	// Miss: runs. The command edits a target file, but the key was taken first.
	code, out, errOut := run(t, nil, append([]string{"run", "-c", cfg, "api:test"}, cmd...)...)
	if code != 0 || out != "ran\n" {
		t.Fatalf("first run: exit %d out %q err %q", code, out, errOut)
	}
	marker := filepath.Join(dir, ".ripple", "markers", "api", "test")
	entries, err := os.ReadDir(marker)
	if err != nil || len(entries) != 1 {
		t.Fatalf("marker dir: %v %v", entries, err)
	}

	// The side effect changed api, so reset it to hit the pre-run key.
	if err := os.Remove(sideEffect); err != nil {
		t.Fatal(err)
	}
	// The marker's file name is the hash 'ripple hash' prints.
	_, hashOut, _ := run(t, nil, "hash", "-c", cfg)
	if !strings.Contains(hashOut, "sha256:"+entries[0].Name()) {
		t.Errorf("marker %s not in hash output %s", entries[0].Name(), hashOut)
	}

	// Hit: skipped. Flags after the step work too.
	code, out, errOut = run(t, nil, "run", "api:test", "-c", cfg, "--", "sh", "-c", "echo ran")
	if code != 0 || out != "" || !strings.Contains(errOut, "skip api:test (hit ") {
		t.Errorf("hit: exit %d out %q err %q", code, out, errOut)
	}
	// -force and RIPPLE_FORCE run anyway.
	if _, out, _ := run(t, nil, "run", "-c", cfg, "-force", "api:test", "--", "echo", "forced"); out != "forced\n" {
		t.Errorf("-force: out %q", out)
	}
	if _, out, _ := run(t, map[string]string{"RIPPLE_FORCE": "1"}, "run", "-c", cfg, "api:test", "--", "echo", "forced"); out != "forced\n" {
		t.Errorf("RIPPLE_FORCE: out %q", out)
	}
	// Another step on the same content is a separate marker.
	if _, out, _ := run(t, nil, "run", "-c", cfg, "api:lint", "--", "echo", "lint"); out != "lint\n" {
		t.Errorf("other step: out %q", out)
	}
	// Failure keeps the exit code and writes no marker.
	if code, _, _ := run(t, nil, "run", "-c", cfg, "web:test", "--", "sh", "-c", "exit 7"); code != 7 {
		t.Errorf("fail: exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, ".ripple", "markers", "web")); !os.IsNotExist(err) {
		t.Errorf("failed step wrote a marker: %v", err)
	}
}

func TestStatusAndChanged(t *testing.T) {
	dir := repo(t)
	cfg := filepath.Join(dir, "ripple.yaml")
	store := "dir:" + t.TempDir()

	if code, _, errOut := run(t, nil, "run", "-c", cfg, "-store", store, "web:test", "--", "true"); code != 0 {
		t.Fatalf("run: exit %d %s", code, errOut)
	}
	// Ignored files must not count.
	write(t, dir, "web/dist/bundle.js", "built")

	code, out, _ := run(t, nil, "status", "-c", cfg, "-store", store, "-step", "test,lint")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 5 || !strings.HasPrefix(lines[0], "TARGET") ||
		!strings.Contains(lines[1], "api") || !strings.Contains(lines[1], "miss") ||
		!strings.Contains(lines[3], "web") || !strings.Contains(lines[3], "hit") ||
		!strings.Contains(lines[4], "lint") || !strings.Contains(lines[4], "miss") {
		t.Errorf("status: exit %d\n%s", code, out)
	}

	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-store", store, "-step", "test"); out != "api\n" {
		t.Errorf("text: %q", out)
	}
	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-store", store, "-step", "test", "-format", "json"); out != "[\"api\"]\n" {
		t.Errorf("json: %q", out)
	}
	want := "api=true\nweb=false\nany=true\nchanged=[\"api\"]\n"
	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-store", store, "-step", "test", "-format", "github"); out != want {
		t.Errorf("github stdout: %q", out)
	}
	ghOut := filepath.Join(t.TempDir(), "gh_output")
	env := map[string]string{"GITHUB_OUTPUT": ghOut}
	if code, out, _ := run(t, env, "changed", "-c", cfg, "-store", store, "-step", "test", "-format", "github"); code != 0 || out != "" {
		t.Errorf("github file: exit %d, stdout %q", code, out)
	}
	if data, _ := os.ReadFile(ghOut); string(data) != want { //nolint:gosec // test temp file
		t.Errorf("GITHUB_OUTPUT: %q", data)
	}

	// Editing web drops its hit.
	write(t, dir, "web/index.html", "<html> edit")
	if _, out, _ := run(t, nil, "changed", "-c", cfg, "-store", store, "-step", "test"); out != "api\nweb\n" {
		t.Errorf("after edit: %q", out)
	}
}

func TestHashStdout(t *testing.T) {
	dir := repo(t)
	code, out, _ := run(t, nil, "hash", "-c", filepath.Join(dir, "ripple.yaml"))
	if code != 0 || !strings.Contains(out, `"version": 2`) || !strings.Contains(out, `"api": "sha256:`) {
		t.Errorf("exit %d, out %q", code, out)
	}
}

func TestErrors(t *testing.T) {
	dir := repo(t)
	cfg := filepath.Join(dir, "ripple.yaml")
	missing := filepath.Join(dir, "none.yaml")
	fileStore := "dir:" + cfg // a file, not a directory

	tests := []struct {
		name string
		args []string
		env  map[string]string
		code int
	}{
		{"no args", nil, nil, exitUsage},
		{"unknown command", []string{"nope"}, nil, exitUsage},
		{"unknown flag", []string{"hash", "-x"}, nil, exitUsage},
		{"extra args", []string{"hash", "extra"}, nil, exitUsage},
		{"missing config", []string{"hash", "-c", missing}, nil, exitErr},
		{"removed -o", []string{"hash", "-c", cfg, "-o", "x"}, nil, exitUsage},
		{"removed -base", []string{"changed", "-c", cfg, "-base", "x"}, nil, exitUsage},
		{"changed no step", []string{"changed", "-c", cfg}, nil, exitUsage},
		{"changed bad step", []string{"changed", "-c", cfg, "-step", "a/b"}, nil, exitUsage},
		{"changed bad format", []string{"changed", "-c", cfg, "-step", "test", "-format", "xml"}, nil, exitUsage},
		{"changed missing config", []string{"changed", "-c", missing, "-step", "test"}, nil, exitErr},
		{"changed bad store", []string{"changed", "-c", cfg, "-step", "test", "-store", "s3:x"}, nil, exitUsage},
		{"changed store error is a miss", []string{"changed", "-c", cfg, "-step", "test", "-store", fileStore}, nil, exitOK},
		{"status no step", []string{"status", "-c", cfg}, nil, exitUsage},
		{"status bad step", []string{"status", "-c", cfg, "-step", "test,"}, nil, exitUsage},
		{"status extra", []string{"status", "-c", cfg, "-step", "test", "x"}, nil, exitUsage},
		{"status missing config", []string{"status", "-c", missing, "-step", "test"}, nil, exitErr},
		{"run no separator", []string{"run", "-c", cfg, "api:test", "true"}, nil, exitUsage},
		{"run no step", []string{"run", "-c", cfg, "--", "true"}, nil, exitUsage},
		{"run no command", []string{"run", "-c", cfg, "api:test", "--"}, nil, exitUsage},
		{"run bad step", []string{"run", "-c", cfg, "api", "--", "true"}, nil, exitUsage},
		{"run extra", []string{"run", "-c", cfg, "api:test", "x", "--", "true"}, nil, exitUsage},
		{"run bad flag", []string{"run", "-x", "api:test", "--", "true"}, nil, exitUsage},
		{"run unknown target", []string{"run", "-c", cfg, "db:test", "--", "true"}, nil, exitUsage},
		{"run bad force env", []string{"run", "-c", cfg, "api:test", "--", "true"}, map[string]string{"RIPPLE_FORCE": "maybe"}, exitUsage},
		{"run missing config", []string{"run", "-c", missing, "api:test", "--", "true"}, nil, exitErr},
		{"run bad store", []string{"run", "-c", cfg, "-store", "dir:", "api:test", "--", "true"}, nil, exitUsage},
		{"run store error still runs", []string{"run", "-c", cfg, "-store", fileStore, "api:test", "--", "true"}, nil, exitOK},
		{"run help", []string{"run", "-h"}, nil, exitOK},
		{"help", []string{"help"}, nil, exitOK},
		{"subcommand help", []string{"hash", "-h"}, nil, exitOK},
	}
	for _, tt := range tests {
		if code, _, errOut := run(t, tt.env, tt.args...); code != tt.code {
			t.Errorf("%s: exit %d, want %d (%s)", tt.name, code, tt.code, errOut)
		}
	}
}
