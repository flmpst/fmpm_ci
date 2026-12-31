package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"path/filepath"
	"strings"
	"time"

	"forgeci/internal/runnerproto"
)

const (
	settingRepoPublishDir   = "repo_publish_dir"
	settingRepoIndexCommand = "repo_index_command"
	settingRepoPublicURL    = "repo_public_url"
)

func (s *Server) repoPublishDir() string {
	v, err := s.store.GetSetting(settingRepoPublishDir)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func (s *Server) repoPublicURL() string {
	v, err := s.store.GetSetting(settingRepoPublicURL)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func (s *Server) repoIndexCommand() string {
	v, err := s.store.GetSetting(settingRepoIndexCommand)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// publishJobArtifacts copies any .flp artifacts produced by a successful job
// into the configured local repository directory (atomically via temp file +
// rename) and optionally runs repo_index_command inside that directory.
func (s *Server) waitForJobPublish(ctx context.Context, jobID string) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, ok := s.publishedJobs.Load(jobID); ok {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) publishJobArtifacts(ctx context.Context, jobID string) {
	defer s.publishedJobs.Store(jobID, true)
	repoDir := s.repoPublishDir()
	if repoDir == "" {
		return
	}
	artifacts, err := s.store.ListArtifacts(jobID)
	if err != nil {
		s.log.Warn("repo publish: list artifacts failed", "job", jobID, "err", err)
		return
	}
	var flps []struct {
		name string
		key  string
	}
	for _, a := range artifacts {
		base := filepath.Base(a.Path)
		if !strings.HasSuffix(strings.ToLower(base), ".flp") {
			continue
		}
		if base == "." || base == ".." || base == "" {
			continue
		}
		flps = append(flps, struct {
			name string
			key  string
		}{name: base, key: a.StorageKey})
	}
	if len(flps) == 0 {
		return
	}

	s.repoMu.Lock()
	defer s.repoMu.Unlock()

	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		msg := fmt.Sprintf("repo publish: create %s: %v", repoDir, err)
		s.log.Warn(msg, "job", jobID)
		_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
		return
	}

	published := 0
	for _, f := range flps {
		rc, _, err := s.artifacts.Get(ctx, f.key)
		if err != nil {
			msg := fmt.Sprintf("repo publish: open %s: %v", f.name, err)
			s.log.Warn(msg, "job", jobID)
			_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
			continue
		}
		tmp, err := os.CreateTemp(repoDir, ".forgeci-pub-*")
		if err != nil {
			_ = rc.Close()
			msg := fmt.Sprintf("repo publish: temp file for %s: %v", f.name, err)
			s.log.Warn(msg, "job", jobID)
			_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
			continue
		}
		tmpName := tmp.Name()
		_, copyErr := io.Copy(tmp, rc)
		_ = rc.Close()
		closeErr := tmp.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmpName)
			err = copyErr
			if err == nil {
				err = closeErr
			}
			msg := fmt.Sprintf("repo publish: write %s: %v", f.name, err)
			s.log.Warn(msg, "job", jobID)
			_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
			continue
		}
		if err := os.Chmod(tmpName, 0o644); err != nil {
			_ = os.Remove(tmpName)
			msg := fmt.Sprintf("repo publish: chmod %s: %v", f.name, err)
			s.log.Warn(msg, "job", jobID)
			_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
			continue
		}
		dst := filepath.Join(repoDir, f.name)
		if err := os.Rename(tmpName, dst); err != nil {
			_ = os.Remove(tmpName)
			msg := fmt.Sprintf("repo publish: rename %s: %v", f.name, err)
			s.log.Warn(msg, "job", jobID)
			_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
			continue
		}
		published++
		_ = s.appendRunnerLog(jobID, runnerproto.LogLine{
			Level: "info",
			Stage: "publish",
			Line:  fmt.Sprintf("published %s -> %s", f.name, dst),
		})
	}

	if published == 0 {
		return
	}
	indexCmd := s.repoIndexCommand()
	if indexCmd == "" {
		return
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "sh", "-c", indexCmd)
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := fmt.Sprintf("repo index failed: %v: %s", err, strings.TrimSpace(string(out)))
		s.log.Warn(msg, "job", jobID)
		_ = s.appendRunnerLog(jobID, runnerproto.LogLine{Level: "error", Stage: "publish", Line: msg})
		return
	}
	_ = s.appendRunnerLog(jobID, runnerproto.LogLine{
		Level: "info",
		Stage: "publish",
		Line:  fmt.Sprintf("repo index updated (%d package(s))", published),
	})
}

// handleServeRepo serves the configured local repository directory read-only
// under /repo/ so fmpm clients (inside containers or VMs) can consume CI-built
// .flp packages and repository metadata without a separate HTTP server.
func (s *Server) handleServeRepo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	repoDir := s.repoPublishDir()
	if repoDir == "" {
		writeError(w, http.StatusNotFound, "repository serving is not configured")
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/repo/")
	if strings.Contains(rel, "..") {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") && seg != "" {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
	}
	// If the exact path does not exist, support flat single-repo directories
	// (e.g. fmpm requesting /repo/<channel>/<name>/<arch>/<file> when
	// Release.json lives directly in repoDir).
	target := filepath.Join(repoDir, filepath.FromSlash(rel))
	if _, err := os.Stat(target); os.IsNotExist(err) {
		if segs := strings.Split(rel, "/"); len(segs) >= 4 {
			flatRel := strings.Join(segs[3:], "/")
			flatTarget := filepath.Join(repoDir, filepath.FromSlash(flatRel))
			if info, ferr := os.Stat(flatTarget); ferr == nil && !info.IsDir() {
				http.ServeFile(w, r, flatTarget)
				return
			}
		}
	}
	http.StripPrefix("/repo/", http.FileServer(http.Dir(repoDir))).ServeHTTP(w, r)
}
