package runner

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"forgeci/internal/runnerproto"
)

const (
	maxPendingLines = 5000
	maxLineBytes    = 64 * 1024
)

// LogBuffer captures job output and periodically ships it to the control
// server. Delivery is best-effort: if the server is unreachable, lines stay
// buffered up to maxPendingLines and are retried.
type LogBuffer struct {
	mu      sync.Mutex
	seq     int64
	pending []runnerproto.LogLine
	send    func(context.Context, string, []runnerproto.LogLine) error
	jobID   string
	log     *slog.Logger
}

func NewLogBuffer(jobID string, send func(context.Context, string, []runnerproto.LogLine) error, logger *slog.Logger) *LogBuffer {
	if logger == nil {
		logger = slog.Default()
	}
	return &LogBuffer{jobID: jobID, send: send, log: logger}
}

// Add appends one line, truncating overly long lines.
func (b *LogBuffer) Add(stage, level, line string) {
	line = strings.TrimRight(line, "\r")
	if len(line) > maxLineBytes {
		line = line[:maxLineBytes] + "… (truncated)"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	b.pending = append(b.pending, runnerproto.LogLine{
		Seq: b.seq, TS: time.Now().UTC().Format(time.RFC3339Nano),
		Level: level, Stage: stage, Line: line,
	})
	if len(b.pending) > maxPendingLines {
		b.pending = b.pending[len(b.pending)-maxPendingLines:]
	}
}

// Flush sends buffered lines. Lines are dropped only after a successful send.
func (b *LogBuffer) Flush(ctx context.Context) error {
	b.mu.Lock()
	if len(b.pending) == 0 {
		b.mu.Unlock()
		return nil
	}
	batch := make([]runnerproto.LogLine, len(b.pending))
	copy(batch, b.pending)
	b.mu.Unlock()

	if err := b.send(ctx, b.jobID, batch); err != nil {
		return err
	}
	b.mu.Lock()
	// Remove the first len(batch) entries if they are still the prefix.
	if len(b.pending) >= len(batch) {
		b.pending = b.pending[len(batch):]
	} else {
		b.pending = nil
	}
	b.mu.Unlock()
	return nil
}

// Run flushes every interval until ctx is cancelled, then flushes once more.
func (b *LogBuffer) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = b.Flush(fctx)
			cancel()
			return
		case <-t.C:
			if err := b.Flush(ctx); err != nil {
				b.log.Warn("log upload failed; will retry", "job", b.jobID, "err", err)
			}
		}
	}
}

// Writer returns an io.Writer that splits output into log lines for stage.
func (b *LogBuffer) Writer(stage, level string) io.Writer {
	return &lineWriter{buf: b, stage: stage, level: level}
}

type lineWriter struct {
	buf   *LogBuffer
	stage string
	level string
	mu    sync.Mutex
	bufB  []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bufB = append(w.bufB, p...)
	for {
		i := indexByte(w.bufB, '\n')
		if i < 0 {
			break
		}
		line := string(w.bufB[:i])
		w.bufB = w.bufB[i+1:]
		w.buf.Add(w.stage, w.level, line)
	}
	// Flush very long partial lines to avoid unbounded buffering.
	if len(w.bufB) > maxLineBytes {
		w.buf.Add(w.stage, w.level, string(w.bufB))
		w.bufB = nil
	}
	return len(p), nil
}

func indexByte(b []byte, c byte) int {
	for i, v := range b {
		if v == c {
			return i
		}
	}
	return -1
}

// AddReader reads r line by line into the buffer (used for command output
// when not streaming directly).
func (b *LogBuffer) AddReader(stage, level string, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	for sc.Scan() {
		b.Add(stage, level, sc.Text())
	}
}
