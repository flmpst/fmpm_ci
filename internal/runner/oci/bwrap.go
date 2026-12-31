package oci

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
)

// Bwrap implements Runtime using Bubblewrap (bwrap) against an extracted
// rootfs directory specified by spec.Image.
type Bwrap struct{}

func (b *Bwrap) Name() string { return "bwrap" }

func (b *Bwrap) Check(ctx context.Context) error {
	if _, err := exec.LookPath("bwrap"); err != nil {
		return fmt.Errorf("bwrap is not usable: %w", err)
	}
	return nil
}

func (b *Bwrap) Run(ctx context.Context, spec Spec) error {
	if spec.Image == "" {
		return fmt.Errorf("bwrap: rootfs directory (image) is empty")
	}
	info, err := os.Stat(spec.Image)
	if err != nil {
		return fmt.Errorf("bwrap: rootfs %q: %w", spec.Image, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("bwrap: rootfs %q is not a directory", spec.Image)
	}
	args := bwrapArgs(spec)
	err = runWithCleanup(ctx, "bwrap", args, spec.Name, spec.Stdout, spec.Stderr)
	if err != nil && ctx.Err() == nil {
		if code := ExitCode(err); code >= 0 {
			return fmt.Errorf("bwrap exited with code %d", code)
		}
		return fmt.Errorf("bwrap run: %w", err)
	}
	return err
}

func (b *Bwrap) Remove(ctx context.Context, name string) error {
	// bwrap runs directly as a child process with --die-with-parent; no
	// detached container state needs removal.
	return nil
}

func bwrapArgs(spec Spec) []string {
	args := []string{
		"--die-with-parent",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--new-session",
	}
	if !spec.Network {
		args = append(args, "--unshare-net")
	}
	if spec.ReadOnlyRoot {
		args = append(args, "--ro-bind", spec.Image, "/")
	} else {
		args = append(args, "--bind", spec.Image, "/")
	}
	args = append(args,
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
		"--tmpfs", "/run",
	)
	if spec.Network {
		args = append(args, "--ro-bind-try", "/etc/resolv.conf", "/etc/resolv.conf")
	}
	for _, m := range spec.Mounts {
		if m.ReadOnly {
			args = append(args, "--ro-bind", m.Source, m.Target)
		} else {
			args = append(args, "--bind", m.Source, m.Target)
		}
	}
	if spec.Workdir != "" {
		args = append(args, "--chdir", spec.Workdir)
	}
	args = append(args, "--clearenv")
	if _, ok := spec.Env["PATH"]; !ok {
		args = append(args, "--setenv", "PATH", "/usr/bin:/usr/sbin")
	}
	keys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--setenv", k, spec.Env[k])
	}
	args = append(args, "--", "/bin/sh", "-c", shellScript(spec.Commands))
	return args
}
