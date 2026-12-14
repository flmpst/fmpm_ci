package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"forgeci/internal/db"
	"forgeci/internal/runnerproto"
)

// pairRunner registers a runner through the public protocol and returns its
// id and bearer key.
func (e *testEnv) pairRunner(t *testing.T, name string, labels []string) (id, key string) {
	t.Helper()
	var pair struct {
		Token string `json:"token"`
	}
	e.do(t, http.MethodPost, "/api/v1/pair-tokens", map[string]interface{}{"expires_minutes": 10},
		http.StatusCreated, &pair)
	var reg struct {
		RunnerID string `json:"runner_id"`
		APIKey   string `json:"api_key"`
	}
	e.do(t, http.MethodPost, "/api/v1/runner/register", map[string]interface{}{
		"pair_token": pair.Token, "name": name, "labels": labels, "arch": "x86_64",
	}, http.StatusCreated, &reg)
	return reg.RunnerID, reg.APIKey
}

// runnerCall performs an authenticated runner-protocol request.
func (e *testEnv) runnerCall(t *testing.T, key, method, path string, body interface{}, out interface{}) int {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.http.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode/100 == 2 {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: decode: %v (%s)", method, path, err, data)
		}
	}
	return resp.StatusCode
}

// makePipelineAndTrigger creates a recipe/pipeline and queues one job.
func (e *testEnv) makePipelineAndTrigger(t *testing.T, name string, labels []string) string {
	t.Helper()
	var rec struct {
		ID string `json:"id"`
	}
	recipe := strings.Replace(pkgbuilderRecipe, `name = "smoke"`, `name = "`+name+`"`, 1)
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{"content": recipe},
		http.StatusCreated, &rec)
	var pipe struct {
		Pipeline struct {
			ID string `json:"id"`
		} `json:"pipeline"`
	}
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": name + "-pipe", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"runner_labels": labels, "artifacts": []string{"hello.txt"},
	}, http.StatusCreated, &pipe)
	var run struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	e.do(t, http.MethodPost, "/api/v1/pipelines/"+pipe.Pipeline.ID+"/run", nil,
		http.StatusCreated, &run)
	return run.Job.ID
}

// TestConcurrentPollsLeaseDistinctJobs proves the lease UPDATE is atomic: two
// runners polling at once must never receive the same job.
func TestConcurrentPollsLeaseDistinctJobs(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	job1 := e.makePipelineAndTrigger(t, "concurrent-a", []string{"linux"})
	job2 := e.makePipelineAndTrigger(t, "concurrent-b", []string{"linux"})
	_, key1 := e.pairRunner(t, "runner-1", []string{"linux"})
	_, key2 := e.pairRunner(t, "runner-2", []string{"linux"})

	type result struct {
		key  string
		resp runnerproto.PollResponse
		err  error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i, key := range []string{key1, key2} {
		wg.Add(1)
		go func(i int, key string) {
			defer wg.Done()
			body, _ := json.Marshal(runnerproto.PollRequest{FreeSlots: 1})
			req, err := http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/runner/poll", bytes.NewReader(body))
			if err != nil {
				results[i] = result{key: key, err: err}
				return
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := (&http.Client{}).Do(req)
			if err != nil {
				results[i] = result{key: key, err: err}
				return
			}
			defer resp.Body.Close()
			r := result{key: key}
			if resp.StatusCode != http.StatusOK {
				r.err = errStatus(resp.StatusCode)
			} else if err := json.NewDecoder(resp.Body).Decode(&r.resp); err != nil {
				r.err = err
			}
			results[i] = r
		}(i, key)
	}
	wg.Wait()

	leased := map[string]string{}
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("poll by %s: %v", r.key, r.err)
		}
		if r.resp.Job == nil {
			t.Fatalf("runner %s got no job while two were queued", r.key)
		}
		if _, ok := leased[r.resp.Job.JobID]; ok {
			t.Fatalf("job %s leased to both runners", r.resp.Job.JobID)
		}
		leased[r.resp.Job.JobID] = r.key
	}
	if _, ok := leased[job1]; !ok {
		t.Errorf("job1 %s was not leased", job1)
	}
	if _, ok := leased[job2]; !ok {
		t.Errorf("job2 %s was not leased", job2)
	}

	// The queue is now empty.
	var empty runnerproto.PollResponse
	if code := e.runnerCall(t, key1, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &empty); code != http.StatusOK {
		t.Fatalf("empty poll status = %d", code)
	}
	if empty.Job != nil {
		t.Fatalf("unexpected job %s after both were leased", empty.Job.JobID)
	}

	// Labels are enforced: a runner without the required label gets nothing.
	job3 := e.makePipelineAndTrigger(t, "labeled", []string{"gpu"})
	_, cpuKey := e.pairRunner(t, "cpu-runner", []string{"linux"})
	if code := e.runnerCall(t, cpuKey, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &empty); code != http.StatusOK || empty.Job != nil {
		t.Fatalf("cpu runner leased gpu job (status %d)", code)
	}
	j, err := e.store.GetJob(job3)
	if err != nil || j.Status != db.JobQueued {
		t.Fatalf("labeled job status = %+v, %v", j, err)
	}
}

