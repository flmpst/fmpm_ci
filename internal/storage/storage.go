// Package storage defines the ForgeCI artifact storage provider interface and
// implementations for local filesystems, HTTP (download-only), FTP/FTPS, S3
// compatible object storage and local-primary+remote-mirror setups.
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrNotFound  = errors.New("storage: object not found")
	ErrReadOnly  = errors.New("storage: provider is read-only")
	ErrBadKey    = errors.New("storage: invalid object key")
	ErrConflict  = errors.New("storage: object already exists")
)

// Metadata describes a stored object.
type Metadata struct {
	Key         string    `json:"key"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256,omitempty"`
	Modified    time.Time `json:"modified,omitempty"`
	ContentType string    `json:"content_type,omitempty"`
}

// Capabilities describes what a provider can do. HTTP endpoints are
// commonly download-only; upload must never be assumed.
type Capabilities struct {
	Read  bool `json:"read"`
	Write bool `json:"write"`
}

// Provider is the unified artifact storage interface.
type Provider interface {
	Name() string
	Capabilities() Capabilities
	Put(ctx context.Context, key string, r io.Reader, size int64) (*Metadata, error)
	Get(ctx context.Context, key string) (io.ReadCloser, *Metadata, error)
	Delete(ctx context.Context, key string) error
	Exists(ctx context.Context, key string) (bool, error)
}

// safeKey validates an object key: relative, no traversal, no leading slash.
func safeKey(key string) error {
	if key == "" {
		return ErrBadKey
	}
	if len(key) > 1024 {
		return ErrBadKey
	}
	if key[0] == '/' {
		return ErrBadKey
	}
	parts := splitComponents(key)
	for _, p := range parts {
		if p == ".." || p == "" || p == "." {
			return ErrBadKey
		}
	}
	return nil
}

func splitComponents(key string) []string {
	var out []string
	cur := ""
	for _, r := range key {
		if r == '/' {
			out = append(out, cur)
			cur = ""
		} else {
			cur += string(r)
		}
	}
	out = append(out, cur)
	return out
}

// Memory is an in-memory provider used in tests.
type Memory struct {
	objects map[string][]byte
	failPut bool
}

func NewMemory() *Memory { return &Memory{objects: map[string][]byte{}} }

// SetFailPut makes Put return an error (for mirror-failure tests).
func (m *Memory) SetFailPut(fail bool) { m.failPut = fail }

func (m *Memory) Name() string { return "memory" }

func (m *Memory) Capabilities() Capabilities { return Capabilities{Read: true, Write: true} }

func (m *Memory) Put(ctx context.Context, key string, r io.Reader, size int64) (*Metadata, error) {
	if m.failPut {
		return nil, errors.New("memory: simulated put failure")
	}
	if err := safeKey(key); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	m.objects[key] = b
	return &Metadata{Key: key, Size: int64(len(b))}, nil
}

type memReader struct {
	b []byte
	i int
}

func (r *memReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

func (r *memReader) Close() error { return nil }

func (m *Memory) Get(ctx context.Context, key string) (io.ReadCloser, *Metadata, error) {
	if err := safeKey(key); err != nil {
		return nil, nil, err
	}
	b, ok := m.objects[key]
	if !ok {
		return nil, nil, ErrNotFound
	}
	return &memReader{b: b}, &Metadata{Key: key, Size: int64(len(b))}, nil
}

func (m *Memory) Delete(ctx context.Context, key string) error {
	if err := safeKey(key); err != nil {
		return err
	}
	delete(m.objects, key)
	return nil
}

func (m *Memory) Exists(ctx context.Context, key string) (bool, error) {
	if err := safeKey(key); err != nil {
		return false, err
	}
	_, ok := m.objects[key]
	return ok, nil
}