package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"forgeci/internal/authn"
	"forgeci/internal/db"
	"forgeci/internal/logstream"
	"forgeci/internal/rbac"
	"forgeci/internal/runnerproto"
)

var runnerNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ---------- web runner management ----------

func (s *Server) handleListRunners(w http.ResponseWriter, r *http.Request) {
	runners, err := s.store.ListRunners()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list runners: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"runners": runners})
}

func (s *Server) handleGetRunner(w http.ResponseWriter, r *http.Request) {
	run, err := s.store.GetRunner(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "runner not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"runner": run})
}

func (s *Server) handleDeleteRunner(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRunnerManage) {
		return
	}
	id := chiURLParam(r, "id")
	run, err := s.store.GetRunner(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "runner not found")
		return
	}
	s.failRunnerJobs(id, "runner deleted")
	if err := s.store.DeleteRunner(run.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "delete runner: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// failRunnerJobs marks in-flight jobs of a runner as lost.
func (s *Server) failRunnerJobs(runnerID, reason string) {
	jobs, err := s.store.ListJobs(db.JobFilter{RunnerID: runnerID, Limit: 1000})
	if err != nil {
		return
	}
	for _, j := range jobs {
		if db.TerminalStates[j.Status] {
			continue
		}
		_ = s.store.FinishJob(j.ID, db.JobLost, reason)
		_ = s.appendRunnerLog(j.ID, runnerproto.LogLine{Level: "error", Stage: "lost", Line: reason})
	}
}

func (s *Server) handleRotateRunnerKey(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRunnerManage) {
		return
	}
	run, err := s.store.GetRunner(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "runner not found")
		return
	}
	key := authn.RunnerAPIKey()
	if err := s.store.UpdateRunnerAPIKey(run.ID, authn.HashToken(key)); err != nil {
		writeError(w, http.StatusInternalServerError, "rotate key: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"runner_id": run.ID, "api_key": key,
		"note": "the old key is invalid immediately; update the runner config and restart it",
	})
}

func (s *Server) handleRevokeRunner(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRunnerManage) {
		return
	}
	id := chiURLParam(r, "id")
	run, err := s.store.GetRunner(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "runner not found")
		return
	}
	// Revoke credentials by replacing the hash with an unusable value.
	if err := s.store.UpdateRunnerAPIKey(run.ID, authn.HashToken("revoked-"+authn.Token(32))); err != nil {
		writeError(w, http.StatusInternalServerError, "revoke runner: %v", err)
		return
	}
	_ = s.store.SetRunnerStatus(run.ID, db.RunnerOffline)
	s.failRunnerJobs(run.ID, "runner credentials revoked")
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

type pairTokenRequest struct {
	Label          string `json:"label"`
	ExpiresMinutes int    `json:"expires_minutes"`
}

func (s *Server) handleCreatePairToken(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRunnerManage) {
		return
	}
	var req pairTokenRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	if req.ExpiresMinutes <= 0 {
		req.ExpiresMinutes = 60
	}
	if req.ExpiresMinutes > 24*60 {
		req.ExpiresMinutes = 24 * 60
	}
	token := authn.PairingToken()
	pt, err := s.store.CreatePairToken(uuid.NewString(), authn.HashToken(token), req.Label, u.ID,
		s.now().Add(time.Duration(req.ExpiresMinutes)*time.Minute))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create pair token: %v", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id": pt.ID, "token": token, "label": pt.Label, "expires_at": pt.ExpiresAt,
		"note": "this token is shown only once",
	})
}

func (s *Server) handleListPairTokens(w http.ResponseWriter, r *http.Request) {
	if !writeGated(w, currentUser(r), rbac.PermRunnerManage) {
		return
	}
	tokens, err := s.store.ListPairTokens()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list pair tokens: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"tokens": tokens})
}

