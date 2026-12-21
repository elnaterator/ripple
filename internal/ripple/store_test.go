package ripple

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkerKey(t *testing.T) {
	if got := MarkerKey("", "api", "test", "sha256:abc"); got != "api/test/abc" {
		t.Errorf("no prefix: %q", got)
	}
	if got := MarkerKey("repo/", "api", "test", "abc"); got != "repo/api/test/abc" {
		t.Errorf("prefix: %q", got)
	}
	if got := ShortHash("sha256:0123456789abcdef"); got != "0123456789ab" {
		t.Errorf("ShortHash: %q", got)
	}
	if got := ShortHash("abc"); got != "abc" {
		t.Errorf("ShortHash short: %q", got)
	}
}

func TestParseStoreSpec(t *testing.T) {
	good := map[string]StoreSpec{
		"dir:.ripple/markers":   {Type: "dir", Path: ".ripple/markers"},
		"dir:/abs/x":            {Type: "dir", Path: "/abs/x"},
		"s3:ci-ripple":          {Type: "s3", Bucket: "ci-ripple"},
		"s3:ci-ripple/repo/sub": {Type: "s3", Bucket: "ci-ripple", Prefix: "repo/sub"},
		"gcs:my.bucket/p":       {Type: "gcs", Bucket: "my.bucket", Prefix: "p"},
		"gha":                   {Type: "gha"},
		"gha:repo/ci":           {Type: "gha", Prefix: "repo/ci"},
	}
	for in, want := range good {
		got, err := ParseStoreSpec(in)
		if err != nil || got != want {
			t.Errorf("ParseStoreSpec(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "dir", "dir:", "s3:", "s3:/p", "s3:UPPER", "s3:a", "gcs:b_/p",
		"s3:bucket/../x", "s3:bucket/a b", "ftp:x", "gha:", "gha:/abs", "gha:a b",
	} {
		if _, err := ParseStoreSpec(in); err == nil {
			t.Errorf("ParseStoreSpec(%q): want error", in)
		}
	}
	if got := (StoreSpec{Type: "s3", Bucket: "b", Prefix: "p/"}).String(); got != "s3:b/p" {
		t.Errorf("String() = %q", got)
	}
	if got := (StoreSpec{Type: "gha"}).String(); got != "gha" {
		t.Errorf("String() = %q", got)
	}
	if got := (StoreSpec{Type: "gha", Prefix: "p/"}).String(); got != "gha:p" {
		t.Errorf("String() = %q", got)
	}
	if got := (StoreSpec{Type: "dir", Path: "x"}).String(); got != "dir:x" {
		t.Errorf("String() = %q", got)
	}
}

func TestStoreSpecValidate(t *testing.T) {
	bad := []StoreSpec{
		{},
		{Type: "dir"},
		{Type: "dir", Path: "x", Bucket: "bucket"},
		{Type: "s3"},
		{Type: "gcs", Bucket: "bucket", Path: "x"},
		{Type: "s3", Bucket: "bucket", Prefix: "/abs"},
		{Type: "nope", Bucket: "bucket"},
		{Type: "gha", Bucket: "bucket"},
		{Type: "gha", Path: "x"},
	}
	for _, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v: want error", s)
		}
	}
	if err := (StoreSpec{Type: "dir", Path: "x", Prefix: "repo/"}).Validate(); err != nil {
		t.Errorf("dir with prefix: %v", err)
	}
}

