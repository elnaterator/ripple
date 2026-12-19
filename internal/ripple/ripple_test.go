package ripple

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
		"invalid yaml":   "targets: [",
		"no targets":     "targets: {}\n",
		"bad name":       "targets:\n  'a b':\n    paths: [x]\n",
		"reserved name":  "targets:\n  any:\n    paths: [x]\n",
		"no paths":       "targets:\n  api:\n    paths: []\n",
		"empty pattern":  "targets:\n  api:\n    paths: ['']\n",
		"bad global":     "global: ['']\ntargets:\n  api:\n    paths: [x]\n",
		"unknown dep":    "targets:\n  api:\n    paths: [x]\n    deps: [nope]\n",
		"self dep":       "targets:\n  api:\n    paths: [x]\n    deps: [api]\n",
		"store no type":  "store: {bucket: b}\ntargets:\n  api:\n    paths: [x]\n",
		"store bad type": "store: {type: ftp}\ntargets:\n  api:\n    paths: [x]\n",
		"s3 no bucket":   "store: {type: s3}\ntargets:\n  api:\n    paths: [x]\n",
		"bad prefix":     "store: {type: s3, bucket: bucket, prefix: ../x}\ntargets:\n  api:\n    paths: [x]\n",
	}
	for name, src := range bad {
		if _, err := ParseConfig([]byte(src)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseConfigStore(t *testing.T) {
	src := "store:\n  type: s3\n  bucket: ci-ripple\n  prefix: myrepo/\ntargets:\n  api: {paths: [api]}\n"
	cfg, err := ParseConfig([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := StoreConfig{Type: "s3", Bucket: "ci-ripple", Prefix: "myrepo/"}
	if cfg.Store == nil || *cfg.Store != want {
		t.Errorf("store = %+v", cfg.Store)
	}
	cfg, err = ParseConfig([]byte("store: {type: dir}\ntargets:\n  api: {paths: [api]}\n"))
	if err != nil || cfg.Store.Spec().Path != DefaultStorePath {
		t.Errorf("dir default path: %v %+v", err, cfg)
	}
}

func TestParseConfigDeps(t *testing.T) {
	src := "global: [ci]\ntargets:\n  lib: {paths: [lib]}\n  api: {paths: [api], deps: [lib]}\n"
	cfg, err := ParseConfig([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Global, []string{"ci"}) || !slices.Equal(cfg.Targets["api"].Deps, []string{"lib"}) {
		t.Errorf("parsed %+v", cfg)
	}

	cyclic := "targets:\n  a: {paths: [a], deps: [b]}\n  b: {paths: [b], deps: [c]}\n  c: {paths: [c], deps: [a]}\n"
	_, err = ParseConfig([]byte(cyclic))
	if err == nil || !strings.Contains(err.Error(), "dep cycle: a -> b -> c -> a") {
		t.Errorf("cycle: got %v", err)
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
	if got := mustHash(t, root, cfg); !slices.Equal(diff(before, got), []string{}) {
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
		if got := diff(prev, cur); !slices.Equal(got, []string{"api"}) {
			t.Errorf("step %d: diff = %v, want [api]", i, got)
		}
		prev = cur
	}

	// Editing a target's patterns changes its hash even with identical files.
	cfg.Targets["web"] = Target{Paths: []string{"web/**"}}
	if got := diff(prev, mustHash(t, root, cfg)); !slices.Equal(got, []string{"web"}) {
		t.Errorf("pattern edit: diff = %v, want [web]", got)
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

func TestHashTargetsDepsAndGlobal(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/a.txt", "a")
	writeFile(t, root, "core/c.txt", "c")
	writeFile(t, root, "api/main.go", "package main")
	writeFile(t, root, "web/index.html", "<html>")
	writeFile(t, root, "ci.sh", "echo")
	cfg := &Config{Global: []string{"ci.sh"}, Targets: map[string]Target{
		"core": {Paths: []string{"core"}},
		"lib":  {Paths: []string{"lib"}, Deps: []string{"core"}},
		"api":  {Paths: []string{"api"}, Deps: []string{"lib", "lib"}},
		"web":  {Paths: []string{"web"}},
	}}
	prev := mustHash(t, root, cfg)

	// A dep change ripples transitively into every consumer.
	writeFile(t, root, "core/c.txt", "c2")
	cur := mustHash(t, root, cfg)
	if got := diff(prev, cur); !slices.Equal(got, []string{"api", "core", "lib"}) {
		t.Errorf("dep edit: diff = %v", got)
	}
	prev = cur

	// A global change hits every target.
	writeFile(t, root, "ci.sh", "echo 2")
	cur = mustHash(t, root, cfg)
	if got := diff(prev, cur); len(got) != 4 {
		t.Errorf("global edit: diff = %v, want all", got)
	}

	// Marker files in the default store dir never affect hashes.
	writeFile(t, root, StoreDir+"/markers/api/test/abc", "")
	cfg.Global = []string{"**"}
	before := mustHash(t, root, cfg)
	writeFile(t, root, StoreDir+"/markers/api/test/def", "")
	if got := diff(before, mustHash(t, root, cfg)); len(got) != 0 {
		t.Errorf("store dir write: diff = %v", got)
	}
}

func TestHashTargetsVersioned(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a/x", "x")
	cfg := &Config{Targets: map[string]Target{"a": {Paths: []string{"a"}}}}
	// The pre-markers scheme hashed only the patterns and files; v2 must differ.
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	fh := &fileHasher{root: r, cache: map[string]string{}}
	own, err := fh.hashPatterns([]string{"a"}, []string{"a/x"})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustHash(t, root, cfg)["a"]; got == "sha256:"+own {
		t.Error("effective hash ignores StateVersion/global")
	}
}

// diff returns the sorted names whose hash differs between a and b.
func diff(a, b map[string]string) []string {
	out := []string{}
	for _, name := range slices.Sorted(maps.Keys(b)) {
		if a[name] != b[name] {
			out = append(out, name)
		}
	}
	return out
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
