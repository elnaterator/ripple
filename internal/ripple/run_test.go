package ripple

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// memStore is an in-memory Store with injectable errors.
type memStore struct {
	keys           map[string]bool
	hasErr, putErr error
}

func newMemStore() *memStore { return &memStore{keys: map[string]bool{}} }

func (m *memStore) Has(_ context.Context, key string) (bool, error) {
	return m.keys[key], m.hasErr
}

func (m *memStore) Put(_ context.Context, key string) error {
	if m.putErr != nil {
		return m.putErr
	}
	m.keys[key] = true
	return nil
}

func skipNoShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
}

func TestParseStep(t *testing.T) {
	s, err := ParseStep("api:test")
	if err != nil || s != (Step{"api", "test"}) || s.String() != "api:test" {
		t.Errorf("got %v, %v", s, err)
	}
	for _, bad := range []string{"api", "api:", ":test", "a/b:test", "api:te st", "api:../x"} {
		if _, err := ParseStep(bad); err == nil {
			t.Errorf("ParseStep(%q): want error", bad)
		}
	}
}

func TestRunStep(t *testing.T) {
	skipNoShell(t)
	ctx := context.Background()
	step := Step{"api", "test"}
	const hash = "sha256:0123456789abcdef"
	key := MarkerKey("", "api", "test", hash)

	run := func(s *memStore, force bool, script string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := RunStep(ctx, step, hash, []string{"sh", "-c", script}, RunOptions{
			Store: s, Force: force, Stdout: &out, Stderr: &errOut,
		})
		return code, out.String(), errOut.String()
	}

	s := newMemStore()
	// Miss + failure: output passes through, exit code kept, no marker.
	if code, out, _ := run(s, false, "echo ran; exit 3"); code != 3 || out != "ran\n" || s.keys[key] {
		t.Errorf("fail: code %d out %q marked %v", code, out, s.keys[key])
	}
	// Miss + success: marker written.
	if code, out, _ := run(s, false, "echo ran"); code != 0 || out != "ran\n" || !s.keys[key] {
		t.Errorf("pass: code %d out %q marked %v", code, out, s.keys[key])
	}
	// Hit: skipped.
	if code, out, errOut := run(s, false, "echo ran"); code != 0 || out != "" || !strings.Contains(errOut, "skip api:test (hit 0123456789ab)") {
		t.Errorf("hit: code %d out %q err %q", code, out, errOut)
	}
	// Force: runs anyway.
	if code, out, _ := run(s, true, "echo ran"); code != 0 || out != "ran\n" {
		t.Errorf("force: code %d out %q", code, out)
	}

	// Lookup error: warn and run.
	s = newMemStore()
	s.keys[key] = true
	s.hasErr = errors.New("boom")
	if code, out, errOut := run(s, false, "echo ran"); code != 0 || out != "ran\n" || !strings.Contains(errOut, "lookup failed") {
		t.Errorf("has err: code %d out %q err %q", code, out, errOut)
	}

	// Write error: warn, keep the command's exit code.
	s = newMemStore()
	s.putErr = errors.New("read-only")
	if code, _, errOut := run(s, false, "true"); code != 0 || !strings.Contains(errOut, "marker was not written") {
		t.Errorf("put err: code %d err %q", code, errOut)
	}

	// Command that can't start: exit 1, no marker.
	s = newMemStore()
	var errOut bytes.Buffer
	code := RunStep(ctx, step, hash, []string{"/nonexistent/cmd"}, RunOptions{Store: s, Stdout: &bytes.Buffer{}, Stderr: &errOut})
	if code != 1 || len(s.keys) != 0 || !strings.Contains(errOut.String(), "api:test") {
		t.Errorf("no such cmd: code %d keys %v err %q", code, s.keys, errOut.String())
	}
}

func TestLookup(t *testing.T) {
	ctx := context.Background()
	s := newMemStore()
	hashes := map[string]string{"web": "sha256:2", "api": "sha256:1"}
	s.keys[MarkerKey("", "api", "test", "sha256:1")] = true

	got := Lookup(ctx, s, "", hashes, []string{"test", "lint"}, &bytes.Buffer{})
	want := []StepStatus{
		{Step{"api", "test"}, "sha256:1", true},
		{Step{"api", "lint"}, "sha256:1", false},
		{Step{"web", "test"}, "sha256:2", false},
		{Step{"web", "lint"}, "sha256:2", false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d: got %v, want %v", i, got[i], want[i])
		}
	}

	s.hasErr = errors.New("boom")
	var warn bytes.Buffer
	for _, st := range Lookup(ctx, s, "", hashes, []string{"test"}, &warn) {
		if st.Hit {
			t.Errorf("store error must count as miss: %v", st)
		}
	}
	if !strings.Contains(warn.String(), "counting as miss") {
		t.Errorf("warn: %q", warn.String())
	}
}

// readyWriter closes ready once "ready" has been written.
type readyWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	ready chan struct{}
	once  sync.Once
}

func (w *readyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if strings.Contains(w.buf.String(), "ready") {
		w.once.Do(func() { close(w.ready) })
	}
	return n, err
}

func TestExecuteForwardsSignals(t *testing.T) {
	skipNoShell(t)
	// The child traps TERM and exits 0, so only the forwarded flag stops a marker.
	script := `trap 'echo got-term; exit 0' TERM; echo ready; while :; do sleep 0.05; done`
	s := newMemStore()
	sigs := make(chan os.Signal, 1)
	out := &readyWriter{ready: make(chan struct{})}
	go func() {
		select {
		case <-out.ready:
			sigs <- syscall.SIGTERM
		case <-time.After(10 * time.Second):
		}
	}()
	code := RunStep(context.Background(), Step{"api", "test"}, "sha256:1", []string{"sh", "-c", script},
		RunOptions{Store: s, Stdout: out, Stderr: &bytes.Buffer{}, Signals: sigs})
	if code != 0 || len(s.keys) != 0 || !strings.Contains(out.buf.String(), "got-term") {
		t.Errorf("code %d keys %v out %q", code, s.keys, out.buf.String())
	}
}

func TestExecuteSignalExitCode(t *testing.T) {
	skipNoShell(t)
	code, _, err := Execute([]string{"sh", "-c", "kill -TERM $$"}, nil, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if err != nil || code != 128+int(syscall.SIGTERM) {
		t.Errorf("code %d err %v", code, err)
	}
	if _, _, err := Execute(nil, nil, nil, nil, nil); err == nil {
		t.Error("empty args: want error")
	}
}
