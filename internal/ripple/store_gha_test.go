package ripple

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func noEnv(string) string { return "" }

// fakeCache is an in-memory stand-in for the Actions cache service plus the
// blob storage behind its signed upload URLs.
type fakeCache struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	entries map[string]bool // finalized key|version
	pending map[string]bool // reserved, not finalized
	uploads map[string]bool // blob PUTs received, by key
	calls   []string

	// override, when set, answers a method instead of the fake logic.
	override map[string]func(w http.ResponseWriter)
}

func newFakeCache(t *testing.T) *fakeCache {
	f := &fakeCache{
		t:        t,
		entries:  map[string]bool{},
		pending:  map[string]bool{},
		uploads:  map[string]bool{},
		override: map[string]func(http.ResponseWriter){},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCache) store() *ghaStore {
	env := map[string]string{"ACTIONS_RESULTS_URL": f.srv.URL + "/", "ACTIONS_RUNTIME_TOKEN": "tok"}
	s := newGHAStore(func(k string) string { return env[k] })
	s.client = f.srv.Client()
	return s
}

func (f *fakeCache) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/blob/") {
		f.calls = append(f.calls, "PUT blob")
		if r.Method != http.MethodPut || r.Header.Get("x-ms-blob-type") != "BlockBlob" {
			f.t.Errorf("blob upload: %s %v", r.Method, r.Header)
		}
		if r.Header.Get("Authorization") != "" {
			f.t.Error("blob upload must not carry the runtime token")
		}
		f.uploads[strings.TrimPrefix(r.URL.Path, "/blob/")] = true
		w.WriteHeader(http.StatusCreated)
		return
	}
	method, ok := strings.CutPrefix(r.URL.Path, ghaService)
	if !ok || r.Method != http.MethodPost {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
		return
	}
	f.calls = append(f.calls, method)
	if got := r.Header.Get("Authorization"); got != "Bearer tok" {
		f.t.Errorf("%s: Authorization = %q", method, got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		f.t.Errorf("%s: Content-Type = %q", method, got)
	}
	if o := f.override[method]; o != nil {
		o(w)
		return
	}
	var req struct {
		Key         string   `json:"key"`
		Version     string   `json:"version"`
		RestoreKeys []string `json:"restore_keys"`
		SizeBytes   string   `json:"size_bytes"`
	}
	data, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(data, &req); err != nil {
		f.t.Errorf("%s: bad body %s", method, data)
	}
	if req.Version != ghaVersion {
		f.t.Errorf("%s: version = %q", method, req.Version)
	}
	id := req.Key + "|" + req.Version
	switch method {
	case "GetCacheEntryDownloadURL":
		if len(req.RestoreKeys) != 0 {
			f.t.Errorf("restore keys sent: %v", req.RestoreKeys)
		}
		if f.entries[id] {
			writeJSON(w, map[string]any{"ok": true, "signed_download_url": f.srv.URL + "/dl", "matched_key": req.Key})
		} else {
			writeJSON(w, map[string]any{"ok": false})
		}
	case "CreateCacheEntry":
		if f.entries[id] || f.pending[id] {
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]any{"code": "already_exists", "msg": "cache entry exists"})
			return
		}
		f.pending[id] = true
		writeJSON(w, map[string]any{"ok": true, "signed_upload_url": f.srv.URL + "/blob/" + req.Key + "?sig=x"})
	case "FinalizeCacheEntryUpload":
		if !f.pending[id] || !f.uploads[req.Key] {
			writeJSON(w, map[string]any{"ok": false})
			return
		}
		if req.SizeBytes != "0" {
			f.t.Errorf("size_bytes = %q", req.SizeBytes)
		}
		delete(f.pending, id)
		f.entries[id] = true
		writeJSON(w, map[string]any{"ok": true, "entry_id": "1"})
	default:
		f.t.Errorf("unknown method %s", method)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

func TestGHAStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newFakeCache(t)
	s := f.store()
	key := MarkerKey("p", "api", "test", "sha256:abc")

	if hit, err := s.Has(ctx, key); err != nil || hit {
		t.Fatalf("Has before Put = %v, %v", hit, err)
	}
	if err := s.Put(ctx, key); err != nil {
		t.Fatal(err)
	}
	if hit, err := s.Has(ctx, key); err != nil || !hit {
		t.Fatalf("Has after Put = %v, %v", hit, err)
	}
	if !f.entries[ghaKeyPrefix+"p/api/test/abc|"+ghaVersion] {
		t.Errorf("entries = %v", f.entries)
	}
	// A second Put hits 409 and still succeeds.
	if err := s.Put(ctx, key); err != nil {
		t.Errorf("Put existing: %v", err)
	}
	want := "GetCacheEntryDownloadURL CreateCacheEntry PUT blob FinalizeCacheEntryUpload GetCacheEntryDownloadURL CreateCacheEntry"
	if got := strings.Join(f.calls, " "); got != want {
		t.Errorf("calls:\n got %s\nwant %s", got, want)
	}
}

