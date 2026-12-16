package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgeci/internal/config"
	"forgeci/internal/db"
	"forgeci/internal/runnerproto"
	"forgeci/internal/storage"
)

type testEnv struct {
	srv    *Server
	store  *db.Store
	http   *httptest.Server
	client *http.Client
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	cfg, err := config.LoadServer("")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg.DataDir = dir
	cfg.Artifacts.LocalDir = filepath.Join(dir, "artifacts")
	cfg.Artifacts.Remote = nil
	database, err := db.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	store := db.NewStore(database)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := New(cfg, store, storage.NewMemory(), nil, logger)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	return &testEnv{srv: srv, store: store, http: hs, client: &http.Client{Jar: jar}}
}

func (e *testEnv) do(t *testing.T, method, path string, body interface{}, wantStatus int, out interface{}) {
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
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s: status = %d, want %d: %s", method, path, resp.StatusCode, wantStatus, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: decode: %v (%s)", method, path, err, data)
		}
	}
}

func (e *testEnv) setupAndLogin(t *testing.T) {
	t.Helper()
	e.do(t, http.MethodPost, "/api/v1/setup", map[string]string{
		"username": "admin", "password": "CorrectHorseBattery9!",
	}, http.StatusCreated, nil)
	e.do(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin", "password": "CorrectHorseBattery9!",
	}, http.StatusOK, nil)
}

const pkgbuilderRecipe = `
[package]
name = "smoke"
version = "1.0"
description = "smoke test package"
arch = "x86_64"

[depends]
build = ["gcc"]
run = []

[build]
system = "custom"
compile = "echo hello > /workspace/hello.txt"
`

func TestSetupFlowAndAuthGate(t *testing.T) {
	e := newTestEnv(t)

	// Everything except health/setup/auth-config requires initialization.
	e.do(t, http.MethodGet, "/api/v1/jobs", nil, http.StatusPreconditionRequired, nil)
	e.do(t, http.MethodGet, "/api/v1/health", nil, http.StatusOK, nil)

	var status struct {
		Initialized bool `json:"initialized"`
	}
	e.do(t, http.MethodGet, "/api/v1/setup/status", nil, http.StatusOK, &status)
	if status.Initialized {
		t.Fatal("fresh database reported initialized")
	}

	// Weak password is rejected.
	e.do(t, http.MethodPost, "/api/v1/setup", map[string]string{
		"username": "admin", "password": "short",
	}, http.StatusUnprocessableEntity, nil)

	e.setupAndLogin(t)
	e.do(t, http.MethodPost, "/api/v1/setup", map[string]string{
		"username": "admin2", "password": "CorrectHorseBattery9!",
	}, http.StatusConflict, nil)

	var me struct {
		User struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
	}
	e.do(t, http.MethodGet, "/api/v1/auth/me", nil, http.StatusOK, &me)
	if me.User.Username != "admin" || me.User.Role != db.RoleAdmin {
		t.Fatalf("me = %+v", me.User)
	}

	// Wrong password and unauthenticated access.
	e.do(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin", "password": "wrong-password",
	}, http.StatusUnauthorized, nil)
	noAuth := &http.Client{}
	resp, err := noAuth.Get(e.http.URL + "/api/v1/jobs")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated jobs status = %d", resp.StatusCode)
	}
}