func TestResolveStore(t *testing.T) {
	cfg := &StoreConfig{Type: "gcs", Bucket: "from-config", Prefix: "c"}
	tests := []struct {
		name, flag, env string
		cfg             *StoreConfig
		want            StoreSpec
	}{
		{"default", "", "", nil, StoreSpec{Type: "dir", Path: DefaultStorePath}},
		{"config", "", "", cfg, StoreSpec{Type: "gcs", Bucket: "from-config", Prefix: "c"}},
		{"config dir default path", "", "", &StoreConfig{Type: "dir"}, StoreSpec{Type: "dir", Path: DefaultStorePath}},
		{"env beats config", "", "s3:from-env", cfg, StoreSpec{Type: "s3", Bucket: "from-env"}},
		{"flag beats env", "dir:flag", "s3:from-env", cfg, StoreSpec{Type: "dir", Path: "flag"}},
	}
	for _, tt := range tests {
		got, err := ResolveStore(tt.flag, tt.env, tt.cfg)
		if err != nil || got != tt.want {
			t.Errorf("%s: got %+v, %v; want %+v", tt.name, got, err, tt.want)
		}
	}
	if _, err := ResolveStore("", "bogus", nil); err == nil || !strings.Contains(err.Error(), "RIPPLE_STORE") {
		t.Errorf("bad env: %v", err)
	}
	if _, err := ResolveStore("bogus", "", nil); err == nil {
		t.Error("bad flag: want error")
	}
}

func TestOpenStore(t *testing.T) {
	if _, err := OpenStore(StoreSpec{Type: "dir"}, ".", noEnv); err == nil {
		t.Error("invalid spec: want error")
	}
	base := t.TempDir()
	s, err := OpenStore(StoreSpec{Type: "dir", Path: "rel/markers"}, base, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(*dirStore).dir; got != filepath.Join(base, "rel/markers") {
		t.Errorf("relative dir resolved to %q", got)
	}
	abs := filepath.Join(base, "abs")
	if s, _ := OpenStore(StoreSpec{Type: "dir", Path: abs}, "elsewhere", noEnv); s.(*dirStore).dir != abs {
		t.Errorf("absolute dir changed")
	}
	if s, _ := OpenStore(StoreSpec{Type: "s3", Bucket: "bucket"}, base, noEnv); s.(*cliStore).bin != "aws" {
		t.Error("s3 store should use aws")
	}
	if s, _ := OpenStore(StoreSpec{Type: "gcs", Bucket: "bucket"}, base, noEnv); s.(*cliStore).bin != "gcloud" {
		t.Error("gcs store should use gcloud")
	}
	env := map[string]string{"ACTIONS_RESULTS_URL": "https://results.example/", "ACTIONS_RUNTIME_TOKEN": "tok"}
	s, err = OpenStore(StoreSpec{Type: "gha"}, base, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if g := s.(*ghaStore); g.baseURL != "https://results.example" || g.token != "tok" {
		t.Errorf("gha store = %+v", g)
	}
	if _, err := OpenStore(StoreSpec{Type: "gha"}, base, noEnv); err != nil {
		t.Errorf("gha without env must open (errors surface on use): %v", err)
	}
}

func TestDirStore(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "markers")
	s := &dirStore{dir: dir}

	if hit, err := s.Has(ctx, "api/test/abc"); hit || err != nil {
		t.Errorf("empty store: %v, %v", hit, err)
	}
	for range 2 { // Put is idempotent
		if err := s.Put(ctx, "api/test/abc"); err != nil {
			t.Fatal(err)
		}
	}
	if hit, err := s.Has(ctx, "api/test/abc"); !hit || err != nil {
		t.Errorf("after put: %v, %v", hit, err)
	}
	if hit, _ := s.Has(ctx, "api/lint/abc"); hit {
		t.Error("other step must miss")
	}
	if _, err := os.Stat(filepath.Join(dir, "api/test/abc")); err != nil {
		t.Errorf("marker file: %v", err)
	}

	// Keys can't escape the store dir.
	if err := s.Put(ctx, "../escape"); err == nil {
		t.Error("escaping put: want error")
	}
	if _, err := s.Has(ctx, "../../etc/passwd"); err == nil {
		t.Error("escaping has: want error")
	}

	// A store dir that is a file errors instead of silently missing.
	file := writeFile(t, t.TempDir(), "f", "x")
	if _, err := (&dirStore{dir: file}).Has(ctx, "k"); err == nil {
		t.Error("file as store: want error")
	}
	if err := (&dirStore{dir: file}).Put(ctx, "k"); err == nil {
		t.Error("file as store put: want error")
	}
}
