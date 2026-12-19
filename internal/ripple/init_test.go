package ripple

import (
	"slices"
	"strings"
	"testing"
)

func TestSuggestTargets(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{
		"api/main.go", "web/src/app.ts", "web/index.html", "README.md",
		".github/workflows/ci.yml", ".ripple/markers/x", "any/x", "bad name/x",
	} {
		writeFile(t, root, f, "x")
	}
	got, err := SuggestTargets(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"api", "web"}; !slices.Equal(got, want) {
		t.Errorf("SuggestTargets = %v, want %v", got, want)
	}
}

func TestRenderConfig(t *testing.T) {
	data, err := RenderConfig(InitOptions{
		Targets: []InitTarget{{"web", []string{"web", "!web/**/*.md"}}, {"api", []string{"api", "go.mod"}}},
		Global:  []string{".github/workflows"},
		Store:   &StoreSpec{Type: "s3", Bucket: "ci-ripple", Prefix: "myrepo/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	for _, want := range []string{
		"# ripple config",
		"store:\n  type: s3\n  bucket: ci-ripple\n  prefix: myrepo/\n",
		"global: [.github/workflows]\n",
		"targets:\n  api:\n    paths: [api, go.mod]\n  web:\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	cfg, err := ParseConfig(data)
	if err != nil || cfg.Store.Bucket != "ci-ripple" || !slices.Equal(cfg.Targets["web"].Paths, []string{"web", "!web/**/*.md"}) {
		t.Errorf("round trip: %v %+v", err, cfg)
	}

	data, err = RenderConfig(InitOptions{Targets: []InitTarget{{"api", []string{"api"}}}})
	if err != nil || strings.Contains(string(data), "store:") || strings.Contains(string(data), "global:") {
		t.Errorf("minimal: %v\n%s", err, data)
	}

	for name, opts := range map[string]InitOptions{
		"no targets": {},
		"duplicate":  {Targets: []InitTarget{{"api", []string{"a"}}, {"api", []string{"b"}}}},
		"bad name":   {Targets: []InitTarget{{"a b", []string{"a"}}}},
		"reserved":   {Targets: []InitTarget{{"any", []string{"a"}}}},
	} {
		if _, err := RenderConfig(opts); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