func TestRecipeCRUDAndValidation(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	var val struct {
		Validation struct {
			Valid  bool     `json:"valid"`
			Errors []string `json:"errors"`
		} `json:"validation"`
	}
	e.do(t, http.MethodPost, "/api/v1/recipes/validate",
		map[string]string{"content": pkgbuilderRecipe}, http.StatusOK, &val)
	if !val.Validation.Valid {
		t.Fatalf("valid recipe rejected: %v", val.Validation.Errors)
	}

	// Legacy/incorrect schema (top-level name/version) is rejected.
	e.do(t, http.MethodPost, "/api/v1/recipes/validate",
		map[string]string{"content": "name = \"legacy\"\nversion = \"1\"\n"}, http.StatusOK, &val)
	if val.Validation.Valid {
		t.Fatal("legacy schema accepted")
	}

	// Invalid recipe is rejected with structured details.
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{
		"content": "[package]\nname = \"x\"\nversion = \"1\"\n[build]\nsystem = \"bogus\"\n",
	}, http.StatusUnprocessableEntity, nil)

	var created struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Version string `json:"version"`
		Arch    string `json:"arch"`
	}
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{
		"content": pkgbuilderRecipe,
	}, http.StatusCreated, &created)
	if created.Name != "smoke" || created.Version != "1.0" || created.Arch != "x86_64" || created.ID == "" {
		t.Fatalf("created recipe = %+v", created)
	}

	// Duplicate name+version conflicts.
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{
		"content": pkgbuilderRecipe,
	}, http.StatusConflict, nil)

	// Name/version are immutable.
	e.do(t, http.MethodPut, "/api/v1/recipes/"+created.ID, map[string]string{
		"content": strings.Replace(pkgbuilderRecipe, `version = "1.0"`, `version = "2.0"`, 1),
	}, http.StatusBadRequest, nil)

	// Editing keeps the recipe ID so pipelines referencing it stay valid.
	var updated struct {
		ID          string `json:"id"`
		Description string `json:"description"`
		Content     string `json:"content"`
	}
	e.do(t, http.MethodPut, "/api/v1/recipes/"+created.ID, map[string]string{
		"content": strings.Replace(pkgbuilderRecipe,
			`description = "smoke test package"`, `description = "edited package"`, 1),
	}, http.StatusOK, &updated)
	if updated.ID != created.ID || updated.Description != "edited package" {
		t.Fatalf("recipe update changed identity: %+v", updated)
	}

	var list struct {
		Recipes []map[string]interface{} `json:"recipes"`
	}
	e.do(t, http.MethodGet, "/api/v1/recipes", nil, http.StatusOK, &list)
	if len(list.Recipes) != 1 {
		t.Errorf("recipe count = %d", len(list.Recipes))
	}
}

func TestPipelineDepsValidationAndJobSnapshot(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	var rec struct {
		ID string `json:"id"`
	}
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{"content": pkgbuilderRecipe},
		http.StatusCreated, &rec)

	// auto mode needs network access to reach package repositories.
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "deps-auto", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"deps_install": "auto",
	}, http.StatusUnprocessableEntity, nil)
	// command mode needs the command itself.
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "deps-command", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"deps_install": "command",
	}, http.StatusUnprocessableEntity, nil)
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "deps-unknown", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"deps_install": "apt",
	}, http.StatusUnprocessableEntity, nil)

	const depCmd = "apk add --no-cache gcc"
	var pipe struct {
		Pipeline struct {
			ID          string `json:"id"`
			Network     bool   `json:"network"`
			DepsInstall string `json:"deps_install"`
			DepsCommand string `json:"deps_command"`
		} `json:"pipeline"`
	}
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "deps-ok", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"network": true, "deps_install": "command", "deps_command": depCmd,
	}, http.StatusCreated, &pipe)
	if !pipe.Pipeline.Network || pipe.Pipeline.DepsInstall != "command" || pipe.Pipeline.DepsCommand != depCmd {
		t.Fatalf("pipeline deps fields = %+v", pipe.Pipeline)
	}

	var run struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	e.do(t, http.MethodPost, "/api/v1/pipelines/"+pipe.Pipeline.ID+"/run", nil,
		http.StatusCreated, &run)

	// Editing the pipeline afterwards must not change the queued job: the
	// dependency policy is snapshotted at trigger time.
	e.do(t, http.MethodPut, "/api/v1/pipelines/"+pipe.Pipeline.ID, map[string]interface{}{
		"name": "deps-ok", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"deps_install": "none",
	}, http.StatusOK, nil)

	_, key := e.pairRunner(t, "deps-runner", nil)
	var poll runnerproto.PollResponse
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &poll); code != http.StatusOK || poll.Job == nil {
		t.Fatalf("poll status = %d", code)
	}
	if !poll.Job.Network || poll.Job.DepsInstall != "command" || poll.Job.DepsCommand != depCmd {
		t.Fatalf("job spec lost dependency snapshot: %+v", poll.Job)
	}
}

