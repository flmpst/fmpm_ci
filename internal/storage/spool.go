package storage

import (
	"fmt"
	"io"
	"os"
)

// spool is a spill-to-disk buffer used by the mirror provider to replicate
// an upload after the primary write has completed.
type spool struct {
	f    *os.File
	size int64
}

func newSpool() (*spool, error) {
	f, err := os.CreateTemp("", "forgeci-spool-*")
	if err != nil {
		return nil, fmt.Errorf("spool: %w", err)
	}
	return &spool{f: f}, nil
}

func (s *spool) Write(p []byte) (int, error) {
	n, err := s.f.Write(p)
	s.size += int64(n)
	return n, err
}

func (s *spool) Read(p []byte) (int, error) { return s.f.Read(p) }

func (s *spool) Rewind() error {
	_, err := s.f.Seek(0, io.SeekStart)
	return err
}

func (s *spool) Close() error {
	name := s.f.Name()
	err := s.f.Close()
	os.Remove(name)
	return err
}
