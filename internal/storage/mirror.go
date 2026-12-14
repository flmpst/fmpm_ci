package storage

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// Mirror writes to a local primary first, then replicates to a remote
// mirror. Remote sync failures are logged but never fail the upload, so the
// local artifact is always preserved. Reads prefer the primary and fall back
// to the mirror.
type Mirror struct {
	Primary Provider
	Remote  Provider
	Logger  *slog.Logger
	// RemoteRead enables Get fallback to the mirror when the primary does
	// not have the object (default true).
	RemoteRead bool
}

func NewMirror(primary, remote Provider, logger *slog.Logger) *Mirror {
	if logger == nil {
		logger = slog.Default()
	}
	return &Mirror{Primary: primary, Remote: remote, Logger: logger, RemoteRead: true}
}

func (m *Mirror) Name() string {
	return fmt.Sprintf("mirror(%s->%s)", m.Primary.Name(), m.Remote.Name())
}

func (m *Mirror) Capabilities() Capabilities {
	c := m.Primary.Capabilities()
	c.Read = c.Read || (m.RemoteRead && m.Remote.Capabilities().Read)
	return c
}

func (m *Mirror) Put(ctx context.Context, key string, r io.Reader, size int64) (*Metadata, error) {
	// tee into a temporary spool so the remote upload can happen after the
	// primary succeeds without buffering unbounded data in memory.
	spool, err := newSpool()
	if err != nil {
		return nil, err
	}
	defer spool.Close()

	meta, err := m.Primary.Put(ctx, key, io.TeeReader(r, spool), size)
	if err != nil {
		return nil, err
	}
	if m.Remote.Capabilities().Write {
		if err := spool.Rewind(); err != nil {
			m.Logger.Warn("mirror: rewind failed", "key", key, "err", err)
			return meta, nil
		}
		if _, err := m.Remote.Put(ctx, key, spool, meta.Size); err != nil {
			// Local artifact is already safe; log and continue.
			m.Logger.Warn("mirror: remote upload failed; local artifact kept",
				"key", key, "remote", m.Remote.Name(), "err", err)
		}
	}
	return meta, nil
}

func (m *Mirror) Get(ctx context.Context, key string) (io.ReadCloser, *Metadata, error) {
	rc, meta, err := m.Primary.Get(ctx, key)
	if err == nil {
		return rc, meta, nil
	}
	if err != ErrNotFound || !m.RemoteRead {
		return nil, nil, err
	}
	rc, meta, rerr := m.Remote.Get(ctx, key)
	if rerr != nil {
		return nil, nil, rerr
	}
	// Warm the primary opportunistically; failure is non-fatal.
	if m.Primary.Capabilities().Write {
		go func() {
			// Not fatal: best-effort local cache fill.
			rc2, _, err := m.Remote.Get(context.Background(), key)
			if err != nil {
				return
			}
			defer rc2.Close()
			_, _ = m.Primary.Put(context.Background(), key, rc2, -1)
		}()
	}
	return rc, meta, nil
}

func (m *Mirror) Delete(ctx context.Context, key string) error {
	err := m.Primary.Delete(ctx, key)
	if m.Remote.Capabilities().Write {
		if rerr := m.Remote.Delete(ctx, key); rerr != nil && rerr != ErrNotFound {
			m.Logger.Warn("mirror: remote delete failed", "key", key, "err", rerr)
		}
	}
	return err
}

func (m *Mirror) Exists(ctx context.Context, key string) (bool, error) {
	ok, err := m.Primary.Exists(ctx, key)
	if err != nil || ok {
		return ok, err
	}
	if !m.RemoteRead {
		return false, nil
	}
	return m.Remote.Exists(ctx, key)
}
