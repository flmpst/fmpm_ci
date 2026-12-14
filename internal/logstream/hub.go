// Package logstream implements an in-process pub/sub hub for live job logs
// delivered to web clients over SSE.
package logstream

import (
	"sync"
)

// Line is one log line as broadcast to subscribers.
type Line struct {
	JobID string `json:"-"`
	Seq   int64  `json:"seq"`
	TS    string `json:"ts"`
	Level string `json:"level"`
	Stage string `json:"stage"`
	Line  string `json:"line"`
}

// Hub fans out log lines to SSE subscribers. Slow subscribers are dropped
// rather than blocking the producer; clients reconnect with after_seq.
type Hub struct {
	mu     sync.RWMutex
	subs   map[string]map[chan Line]struct{}
	bufLen int
}

func NewHub() *Hub {
	return &Hub{subs: map[string]map[chan Line]struct{}{}, bufLen: 256}
}

// Subscribe returns a channel receiving lines for jobID and a cancel func.
func (h *Hub) Subscribe(jobID string) (<-chan Line, func()) {
	ch := make(chan Line, h.bufLen)
	h.mu.Lock()
	m := h.subs[jobID]
	if m == nil {
		m = map[chan Line]struct{}{}
		h.subs[jobID] = m
	}
	m[ch] = struct{}{}
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		if m := h.subs[jobID]; m != nil {
			if _, ok := m[ch]; ok {
				delete(m, ch)
				close(ch)
			}
			if len(m) == 0 {
				delete(h.subs, jobID)
			}
		}
		h.mu.Unlock()
	}
	return ch, cancel
}

// Publish sends a line to all subscribers of the job without blocking. The
// caller must have already persisted the line.
func (h *Hub) Publish(jobID string, line Line) {
	line.JobID = jobID
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs[jobID] {
		select {
		case ch <- line:
		default:
			// Subscriber is slow; drop this line. It can recover from the
			// database via after_seq on reconnect.
		}
	}
}

// SubscriberCount reports active subscribers for a job (used in tests).
func (h *Hub) SubscriberCount(jobID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[jobID])
}
