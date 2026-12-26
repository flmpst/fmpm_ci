package runner

import (
	"bufio"
	"bytes"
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
	lastSentSeq := batch[len(batch)-1].Seq
	b.mu.Lock()
	drop := 0
	for drop < len(b.pending) && b.pending[drop].Seq <= lastSentSeq {
		drop++
	}
	if drop > 0 {
		b.pending = b.pending[drop:]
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

// stageTracker is shared by the stdout and stderr writers so both attribute
// lines to the stage announced by the last marker.
type stageTracker struct {
	mu    sync.Mutex
	stage string
}

func newStageTracker(def string) *stageTracker { return &stageTracker{stage: def} }

func (t *stageTracker) set(stage string) {
	t.mu.Lock()
	t.stage = stage
	t.mu.Unlock()
}

func (t *stageTracker) get() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stage
}

// stageWriter turns container output into log lines and switches the stage
// whenever it sees a FORGECI-STAGE marker printed by buildScript.
type stageWriter struct {
	buf     *LogBuffer
	tracker *stageTracker
	level   string
	mu      sync.Mutex
	partial []byte
}

func (w *stageWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.partial[:i]), "\r")
		w.partial = w.partial[i+1:]
		w.emit(line)
	}
	// Flush very long partial lines to avoid unbounded buffering.
	if len(w.partial) > maxLineBytes {
		w.emit(string(w.partial))
		w.partial = nil
	}
	return len(p), nil
}

// Flush emits a trailing line that was not newline-terminated.
func (w *stageWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.emit(string(w.partial))
		w.partial = nil
	}
}

func (w *stageWriter) emit(line string) {
	if stage, ok := parseStageMarker(line); ok {
		w.tracker.set(stage)
		w.buf.Add(stage, "info", "=== stage: "+stage+" ===")
		return
	}
	w.buf.Add(w.tracker.get(), w.level, line)
}

// parseStageMarker recognizes a marker line emitted by buildScript. Only the
// stage names ForgeCI itself emits are accepted, so arbitrary build output
// cannot invent new stages.
func parseStageMarker(line string) (string, bool) {
	if len(line) < 3 || line[0] != 0x1e || line[len(line)-1] != 0x1e {
		return "", false
	}
	inner := line[1 : len(line)-1]
	if !strings.HasPrefix(inner, stageMarkerPrefix) {
		return "", false
	}
	name := strings.TrimPrefix(inner, stageMarkerPrefix)
	switch name {
	case "deps", "prepare", "configure", "compile", "check", "install":
		return name, true
	default:
		return "", false
	}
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
