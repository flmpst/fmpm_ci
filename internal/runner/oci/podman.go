package oci

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Podman implements Runtime with rootless Podman.
type Podman struct{}

func (p *Podman) Name() string { return "podman" }

func (p *Podman) Check(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "podman", "info", "--format", "{{.Host.Security.Rootless}}").CombinedOutput()
	if err != nil {
		return fmt.Errorf("podman is not usable: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) == "false" {
		// Rootful podman is permitted but discouraged; the container
		// hardening flags still apply.
		return nil
	}
	return nil
}

func (p *Podman) Run(ctx context.Context, spec Spec) error {
	args := baseArgs(spec, "Z")
	args = append(args, spec.Image, "/bin/sh", "-c", shellScript(spec.Commands))
	err := runWithCleanup(ctx, "podman", args, spec.Name, spec.Stdout, spec.Stderr)
	if err != nil && ctx.Err() == nil {
		if code := ExitCode(err); code >= 0 {
			return fmt.Errorf("container exited with code %d", code)
		}
		return fmt.Errorf("podman run: %w", err)
	}
	return err
}

func (p *Podman) Remove(ctx context.Context, name string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "podman", "rm", "-f", name)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if strings.Contains(msg, "no such container") || strings.Contains(msg, "no container with name") {
			return nil
		}
		return fmt.Errorf("podman rm %s: %v: %s", name, err, strings.TrimSpace(msg))
	}
	return nil
}