func TestAttachmentUploadAndDeleteConflict(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "kernel.config")
	fw.Write([]byte("CONFIG_X=y\n"))
	mw.Close()

	req, _ := http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d: %s", resp.StatusCode, data)
	}
	var up struct {
		Attachment struct {
			ID       string `json:"id"`
			Filename string `json:"filename"`
			SHA256   string `json:"sha256"`
			Size     int64  `json:"size"`
		} `json:"attachment"`
	}
	if err := json.Unmarshal(data, &up); err != nil {
		t.Fatal(err)
	}
	if up.Attachment.Filename != "kernel.config" || up.Attachment.Size != 11 || up.Attachment.ID == "" {
		t.Fatalf("attachment = %+v", up.Attachment)
	}

	// Same content deduplicates.
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("file", "renamed.config")
	fw.Write([]byte("CONFIG_X=y\n"))
	mw.Close()
	req, _ = http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, _ = e.client.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("dedup upload status = %d", resp.StatusCode)
	}

	// Download returns the content.
	resp, err = e.client.Get(e.http.URL + "/api/v1/attachments/" + up.Attachment.ID + "/download")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "CONFIG_X=y\n" {
		t.Errorf("download = %q", body)
	}

	// Recipe + pipeline referencing the attachment.
	var rec struct {
		ID string `json:"id"`
	}
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{"content": pkgbuilderRecipe}, http.StatusCreated, &rec)
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "with-attachment", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"attachments": []string{up.Attachment.ID}, "artifacts": []string{"hello.txt"},
	}, http.StatusCreated, nil)
	e.do(t, http.MethodDelete, "/api/v1/attachments/"+up.Attachment.ID, nil, http.StatusConflict, nil)
}

func TestArtifactPathValidation(t *testing.T) {
	bad := []string{"", "/abs", "../escape", "a/../b", `a\b`, "./x", "a//b"}
	for _, p := range bad {
		if err := validateArtifactPath(p); err == nil {
			t.Errorf("artifact path %q accepted", p)
		}
	}
	good := []string{"hello.txt", "out/build.tar.gz", "dir/sub/file"}
	for _, p := range good {
		if err := validateArtifactPath(p); err != nil {
			t.Errorf("artifact path %q rejected: %v", p, err)
		}
	}
}