func (s *Server) handleRevokePairToken(w http.ResponseWriter, r *http.Request) {
	if !writeGated(w, currentUser(r), rbac.PermRunnerManage) {
		return
	}
	if err := s.store.RevokePairToken(chiURLParam(r, "id")); err != nil {
		writeError(w, http.StatusInternalServerError, "revoke token: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// ---------- runner protocol ----------

func (s *Server) handleRunnerRegister(w http.ResponseWriter, r *http.Request) {
	var req runnerproto.RegisterRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.PairToken == "" {
		writeError(w, http.StatusUnauthorized, "pair_token required")
		return
	}
	pt, err := s.store.GetPairTokenByHash(authn.HashToken(req.PairToken))
	if err != nil || pt.RevokedAt != nil || pt.UsedAt != nil || !s.now().Before(pt.ExpiresAt) {
		writeError(w, http.StatusUnauthorized, "invalid or expired pairing token")
		return
	}
	if !runnerNameRe.MatchString(req.Name) {
		writeError(w, http.StatusUnprocessableEntity, "invalid runner name (letters, digits, . _ -)")
		return
	}
	if req.Arch == "" {
		req.Arch = "amd64"
	}
	if err := s.store.MarkPairTokenUsed(pt.ID); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or already used pairing token")
		return
	}
	key := authn.RunnerAPIKey()
	run, err := s.store.CreateRunner(req.Name, authn.HashToken(key), req.Labels, req.Capabilities, req.Arch)
	if err != nil {
		writeError(w, http.StatusConflict, "runner name already registered")
		return
	}
	_ = s.store.UpdateRunnerHeartbeat(run.ID, s.now())
	s.log.Info("runner registered", "runner", run.Name, "id", run.ID, "arch", run.Arch)
	writeJSON(w, http.StatusCreated, runnerproto.RegisterResponse{
		RunnerID:         run.ID,
		APIKey:           key,
		HeartbeatSeconds: s.cfg.Scheduler.HeartbeatSeconds,
		LeaseSeconds:     s.cfg.Scheduler.LeaseSeconds,
	})
}

func (s *Server) handleRunnerHeartbeat(w http.ResponseWriter, r *http.Request) {
	run := currentRunner(r)
	var req runnerproto.HeartbeatRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	if err := s.store.UpdateRunnerHeartbeat(run.ID, s.now()); err != nil {
		writeError(w, http.StatusInternalServerError, "heartbeat: %v", err)
		return
	}
	lease := s.cfg.LeaseDuration()
	resp := runnerproto.HeartbeatResponse{}
	for _, jobID := range req.RunningJobs {
		j, err := s.store.GetJob(jobID)
		if err != nil {
			continue
		}
		if j.RunnerID != run.ID {
			continue
		}
		if !db.TerminalStates[j.Status] {
			// A live heartbeat extends the lease so long builds are not
			// mistaken for lost work.
			_ = s.store.RenewLease(jobID, run.ID, lease)
		}
		if j.Status == db.JobCancelled {
			resp.CancelJobs = append(resp.CancelJobs, jobID)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRunnerPoll(w http.ResponseWriter, r *http.Request) {
	run := currentRunner(r)
	var req runnerproto.PollRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	if req.FreeSlots <= 0 {
		writeJSON(w, http.StatusOK, runnerproto.PollResponse{RetryAfterSeconds: s.cfg.Scheduler.QueuePollSeconds})
		return
	}
	lease := s.cfg.LeaseDuration()
	job, err := s.store.LeaseJob(run.ID, run.Arch, run.Labels, lease)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "lease job: %v", err)
		return
	}
	if job == nil {
		writeJSON(w, http.StatusOK, runnerproto.PollResponse{RetryAfterSeconds: s.cfg.Scheduler.QueuePollSeconds})
		return
	}
	spec, err := s.jobSpecFromJob(job, s.now().Add(lease))
	if err != nil {
		_ = s.store.FinishJob(job.ID, db.JobFailed, err.Error())
		_ = s.appendRunnerLog(job.ID, runnerproto.LogLine{Level: "error", Stage: "prepare", Line: err.Error()})
		writeJSON(w, http.StatusOK, runnerproto.PollResponse{RetryAfterSeconds: 1})
		return
	}
	s.log.Info("job leased", "job", job.ID, "runner", run.Name)
	wire := toWireSpec(spec)
	if repoURL := s.repoPublicURL(); repoURL != "" {
		if wire.Env == nil {
			wire.Env = map[string]string{}
		}
		if _, exists := wire.Env["FORGECI_REPO_URL"]; !exists {
			wire.Env["FORGECI_REPO_URL"] = repoURL
		}
	}
	writeJSON(w, http.StatusOK, runnerproto.PollResponse{Job: wire})
}

// getOwnedJob loads a job and enforces runner ownership.
func (s *Server) getOwnedJob(w http.ResponseWriter, r *http.Request) (*db.Job, bool) {
	run := currentRunner(r)
	job, err := s.store.GetJob(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return nil, false
	}
	if job.RunnerID != run.ID {
		writeError(w, http.StatusForbidden, "job is not leased to this runner")
		return nil, false
	}
	return job, true
}

func (s *Server) handleRunnerStatus(w http.ResponseWriter, r *http.Request) {
	job, ok := s.getOwnedJob(w, r)
	if !ok {
		return
	}
	var req runnerproto.StatusRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	switch req.Status {
	case db.JobPreparing, db.JobRunning, db.JobUploading:
	case db.JobSuccess, db.JobFailed, db.JobCancelled, db.JobTimeout:
		writeError(w, http.StatusBadRequest, "terminal states must be reported via /complete")
		return
	default:
		writeError(w, http.StatusBadRequest, "invalid status %q", req.Status)
		return
	}
	if db.TerminalStates[job.Status] {
		writeError(w, http.StatusConflict, "job already finished")
		return
	}
	var updateErr error
	if req.Status == db.JobPreparing && job.StartedAt == nil {
		updateErr = s.store.StartJob(job.ID, job.RunnerID)
	} else {
		updateErr = s.store.UpdateJobStatus(job.ID, req.Status, req.Error)
	}
	if updateErr != nil {
		writeError(w, http.StatusInternalServerError, "update job: %v", updateErr)
		return
	}
	if req.Stage != "" {
		_ = s.appendRunnerLog(job.ID, runnerproto.LogLine{
			Level: "info", Stage: req.Stage, Line: "stage started",
		})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleRunnerLogs(w http.ResponseWriter, r *http.Request) {
	job, ok := s.getOwnedJob(w, r)
	if !ok {
		return
	}
	var batch runnerproto.LogBatch
	if !decodeJSON(w, r, &batch) {
		return
	}
	maxSeq, err := s.store.MaxLogSeq(job.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read log seq: %v", err)
		return
	}
	// Runner sequence numbers are independent from the server-assigned
	// job_logs.seq, so compare against the persisted runner high-water mark
	// instead (status updates also append server-side lines).
	lastRunnerSeq, err := s.store.RunnerLogSeq(job.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read runner log seq: %v", err)
		return
	}
	next := maxSeq + 1
	inserted := int64(0)
	accepted := lastRunnerSeq
	for _, l := range batch.Lines {
		if l.Seq > 0 && l.Seq <= lastRunnerSeq {
			continue // already persisted (runner retry)
		}
		ts, err := time.Parse(time.RFC3339Nano, l.TS)
		if err != nil {
			ts = s.now()
		}
		line := &db.JobLog{JobID: job.ID, Seq: next, TS: ts,
			Level: normLevel(l.Level), Stage: l.Stage, Line: l.Line}
		if err := s.store.AppendLogs([]*db.JobLog{line}); err != nil {
			// Skip duplicates from concurrent retries.
			continue
		}
		if l.Seq > accepted {
			accepted = l.Seq
		}
		inserted++
		next++
		s.hub.Publish(job.ID, logstream.Line{
			Seq: line.Seq, TS: line.TS.UTC().Format(time.RFC3339Nano),
			Level: line.Level, Stage: line.Stage, Line: line.Line,
		})
	}
	if accepted > lastRunnerSeq {
		if err := s.store.SetRunnerLogSeq(job.ID, accepted); err != nil {
			s.log.Warn("could not persist runner log seq", "job", job.ID, "err", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"inserted": inserted, "next_seq": next})
}

func normLevel(l string) string {
	switch strings.ToLower(l) {
	case "error", "warn", "warning", "debug", "info":
		if strings.HasPrefix(strings.ToLower(l), "warn") {
			return "warn"
		}
		return strings.ToLower(l)
	default:
		return "info"
	}
}

func (s *Server) appendRunnerLog(jobID string, l runnerproto.LogLine) error {
	maxSeq, err := s.store.MaxLogSeq(jobID)
	if err != nil {
		return err
	}
	if l.TS == "" {
		l.TS = s.now().Format(time.RFC3339Nano)
	}
	ts, err := time.Parse(time.RFC3339Nano, l.TS)
	if err != nil {
		ts = s.now()
	}
	dbLine := &db.JobLog{JobID: jobID, Seq: maxSeq + 1, TS: ts,
		Level: normLevel(l.Level), Stage: l.Stage, Line: l.Line}
	if err := s.store.AppendLogs([]*db.JobLog{dbLine}); err != nil {
		return err
	}
	s.hub.Publish(jobID, logstream.Line{
		Seq: dbLine.Seq, TS: ts.UTC().Format(time.RFC3339Nano),
		Level: dbLine.Level, Stage: dbLine.Stage, Line: dbLine.Line,
	})
	return nil
}

func (s *Server) handleRunnerArtifact(w http.ResponseWriter, r *http.Request) {
	job, ok := s.getOwnedJob(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if err := validateArtifactPath(rel); err != nil {
		writeError(w, http.StatusBadRequest, "invalid artifact path: %v", err)
		return
	}
	key := fmt.Sprintf("jobs/%s/%s", job.ID, rel)
	h := sha256.New()
	body := io.TeeReader(r.Body, h)
	meta, err := s.artifacts.Put(r.Context(), key, body, r.ContentLength)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store artifact: %v", err)
		return
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if want := r.Header.Get("X-ForgeCI-SHA256"); want != "" && !strings.EqualFold(want, gotSHA) {
		_ = s.artifacts.Delete(r.Context(), key)
		writeError(w, http.StatusBadRequest, "artifact sha256 mismatch (sent %s, computed %s)", want, gotSHA)
		return
	}
	a, err := s.store.CreateArtifact(job.ID, rel, key, gotSHA, meta.Size)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record artifact: %v", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"artifact": a})
}

func validateArtifactPath(p string) error {
	if p == "" || len(p) > 1024 {
		return errors.New("empty or too long")
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return errors.New("must be a relative /-separated path")
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "" || part == "." {
			return errors.New("must not contain . or .. segments")
		}
	}
	if path.Clean(p) != p {
		return errors.New("must be a clean path")
	}
	return nil
}

func (s *Server) handleRunnerComplete(w http.ResponseWriter, r *http.Request) {
	job, ok := s.getOwnedJob(w, r)
	if !ok {
		return
	}
	var req runnerproto.CompleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	switch req.Status {
	case db.JobSuccess, db.JobFailed, db.JobCancelled, db.JobTimeout, db.JobLost:
	default:
		writeError(w, http.StatusBadRequest, "invalid terminal status %q", req.Status)
		return
	}
	errMsg := req.Error
	if errMsg == "" && req.Status != db.JobSuccess && req.Status != db.JobCancelled {
		errMsg = "job finished with status " + req.Status
	}
	if err := s.store.FinishJobWithMetrics(job.ID, req.Status, errMsg,
		req.DurationSeconds, req.PeakMemoryBytes); err != nil {
		writeError(w, http.StatusInternalServerError, "finish job: %v", err)
		return
	}
	level := "info"
	if req.Status == db.JobFailed || req.Status == db.JobTimeout || req.Status == db.JobLost {
		level = "error"
	}
	text := fmt.Sprintf("job finished: %s", req.Status)
	if errMsg != "" {
		text += " (" + errMsg + ")"
	}
	_ = s.appendRunnerLog(job.ID, runnerproto.LogLine{Level: level, Stage: "complete", Line: text})
	s.log.Info("job finished", "job", job.ID, "status", req.Status)
	if req.Status == db.JobSuccess {
		go s.publishJobArtifacts(context.Background(), job.ID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

// wire types

func toWireSpec(sp *runnerJobSpec) *runnerproto.JobSpec {
	out := &runnerproto.JobSpec{
		JobID: sp.JobID, PipelineID: sp.PipelineID, Image: sp.Image, Recipe: sp.Recipe,
		Env: sp.Env, Params: sp.Params, Artifacts: sp.Artifacts,
		CacheScope:     sp.CacheScope,
		TimeoutSeconds: sp.TimeoutSeconds, LeaseExpiresAt: sp.LeaseExpiresAt,
		Network: sp.Network, DepsInstall: sp.DepsInstall, DepsCommand: sp.DepsCommand,
	}
	for _, a := range sp.Attachments {
		out.Attachments = append(out.Attachments, runnerproto.AttachmentRef{
			Name: a.Name, Path: a.Path, SHA256: a.SHA256, Size: a.Size,
			Required: a.Required, Executable: a.Executable,
		})
	}
	return out
}

var _ = uuid.NewString
