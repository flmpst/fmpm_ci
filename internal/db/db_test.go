package db

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	d, err := Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return NewStore(d)
}

func TestMigrateIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.db")
	d1, err := Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	d1.Close()
	// Reopening runs Migrate again; it must not fail or duplicate.
	d2, err := Open("sqlite", path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer d2.Close()
	var n int
	if err := d2.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, e := range entries {
		if !e.IsDir() {
			want++
		}
	}
	if n != want {
		t.Errorf("migrations = %d, want %d", n, want)
	}
}

func TestUserCRUD(t *testing.T) {
	s := newTestStore(t)
	u, err := s.CreateUser("alice", "hash", RoleAdmin, AuthProviderBuiltin, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUserByUsername("alice")
	if err != nil || got.ID != u.ID {
		t.Fatalf("get by username: %v %+v", err, got)
	}
	if _, err := s.GetUser("missing"); err != ErrNotFound {
		t.Errorf("missing user err = %v", err)
	}
	if err := s.UpdateUserPassword(u.ID, "hash2"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUser(u.ID)
	if got.PasswordHash != "hash2" {
		t.Error("password not updated")
	}
	if err := s.SetUserDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUser(u.ID)
	if !got.Disabled {
		t.Error("not disabled")
	}
	if err := s.UpdateUserRole(u.ID, RoleViewer); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUser(u.ID)
	if got.Role != RoleViewer {
		t.Error("role not updated")
	}
	users, err := s.ListUsers()
	if err != nil || len(users) != 1 {
		t.Fatalf("list users: %v %d", err, len(users))
	}
	if err := s.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountUsers(); n != 0 {
		t.Errorf("users left = %d", n)
	}
}

func TestSessions(t *testing.T) {
	s := newTestStore(t)
	u, _ := s.CreateUser("bob", "h", RoleDeveloper, AuthProviderBuiltin, "")
	if err := s.CreateSession("sess1", u.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	sess, err := s.GetSession("sess1")
	if err != nil || sess.UserID != u.ID {
		t.Fatalf("get session: %v", err)
	}
	if err := s.DeleteSession("sess1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession("sess1"); err != ErrNotFound {
		t.Error("session should be gone")
	}
	// Expired cleanup
	s.CreateSession("old", u.ID, time.Now().Add(-time.Hour))
	s.CreateSession("live", u.ID, time.Now().Add(time.Hour))
	if err := s.DeleteExpiredSessions(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession("live"); err != nil {
		t.Error("live session deleted")
	}
	if _, err := s.GetSession("old"); err != ErrNotFound {
		t.Error("expired session survived")
	}
}

func TestPairTokens(t *testing.T) {
	s := newTestStore(t)
	pt, err := s.CreatePairToken(newID(), "hash1", "lab", "admin", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPairTokenByHash("hash1")
	if err != nil || got.ID != pt.ID {
		t.Fatalf("get by hash: %v", err)
	}
	if got.UsedAt != nil {
		t.Error("used_at should be nil")
	}
	if err := s.MarkPairTokenUsed(pt.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetPairToken(pt.ID)
	if got.UsedAt == nil {
		t.Error("used_at not set")
	}
	if err := s.RevokePairToken(pt.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetPairToken(pt.ID)
	if got.RevokedAt == nil {
		t.Error("revoked_at not set")
	}
	tokens, err := s.ListPairTokens()
	if err != nil || len(tokens) != 1 {
		t.Fatalf("list tokens: %v %d", err, len(tokens))
	}
}

func TestRunners(t *testing.T) {
	s := newTestStore(t)
	r, err := s.CreateRunner("runner-1", "keyhash", []string{"linux", "x86_64"}, []string{"podman"}, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRunnerByAPIKeyHash("keyhash")
	if err != nil || got.ID != r.ID {
		t.Fatalf("get by key: %v", err)
	}
	if len(got.Labels) != 2 || got.Labels[0] != "linux" {
		t.Errorf("labels lost: %+v", got.Labels)
	}
	if got.Status != RunnerOffline {
		t.Errorf("new runner status = %q", got.Status)
	}

	if err := s.UpdateRunnerHeartbeat(r.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetRunner(r.ID)
	if got.Status != RunnerOnline || got.LastHeartbeatAt.IsZero() {
		t.Errorf("heartbeat not applied: %+v", got)
	}

	// Offline detection: heartbeat far in the past
	old := time.Now().Add(-time.Hour)
	if err := s.UpdateRunnerHeartbeat(r.ID, old); err != nil {
		t.Fatal(err)
	}
	ids, err := s.MarkRunnersOffline(time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != r.ID {
		t.Errorf("offline ids = %v", ids)
	}
	got, _ = s.GetRunner(r.ID)
	if got.Status != RunnerOffline {
		t.Error("runner not offline")
	}

	if err := s.UpdateRunnerMeta(r.ID, []string{"gpu"}, []string{"docker"}, "arm64"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetRunner(r.ID)
	if got.Arch != "arm64" || len(got.Labels) != 1 || got.Labels[0] != "gpu" {
		t.Errorf("meta not updated: %+v", got)
	}
	if err := s.UpdateRunnerAPIKey(r.ID, "newhash"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRunnerByAPIKeyHash("newhash"); err != nil {
		t.Error("new key lookup failed")
	}
	runners, err := s.ListRunners()
	if err != nil || len(runners) != 1 {
		t.Fatalf("list runners: %v %d", err, len(runners))
	}
	if err := s.DeleteRunner(r.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRecipesAndPipelines(t *testing.T) {
	s := newTestStore(t)
	rec, err := s.CreateRecipe("lfs", "1.0.0", "LFS build", "x86_64", "name='x'", "u1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRecipeByNameVersion("lfs", "1.0.0")
	if err != nil || got.ID != rec.ID {
		t.Fatalf("get recipe: %v", err)
	}
	if _, err := s.CreateRecipe("lfs", "1.0.0", "", "", "", ""); err == nil {
		t.Error("duplicate name/version should fail")
	}
	// Independent versions
	if _, err := s.CreateRecipe("lfs", "1.0.1", "", "", "", ""); err != nil {
		t.Errorf("second version should insert: %v", err)
	}
	recipes, err := s.ListRecipes()
	if err != nil || len(recipes) != 2 {
		t.Fatalf("list recipes: %v %d", err, len(recipes))
	}

	p, err := s.CreatePipeline(PipelineInput{
		Name: "nightly", RecipeID: rec.ID, RunnerLabels: []string{"linux"},
		OCIImage: "alpine:3.20", Env: map[string]string{"A": "1"}, Cron: "0 2 * * *",
		GitProvider: "github", WebhookSecret: "secret123", BranchFilter: "main",
		Attachments: []string{"att1"}, Artifacts: []string{"out/*.tar.gz"},
		TimeoutSeconds: 3600, CreatedBy: "u1",
	})
	if err != nil {
		t.Fatal(err)
	}
	gotP, err := s.GetPipeline(p.ID)
	if err != nil || gotP.Name != "nightly" {
		t.Fatalf("get pipeline: %v", err)
	}
	if gotP.Env["A"] != "1" || gotP.RunnerLabels[0] != "linux" {
		t.Errorf("json fields lost: %+v", gotP)
	}
	if gotP.TimeoutSeconds != 3600 || len(gotP.Artifacts) != 1 {
		t.Errorf("artifacts/timeout lost: %+v", gotP)
	}
	bySecret, err := s.GetPipelineByWebhookSecret("secret123")
	if err != nil || bySecret.ID != p.ID {
		t.Errorf("get by webhook secret: %v", err)
	}
	cronPipes, err := s.ListPipelinesByCron()
	if err != nil || len(cronPipes) != 1 {
		t.Errorf("cron pipelines: %v %d", err, len(cronPipes))
	}
	if err := s.DeletePipeline(p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLeaseJobConcurrency(t *testing.T) {
	s := newTestStore(t)
	rec, _ := s.CreateRecipe("r", "1", "", "", "", "")
	// Job from a pipeline requiring label "linux"
	p, _ := s.CreatePipeline(PipelineInput{
		Name: "p", RecipeID: rec.ID, RunnerLabels: []string{"linux"}, OCIImage: "alpine",
	})
	if _, err := s.CreateJob(p.ID, rec.ID, "1", "u", nil, nil); err != nil {
		t.Fatal(err)
	}

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		got []*Job
	)
	// Two runners concurrently try to lease the single job; exactly one
	// must win regardless of label.
	runners := []struct {
		name   string
		labels []string
	}{
		{"r1", []string{"linux", "x86_64"}},
		{"r2", []string{"linux"}},
	}
	for _, rn := range runners {
		r, err := s.CreateRunner(rn.name, "key-"+rn.name, rn.labels, nil, "amd64")
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func(id string, labels []string) {
			defer wg.Done()
			j, err := s.LeaseJob(id, "amd64", labels, time.Minute)
			if err != nil {
				t.Errorf("lease: %v", err)
				return
			}
			if j != nil {
				mu.Lock()
				got = append(got, j)
				mu.Unlock()
			}
		}(r.ID, rn.labels)
	}
	wg.Wait()
	if len(got) != 1 {
		t.Fatalf("leased %d jobs, want exactly 1", len(got))
	}
	if got[0].Status != JobAssigned || got[0].RunnerID == "" {
		t.Errorf("bad leased job: %+v", got[0])
	}

	// A runner without the required label must not get a job.
	other, _ := s.CreateRunner("r3", "key-r3", []string{"windows"}, nil, "amd64")
	j, err := s.LeaseJob(other.ID, "amd64", []string{"windows"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil {
		t.Error("unlabeled runner leased a linux job")
	}
}

func TestJobLifecycle(t *testing.T) {
	s := newTestStore(t)
	rec, _ := s.CreateRecipe("r", "1", "", "", "", "")
	j, err := s.CreateJob("", rec.ID, "1", "u", map[string]string{"K": "V"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != JobQueued {
		t.Errorf("new job status = %q", j.Status)
	}
	if j.Params["K"] != "V" {
		t.Error("params lost")
	}
	if err := s.StartJob(j.ID, "runner1"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetJob(j.ID)
	if got.Status != JobPreparing || got.StartedAt == nil {
		t.Errorf("start not applied: %+v", got)
	}
	if err := s.UpdateJobStatus(j.ID, JobRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishJob(j.ID, JobSuccess, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetJob(j.ID)
	if got.Status != JobSuccess || got.FinishedAt == nil {
		t.Errorf("finish not applied: %+v", got)
	}
	// Terminal jobs cannot be cancelled.
	if err := s.CancelJob(j.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetJob(j.ID)
	if got.Status != JobSuccess {
		t.Error("terminal job was modified")
	}

	// Lease recovery: an assigned job with an expired lease is flagged lost.
	j2, _ := s.CreateJob("", rec.ID, "1", "u", nil, nil)
	if _, err := s.LeaseJob("runner1", "amd64", nil, -time.Minute); err != nil {
		t.Fatal(err)
	}
	ids, err := s.RecoverLostJobs(time.Now(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != j2.ID {
		t.Errorf("recovered = %v", ids)
	}
	got, _ = s.GetJob(j2.ID)
	if got.Status != JobLost {
		t.Errorf("lost job status = %q", got.Status)
	}

	counts, err := s.CountJobsByStatus()
	if err != nil {
		t.Fatal(err)
	}
	if counts[JobSuccess] != 1 || counts[JobLost] != 1 {
		t.Errorf("counts = %v", counts)
	}

	jobs, err := s.ListJobs(JobFilter{})
	if err != nil || len(jobs) != 2 {
		t.Fatalf("list jobs: %v %d", err, len(jobs))
	}
	jobs, err = s.ListJobs(JobFilter{Status: JobLost})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("filter jobs: %v %d", err, len(jobs))
	}
}

func TestLogsAndArtifacts(t *testing.T) {
	s := newTestStore(t)
	rec, _ := s.CreateRecipe("r", "1", "", "", "", "")
	j, _ := s.CreateJob("", rec.ID, "1", "u", nil, nil)

	batch := []*JobLog{
		{JobID: j.ID, Seq: 1, TS: time.Now(), Level: "info", Stage: "prepare", Line: "hello"},
		{JobID: j.ID, Seq: 2, TS: time.Now(), Level: "info", Stage: "build", Line: "world"},
		{JobID: j.ID, Seq: 3, TS: time.Now(), Level: "error", Stage: "build", Line: "boom"},
	}
	if err := s.AppendLogs(batch); err != nil {
		t.Fatal(err)
	}
	logs, err := s.GetLogs(j.ID, 0, 10)
	if err != nil || len(logs) != 3 {
		t.Fatalf("get logs: %v %d", err, len(logs))
	}
	if logs[2].Stage != "build" || logs[2].Level != "error" {
		t.Errorf("log fields lost: %+v", logs[2])
	}
	logs, err = s.GetLogs(j.ID, 1, 10)
	if err != nil || len(logs) != 2 || logs[0].Seq != 2 {
		t.Fatalf("incremental logs: %v %+v", err, logs)
	}
	maxSeq, err := s.MaxLogSeq(j.ID)
	if err != nil || maxSeq != 3 {
		t.Errorf("max seq = %d, %v", maxSeq, err)
	}
	// Duplicate seq must violate the unique index.
	if err := s.AppendLogs([]*JobLog{{JobID: j.ID, Seq: 3, TS: time.Now(), Line: "dup"}}); err == nil {
		t.Error("duplicate seq accepted")
	}

	a, err := s.CreateArtifact(j.ID, "out/bzImage", "jobs/x/bzImage", "abc", 1024)
	if err != nil {
		t.Fatal(err)
	}
	arts, err := s.ListArtifacts(j.ID)
	if err != nil || len(arts) != 1 || arts[0].Path != "out/bzImage" {
		t.Fatalf("list artifacts: %v %+v", err, arts)
	}
	got, err := s.GetArtifact(a.ID)
	if err != nil || got.Size != 1024 {
		t.Fatalf("get artifact: %v", err)
	}
	// Expiry cleanup
	if _, err := s.DBCleanupArtifacts(t, a); err != nil {
		t.Fatal(err)
	}
}

// DBCleanupArtifacts manipulates created_at to test retention cleanup.
func (s *Store) DBCleanupArtifacts(t *testing.T, a *Artifact) ([]string, error) {
	t.Helper()
	past := time.Now().Add(-48 * time.Hour).Format(timeRFC3339Nano)
	if _, err := s.DB.Exec(`UPDATE job_artifacts SET created_at = ? WHERE id = ?`, past, a.ID); err != nil {
		return nil, err
	}
	keys, err := s.DeleteExpiredArtifacts(time.Now().Add(-24 * time.Hour))
	if err != nil {
		return nil, err
	}
	if len(keys) != 1 || keys[0] != a.StorageKey {
		t.Fatalf("expired keys = %v", keys)
	}
	arts, err := s.ListArtifacts(a.JobID)
	if err != nil {
		return nil, err
	}
	if len(arts) != 0 {
		t.Fatalf("artifacts left = %d", len(arts))
	}
	return keys, nil
}

func TestWebhookDedupAndSettings(t *testing.T) {
	s := newTestStore(t)
	ok, err := s.ClaimWebhookEvent("gh:delivery-1", "github")
	if err != nil || !ok {
		t.Fatalf("first claim: %v %v", ok, err)
	}
	ok, err = s.ClaimWebhookEvent("gh:delivery-1", "github")
	if err != nil || ok {
		t.Fatalf("duplicate claim: %v %v", ok, err)
	}

	if _, err := s.GetSetting("admin_initialized"); err != ErrNotFound {
		t.Errorf("missing setting err = %v", err)
	}
	if err := s.SetSetting("admin_initialized", "false"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("admin_initialized", "true"); err != nil {
		t.Fatal(err)
	}
	v, err := s.GetSetting("admin_initialized")
	if err != nil || v != "true" {
		t.Errorf("setting = %q, %v", v, err)
	}
}

func TestRebind(t *testing.T) {
	q := `SELECT * FROM t WHERE a = ? AND b = '?' AND c = ? AND d = "?"`
	want := `SELECT * FROM t WHERE a = $1 AND b = '?' AND c = $2 AND d = "?"`
	if got := Rebind(q); got != want {
		t.Errorf("rebind:\n got %q\nwant %q", got, want)
	}
	q2 := `INSERT INTO x VALUES ('it''s ?', ?)`
	want2 := `INSERT INTO x VALUES ('it''s ?', $1)`
	if got := Rebind(q2); got != want2 {
		t.Errorf("rebind escaped:\n got %q\nwant %q", got, want2)
	}
}
