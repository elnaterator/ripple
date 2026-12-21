package ripple

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The GitHub Actions cache service (v2, twirp over JSON). It is an internal
// API that can change, so everything about it stays in this file.
const ghaService = "/twirp/github.actions.results.api.v1.CacheService/"

// ghaKeyPrefix namespaces marker entries in the repo's cache.
const ghaKeyPrefix = "ripple-marker:"

// ghaMaxKey is the cache service's key length limit.
const ghaMaxKey = 512

// ghaVersion tags every entry ripple writes. Lookups match key and version,
// so ripple entries never collide with actions/cache entries of the same key.
var ghaVersion = func() string {
	sum := sha256.Sum256([]byte("ripple-marker-v1"))
	return hex.EncodeToString(sum[:])
}()

// errGHAEnv explains the missing runner credentials. It surfaces from Has /
// Put (so it fails safe), not from OpenStore.
var errGHAEnv = errors.New("ACTIONS_RESULTS_URL and ACTIONS_RUNTIME_TOKEN are not set: " +
	"add `uses: elnaterator/ripple@v1` before this step (run: steps don't get them otherwise)")

// ghaStore keeps markers as empty entries in the GitHub Actions cache.
type ghaStore struct {
	baseURL string // ACTIONS_RESULTS_URL, no trailing slash
	token   string // ACTIONS_RUNTIME_TOKEN
	client  *http.Client
	timeout time.Duration
}

func newGHAStore(getenv func(string) string) *ghaStore {
	return &ghaStore{
		baseURL: strings.TrimRight(getenv("ACTIONS_RESULTS_URL"), "/"),
		token:   getenv("ACTIONS_RUNTIME_TOKEN"),
		client:  http.DefaultClient,
		timeout: cloudTimeout,
	}
}

func (s *ghaStore) Has(ctx context.Context, key string) (bool, error) {
	ck, err := s.prepare(key)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var resp struct {
		OK              bool   `json:"ok"`
		MatchedKey      string `json:"matched_key"`
		MatchedKeyCamel string `json:"matchedKey"`
	}
	status, err := s.call(ctx, "GetCacheEntryDownloadURL", map[string]any{
		"key":          ck,
		"restore_keys": []string{},
		"version":      ghaVersion,
	}, &resp)
	switch {
	case status == http.StatusNotFound:
		return false, nil
	case err != nil:
		return false, err
	case !resp.OK:
		return false, nil
	}
	// Guard against prefix (restore-key style) matching.
	matched := resp.MatchedKey + resp.MatchedKeyCamel
	return matched == "" || matched == ck, nil
}

func (s *ghaStore) Put(ctx context.Context, key string) error {
	ck, err := s.prepare(key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	var created struct {
		OK                   bool   `json:"ok"`
		SignedUploadURL      string `json:"signed_upload_url"`
		SignedUploadURLCamel string `json:"signedUploadUrl"`
	}
	status, err := s.call(ctx, "CreateCacheEntry", map[string]any{"key": ck, "version": ghaVersion}, &created)
	if status == http.StatusConflict {
		return nil // already written; markers are identical
	}
	if err != nil {
		return err
	}
	uploadURL := created.SignedUploadURL + created.SignedUploadURLCamel
	if !created.OK || uploadURL == "" {
		return fmt.Errorf("gha cache: could not reserve %s (another job may be writing it)", ck)
	}

	if err := s.upload(ctx, uploadURL); err != nil {
		return err
	}

	var done struct {
		OK bool `json:"ok"`
	}
	if _, err := s.call(ctx, "FinalizeCacheEntryUpload", map[string]any{
		"key": ck, "size_bytes": "0", "version": ghaVersion,
	}, &done); err != nil {
		return err
	}
	if !done.OK {
		return fmt.Errorf("gha cache: finalize %s: not ok", ck)
	}
	return nil
}

// prepare checks the runner credentials and maps a marker key to a cache key.
func (s *ghaStore) prepare(key string) (string, error) {
	if s.baseURL == "" || s.token == "" {
		return "", errGHAEnv
	}
	ck := ghaKeyPrefix + key
	if len(ck) > ghaMaxKey || strings.Contains(ck, ",") {
		return "", fmt.Errorf("gha cache: key %q: want at most %d chars and no commas", ck, ghaMaxKey)
	}
	return ck, nil
}

// maxResponse caps how much of a response body is read.
const maxResponse = 1 << 20

// call POSTs a twirp JSON request and decodes a 200 response into out. It
// returns the HTTP status (0 if the request failed) so callers can treat 404
// and 409 specially.
func (s *ghaStore) call(ctx context.Context, method string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+ghaService+method, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("gha cache %s: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("gha cache %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("gha cache %s: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("gha cache %s: %s: %s", method, resp.Status, twirpMessage(data))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return resp.StatusCode, fmt.Errorf("gha cache %s: bad response: %w", method, err)
	}
	return resp.StatusCode, nil
}

// upload PUTs an empty block blob to the signed URL the service handed out.
// The URL carries its own auth (SAS), so no token is sent.
func (s *ghaStore) upload(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, http.NoBody)
	if err != nil {
		return fmt.Errorf("gha cache upload: %w", err)
	}
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("gha cache upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
		return fmt.Errorf("gha cache upload: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return nil
}

// twirpMessage pulls "msg" out of a twirp error body, else the raw body.
func twirpMessage(data []byte) string {
	var e struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
	}
	if json.Unmarshal(data, &e) == nil && (e.Code != "" || e.Msg != "") {
		return strings.TrimSpace(e.Code + " " + e.Msg)
	}
	return strings.TrimSpace(string(data))
}
