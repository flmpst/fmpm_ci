package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTP reads objects from a plain HTTP(S) base URL. Plain HTTP endpoints are
// download-only by default; ForgeCI never assumes a URL accepts PUT.
type HTTP struct {
	base   *url.URL
	client *http.Client
}

// NewHTTP creates a read-only HTTP provider.
func NewHTTP(baseURL string, timeout time.Duration) (*HTTP, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("http storage: bad base url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("http storage: base url must be http(s)")
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	return &HTTP{base: u, client: &http.Client{Timeout: timeout}}, nil
}

func (h *HTTP) Name() string { return "http" }

func (h *HTTP) Capabilities() Capabilities { return Capabilities{Read: true, Write: false} }

func (h *HTTP) Put(ctx context.Context, key string, r io.Reader, size int64) (*Metadata, error) {
	return nil, ErrReadOnly
}

func (h *HTTP) objectURL(key string) (string, error) {
	if err := safeKey(key); err != nil {
		return "", err
	}
	u := *h.base
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + key
	return u.String(), nil
}

func (h *HTTP) Get(ctx context.Context, key string) (io.ReadCloser, *Metadata, error) {
	u, err := h.objectURL(key)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, nil, fmt.Errorf("http storage: GET %s: %s", key, resp.Status)
	}
	meta := &Metadata{Key: key, Size: resp.ContentLength, ContentType: resp.Header.Get("Content-Type")}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			meta.Modified = t
		}
	}
	return resp.Body, meta, nil
}

func (h *HTTP) Delete(ctx context.Context, key string) error {
	return ErrReadOnly
}

func (h *HTTP) Exists(ctx context.Context, key string) (bool, error) {
	u, err := h.objectURL(key)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return false, err
	}
	// Some servers reject HEAD; fall back to a ranged GET.
	resp, err := h.client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return true, nil
		}
		if resp.StatusCode == http.StatusNotFound {
			return false, nil
		}
	}
	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	req2.Header.Set("Range", "bytes=0-0")
	resp2, err := h.client.Do(req2)
	if err != nil {
		return false, err
	}
	defer resp2.Body.Close()
	switch resp2.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		return true, nil
	case http.StatusNotFound, http.StatusForbidden, http.StatusMethodNotAllowed:
		return false, nil
	}
	return false, fmt.Errorf("http storage: HEAD %s: %s", key, resp2.Status)
}
