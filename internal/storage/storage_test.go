package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalRoundtrip(t *testing.T) {
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	content := []byte("hello artifact")
	meta, err := l.Put(ctx, "jobs/1/out/file.txt", bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Size != int64(len(content)) || len(meta.SHA256) != 64 {
		t.Errorf("meta = %+v", meta)
	}
	ok, err := l.Exists(ctx, "jobs/1/out/file.txt")
	if err != nil || !ok {
		t.Fatalf("exists: %v %v", ok, err)
	}
	rc, gm, err := l.Get(ctx, "jobs/1/out/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, content) || gm.Size != int64(len(content)) {
		t.Errorf("content mismatch: %q", got)
	}
	if err := l.Delete(ctx, "jobs/1/out/file.txt"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := l.Exists(ctx, "jobs/1/out/file.txt"); ok {
		t.Error("object still exists")
	}
	if _, _, err := l.Get(ctx, "jobs/1/out/file.txt"); err != ErrNotFound {
		t.Errorf("get missing err = %v", err)
	}
}

func TestLocalSizeMismatch(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	_, err := l.Put(context.Background(), "a", strings.NewReader("12345"), 3)
	if err == nil {
		t.Error("expected size mismatch error")
	}
}

func TestLocalTraversalRejected(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	ctx := context.Background()
	for _, key := range []string{"", "/abs", "../escape", "a/../../b", "a/./b"} {
		if _, err := l.Put(ctx, key, strings.NewReader("x"), 1); err == nil {
			t.Errorf("key %q accepted by Put", key)
		}
		if _, _, err := l.Get(ctx, key); err == nil {
			t.Errorf("key %q accepted by Get", key)
		}
	}
	outside := t.TempDir()
	// Key that would escape via symlink-like components still rejected at key
	// validation.
	_ = outside
}

func TestMemoryProvider(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	if _, err := m.Put(ctx, "a/b", strings.NewReader("data"), 4); err != nil {
		t.Fatal(err)
	}
	rc, _, err := m.Get(ctx, "a/b")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	if string(b) != "data" {
		t.Errorf("got %q", b)
	}
	rc.Close()
	if err := m.Delete(ctx, "a/b"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Exists(ctx, "a/b"); ok {
		t.Error("not deleted")
	}
}

func TestMirrorKeepsLocalOnRemoteFailure(t *testing.T) {
	local, _ := NewLocal(t.TempDir())
	remote := NewMemory()
	remote.SetFailPut(true)
	m := NewMirror(local, remote, nil)
	ctx := context.Background()

	meta, err := m.Put(ctx, "artifact.bin", strings.NewReader("payload"), 7)
	if err != nil {
		t.Fatalf("put should succeed despite mirror failure: %v", err)
	}
	if meta.Size != 7 {
		t.Errorf("size = %d", meta.Size)
	}
	// Local copy must exist and be readable.
	rc, _, err := m.Get(ctx, "artifact.bin")
	if err != nil {
		t.Fatalf("local read after mirror failure: %v", err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "payload" {
		t.Errorf("payload = %q", b)
	}
	// Reading directly from local provider also works.
	rc, _, err = local.Get(ctx, "artifact.bin")
	if err != nil {
		t.Fatalf("local provider missing artifact: %v", err)
	}
	rc.Close()
}

func TestMirrorReadFallback(t *testing.T) {
	local, _ := NewLocal(t.TempDir())
	remote := NewMemory()
	m := NewMirror(local, remote, nil)
	ctx := context.Background()
	// Seed only the remote.
	if _, err := remote.Put(ctx, "only-remote.txt", strings.NewReader("r"), 1); err != nil {
		t.Fatal(err)
	}
	rc, _, err := m.Get(ctx, "only-remote.txt")
	if err != nil {
		t.Fatalf("fallback get: %v", err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "r" {
		t.Errorf("got %q", b)
	}
	ok, err := m.Exists(ctx, "only-remote.txt")
	if err != nil || !ok {
		t.Errorf("exists fallback: %v %v", ok, err)
	}
}

func TestHTTPProvider(t *testing.T) {
	content := []byte("remote artifact")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/file.bin") {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(content)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	h, err := NewHTTP(srv.URL+"/base", 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if h.Capabilities().Write {
		t.Error("plain HTTP must be read-only")
	}
	rc, meta, err := h.Get(ctx, "file.bin")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != string(content) {
		t.Errorf("got %q", b)
	}
	if meta.Size != int64(len(content)) {
		t.Errorf("size = %d", meta.Size)
	}
	if ok, err := h.Exists(ctx, "file.bin"); err != nil || !ok {
		t.Errorf("exists: %v %v", ok, err)
	}
	if ok, _ := h.Exists(ctx, "missing.bin"); ok {
		t.Error("missing reported as existing")
	}
	if _, _, err := h.Get(ctx, "missing.bin"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing get err = %v", err)
	}
	if _, err := h.Put(ctx, "x", strings.NewReader("1"), 1); !errors.Is(err, ErrReadOnly) {
		t.Errorf("put err = %v", err)
	}
}

func TestKeyValidation(t *testing.T) {
	good := []string{"a", "a/b", "jobs/x/out.tar.gz"}
	for _, k := range good {
		if err := safeKey(k); err != nil {
			t.Errorf("good key %q rejected: %v", k, err)
		}
	}
	bad := []string{"", "/a", "../a", "a/../b", "a//b", "./a"}
	for _, k := range bad {
		if err := safeKey(k); err == nil {
			t.Errorf("bad key %q accepted", k)
		}
	}
}