func TestRunnerPairingPollAndKeyRotation(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	var pair struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	e.do(t, http.MethodPost, "/api/v1/pair-tokens", map[string]interface{}{"expires_minutes": 10},
		http.StatusCreated, &pair)
	if pair.Token == "" || pair.ID == "" {
		t.Fatal("pairing token missing")
	}

	var reg struct {
		RunnerID string `json:"runner_id"`
		APIKey   string `json:"api_key"`
	}
	e.do(t, http.MethodPost, "/api/v1/runner/register", map[string]interface{}{
		"pair_token": pair.Token, "name": "test-runner",
		"labels": []string{"linux"}, "arch": "x86_64",
	}, http.StatusCreated, &reg)
	if reg.RunnerID == "" || !strings.HasPrefix(reg.APIKey, "frk_") {
		t.Fatalf("registration = %+v", reg)
	}

	// A pairing token is single-use.
	e.do(t, http.MethodPost, "/api/v1/runner/register", map[string]interface{}{
		"pair_token": pair.Token, "name": "second-runner",
	}, http.StatusUnauthorized, nil)

	runnerClient := &http.Client{}
	poll := func(key string, want int) {
		req, _ := http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/runner/poll",
			strings.NewReader(`{"free_slots":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := runnerClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("poll status = %d, want %d: %s", resp.StatusCode, want, b)
		}
	}
	poll(reg.APIKey, http.StatusOK)
	poll("frk_invalid", http.StatusUnauthorized)

	var rotated struct {
		APIKey string `json:"api_key"`
	}
	e.do(t, http.MethodPost, "/api/v1/runners/"+reg.RunnerID+"/rotate", nil, http.StatusOK, &rotated)
	poll(reg.APIKey, http.StatusUnauthorized)
	poll(rotated.APIKey, http.StatusOK)

	var runners struct {
		Runners []map[string]interface{} `json:"runners"`
	}
	e.do(t, http.MethodGet, "/api/v1/runners", nil, http.StatusOK, &runners)
	if len(runners.Runners) != 1 {
		t.Errorf("runner count = %d", len(runners.Runners))
	}
}

func TestWebhookSignatureDedupAndBranchFilter(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	var rec struct {
		ID string `json:"id"`
	}
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{"content": pkgbuilderRecipe},
		http.StatusCreated, &rec)
	const secret = "0123456789abcdef"
	var pipe struct {
		Pipeline struct {
			ID string `json:"id"`
		} `json:"pipeline"`
	}
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "webhook-pipe", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
		"git_provider": "github", "webhook_secret": secret, "branch_filter": "main",
		"artifacts": []string{"hello.txt"},
	}, http.StatusCreated, &pipe)

	body := []byte(`{"ref":"refs/heads/main","after":"abc123"}`)
	sign := func(b []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(b)
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}
	post := func(b []byte, sig, delivery string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost,
			e.http.URL+"/api/v1/webhooks/github/"+pipe.Pipeline.ID, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-GitHub-Delivery", delivery)
		if sig != "" {
			req.Header.Set("X-Hub-Signature-256", sig)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := post(body, "sha256=deadbeef", "d1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad signature status = %d", resp.StatusCode)
	}

	resp = post(body, sign(body), "d1")
	payload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("valid webhook status = %d: %s", resp.StatusCode, payload)
	}

	// Same delivery ID is deduplicated.
	resp = post(body, sign(body), "d1")
	payload, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(payload), "duplicate") {
		t.Errorf("duplicate status = %d: %s", resp.StatusCode, payload)
	}

	// Different branch is ignored.
	devBody := []byte(`{"ref":"refs/heads/dev"}`)
	resp = post(devBody, sign(devBody), "d2")
	payload, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(payload), "ignored") {
		t.Errorf("branch filter status = %d: %s", resp.StatusCode, payload)
	}

	jobs, err := e.store.ListJobs(db.JobFilter{PipelineID: pipe.Pipeline.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Errorf("jobs created = %d, want 1", len(jobs))
	}
}

func TestViewerCannotCancelOrWrite(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	e.do(t, http.MethodPost, "/api/v1/users", map[string]string{
		"username": "viewer", "password": "SomeOtherPassword9!", "role": db.RoleViewer,
	}, http.StatusCreated, nil)

	// Log in as the viewer in a separate cookie jar.
	jar, _ := cookiejar.New(nil)
	viewer := &http.Client{Jar: jar}
	loginBody := bytes.NewBufferString(`{"username":"viewer","password":"SomeOtherPassword9!"}`)
	req, _ := http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/auth/login", loginBody)
	req.Header.Set("Content-Type", "application/json")
	resp, err := viewer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer login = %d", resp.StatusCode)
	}

	// Viewers can read but not write.
	resp, err = viewer.Get(e.http.URL + "/api/v1/recipes")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("viewer read status = %d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/recipes",
		strings.NewReader(`{"content":"[package]\nname=\"x\"\nversion=\"1\""}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = viewer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("viewer write status = %d, want 403", resp.StatusCode)
	}
}

func TestRunnerLogSeqIndependentOfServerSeq(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)
	jobID := e.makePipelineAndTrigger(t, "logseq", []string{"linux"})
	_, key := e.pairRunner(t, "logseq-runner", []string{"linux"})

	var poll runnerproto.PollResponse
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: 1}, &poll); code != http.StatusOK || poll.Job == nil {
		t.Fatalf("poll status = %d", code)
	}
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/jobs/"+jobID+"/status",
		runnerproto.StatusRequest{Status: "preparing", Stage: "prepare"}, nil); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}

	// The status call appended a server-side line with seq 1. Runner seq 1
	// must still be accepted; the two counters are unrelated.
	batch := runnerproto.LogBatch{Lines: []runnerproto.LogLine{
		{Seq: 1, TS: time.Now().UTC().Format(time.RFC3339Nano), Level: "info", Stage: "prepare", Line: "first runner line"},
		{Seq: 2, TS: time.Now().UTC().Format(time.RFC3339Nano), Level: "info", Stage: "prepare", Line: "second runner line"},
	}}
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/jobs/"+jobID+"/logs", batch, nil); code != http.StatusOK {
		t.Fatalf("logs = %d", code)
	}
	// A retried batch must not duplicate lines.
	if code := e.runnerCall(t, key, http.MethodPost, "/api/v1/runner/jobs/"+jobID+"/logs", batch, nil); code != http.StatusOK {
		t.Fatalf("retry logs = %d", code)
	}

	var got struct {
		Lines []struct {
			Seq  int64  `json:"seq"`
			Line string `json:"line"`
		} `json:"lines"`
	}
	e.do(t, http.MethodGet, "/api/v1/jobs/"+jobID+"/logs", nil, http.StatusOK, &got)
	counts := map[string]int{}
	seqs := map[int64]bool{}
	for _, l := range got.Lines {
		counts[l.Line]++
		if seqs[l.Seq] {
			t.Errorf("duplicate server seq %d", l.Seq)
		}
		seqs[l.Seq] = true
	}
	for _, want := range []string{"first runner line", "second runner line"} {
		if counts[want] != 1 {
			t.Errorf("%q persisted %d times", want, counts[want])
		}
	}
}

