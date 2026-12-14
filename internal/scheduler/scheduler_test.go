package scheduler

import (
	"path/filepath"
	"testing"
	"time"

	"forgeci/internal/config"
	"forgeci/internal/db"
)

func newStore(t *testing.T) *db.Store {
	t.Helper()
	d, err := db.Open("sqlite", filepath.Join(t.TempDir(), "scheduler.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return db.NewStore(d)
}

func testConfig() *config.Server {
	cfg, err := config.LoadServer("")
	if err != nil {
		panic(err)
	}
	cfg.Scheduler.QueuePollSeconds = 1
	return cfg
}

func TestTickMarksRunnerOffline(t *testing.T) {
	store := newStore(t)
	run, err := store.CreateRunner("r1", "hash", []string{"linux"}, nil, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an online runner whose heartbeat is older than the offline
	// window.
	if err := store.UpdateRunnerHeartbeat(run.ID, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var lostID string
	s := New(store, testConfig(), nil, nil, func(id string) { lostID = id })
	s.tick()
	if lostID != run.ID {
		t.Errorf("runnerLost id = %q, want %q", lostID, run.ID)
	}
	got, _ := store.GetRunner(run.ID)
	if got.Status != db.RunnerOffline {
		t.Errorf("status = %q, want offline", got.Status)
	}
}

func TestCronRegistration(t *testing.T) {
	store := newStore(t)
	rec, _ := store.CreateRecipe("r", "1", "", "", "", "")
	if _, err := store.CreatePipeline(db.PipelineInput{
		Name: "nightly", RecipeID: rec.ID, Cron: "0 2 * * *",
	}); err != nil {
		t.Fatal(err)
	}
	s := New(store, testConfig(), nil, func(p *db.Pipeline) error { return nil }, nil)
	s.WaitReady()
	if n := s.CronEntries(); n != 1 {
		t.Fatalf("cron entries = %d, want 1", n)
	}
	// Invalid cron must be skipped without panicking.
	if _, err := store.CreatePipeline(db.PipelineInput{
		Name: "bad", RecipeID: rec.ID, Cron: "not a cron",
	}); err != nil {
		t.Fatal(err)
	}
	s.WaitReady()
	if n := s.CronEntries(); n != 1 {
		t.Errorf("invalid cron should be skipped, entries = %d", n)
	}
}

func TestCleanupExpired(t *testing.T) {
	store := newStore(t)
	u, _ := store.CreateUser("u", "h", db.RoleAdmin, db.AuthProviderBuiltin, "")
	_ = store.CreateSession("expired", u.ID, time.Now().Add(-time.Hour))
	_ = store.CreateSession("live", u.ID, time.Now().Add(time.Hour))
	pt, _ := store.CreatePairToken("pt", "hash-expired", "", u.ID, time.Now().Add(-time.Hour))
	_ = pt
	// Expired webhook event.
	d, _ := store.ClaimWebhookEvent("old-event", "github")
	if !d {
		t.Fatal("claim failed")
	}
	s := New(store, testConfig(), nil, nil, nil)
	// Move the event's timestamp into the past directly.
	if _, err := store.DB.Exec(`UPDATE webhook_events SET received_at = ? WHERE dedup_key = ?`,
		time.Now().AddDate(0, 0, -40).Format(time.RFC3339Nano), "old-event"); err != nil {
		t.Fatal(err)
	}
	s.cleanup()
	if _, err := store.GetSession("expired"); err != db.ErrNotFound {
		t.Error("expired session survived cleanu p")
	}
	if _, err := store.GetSession("live"); err != nil {
		t.Error("live session was removed")
	}
	if _, err := store.GetPairTokenByHash("hash-expired"); err != db.ErrNotFound {
		t.Error("expired pair token survived cleanup")
	}
	if dup, _ := store.ClaimWebhookEvent("old-event", "github"); !dup {
		t.Error("old webhook event should have been purged")
	}
}
