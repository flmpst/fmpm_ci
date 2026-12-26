// Package scheduler runs control-plane background work: cron-triggered
// pipelines, runner offline detection with lost-job recovery, and periodic
// cleanup of expired sessions/tokens/webhook events.
package scheduler

import (
	"log/slog"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"forgeci/internal/config"
	"forgeci/internal/db"
)

// Scheduler coordinates background jobs for the control server.
type Scheduler struct {
	store      *db.Store
	cfg        *config.Server
	log        *slog.Logger
	enqueue    func(*db.Pipeline) error
	runnerLost func(string)

	cron     *cron.Cron
	mu       sync.Mutex
	entries  map[string]cron.EntryID
	cronSpec map[string]string
	stop     chan struct{}
	done     chan struct{}
	started  bool
}

// New creates a scheduler. enqueue starts a job for a cron-triggered
// pipeline; runnerLost is called for each runner detected offline.
func New(store *db.Store, cfg *config.Server, logger *slog.Logger,
	enqueue func(*db.Pipeline) error, runnerLost func(string)) *Scheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{
		store: store, cfg: cfg, log: logger,
		enqueue: enqueue, runnerLost: runnerLost,
		cron:     cron.New(cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger))),
		entries:  map[string]cron.EntryID{},
		cronSpec: map[string]string{},
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins cron scheduling and the background sweep loop.
func (s *Scheduler) Start() {
	if s.started {
		return
	}
	s.started = true
	s.refreshCron()
	s.cron.Start()
	go s.loop()
}

func (s *Scheduler) Stop() {
	if !s.started {
		return
	}
	s.started = false
	close(s.stop)
	<-s.done
	ctx := s.cron.Stop()
	<-ctx.Done()
}

func (s *Scheduler) loop() {
	defer close(s.done)
	poll := time.Duration(s.cfg.Scheduler.QueuePollSeconds) * time.Second
	if poll < 500*time.Millisecond {
		poll = 500 * time.Millisecond
	}
	sweep := time.NewTicker(poll)
	defer sweep.Stop()
	refresh := time.NewTicker(time.Minute)
	defer refresh.Stop()
	cleanup := time.NewTicker(10 * time.Minute)
	defer cleanup.Stop()
	s.tick()
	for {
		select {
		case <-s.stop:
			return
		case <-sweep.C:
			s.tick()
		case <-refresh.C:
			s.refreshCron()
		case <-cleanup.C:
			s.cleanup()
		}
	}
}

// tick performs one reconciliation pass.
func (s *Scheduler) tick() {
	now := time.Now().UTC()
	offlineAfter := s.cfg.RunnerOfflineAfter()
	lost, err := s.store.MarkRunnersOffline(now.Add(-offlineAfter))
	if err != nil {
		s.log.Error("runner offline sweep failed", "err", err)
	}
	for _, id := range lost {
		s.log.Warn("runner went offline", "runner", id)
		if s.runnerLost != nil {
			s.runnerLost(id)
		}
	}
	recovered, err := s.store.RecoverLostJobs(now, 3)
	if err != nil {
		s.log.Error("lost job recovery failed", "err", err)
	}
	for _, id := range recovered {
		s.log.Warn("job lease expired; requeued", "job", id)
	}
}

func (s *Scheduler) cleanup() {
	now := time.Now().UTC()
	if err := s.store.DeleteExpiredSessions(now); err != nil {
		s.log.Warn("session cleanup failed", "err", err)
	}
	if err := s.store.DeleteExpiredPairTokens(now); err != nil {
		s.log.Warn("pair token cleanup failed", "err", err)
	}
	if err := s.store.PurgeWebhookEvents(now.AddDate(0, 0, -30)); err != nil {
		s.log.Warn("webhook event cleanup failed", "err", err)
	}
}

// refreshCron reconciles the cron schedule with the pipelines table.
func (s *Scheduler) refreshCron() {
	pipelines, err := s.store.ListPipelinesByCron()
	if err != nil {
		s.log.Error("load cron pipelines failed", "err", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := map[string]bool{}
	for _, p := range pipelines {
		seen[p.ID] = true
		if oldID, ok := s.entries[p.ID]; ok {
			if s.cronSpec[p.ID] == p.Cron {
				continue
			}
			s.cron.Remove(oldID)
			delete(s.entries, p.ID)
			delete(s.cronSpec, p.ID)
		}
		p := p
		id, err := s.cron.AddFunc(p.Cron, func() {
			if err := s.enqueue(p); err != nil {
				s.log.Error("cron trigger failed", "pipeline", p.Name, "err", err)
				return
			}
			s.log.Info("cron triggered pipeline", "pipeline", p.Name)
		})
		if err != nil {
			s.log.Error("invalid cron for pipeline", "pipeline", p.Name, "cron", p.Cron, "err", err)
			continue
		}
		s.entries[p.ID] = id
		s.cronSpec[p.ID] = p.Cron
	}
	for id, entry := range s.entries {
		if !seen[id] {
			s.cron.Remove(entry)
			delete(s.entries, id)
			delete(s.cronSpec, id)
		}
	}
}

// EnqueueNow lets tests and API callers trigger a pipeline immediately.
func (s *Scheduler) EnqueueNow(p *db.Pipeline) error {
	if s.enqueue == nil {
		return nil
	}
	return s.enqueue(p)
}

// WaitReady is a test helper: it refreshes cron entries synchronously.
func (s *Scheduler) WaitReady() { s.refreshCron() }

// CronEntries reports the number of registered cron entries (tests/UI).
func (s *Scheduler) CronEntries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}
