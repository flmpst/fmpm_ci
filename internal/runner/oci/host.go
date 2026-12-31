package oci

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"syscall"
)

// Host implements Runtime by running build commands directly on the host
// without container isolation. Intended only for trusted, single-tenant build
// machines. Mount targets (such as /workspace and /cache) are rewritten to
// their corresponding host directories in workdir, env, and scripts.
type Host struct{}

func (h *Host) Name() string { return "host" }

func (h *Host) Check(ctx context.Context) error {
	if _, err := os.Stat("/bin/sh"); err != nil {
		return fmt.Errorf("host runtime requires /bin/sh: %w", err)
	}
	return nil
}

func (h *Host) Run(ctx context.Context, spec Spec) error {
	workdir := rewriteMountPaths(spec.Workdir, spec.Mounts)
	cmds := make([]string, len(spec.Commands))
	for i, c := range spec.Commands {
		cmds[i] = rewriteMountPaths(c, spec.Mounts)
	}
	script := shellScript(cmds)

	envMap := make(map[string]string, len(spec.Env)+2)
	for k, v := range spec.Env {
		envMap[k] = rewriteMountPaths(v, spec.Mounts)
	}
	if _, ok := envMap["PATH"]; !ok {
		cur := os.Getenv("PATH")
		if cur == "" {
			envMap["PATH"] = "/usr/bin:/usr/sbin"
		} else if !strings.Contains(":"+cur+":", ":/usr/sbin:") {
			envMap["PATH"] = "/usr/bin:/usr/sbin:" + cur
		} else {
			envMap["PATH"] = cur
		}
	}
	envMap["FORGECI_CONTAINER"] = "0"

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+envMap[k])
	}

	cmd := exec.Command("/bin/sh", "-c", script)
	if workdir != "" {
		cmd.Dir = workdir
	}
	cmd.Env = env
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("host run: %w", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	select {
	case err := <-waitCh:
		if err != nil {
			if code := ExitCode(err); code >= 0 {
				return fmt.Errorf("host command exited with code %d", code)
			}
			return fmt.Errorf("host run: %w", err)
		}
		return nil
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		<-waitCh
		return ctx.Err()
	}
}

func (h *Host) Remove(ctx context.Context, name string) error {
	return nil
}

// rewriteMountPaths replaces exact mount target prefixes (e.g. /workspace,
// /cache) with their host source paths, longest target first. A prefix matches
// only when followed by '/', end-of-string, quote, whitespace, or ':'.
func rewriteMountPaths(s string, mounts []Mount) string {
	if s == "" || len(mounts) == 0 {
		return s
	}
	ordered := make([]Mount, len(mounts))
	copy(ordered, mounts)
	sort.Slice(ordered, func(i, j int) bool {
		return len(ordered[i].Target) > len(ordered[j].Target)
	})
	out := s
	for _, m := range ordered {
		target := strings.TrimRight(m.Target, "/")
		if target == "" {
			continue
		}
		src := strings.TrimRight(m.Source, "/")
		var b strings.Builder
		i := 0
		for i < len(out) {
			idx := strings.Index(out[i:], target)
			if idx < 0 {
				b.WriteString(out[i:])
				break
			}
			pos := i + idx
			end := pos + len(target)
			prevOK := pos == 0 || isPathBoundary(out[pos-1])
			nextOK := end == len(out) || out[end] == '/' || isPathBoundary(out[end])
			b.WriteString(out[i:pos])
			if prevOK && nextOK {
				b.WriteString(src)
			} else {
				b.WriteString(target)
			}
			i = end
		}
		out = b.String()
	}
	return out
}

func isPathBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\'', '"', '=', ':', ';', '(', ')', '{', '}':
		return true
	default:
		return false
	}
}