func TestGHAStoreResponses(t *testing.T) {
	ctx := context.Background()
	status := func(code int, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
	}
	tests := []struct {
		name    string
		method  string
		answer  func(http.ResponseWriter)
		hit     bool
		wantErr string
	}{
		{"camelCase hit", "GetCacheEntryDownloadURL", status(200, `{"ok":true,"matchedKey":"ripple-marker:k"}`), true, ""},
		{"no matched key", "GetCacheEntryDownloadURL", status(200, `{"ok":true}`), true, ""},
		{"prefix match is a miss", "GetCacheEntryDownloadURL", status(200, `{"ok":true,"matched_key":"ripple-marker:k2"}`), false, ""},
		{"404 is a miss", "GetCacheEntryDownloadURL", status(404, `{"code":"not_found","msg":"no entry"}`), false, ""},
		{"401", "GetCacheEntryDownloadURL", status(401, `{"code":"unauthenticated","msg":"bad token"}`), false, "unauthenticated bad token"},
		{"500 raw body", "GetCacheEntryDownloadURL", status(500, `boom`), false, "boom"},
		{"bad json", "GetCacheEntryDownloadURL", status(200, `{`), false, "bad response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeCache(t)
			f.override[tt.method] = tt.answer
			hit, err := f.store().Has(ctx, "k")
			if hit != tt.hit {
				t.Errorf("hit = %v", hit)
			}
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestGHAStorePutErrors(t *testing.T) {
	ctx := context.Background()
	status := func(code int, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
	}
	tests := []struct {
		name    string
		method  string
		answer  func(http.ResponseWriter)
		wantErr string
	}{
		{"create not ok", "CreateCacheEntry", status(200, `{"ok":false}`), "could not reserve"},
		{"create 403", "CreateCacheEntry", status(403, `{"code":"permission_denied","msg":"read only"}`), "permission_denied"},
		{"create camelCase url", "CreateCacheEntry", nil, ""},
		{"finalize not ok", "FinalizeCacheEntryUpload", status(200, `{"ok":false}`), "not ok"},
		{"finalize 500", "FinalizeCacheEntryUpload", status(500, `x`), "500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeCache(t)
			if tt.answer != nil {
				f.override[tt.method] = tt.answer
			} else {
				f.override[tt.method] = func(w http.ResponseWriter) {
					writeJSON(w, map[string]any{"ok": true, "signedUploadUrl": f.srv.URL + "/blob/x"})
				}
				f.override["FinalizeCacheEntryUpload"] = status(200, `{"ok":true}`)
			}
			err := f.store().Put(ctx, "k")
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestGHAStoreUploadFailure(t *testing.T) {
	blob := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "AuthenticationFailed")
	}))
	defer blob.Close()
	f := newFakeCache(t)
	f.override["CreateCacheEntry"] = func(w http.ResponseWriter) {
		writeJSON(w, map[string]any{"ok": true, "signed_upload_url": blob.URL + "/b"})
	}
	err := f.store().Put(context.Background(), "k")
	if err == nil || !strings.Contains(err.Error(), "AuthenticationFailed") {
		t.Errorf("err = %v", err)
	}
	for _, c := range f.calls {
		if c == "FinalizeCacheEntryUpload" {
			t.Error("finalized after a failed upload")
		}
	}
}

func TestGHAStoreMissingEnv(t *testing.T) {
	s := newGHAStore(noEnv)
	if _, err := s.Has(context.Background(), "k"); !errors.Is(err, errGHAEnv) {
		t.Errorf("Has: %v", err)
	}
	if err := s.Put(context.Background(), "k"); !errors.Is(err, errGHAEnv) {
		t.Errorf("Put: %v", err)
	}
}

func TestGHAStoreBadKey(t *testing.T) {
	f := newFakeCache(t)
	s := f.store()
	if _, err := s.Has(context.Background(), strings.Repeat("a", ghaMaxKey)); err == nil {
		t.Error("long key: want error")
	}
	if err := s.Put(context.Background(), "a,b"); err == nil {
		t.Error("comma key: want error")
	}
	if len(f.calls) != 0 {
		t.Errorf("bad keys reached the service: %v", f.calls)
	}
}

func TestGHAStoreTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	env := map[string]string{"ACTIONS_RESULTS_URL": srv.URL, "ACTIONS_RUNTIME_TOKEN": "tok"}
	s := newGHAStore(func(k string) string { return env[k] })
	s.timeout = 50 * time.Millisecond
	if _, err := s.Has(context.Background(), "k"); err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Has: %v", err)
	}
	if err := s.Put(context.Background(), "k"); err == nil {
		t.Error("Put: want timeout error")
	}
	// Unreachable server: the request itself fails.
	env["ACTIONS_RESULTS_URL"] = "http://127.0.0.1:1"
	s = newGHAStore(func(k string) string { return env[k] })
	if _, err := s.Has(context.Background(), "k"); err == nil {
		t.Error("unreachable: want error")
	}
}
