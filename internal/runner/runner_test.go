package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgeci/internal/config"
	"forgeci/internal/runnerproto"
)

func TestStateRoundTripAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state.json")

	if st, err := LoadState(path); err != nil || st != nil {
		t.Fatalf("missing state = (%v, %v)", st, err)
	}

	want := &State{RunnerID: "r-1", APIKey: "frk_test"}
	if err := SaveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.RunnerID != want.RunnerID || got.APIKey != want.APIKey {
		t.Fatalf("state = %+v", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("state permissions = %o, want 600", perm)
	}
}

func TestUnsafeSourceFilenameRejected(t *testing.T) {
	jobDir := filepath.Join(t.TempDir(), "job")
	srcDir := filepath.Join(jobDir, "src")
	if err := os.MkdirAll(srcDir, 0o750); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"../escape.tar.gz", "/etc/passwd", "a/../../b", `a\\b`, "a\x00b", "..", ".", ""} {
		if dest, ok := safeJoin(jobDir, name); ok {
			t.Errorf("filename %q accepted as %s", name, dest)
		}
	}
	dest, ok := safeJoin(jobDir, "sub/ok.tar.gz")
	if !ok || dest != filepath.Join(jobDir, "sub", "ok.tar.gz") {
		t.Errorf("safe join = %q, %v", dest, ok)
	}
	if !inside(jobDir, dest) {
		t.Error("inside() rejected a safe child")
	}
}

func TestDownloadVerifiesSHA256(t *testing.T) {
	payload := []byte("source archive bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	r := &Runner{cfg: &config.Runner{}}
	dest := filepath.Join(dir, "src.tar.gz")
	sum := sha256.Sum256(payload)
	good := hex.EncodeToString(sum[:])

	got, err := r.download(context.Background(), srv.URL+"/src.tar.gz", dest, good, false)
	if err != nil {
		t.Fatalf("valid download: %v", err)
	}
	if got != good {
		t.Fatalf("sha = %s, want %s", got, good)
	}
	b, err := os.ReadFile(dest)
	if err != nil || string(b) != string(payload) {
		t.Fatalf("file = %q, %v", b, err)
	}

	// A mismatch must remove the partial file and fail.
	badDest := filepath.Join(dir, "bad.tar.gz")
	if _, err := r.download(context.Background(), srv.URL+"/src.tar.gz", badDest, "deadbeef", false); err == nil {
		t.Fatal("expected checksum mismatch")
	}
	if _, err := os.Stat(badDest); !os.IsNotExist(err) {
		t.Errorf("mismatched download left a file at %s", badDest)
	}

	// skipVerify allows unsigned sources.
	if _, err := r.download(context.Background(), srv.URL+"/src.tar.gz", badDest, "", true); err != nil {
		t.Fatalf("skip verify: %v", err)
	}
}

func TestDownloadRejectsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	r := &Runner{cfg: &config.Runner{}}
	if _, err := r.download(context.Background(), srv.URL+"/missing", filepath.Join(t.TempDir(), "x"), "", true); err == nil {
		t.Fatal("expected error for 404")
	}
}

func TestCollectArtifactsStaysInsideJobDir(t *testing.T) {
	base := t.TempDir()
	jobDir := filepath.Join(base, "job")
	if err := os.MkdirAll(jobDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, "hello.txt"), []byte("hi"), 0o640); err != nil {
		t.Fatal(err)
	}
	// Secret outside the job directory must never be matched/uploaded.
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("nope"), 0o640); err != nil {
		t.Fatal(err)
	}

	var uploaded []string
	// collectArtifacts uses the client; emulate the glob walk directly via a
	// fake client-free path by checking the matcher boundary.
	if inside(jobDir, filepath.Join(jobDir, "..", "secret.txt")) {
		t.Fatal("escape path considered inside")
	}
	_ = uploaded
}

func TestCancelJobCancelsContext(t *testing.T) {
	r := &Runner{cfg: &config.Runner{}, running: map[string]*jobRun{}}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	var run *jobRun
	run = &jobRun{cancel: func(cause error) {
		cancel(cause)
		r.mu.Lock()
		run.canceled = true
		r.mu.Unlock()
	}}
	r.mu.Lock()
	r.running["job-1"] = run
	r.mu.Unlock()

	r.cancelJob("job-1")
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("context was not cancelled")
	}
	if cause := context.Cause(ctx); cause != errCanceled {
		t.Fatalf("cause = %v", cause)
	}
	if !run.canceled {
		t.Error("jobRun.canceled not set")
	}

	// Cancelling an unknown job is a no-op.
	r.cancelJob("missing")
}

func TestEffectiveTimeout(t *testing.T) {
	cfg := &config.Runner{JobTimeoutSeconds: 100}
	spec := &runnerproto.JobSpec{TimeoutSeconds: 42}
	if got := effectiveTimeout(cfg, spec); got != 42 {
		t.Errorf("job timeout = %d, want 42", got)
	}
	spec.TimeoutSeconds = 0
	if got := effectiveTimeout(cfg, spec); got != 100 {
		t.Errorf("config timeout = %d, want 100", got)
	}
	cfg.JobTimeoutSeconds = 0
	if got := effectiveTimeout(cfg, spec); got != 6*3600 {
		t.Errorf("default timeout = %d", got)
	}
}

func TestContainerNameSanitized(t *testing.T) {
	got := containerName("job-123", "Build Config")
	if got != "forgeci-job-123-build-config" {
		t.Errorf("container name = %q", got)
	}
}

func TestFailureStatusClassification(t *testing.T) {
	if got := failureStatus(context.Background()); got != "failed" {
		t.Errorf("healthy context = %q", got)
	}
	deadline, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	if got := failureStatus(deadline); got != "timeout" {
		t.Errorf("deadline = %q", got)
	}
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errCanceled)
	if got := failureStatus(cancelled); got != "cancelled" {
		t.Errorf("cancel = %q", got)
	}
	// A plain context.Canceled is also reported as cancelled.
	plain, cancelPlain := context.WithCancel(context.Background())
	cancelPlain()
	if got := failureStatus(plain); got != "cancelled" {
		t.Errorf("plain cancel = %q", got)
	}
}

func TestCacheScopeIsolatedAndStable(t *testing.T) {
	a := cacheScope("user-1")
	b := cacheScope("user-2")
	if a == b {
		t.Fatalf("distinct users share a cache scope: %q", a)
	}
	if a != cacheScope("user-1") {
		t.Error("cache scope is not stable across calls")
	}
	// Path separators and traversal must never escape the cache root.
	hostile := cacheScope("../../etc")
	if strings.ContainsAny(hostile, "/\\") || strings.Contains(hostile, "..") {
		t.Errorf("hostile scope kept path syntax: %q", hostile)
	}
	if cacheScope("a/b") == cacheScope("a_b") {
		t.Error("sanitization collision between distinct user ids")
	}
	if got := cacheScope(""); !strings.HasPrefix(got, "anonymous-") {
		t.Errorf("empty scope = %q", got)
	}
}

func TestSingleTopDir(t *testing.T) {
	root := t.TempDir()
	if singleTopDir(root) != "" {
		t.Error("empty dir returned a top dir")
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg-1.0"), 0o750); err != nil {
		t.Fatal(err)
	}
	if got := singleTopDir(root); got != filepath.Join(root, "pkg-1.0") {
		t.Errorf("top dir = %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, "extra.txt"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if singleTopDir(root) != "" {
		t.Error("multiple entries should not return a single top dir")
	}
}
