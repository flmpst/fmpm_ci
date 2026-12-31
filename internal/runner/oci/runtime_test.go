package oci

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNewRuntimes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "podman"},
		{"podman", "podman"},
		{"docker", "docker"},
		{"bwrap", "bwrap"},
		{"nspawn", "nspawn"},
		{"host", "host"},
		{"local", "host"},
	}
	for _, tc := range cases {
		rt, err := New(tc.in)
		if err != nil {
			t.Fatalf("New(%q) unexpected error: %v", tc.in, err)
		}
		if rt.Name() != tc.want {
			t.Errorf("New(%q).Name() = %q, want %q", tc.in, rt.Name(), tc.want)
		}
	}
	if _, err := New("runc"); err == nil {
		t.Fatal("New(\"runc\") expected error, got nil")
	}
}

func TestBwrapArgs(t *testing.T) {
	args := bwrapArgs(Spec{
		Image:        "/srv/rootfs",
		Workdir:      "/workspace/src",
		Commands:     []string{"echo hi"},
		Env:          map[string]string{"FOO": "bar", "ZED": "1"},
		Network:      false,
		ReadOnlyRoot: true,
		Mounts: []Mount{
			{Source: "/tmp/job", Target: "/workspace"},
			{Source: "/tmp/cache", Target: "/cache", ReadOnly: true},
		},
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--unshare-net",
		"--ro-bind /srv/rootfs /",
		"--bind /tmp/job /workspace",
		"--ro-bind /tmp/cache /cache",
		"--chdir /workspace/src",
		"--clearenv",
		"--setenv PATH /usr/bin:/usr/sbin",
		"--setenv FOO bar",
		"--setenv ZED 1",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("bwrapArgs missing %q in: %s", want, joined)
		}
	}
}

func TestNspawnArgs(t *testing.T) {
	argsPath := nspawnArgs(Spec{
		Image:        "/var/lib/machines/flmp",
		Name:         "forgeci-1",
		Workdir:      "/workspace",
		Commands:     []string{"true"},
		Env:          map[string]string{"A": "b"},
		Network:      false,
		ReadOnlyRoot: true,
		Mounts:       []Mount{{Source: "/tmp/job", Target: "/workspace"}},
	})
	joined := strings.Join(argsPath, " ")
	for _, want := range []string{
		"--machine=forgeci-1",
		"--directory=/var/lib/machines/flmp",
		"--private-network",
		"--read-only",
		"--tmpfs=/tmp",
		"--tmpfs=/run",
		"--bind=/tmp/job:/workspace",
		"--chdir=/workspace",
		"--setenv=PATH=/usr/bin:/usr/sbin",
		"--setenv=A=b",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("nspawnArgs(path) missing %q in: %s", want, joined)
		}
	}

	argsMachine := nspawnArgs(Spec{
		Image:    "flmp-base",
		Commands: []string{"true"},
	})
	if !strings.Contains(strings.Join(argsMachine, " "), "--machine=flmp-base") {
		t.Errorf("nspawnArgs(machine) missing --machine=flmp-base: %v", argsMachine)
	}
}

func TestRewriteMountPaths(t *testing.T) {
	mounts := []Mount{
		{Source: "/tmp/job1", Target: "/workspace"},
		{Source: "/tmp/sub", Target: "/workspace/sub"},
		{Source: "/tmp/c1", Target: "/cache"},
	}
	in := `cd '/workspace/src' && echo /workspace/sub/a /workspace2 /cache:x "$PKGDIR"`
	got := rewriteMountPaths(in, mounts)
	want := `cd '/tmp/job1/src' && echo /tmp/sub/a /workspace2 /tmp/c1:x "$PKGDIR"`
	if got != want {
		t.Errorf("rewriteMountPaths:\n got: %q\nwant: %q", got, want)
	}
}

func TestHostRun(t *testing.T) {
	jobDir := t.TempDir()
	srcDir := filepath.Join(jobDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	h := &Host{}
	if err := h.Check(context.Background()); err != nil {
		t.Fatalf("Host.Check: %v", err)
	}
	err := h.Run(context.Background(), Spec{
		Workdir:  "/workspace/src",
		Commands: []string{`printf '%s' "$SRCDIR" > /workspace/out.txt && echo ok`},
		Env:      map[string]string{"SRCDIR": "/workspace/src"},
		Mounts:   []Mount{{Source: jobDir, Target: "/workspace"}},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Host.Run failed: %v (stderr=%s)", err, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "ok" {
		t.Errorf("stdout = %q, want ok", got)
	}
	b, err := os.ReadFile(filepath.Join(jobDir, "out.txt"))
	if err != nil {
		t.Fatalf("read out.txt: %v", err)
	}
	if string(b) != srcDir {
		t.Errorf("out.txt = %q, want %q", string(b), srcDir)
	}
	// Ensure Remove is a clean no-op.
	if !reflect.DeepEqual(h.Remove(context.Background(), "x"), nil) {
		t.Errorf("expected nil from Remove")
	}
}
