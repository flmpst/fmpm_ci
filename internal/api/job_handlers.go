package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"forgeci/internal/db"
	"forgeci/internal/logstream"
	"forgeci/internal/rbac"
)

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := db.JobFilter{
		Status:     q.Get("status"),
		PipelineID: q.Get("pipeline_id"),
		RunnerID:   q.Get("runner_id"),
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil {
		f.Limit = n
	}
	if n, err := strconv.Atoi(q.Get("offset")); err == nil {
		f.Offset = n
	}
	jobs, err := s.store.ListJobs(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list jobs: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"jobs": jobs})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.GetJob(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	resp := map[string]interface{}{"job": job}
	if rec, err := s.store.GetRecipe(job.RecipeID); err == nil {
		resp["recipe"] = map[string]string{
			"id": rec.ID, "name": rec.Name, "version": rec.Version,
		}
	}
	if job.PipelineID != "" {
		if p, err := s.store.GetPipeline(job.PipelineID); err == nil {
			resp["pipeline"] = map[string]string{"id": p.ID, "name": p.Name}
		}
	}
	if job.RunnerID != "" {
		if run, err := s.store.GetRunner(job.RunnerID); err == nil {
			resp["runner"] = map[string]string{"id": run.ID, "name": run.Name}
		}
	}
	if arts, err := s.store.ListArtifacts(job.ID); err == nil {
		resp["artifacts"] = arts
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermCancel) {
		return
	}
	job, err := s.store.GetJob(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	if db.TerminalStates[job.Status] {
		writeError(w, http.StatusConflict, "job already finished (%s)", job.Status)
		return
	}
	if err := s.store.CancelJob(job.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "cancel job: %v", err)
		return
	}
	if job.RunnerID != "" {
		s.log.Info("job cancel requested", "job", job.ID, "runner", job.RunnerID)
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "cancel requested",
		"note":   "the runner stops the container at its next heartbeat",
	})
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermCancel) {
		return
	}
	job, err := s.store.GetJob(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	if !db.TerminalStates[job.Status] {
		writeError(w, http.StatusConflict, "cannot delete an active job (%s); cancel it first", job.Status)
		return
	}
	keys, err := s.store.DeleteJob(job.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete job: %v", err)
		return
	}
	for _, k := range keys {
		if err := s.artifacts.Delete(r.Context(), k); err != nil {
			s.log.Warn("artifact blob delete failed", "job", job.ID, "key", k, "err", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "deleted",
		"id":     job.ID,
	})
}

// handleGetLogs returns persisted log lines after a sequence number.
func (s *Server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	job, err := s.store.GetJob(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	logs, err := s.store.GetLogs(id, after, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read logs: %v", err)
		return
	}
	maxSeq, _ := s.store.MaxLogSeq(id)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"job_id": id, "status": job.Status, "lines": logs, "max_seq": maxSeq,
	})
}

// handleLogStream streams logs via SSE, replaying from after_seq then
// forwarding live lines. Terminal jobs close the stream after flushing.
func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	job, err := s.store.GetJob(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	send := func(l *db.JobLog) error {
		payload, _ := json.Marshal(map[string]interface{}{
			"seq": l.Seq, "ts": l.TS, "level": l.Level, "stage": l.Stage, "line": l.Line,
		})
		if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", l.Seq, payload); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	// Replay backlog.
	for {
		batch, err := s.store.GetLogs(id, after, 1000)
		if err != nil {
			return
		}
		for _, l := range batch {
			if err := send(l); err != nil {
				return
			}
			after = l.Seq
		}
		if len(batch) < 1000 {
			break
		}
	}

	// If the job already terminated, send a final event and close.
	job, _ = s.store.GetJob(id)
	if db.TerminalStates[job.Status] {
		fmt.Fprintf(w, "event: end\ndata: {\"status\":%q}\n\n", job.Status)
		flusher.Flush()
		return
	}

	ch, cancel := s.hub.Subscribe(id)
	defer cancel()
	// Heartbeat comment to keep proxies from closing idle connections.
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
			// Detect terminal state even if the runner never publishes again.
			if j, err := s.store.GetJob(id); err == nil && db.TerminalStates[j.Status] {
				// Drain any final lines first.
				if batch, err := s.store.GetLogs(id, after, 1000); err == nil {
					for _, l := range batch {
						if l.Seq > after {
							_ = send(l)
							after = l.Seq
						}
					}
				}
				fmt.Fprintf(w, "event: end\ndata: {\"status\":%q}\n\n", j.Status)
				flusher.Flush()
				return
			}
		case line, ok := <-ch:
			if !ok {
				return
			}
			if line.Seq <= after {
				continue
			}
			l := &db.JobLog{Seq: line.Seq, Level: line.Level, Stage: line.Stage, Line: line.Line}
			l.TS, _ = time.Parse(time.RFC3339Nano, line.TS)
			if err := send(l); err != nil {
				return
			}
			after = line.Seq
		}
	}
}

