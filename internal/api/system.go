package api

import (
	"forgeci/internal/db"
	"forgeci/internal/runnerproto"
)

// TriggerPipeline queues a build without a browser session. Used by the
// scheduler for cron triggers. The synthetic user id is recorded on the job.
func (s *Server) TriggerPipeline(p *db.Pipeline, trigger string) (*db.Job, error) {
	if trigger == "" {
		trigger = "cron"
	}
	params := map[string]string{"trigger": trigger}
	return s.createJobFromPipeline(p, "system", params, nil)
}

// HandleRunnerOffline is called by the scheduler when a runner misses its
// heartbeats. Its non-terminal jobs are requeued so another runner can pick
// them up; the lease sweep provides a second safety net.
func (s *Server) HandleRunnerOffline(runnerID string) {
	ids, err := s.store.RequeueRunnerJobs(runnerID, "runner went offline; job requeued")
	if err != nil {
		s.log.Error("requeue offline runner jobs failed", "runner", runnerID, "err", err)
		return
	}
	for _, id := range ids {
		_ = s.appendRunnerLog(id, runnerproto.LogLine{
			Level: "warn", Stage: "lost", Line: "runner went offline; job requeued",
		})
	}
	if len(ids) > 0 {
		s.log.Warn("requeued jobs from offline runner", "runner", runnerID, "jobs", len(ids))
	}
}
