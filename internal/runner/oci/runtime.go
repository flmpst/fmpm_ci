// Package oci provides the container runtime abstraction used by the
// ForgeCI runner. Podman (rootless) is the default; Docker is supported via
// the same interface.
package oci

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// Mount is a bind mount into the build container.
type Mount struct {
	Source   string
	Target   string
	ReadOnly bool
}

// Spec describes one container run.
type Spec struct {
	Image   string
	Name    string
	Workdir string
	// Commands are joined with a failing shell script.
	Commands  []string
	Env       map[string]string
	Network   bool
	CPUs      float64
	MemoryMB  int
	PidsLimit int
	Mounts    []Mount
	// ReadOnlyRoot adds --read-only plus tmpfs for /tmp and /run.
	ReadOnlyRoot bool
	Stdout       io.Writer
	Stderr       io.Writer
}

// Runtime executes build containers.
type Runtime interface {
	Name() string
	// Check verifies the runtime is installed and usable.
	Check(ctx context.Context) error
	// Run executes the container and waits for completion. The caller
	// controls the deadline through ctx; on cancellation the container is
	// force-removed.
	Run(ctx context.Context, spec Spec) error
	// Remove force-removes a container by name (idempotent).
	Remove(ctx context.Context, name string) error
}

// New returns the runtime implementation for name.
func New(name string) (Runtime, error) {
	switch name {
	case "", "podman":
		return &Podman{}, nil
	case "docker":
		return &Docker{}, nil
	case "bwrap":
		return &Bwrap{}, nil
	case "nspawn":
		return &Nspawn{}, nil
	case "host", "local":
		return &Host{}, nil
	default:
		return nil, fmt.Errorf("unsupported OCI runtime %q", name)
	}
}

// commandSpec is shared between the runtime implementations.
func baseArgs(spec Spec, selinuxLabel string) []string {
	args := []string{"run", "--rm", "--name", spec.Name, "--init"}
	if spec.CPUs > 0 {
		args = append(args, "--cpus", fmt.Sprintf("%.2f", spec.CPUs))
	}
	if spec.MemoryMB > 0 {
		args = append(args, "--memory", fmt.Sprintf("%dm", spec.MemoryMB))
	}
	if spec.PidsLimit > 0 {
		args = append(args, "--pids-limit", fmt.Sprintf("%d", spec.PidsLimit))
	}
	if !spec.Network {
		args = append(args, "--network", "none")
	}
	args = append(args,
		"--security-opt", "no-new-privileges",
		"--cap-drop", "ALL",
	)
	if spec.ReadOnlyRoot {
		args = append(args,
			"--read-only",
			"--tmpfs", "/tmp:rw,size=512m,mode=1777",
			"--tmpfs", "/run:rw,size=64m",
		)
	}
	for _, m := range spec.Mounts {
		v := m.Source + ":" + m.Target
		if m.ReadOnly {
			v += ":ro"
		}
		if selinuxLabel != "" {
			if m.ReadOnly {
				v += "," + selinuxLabel
			} else {
				v += ":" + selinuxLabel
			}
		}
		args = append(args, "-v", v)
	}
	if spec.Workdir != "" {
		args = append(args, "--workdir", spec.Workdir)
	}
	for k, v := range spec.Env {
		args = append(args, "--env", k+"="+v)
	}
	return args
}

// shellScript joins commands so any failure aborts the stage.
func shellScript(cmds []string) string {
	out := "set -eu\n"
	for _, c := range cmds {
		out += c + "\n"
	}
	return out
}

// runWithCleanup starts the command, waits, and force-removes the container
// if ctx is cancelled before completion.
func runWithCleanup(ctx context.Context, bin string, args []string, name string,
	stdout, stderr io.Writer) error {
	cmd := exec.Command(bin, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), "FORGECI_CONTAINER=1")
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", bin, err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	select {
	case err := <-waitCh:
		return err
	case <-ctx.Done():
		// Kill the container, then the client process.
		rmCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = exec.CommandContext(rmCtx, bin, "rm", "-f", name).Run()
		select {
		case <-waitCh:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
		return ctx.Err()
	}
}

// ExitCode extracts a process exit code from an error, or -1.
func ExitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
