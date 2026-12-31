package oci

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Nspawn implements Runtime using systemd-nspawn against a rootfs directory
// (absolute path) or a machine name registered under /var/lib/machines.
type Nspawn struct{}

func (n *Nspawn) Name() string { return "nspawn" }

func (n *Nspawn) Check(ctx context.Context) error {
	if _, err := exec.LookPath("systemd-nspawn"); err != nil {
		return fmt.Errorf("systemd-nspawn is not usable: %w", err)
	}
	return nil
}

func (n *Nspawn) Run(ctx context.Context, spec Spec) error {
	if spec.Image == "" {
		return fmt.Errorf("nspawn: rootfs directory or machine name (image) is empty")
	}
	args := nspawnArgs(spec)
	err := runWithCleanup(ctx, "systemd-nspawn", args, spec.Name, spec.Stdout, spec.Stderr)
	if err != nil && ctx.Err() == nil {
		if code := ExitCode(err); code >= 0 {
			return fmt.Errorf("systemd-nspawn exited with code %d", code)
		}
		return fmt.Errorf("systemd-nspawn run: %w", err)
	}
	return err
}

func (n *Nspawn) Remove(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	if _, err := exec.LookPath("machinectl"); err != nil {
		return nil
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "machinectl", "terminate", name)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.ToLower(stderr.String())
		if strings.Contains(msg, "not known") || strings.Contains(msg, "no machine") {
			return nil
		}
		return fmt.Errorf("machinectl terminate %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func nspawnArgs(spec Spec) []string {
	args := []string{
		"--quiet",
		"--register=no",
		"--as-pid2",
	}
	if spec.Name != "" {
		args = append(args, "--machine="+spec.Name)
	}
	if filepath.IsAbs(spec.Image) || strings.ContainsRune(spec.Image, filepath.Separator) {
		args = append(args, "--directory="+spec.Image)
	} else {
		args = append(args, "--machine="+spec.Image)
	}
	if !spec.Network {
		args = append(args, "--private-network")
	}
	if spec.ReadOnlyRoot {
		args = append(args,
			"--read-only",
			"--tmpfs=/tmp",
			"--tmpfs=/run",
		)
	}
	for _, m := range spec.Mounts {
		if m.ReadOnly {
			args = append(args, "--bind-ro="+m.Source+":"+m.Target)
		} else {
			args = append(args, "--bind="+m.Source+":"+m.Target)
		}
	}
	if spec.Workdir != "" {
		args = append(args, "--chdir="+spec.Workdir)
	}
	if _, ok := spec.Env["PATH"]; !ok {
		args = append(args, "--setenv=PATH=/usr/bin:/usr/sbin")
	}
	keys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--setenv="+k+"="+spec.Env[k])
	}
	args = append(args, "--", "/bin/sh", "-c", shellScript(spec.Commands))
	return args
}
