package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Local stores objects under a root directory on the filesystem.
type Local struct {
	root string
}

// NewLocal creates a local provider rooted at dir (created if missing).
func NewLocal(dir string) (*Local, error) {
	if dir == "" {
		return nil, errors.New("local storage: root dir required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("local storage: create root: %w", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return &Local{root: abs}, nil
}

func (l *Local) Name() string { return "local" }
func (l *Local) Capabilities() Capabilities {
	return Capabilities{Read: true, Write: true}
}

// path resolves a key to a filesystem path, refusing anything that would
// escape the root (defence in depth on top of safeKey).
func (l *Local) path(key string) (string, error) {
	if err := safeKey(key); err != nil {
		return "", err
	}
	full := filepath.Join(l.root, filepath.FromSlash(key))
	rel, err := filepath.Rel(l.root, full)
	if err != nil || rel == ".." || (len(rel) >= 3 && rel[:3] == ".."+string(filepath.Separator)) {
		return "", ErrBadKey
	}
	return full, nil
}

func (l *Local) Put(ctx context.Context, key string, r io.Reader, size int64) (*Metadata, error) {
	full, err := l.path(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".upload-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()

	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return nil, err
	}
	if size >= 0 && written != size {
		return nil, fmt.Errorf("local storage: size mismatch: wrote %d, expected %d", written, size)
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpName, full); err != nil {
		return nil, err
	}
	return &Metadata{
		Key:      key,
		Size:     written,
		SHA256:   hex.EncodeToString(h.Sum(nil)),
		Modified: time.Now().UTC(),
	}, nil
}

type fileReader struct{ *os.File }

func (f fileReader) Close() error { return f.File.Close() }

func (l *Local) Get(ctx context.Context, key string) (io.ReadCloser, *Metadata, error) {
	full, err := l.path(key)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return fileReader{f}, &Metadata{Key: key, Size: st.Size(), Modified: st.ModTime().UTC()}, nil
}

func (l *Local) Delete(ctx context.Context, key string) error {
	full, err := l.path(key)
	if err != nil {
		return err
	}
	err = os.Remove(full)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (l *Local) Exists(ctx context.Context, key string) (bool, error) {
	full, err := l.path(key)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(full)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Root returns the absolute root directory.
func (l *Local) Root() string { return l.root }