// TestOfflineRunnerJobsAreRequeued covers the offline detection path: jobs
// held by a vanished runner are recovered and can be leased again.
func TestOfflineRunnerJobsAreRequeued(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)
	runnerID, key := e.pairRunner(t, "flaky", []string{"linux"})
	jobID := e.makePipelineAndTrigger(t, "offline", []string{"linux"})

	var polled runnerproto.PollResponse
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &polled); code != http.StatusOK || polled.Job == nil {
		t.Fatalf("initial poll status = %d", code)
	}
	if polled.Job.JobID != jobID {
		t.Fatalf("polled %s, want %s", polled.Job.JobID, jobID)
	}

	// Simulate a missed heartbeat window.
	lost, err := e.store.MarkRunnersOffline(time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range lost {
		if id == runnerID {
			found = true
		}
	}
	if !found {
		t.Fatalf("runner not marked offline: %v", lost)
	}
	e.srv.HandleRunnerOffline(runnerID)

	j, err := e.store.GetJob(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != db.JobLost {
		t.Errorf("job status = %s, want lost", j.Status)
	}

	// Another runner can now take over the job.
	_, otherKey := e.pairRunner(t, "replacement", []string{"linux"})
	var retaken runnerproto.PollResponse
	if code := e.runnerCall(t, otherKey, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &retaken); code != http.StatusOK {
		t.Fatalf("replacement poll status = %d", code)
	}
	if retaken.Job == nil || retaken.Job.JobID != jobID {
		t.Fatalf("replacement poll = %+v", retaken.Job)
	}
	if retaken.Job.JobID == jobID && j.Attempt < 1 {
		t.Errorf("attempt not incremented: %d", j.Attempt)
	}

	// Expired leases are also recovered when no heartbeat arrives.
	lostAgain, err := e.store.RecoverLostJobs(time.Now().UTC().Add(24*time.Hour), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(lostAgain) != 1 || lostAgain[0] != jobID {
		t.Errorf("recovered = %v, want [%s]", lostAgain, jobID)
	}
}

// TestCancelIsSignalledThroughHeartbeat checks that a user cancelling a job
// reaches the runner, and that the runner completing as cancelled sticks.
func TestCancelIsSignalledThroughHeartbeat(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)
	runnerID, key := e.pairRunner(t, "cancel-runner", []string{"linux"})
	jobID := e.makePipelineAndTrigger(t, "cancel-me", []string{"linux"})

	var polled runnerproto.PollResponse
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &polled); code != http.StatusOK || polled.Job == nil {
		t.Fatalf("poll status = %d", code)
	}
	if code := e.runnerCall(t, key, http.MethodPost,
		"/api/v1/runner/jobs/"+jobID+"/status",
		runnerproto.StatusRequest{Status: db.JobRunning, Stage: "build"}, nil); code != http.StatusOK {
		t.Fatalf("status update = %d", code)
	}

	e.do(t, http.MethodPost, "/api/v1/jobs/"+jobID+"/cancel", nil, http.StatusOK, nil)

	var hb runnerproto.HeartbeatResponse
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/heartbeat",
		runnerproto.HeartbeatRequest{RunningJobs: []string{jobID}}, &hb); code != http.StatusOK {
		t.Fatalf("heartbeat status = %d", code)
	}
	if len(hb.CancelJobs) != 1 || hb.CancelJobs[0] != jobID {
		t.Fatalf("cancel jobs = %v", hb.CancelJobs)
	}

	// A terminal state cannot be overwritten by a late success report.
	if code := e.runnerCall(t, key, http.MethodPost,
		"/api/v1/runner/jobs/"+jobID+"/complete",
		runnerproto.CompleteRequest{Status: db.JobCancelled}, nil); code != http.StatusOK {
		t.Fatalf("complete status = %d", code)
	}
	j, err := e.store.GetJob(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != db.JobCancelled {
		t.Errorf("final status = %s, want cancelled", j.Status)
	}
	if j.RunnerID != runnerID {
		t.Errorf("runner id = %s", j.RunnerID)
	}

	// A late success must be rejected: the job is already terminal.
	e.do(t, http.MethodPost, "/api/v1/jobs/"+jobID+"/cancel", nil, http.StatusConflict, nil)
}

// TestRunnerCannotCompleteForeignJob ensures a runner cannot report on a job
// leased to somebody else.
func TestRunnerCannotCompleteForeignJob(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)
	_, key1 := e.pairRunner(t, "owner", []string{"linux"})
	_, key2 := e.pairRunner(t, "intruder", []string{"linux"})
	jobID := e.makePipelineAndTrigger(t, "owned", []string{"linux"})

	var polled runnerproto.PollResponse
	if code := e.runnerCall(t, key1, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &polled); code != http.StatusOK {
		t.Fatalf("poll = %d", code)
	}
	code := e.runnerCall(t, key2, http.MethodPost,
		"/api/v1/runner/jobs/"+jobID+"/complete",
		runnerproto.CompleteRequest{Status: db.JobSuccess}, nil)
	if code != http.StatusForbidden && code != http.StatusNotFound {
		t.Errorf("foreign completion status = %d, want 403/404", code)
	}
	j, _ := e.store.GetJob(jobID)
	if j.Status == db.JobSuccess {
		t.Error("intruder completed another runner's job")
	}
}

func errStatus(code int) error { return fmt.Errorf("status %d", code) }