func (s *Server) handleDownloadLogs(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	job, err := s.store.GetJob(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="job-%s.log"`, id))
	after := int64(0)
	for {
		batch, err := s.store.GetLogs(id, after, 1000)
		if err != nil {
			return
		}
		for _, l := range batch {
			fmt.Fprintf(w, "%s [%s] %s\n", l.TS.Format(time.RFC3339), l.Stage, l.Line)
			after = l.Seq
		}
		if len(batch) < 1000 {
			break
		}
	}
	fmt.Fprintf(w, "\n-- job %s finished with status %s --\n", id, job.Status)
}

func (s *Server) handleListJobArtifacts(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	if _, err := s.store.GetJob(id); err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	arts, err := s.store.ListArtifacts(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list artifacts: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"artifacts": arts})
}

func (s *Server) handleDownloadArtifact(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetArtifact(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "artifact not found")
		return
	}
	rc, meta, err := s.artifacts.Get(r.Context(), a.StorageKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, "artifact unavailable: %v", err)
		return
	}
	defer rc.Close()
	filename := path.Base(a.Path)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(filename, `"`, "")))
	if meta != nil && meta.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	}
	if _, err := io.Copy(w, rc); err != nil {
		s.log.Warn("artifact download interrupted", "key", a.StorageKey, "err", err)
	}
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	runners, err := s.store.ListRunners()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "runners: %v", err)
		return
	}
	online, offline := 0, 0
	for _, run := range runners {
		if run.Status == db.RunnerOnline {
			online++
		} else {
			offline++
		}
	}
	counts, err := s.store.CountJobsByStatus()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "job counts: %v", err)
		return
	}
	recent, err := s.store.ListJobs(db.JobFilter{Limit: 10})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "recent jobs: %v", err)
		return
	}
	finished := counts[db.JobSuccess] + counts[db.JobFailed] + counts[db.JobTimeout] + counts[db.JobCancelled] + counts[db.JobLost]
	rate := 0.0
	if finished > 0 {
		rate = float64(counts[db.JobSuccess]) / float64(finished) * 100
	}
	running := counts[db.JobRunning] + counts[db.JobPreparing] + counts[db.JobUploading] + counts[db.JobAssigned]
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"runners": map[string]interface{}{
			"total": len(runners), "online": online, "offline": offline, "items": runners,
		},
		"jobs": map[string]interface{}{
			"counts": counts, "queue": counts[db.JobQueued], "running": running,
			"success_rate": rate,
		},
		"recent_jobs": recent,
	})
}

// publishLogLine persists one line and broadcasts it to SSE subscribers.
func (s *Server) publishLogLine(line *db.JobLog) error {
	if line.ID == "" {
		line.ID = uuid.NewString()
	}
	if err := s.store.AppendLogs([]*db.JobLog{line}); err != nil {
		return err
	}
	s.hub.Publish(line.JobID, logstream.Line{
		Seq: line.Seq, TS: line.TS.UTC().Format(time.RFC3339Nano),
		Level: line.Level, Stage: line.Stage, Line: line.Line,
	})
	return nil
}
