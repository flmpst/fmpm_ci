package oci

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Docker implements Runtime with the Docker CLI.
type Docker struct{}

func (d *Docker) Name() string { return "docker" }

func (d *Docker) Check(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Version}}").CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker is not usable: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *Docker) Run(ctx context.Context, spec Spec) error {
	// Docker does not understand Podman's :Z SELinux suffix.
	args := baseArgs(spec, "")
	args = append(args, spec.Image, "/bin/sh", "-c", shellScript(spec.Commands))
	err := runWithCleanup(ctx, "docker", args, spec.Name, spec.Stdout, spec.Stderr)
	if err != nil && ctx.Err() == nil {
		if code := ExitCode(err); code >= 0 {
			return fmt.Errorf("container exited with code %d", code)
		}
		return fmt.Errorf("docker run: %w", err)
	}
	return err
}

func (d *Docker) Remove(ctx context.Context, name string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", "rm", "-f", name)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if strings.Contains(msg, "No such container") {
			return nil
		}
		return fmt.Errorf("docker rm %s: %v: %s", name, err, strings.TrimSpace(msg))
	}
	return nil
}
