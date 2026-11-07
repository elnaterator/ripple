package ripple

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMatcher(t *testing.T) {
	tests := []struct {
		patterns []string
		path     string
		want     bool
	}{
		{[]string{"web"}, "web/index.html", true},
		{[]string{"web"}, "web", true},
		{[]string{"web"}, "webapp/index.html", false},
		{[]string{"web/"}, "web/a/b.css", true},
		{[]string{"*.md"}, "README.md", true},
		{[]string{"*.md"}, "docs/guide.md", false},
		{[]string{"**/*.md"}, "docs/guide.md", true},
		{[]string{"**/*.md"}, "README.md", true},
		{[]string{"services/**"}, "services/api/main.go", true},
		{[]string{"services/*/go.mod"}, "services/api/go.mod", true},
		{[]string{"services/*/go.mod"}, "services/api/x/go.mod", false},
		{[]string{"file?.txt"}, "file1.txt", true},
		{[]string{"file?.txt"}, "file10.txt", false},
		{[]string{"a.b"}, "aXb", false},
		{[]string{"api", "!api/**/*.md"}, "api/main.go", true},
		{[]string{"api", "!api/**/*.md"}, "api/docs/x.md", false},
		{[]string{"!api"}, "api/main.go", false},
	}
	for _, tt := range tests {
		m, err := NewMatcher(tt.patterns)
		if err != nil {
			t.Fatalf("NewMatcher(%v): %v", tt.patterns, err)
		}
		if got := m.Match(tt.path); got != tt.want {
			t.Errorf("Match(%v, %q) = %v, want %v", tt.patterns, tt.path, got, tt.want)
		}
	}
}

func TestNewMatcherRejectsEmpty(t *testing.T) {
	for _, p := range []string{"", "!", "/"} {
		if _, err := NewMatcher([]string{p}); err == nil {
			t.Errorf("NewMatcher(%q): want error", p)
		}
	}
}

func TestParseConfig(t *testing.T) {
	good := "targets:\n  api:\n    paths: [api]\n  web:\n    paths: [web, '!web/**/*.md']\n"
	cfg, err := ParseConfig([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Names(); !slices.Equal(got, []string{"api", "web"}) {
		t.Errorf("Names() = %v", got)
	}

	bad := map[string]string{
		"invalid yaml":  "targets: [",
		"no targets":    "targets: {}\n",
		"bad name":      "targets:\n  'a b':\n    paths: [x]\n",
		"reserved name": "targets:\n  any:\n    paths: [x]\n",
		"no paths":      "targets:\n  api:\n    paths: []\n",
		"empty pattern": "targets:\n  api:\n    paths: ['']\n",
	}
	for name, src := range bad {
		if _, err := ParseConfig([]byte(src)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("want error for missing file")
	}
	path := writeFile(t, t.TempDir(), "ripple.yaml", "targets:\n  api:\n    paths: [api]\n")
	if _, err := LoadConfig(path); err != nil {
		t.Error(err)
	}
}

func TestHashTargets(t *testing.T) {
	root := t.TempDir() // not a git repo: exercises the filesystem walk
	writeFile(t, root, "api/main.go", "package main")
	writeFile(t, root, "api/README.md", "docs")
	writeFile(t, root, "web/index.html", "<html>")
	cfg := &Config{Targets: map[string]Target{
		"api": {Paths: []string{"api", "!**/*.md"}},
		"web": {Paths: []string{"web"}},
	}}

	before := mustHash(t, root, cfg)

	// Excluded file: no change.
	writeFile(t, root, "api/README.md", "more docs")
	if got := mustHash(t, root, cfg); !slices.Equal(Changed(&State{StateVersion, before}, got), []string{}) {
		t.Errorf("excluded edit changed hashes")
	}

	// Edit, add and rename each change only the owning target.
	steps := []func(){
		func() { writeFile(t, root, "api/main.go", "package main // edit") },
		func() { writeFile(t, root, "api/extra.go", "package main") },
		func() {
			if err := os.Rename(filepath.Join(root, "api/extra.go"), filepath.Join(root, "api/renamed.go")); err != nil {
				t.Fatal(err)
			}
		},
	}
	prev := before
	for i, step := range steps {
		step()
		cur := mustHash(t, root, cfg)
		if got := Changed(&State{StateVersion, prev}, cur); !slices.Equal(got, []string{"api"}) {
			t.Errorf("step %d: Changed = %v, want [api]", i, got)
		}
		prev = cur
	}

	// Editing a target's patterns changes its hash even with identical files.
	cfg.Targets["web"] = Target{Paths: []string{"web/**"}}
	if got := Changed(&State{StateVersion, prev}, mustHash(t, root, cfg)); !slices.Equal(got, []string{"web"}) {
		t.Errorf("pattern edit: Changed = %v, want [web]", got)
	}
}

func TestHashTargetsSymlink(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a/real.txt", "x")
	if err := os.Symlink("nowhere", filepath.Join(root, "a/link")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	cfg := &Config{Targets: map[string]Target{"a": {Paths: []string{"a"}}}}
	mustHash(t, root, cfg) // dangling link must hash, not error
}

func TestChanged(t *testing.T) {
	cur := map[string]string{"api": "1", "web": "2", "new": "3"}
	base := &State{Version: StateVersion, Targets: map[string]string{"api": "1", "web": "old"}}
	if got := Changed(base, cur); !slices.Equal(got, []string{"new", "web"}) {
		t.Errorf("Changed = %v", got)
	}
	if got := Changed(nil, cur); len(got) != 3 {
		t.Errorf("nil base: Changed = %v, want all", got)
	}
	stale := &State{Version: StateVersion - 1, Targets: cur}
	if got := Changed(stale, cur); len(got) != 3 {
		t.Errorf("old version: Changed = %v, want all", got)
	}
}

func TestLoadState(t *testing.T) {
	dir := t.TempDir()
	if s, err := LoadState(filepath.Join(dir, "missing.json")); s != nil || err != nil {
		t.Errorf("missing: got %v, %v", s, err)
	}
	if _, err := LoadState(writeFile(t, dir, "bad.json", "{")); err == nil {
		t.Error("bad json: want error")
	}
	s, err := LoadState(writeFile(t, dir, "ok.json", `{"version":1,"targets":{"api":"h"}}`))
	if err != nil || s.Targets["api"] != "h" {
		t.Errorf("ok: got %v, %v", s, err)
	}
}

func mustHash(t *testing.T, root string, cfg *Config) map[string]string {
	t.Helper()
	h, err := HashTargets(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func writeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
