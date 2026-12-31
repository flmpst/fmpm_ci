package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func parseTimePtr(s sql.NullString) *time.Time {
	if !s.Valid || s.String == "" {
		return nil
	}
	t := parseTime(s.String)
	return &t
}

// ---------- jobs ----------

func (s *Store) CreateJob(pipelineID, recipeID, recipeVersion, createdBy string,
	params, env map[string]string) (*Job, error) {
	if params == nil {
		params = map[string]string{}
	}
	if env == nil {
		env = map[string]string{}
	}
	pj, _ := json.Marshal(params)
	ej, _ := json.Marshal(env)
	j := &Job{
		ID:            newID(),
		PipelineID:    pipelineID,
		RecipeID:      recipeID,
		RecipeVersion: recipeVersion,
		Status:        JobQueued,
		Params:        params,
		Env:           env,
		CreatedBy:     createdBy,
		CreatedAt:     now(),
	}
	_, err := s.DB.Exec(`INSERT INTO jobs (id, pipeline_id, recipe_id, recipe_version, status, attempt, error_msg,
		params, env, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, 0, '', ?, ?, ?, ?)`,
		j.ID, j.PipelineID, j.RecipeID, j.RecipeVersion, j.Status, string(pj), string(ej),
		j.CreatedBy, j.CreatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return j, nil
}

const jobCols = `id, pipeline_id, recipe_id, recipe_version, runner_id, status, attempt, error_msg,
	params, env, created_by, created_at, started_at, finished_at, lease_expires_at,
	duration_seconds, peak_memory_bytes`

func scanJob(row scanner) (*Job, error) {
	var (
		j          Job
		pj, ej     string
		ca         string
		sa, fa, la sql.NullString
	)
	err := row.Scan(&j.ID, &j.PipelineID, &j.RecipeID, &j.RecipeVersion, &j.RunnerID,
		&j.Status, &j.Attempt, &j.ErrorMsg, &pj, &ej, &j.CreatedBy, &ca, &sa, &fa, &la,
		&j.DurationSeconds, &j.PeakMemoryBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(pj), &j.Params)
	_ = json.Unmarshal([]byte(ej), &j.Env)
	if j.Params == nil {
		j.Params = map[string]string{}
	}
	if j.Env == nil {
		j.Env = map[string]string{}
	}
	j.CreatedAt = parseTime(ca)
	j.StartedAt = parseTimePtr(sa)
	j.FinishedAt = parseTimePtr(fa)
	j.LeaseExpiresAt = parseTimePtr(la)
	return &j, nil
}

func (s *Store) GetJob(id string) (*Job, error) {
	return scanJob(s.DB.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
}

// JobFilter narrows ListJobs.
type JobFilter struct {
	Status     string
	PipelineID string
	RunnerID   string
	Limit      int
	Offset     int
}

func (s *Store) ListJobs(f JobFilter) ([]*Job, error) {
	var (
		conds []string
		args  []interface{}
	)
	if f.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, f.Status)
	}
	if f.PipelineID != "" {
		conds = append(conds, "pipeline_id = ?")
		args = append(args, f.PipelineID)
	}
	if f.RunnerID != "" {
		conds = append(conds, "runner_id = ?")
		args = append(args, f.RunnerID)
	}
	q := `SELECT ` + jobCols + ` FROM jobs`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY created_at DESC"
	if f.Limit <= 0 {
		f.Limit = 100
	}
	q += " LIMIT ? OFFSET ?"
	args = append(args, f.Limit, f.Offset)

	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// CountJobsByStatus returns counts keyed by status.
func (s *Store) CountJobsByStatus() (map[string]int, error) {
	rows, err := s.DB.Query(`SELECT status, COUNT(*) FROM jobs GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// UpdateJobStatus sets the status and optional timestamps, guarding against
// transitions away from terminal states.
func (s *Store) UpdateJobStatus(id, status, errMsg string) error {
	_, err := s.DB.Exec(`UPDATE jobs SET status = ?, error_msg = ? WHERE id = ? AND status NOT IN (?, ?, ?, ?, ?)`,
		status, errMsg, id, JobSuccess, JobFailed, JobCancelled, JobTimeout, JobLost)
	return err
}

// StartJob marks a leased job as preparing and records the start time.
func (s *Store) StartJob(id, runnerID string) error {
	_, err := s.DB.Exec(`UPDATE jobs SET status = ?, started_at = ?, runner_id = ? WHERE id = ? AND status NOT IN (?, ?, ?, ?, ?)`,
		JobPreparing, now().UTC().Format(timeRFC3339Nano), runnerID, id,
		JobSuccess, JobFailed, JobCancelled, JobTimeout, JobLost)
	return err
}

// FinishJob writes a terminal status.
func (s *Store) FinishJob(id, status, errMsg string) error {
	return s.FinishJobWithMetrics(id, status, errMsg, 0, 0)
}

// FinishJobWithMetrics writes a terminal status plus resource usage.
func (s *Store) FinishJobWithMetrics(id, status, errMsg string, durationSeconds float64, peakMemoryBytes int64) error {
	_, err := s.DB.Exec(`UPDATE jobs SET status = ?, error_msg = ?, finished_at = ?,
		duration_seconds = ?, peak_memory_bytes = ? WHERE id = ? AND status NOT IN (?, ?, ?, ?, ?)`,
		status, errMsg, now().UTC().Format(timeRFC3339Nano), durationSeconds, peakMemoryBytes, id,
		JobSuccess, JobFailed, JobCancelled, JobTimeout, JobLost)
	return err
}

// LeaseJob atomically claims one queued job for a runner matching required
// labels. It returns nil when no matching job is available.
func (s *Store) LeaseJob(runnerID, runnerArch string, labels []string, leaseFor time.Duration) (*Job, error) {
	rows, err := s.DB.Query(`SELECT id, pipeline_id, params FROM jobs
		WHERE status = ?
		ORDER BY created_at ASC LIMIT 100`, JobQueued)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id         string
		pipelineID string
		params     string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.pipelineID, &c.params); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	labelSet := map[string]bool{}
	for _, l := range labels {
		labelSet[l] = true
	}

	for _, c := range cands {
		var required []string
		var params map[string]string
		if c.params != "" {
			_ = json.Unmarshal([]byte(c.params), &params)
		}
		if raw := params["runner_labels"]; raw != "" {
			for _, v := range strings.Split(raw, ",") {
				if v != "" {
					required = append(required, v)
				}
			}
		} else if c.pipelineID != "" {
			// Legacy jobs without a label snapshot: consult the pipeline.
			if p, err := s.GetPipeline(c.pipelineID); err == nil {
				required = p.RunnerLabels
				if img := params["image"]; img == "" && p.OCIImage != "" {
					// no-op; keep snapshot semantics
					_ = img
				}
			} else {
				continue
			}
		}
		ok := true
		for _, want := range required {
			if !labelSet[want] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		res, err := s.DB.Exec(`UPDATE jobs SET status = ?, runner_id = ?, attempt = attempt + 1, lease_expires_at = ?
			WHERE id = ? AND status = ?`,
			JobAssigned, runnerID, now().Add(leaseFor).UTC().Format(timeRFC3339Nano),
			c.id, JobQueued)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		return s.GetJob(c.id)
	}
	return nil, nil
}

// RenewLease extends a job lease held by runnerID.
func (s *Store) RenewLease(jobID, runnerID string, leaseFor time.Duration) error {
	_, err := s.DB.Exec(`UPDATE jobs SET lease_expires_at = ? WHERE id = ? AND runner_id = ?`,
		now().Add(leaseFor).UTC().Format(timeRFC3339Nano), jobID, runnerID)
	return err
}

// RecoverLostJobs marks non-terminal jobs with expired leases as lost and
// requeues them for another attempt (attempts capped at maxAttempts).
func (s *Store) RecoverLostJobs(nowTime time.Time, maxAttempts int) ([]string, error) {
	rows, err := s.DB.Query(`SELECT id, attempt FROM jobs
		WHERE status IN (?, ?, ?, ?, ?) AND lease_expires_at IS NOT NULL AND lease_expires_at < ?`,
		JobAssigned, JobPreparing, JobRunning, JobUploading, JobQueued,
		nowTime.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	type lost struct {
		id      string
		attempt int
	}
	var losts []lost
	for rows.Next() {
		var l lost
		if err := rows.Scan(&l.id, &l.attempt); err != nil {
			rows.Close()
			return nil, err
		}
		losts = append(losts, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var ids []string
	for _, l := range losts {
		if l.attempt >= maxAttempts {
			if err := s.FinishJob(l.id, JobLost, fmt.Sprintf("lease expired after %d attempts", l.attempt)); err != nil {
				return nil, err
			}
		} else {
			// Requeue to JobQueued so JobLost remains strictly terminal.
			if _, err := s.DB.Exec(`UPDATE jobs SET status = ?, error_msg = ?, runner_id = '',
				lease_expires_at = NULL WHERE id = ? AND status IN (?, ?, ?, ?, ?)`,
				JobQueued, "lease expired; requeued", l.id,
				JobAssigned, JobPreparing, JobRunning, JobUploading, JobQueued); err != nil {
				return nil, err
			}
		}
		ids = append(ids, l.id)
	}
	return ids, nil
}

// RequeueRunnerJobs returns a lost runner's non-terminal jobs to the queue.
// Called when a runner is detected offline so work is not stuck forever.
func (s *Store) RequeueRunnerJobs(runnerID, reason string) ([]string, error) {
	rows, err := s.DB.Query(`SELECT id FROM jobs WHERE runner_id = ? AND status IN (?, ?, ?, ?)`,
		runnerID, JobAssigned, JobPreparing, JobRunning, JobUploading)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err := s.DB.Exec(`UPDATE jobs SET status = ?, error_msg = ?, runner_id = '',
			lease_expires_at = NULL WHERE id = ? AND status IN (?, ?, ?, ?)`,
			JobQueued, reason, id, JobAssigned, JobPreparing, JobRunning, JobUploading); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// CancelJob requests cancellation of a non-terminal job.
func (s *Store) CancelJob(id string) error {
	_, err := s.DB.Exec(`UPDATE jobs SET status = ?, finished_at = ? WHERE id = ? AND status NOT IN (?, ?, ?, ?, ?)`,
		JobCancelled, now().UTC().Format(timeRFC3339Nano), id,
		JobSuccess, JobFailed, JobCancelled, JobTimeout, JobLost)
	return err
}

// DeleteJob removes a finished job along with its logs and artifact metadata,
// returning the deleted artifact storage keys so callers can clean up blobs.
func (s *Store) DeleteJob(id string) ([]string, error) {
	rows, err := s.DB.Query(`SELECT storage_key FROM job_artifacts WHERE job_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM job_artifacts WHERE job_id = ?`,
		`DELETE FROM job_logs WHERE job_id = ?`,
		`DELETE FROM jobs WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return keys, nil
}

// ---------- logs ----------

// AppendLogs inserts a batch of log lines. seq values are assigned by the
// caller and must be monotonically increasing per job.
func (s *Store) AppendLogs(logs []*JobLog) error {
	if len(logs) == 0 {
		return nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO job_logs (id, job_id, seq, ts, level, stage, line) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, l := range logs {
		if l.ID == "" {
			l.ID = newID()
		}
		if _, err := stmt.Exec(l.ID, l.JobID, l.Seq, l.TS.UTC().Format(timeRFC3339Nano), l.Level, l.Stage, l.Line); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// GetLogs returns log lines after the given seq (exclusive) ordered by seq.
func (s *Store) GetLogs(jobID string, afterSeq int64, limit int) ([]*JobLog, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := s.DB.Query(`SELECT id, job_id, seq, ts, level, stage, line FROM job_logs
		WHERE job_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`, jobID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*JobLog
	for rows.Next() {
		var l JobLog
		var ts string
		if err := rows.Scan(&l.ID, &l.JobID, &l.Seq, &ts, &l.Level, &l.Stage, &l.Line); err != nil {
			return nil, err
		}
		l.TS = parseTime(ts)
		out = append(out, &l)
	}
	return out, rows.Err()
}

// MaxLogSeq returns the highest seq written for a job (0 when none).
func (s *Store) MaxLogSeq(jobID string) (int64, error) {
	var seq sql.NullInt64
	err := s.DB.QueryRow(`SELECT MAX(seq) FROM job_logs WHERE job_id = ?`, jobID).Scan(&seq)
	if err != nil {
		return 0, err
	}
	if !seq.Valid {
		return 0, nil
	}
	return seq.Int64, nil
}

// RunnerLogSeq returns the last runner-supplied log sequence accepted for a
// job. Runner sequences are independent from server-assigned job_logs.seq.
func (s *Store) RunnerLogSeq(jobID string) (int64, error) {
	var seq int64
	err := s.DB.QueryRow(`SELECT last_runner_log_seq FROM jobs WHERE id = ?`, jobID).Scan(&seq)
	return seq, err
}

// SetRunnerLogSeq records the runner log high-water mark for a job.
func (s *Store) SetRunnerLogSeq(jobID string, seq int64) error {
	_, err := s.DB.Exec(`UPDATE jobs SET last_runner_log_seq = ? WHERE id = ?`, seq, jobID)
	return err
}

// ---------- artifacts ----------

func (s *Store) CreateArtifact(jobID, path, storageKey, sha256 string, size int64) (*Artifact, error) {
	a := &Artifact{
		ID: newID(), JobID: jobID, Path: path, StorageKey: storageKey,
		SHA256: sha256, Size: size, CreatedAt: now(),
	}
	_, err := s.DB.Exec(`INSERT INTO job_artifacts (id, job_id, path, storage_key, sha256, size, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.JobID, a.Path, a.StorageKey, a.SHA256, a.Size, a.CreatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Store) ListArtifacts(jobID string) ([]*Artifact, error) {
	rows, err := s.DB.Query(`SELECT id, job_id, path, storage_key, sha256, size, created_at
		FROM job_artifacts WHERE job_id = ? ORDER BY path`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Artifact
	for rows.Next() {
		var a Artifact
		var ca string
		if err := rows.Scan(&a.ID, &a.JobID, &a.Path, &a.StorageKey, &a.SHA256, &a.Size, &ca); err != nil {
			return nil, err
		}
		a.CreatedAt = parseTime(ca)
		out = append(out, &a)
	}
	return out, rows.Err()
}

func (s *Store) GetArtifact(id string) (*Artifact, error) {
	var a Artifact
	var ca string
	err := s.DB.QueryRow(`SELECT id, job_id, path, storage_key, sha256, size, created_at
		FROM job_artifacts WHERE id = ?`, id).
		Scan(&a.ID, &a.JobID, &a.Path, &a.StorageKey, &a.SHA256, &a.Size, &ca)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.CreatedAt = parseTime(ca)
	return &a, nil
}

// DeleteExpiredArtifacts removes artifact rows older than cutoff and returns
// the storage keys so callers can delete the underlying blobs.
func (s *Store) DeleteExpiredArtifacts(cutoff time.Time) ([]string, error) {
	rows, err := s.DB.Query(`SELECT storage_key FROM job_artifacts WHERE created_at < ?`,
		cutoff.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		if _, err := s.DB.Exec(`DELETE FROM job_artifacts WHERE created_at < ?`, cutoff.UTC().Format(timeRFC3339Nano)); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// ---------- webhook dedup ----------

// ClaimWebhookEvent inserts a dedup key; it returns false when the key was
// already present (duplicate delivery).
func (s *Store) ClaimWebhookEvent(dedupKey, provider string) (bool, error) {
	res, err := s.DB.Exec(`INSERT INTO webhook_events (dedup_key, provider, received_at) VALUES (?, ?, ?)`,
		dedupKey, provider, now().UTC().Format(timeRFC3339Nano))
	if err != nil {
		if isUniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func isUniqueViolation(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "SQLITE_CONSTRAINT_UNIQUE")
}

func (s *Store) PurgeWebhookEvents(before time.Time) error {
	_, err := s.DB.Exec(`DELETE FROM webhook_events WHERE received_at < ?`, before.UTC().Format(timeRFC3339Nano))
	return err
}

// ---------- settings ----------

func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.DB.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *Store) SetSetting(key, value string) error {
	// Portable upsert: try update, then insert.
	res, err := s.DB.Exec(`UPDATE settings SET value = ? WHERE key = ?`, value, key)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		return nil
	}
	_, err = s.DB.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, key, value)
	return err
}
