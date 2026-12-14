package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"forgeci/internal/db"
)

const maxWebhookBody = 5 << 20

// verifyHMAC checks an HMAC-SHA256 signature (hex encoded, optional sha256=
// prefix) against the request body.
func verifyHMAC(secret string, body []byte, signature string) bool {
	signature = strings.TrimPrefix(signature, "sha256=")
	if signature == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(strings.ToLower(signature)))
}

func webhookBranch(payload map[string]interface{}) string {
	if ref, ok := payload["ref"].(string); ok && ref != "" {
		return strings.TrimPrefix(ref, "refs/heads/")
	}
	return ""
}

// commonWebhook processes an already-authenticated webhook delivery.
func (s *Server) commonWebhook(w http.ResponseWriter, r *http.Request, pipelineID, provider, event, delivery string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: %v", err)
		return
	}
	p, err := s.store.GetPipelineByIDOrName(pipelineID)
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	if p.GitProvider != provider {
		writeError(w, http.StatusBadRequest, "pipeline is not configured for %s webhooks", provider)
		return
	}
	if p.WebhookSecret == "" {
		writeError(w, http.StatusForbidden, "pipeline has no webhook secret")
		return
	}
	if !verifySignature(p, provider, body, r) {
		writeError(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}
	if delivery == "" {
		sum := sha256.Sum256(body)
		delivery = hex.EncodeToString(sum[:])
	}
	dedupKey := provider + ":" + p.ID + ":" + delivery
	ok, err := s.store.ClaimWebhookEvent(dedupKey, provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "webhook dedup: %v", err)
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate", "delivery": delivery})
		return
	}
	var payload map[string]interface{}
	_ = json.Unmarshal(body, &payload)
	branch := webhookBranch(payload)
	if p.BranchFilter != "" && branch != p.BranchFilter {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status": "ignored", "reason": "branch does not match filter", "branch": branch,
		})
		return
	}
	job, err := s.createJobFromPipeline(p, "webhook:"+provider, map[string]string{
		"webhook_event":    event,
		"webhook_branch":   branch,
		"webhook_delivery": delivery,
	}, nil)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "cannot queue build: %v", err)
		return
	}
	s.log.Info("webhook triggered build", "pipeline", p.Name, "provider", provider, "job", job.ID, "branch", branch)
	writeJSON(w, http.StatusAccepted, map[string]interface{}{"status": "queued", "job_id": job.ID})
}

func verifySignature(p *db.Pipeline, provider string, body []byte, r *http.Request) bool {
	switch provider {
	case "github":
		return verifyHMAC(p.WebhookSecret, body, r.Header.Get("X-Hub-Signature-256"))
	case "gitea":
		return verifyHMAC(p.WebhookSecret, body, r.Header.Get("X-Gitea-Signature"))
	case "gitlab":
		token := r.Header.Get("X-Gitlab-Token")
		if token == "" {
			return false
		}
		return hmac.Equal([]byte(token), []byte(p.WebhookSecret))
	}
	return false
}

func (s *Server) handleWebhookGitHub(w http.ResponseWriter, r *http.Request) {
	event := r.Header.Get("X-GitHub-Event")
	if event == "" {
		writeError(w, http.StatusBadRequest, "missing X-GitHub-Event")
		return
	}
	if event != "push" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "reason": "event " + event})
		return
	}
	s.commonWebhook(w, r, chiURLParam(r, "pipelineID"), "github", event, r.Header.Get("X-GitHub-Delivery"))
}

func (s *Server) handleWebhookGitLab(w http.ResponseWriter, r *http.Request) {
	event := r.Header.Get("X-Gitlab-Event")
	if event == "" {
		writeError(w, http.StatusBadRequest, "missing X-Gitlab-Event")
		return
	}
	if !strings.Contains(event, "Push Hook") {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "reason": "event " + event})
		return
	}
	// GitLab provides a per-delivery UUID in newer versions; otherwise the
	// body hash is used for dedup.
	delivery := r.Header.Get("X-Gitlab-Event-UUID")
	if delivery == "" {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		if err != nil {
			writeError(w, http.StatusBadRequest, "read body: %v", err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		sum := sha256.Sum256(body)
		delivery = hex.EncodeToString(sum[:])
	}
	s.commonWebhook(w, r, chiURLParam(r, "pipelineID"), "gitlab", event, delivery)
}

func (s *Server) handleWebhookGitea(w http.ResponseWriter, r *http.Request) {
	event := r.Header.Get("X-Gitea-Event")
	if event == "" {
		event = r.Header.Get("X-Gogs-Event")
	}
	if event == "" {
		writeError(w, http.StatusBadRequest, "missing X-Gitea-Event")
		return
	}
	if event != "push" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "reason": "event " + event})
		return
	}
	s.commonWebhook(w, r, chiURLParam(r, "pipelineID"), "gitea", event, r.Header.Get("X-Gitea-Delivery"))
}
