package runner

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"forgeci/internal/config"
	"forgeci/internal/runnerproto"
)

// Client talks to the ForgeCI control server.
type Client struct {
	base   string
	key    string
	http   *http.Client
}

// NewClient builds a control-plane client with TLS options from config.
func NewClient(cfg *config.Runner) (*Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.TLS.Insecure {
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // explicit operator opt-in
	}
	if cfg.TLS.CAFile != "" {
		pem, err := os.ReadFile(cfg.TLS.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %s contains no certificates", cfg.TLS.CAFile)
		}
		tlsCfg.RootCAs = pool
	}
	transport := &http.Transport{
		TLSClientConfig:     tlsCfg,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Client{
		base: cfg.ControlURL,
		http: &http.Client{Transport: transport},
	}, nil
}

// SetKey sets the bearer credential used for authenticated calls.
func (c *Client) SetKey(key string) { c.key = key }

// HasKey reports whether a credential is configured.
func (c *Client) HasKey() bool { return c.key != "" }

func (c *Client) do(ctx context.Context, method, path string, body interface{}) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		var e runnerproto.ErrorResponse
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		_ = json.Unmarshal(b, &e)
		msg := strings.TrimSpace(e.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(b))
		}
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, msg)
	}
	return resp, nil
}

func decode[T any](resp *http.Response, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &out, nil
}

// Register pairs this runner with a one-time token.
func (c *Client) Register(ctx context.Context, req runnerproto.RegisterRequest) (*runnerproto.RegisterResponse, error) {
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/runner/register", req)
	return decode[runnerproto.RegisterResponse](resp, err)
}

// Heartbeat reports liveness and running jobs.
func (c *Client) Heartbeat(ctx context.Context, running []string) (*runnerproto.HeartbeatResponse, error) {
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/runner/heartbeat",
		runnerproto.HeartbeatRequest{RunningJobs: running})
	return decode[runnerproto.HeartbeatResponse](resp, err)
}

// Poll asks the server for a job.
func (c *Client) Poll(ctx context.Context, freeSlots int) (*runnerproto.PollResponse, error) {
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/runner/poll",
		runnerproto.PollRequest{FreeSlots: freeSlots})
	return decode[runnerproto.PollResponse](resp, err)
}

// Status reports an intermediate job state.
func (c *Client) Status(ctx context.Context, jobID, status, stage, errMsg string) error {
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/runner/jobs/"+jobID+"/status",
		runnerproto.StatusRequest{Status: status, Stage: stage, Error: errMsg})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// SendLogs uploads a batch of log lines.
func (c *Client) SendLogs(ctx context.Context, jobID string, lines []runnerproto.LogLine) error {
	if len(lines) == 0 {
		return nil
	}
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/runner/jobs/"+jobID+"/logs",
		runnerproto.LogBatch{Lines: lines})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// UploadArtifact streams one artifact to the server.
func (c *Client) UploadArtifact(ctx context.Context, jobID, relPath string, r io.Reader, size int64, sha256 string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		c.base+"/api/v1/runner/jobs/"+jobID+"/artifacts?path="+urlQueryEscape(relPath), r)
	if err != nil {
		return err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-ForgeCI-SHA256", sha256)
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return fmt.Errorf("artifact upload %s: %s: %s", relPath, resp.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

// Complete finalizes a job.
func (c *Client) Complete(ctx context.Context, jobID string, req runnerproto.CompleteRequest) error {
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/runner/jobs/"+jobID+"/complete", req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// DownloadAttachment fetches attachment content by sha256.
func (c *Client) DownloadAttachment(ctx context.Context, sha256 string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/runner/attachments/"+sha256, nil)
	if err != nil {
		return err
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("download attachment %s: %s: %s", sha256, resp.Status, strings.TrimSpace(string(b)))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

func urlQueryEscape(s string) string {
	// minimal escaping sufficient for artifact paths (no '&' or '#').
	replacer := strings.NewReplacer("%", "%25", " ", "%20", "?", "%3F", "#", "%23", "&", "%26", "+", "%2B")
	return replacer.Replace(s)
}