func TestLogStreamReplayForFinishedJob(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)

	var rec struct {
		ID string `json:"id"`
	}
	e.do(t, http.MethodPost, "/api/v1/recipes", map[string]string{"content": pkgbuilderRecipe},
		http.StatusCreated, &rec)
	var run struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	e.do(t, http.MethodPost, "/api/v1/pipelines", map[string]interface{}{
		"name": "logs-pipe", "recipe_id": rec.ID, "oci_image": "alpine:3.20",
	}, http.StatusCreated, nil)
	var pipes struct {
		Pipelines []struct {
			ID string `json:"id"`
		} `json:"pipelines"`
	}
	e.do(t, http.MethodGet, "/api/v1/pipelines", nil, http.StatusOK, &pipes)
	e.do(t, http.MethodPost, "/api/v1/pipelines/"+pipes.Pipelines[0].ID+"/run", nil,
		http.StatusCreated, &run)

	// Simulate runner-published logs, then a terminal state.
	for _, line := range []string{"configure: ok", "compile: ok"} {
		if err := e.srv.appendRunnerLog(run.Job.ID, runnerproto.LogLine{Level: "info", Stage: "build", Line: line}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.FinishJob(run.Job.ID, db.JobSuccess, ""); err != nil {
		t.Fatal(err)
	}

	resp, err := e.client.Get(e.http.URL + "/api/v1/jobs/" + run.Job.ID + "/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	if !strings.Contains(text, "compile: ok") || !strings.Contains(text, "event: end") {
		t.Errorf("SSE body = %q", text)
	}

	// Download endpoint includes the same lines.
	resp, err = e.client.Get(e.http.URL + "/api/v1/jobs/" + run.Job.ID + "/logs/download")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "configure: ok") {
		t.Errorf("download body = %q", body)
	}

	// Job artifact listing is empty but authorized.
	e.do(t, http.MethodGet, "/api/v1/jobs/"+run.Job.ID+"/artifacts", nil, http.StatusOK, nil)
}

func TestLoginIsRateLimited(t *testing.T) {
	e := newTestEnv(t)
	e.setupAndLogin(t)
	for i := 0; i < 10; i++ {
		e.do(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
			"username": "admin", "password": "wrong",
		}, http.StatusUnauthorized, nil)
	}
	e.do(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin", "password": "CorrectHorseBattery9!",
	}, http.StatusTooManyRequests, nil)
}

func TestOIDCRoleMapping(t *testing.T) {
	s := &Server{oidc: &oidcProvider{cfg: &config.OIDCConfig{
		RoleMapping: map[string]string{
			"ci-admins":    "admin",
			"ci-builders":  "developer",
			"ci-observers": "viewer",
		},
	}}}

	role, ok := s.oidcRole([]string{"ci-builders"})
	if !ok || role != db.RoleDeveloper {
		t.Errorf("builder role = %q/%v", role, ok)
	}
	// Highest matching role wins regardless of claim order.
	role, ok = s.oidcRole([]string{"ci-observers", "ci-admins", "ci-builders"})
	if !ok || role != db.RoleAdmin {
		t.Errorf("combined role = %q/%v", role, ok)
	}
	if role, ok := s.oidcRole([]string{"unmapped"}); ok || role != "" {
		t.Errorf("unmapped groups produced %q/%v", role, ok)
	}
}

func TestOIDCClaimHelpers(t *testing.T) {
	raw := map[string]interface{}{
		"preferred_username": "alice",
		"groups":             []interface{}{"a", "", "b"},
		"roles":              "one two",
	}
	if got := claimString(raw, "preferred_username"); got != "alice" {
		t.Errorf("claimString = %q", got)
	}
	if got := claimStrings(raw, "groups"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("claimStrings = %#v", got)
	}
	if got := claimStrings(raw, "roles"); len(got) != 2 {
		t.Errorf("space-separated claim = %#v", got)
	}
	if got := claimStrings(raw, "missing"); got != nil {
		t.Errorf("missing claim = %#v", got)
	}
}
