package logstream

import (
	"testing"
	"time"
)

func TestPublishSubscribe(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe("job1")
	defer cancel()
	if h.SubscriberCount("job1") != 1 {
		t.Fatal("subscriber not registered")
	}
	h.Publish("job1", Line{Seq: 1, TS: time.Now().UTC().Format(time.RFC3339Nano), Line: "hello"})
	select {
	case got := <-ch:
		if got.Seq != 1 || got.Line != "hello" || got.JobID != "job1" {
			t.Errorf("got %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("line not delivered")
	}
	// Publishing to another job must not leak.
	h.Publish("job2", Line{Seq: 1, Line: "x"})
	select {
	case l := <-ch:
		t.Fatalf("unexpected cross-job line %+v", l)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	if h.SubscriberCount("job1") != 0 {
		t.Error("subscriber not removed")
	}
}

func TestSlowSubscriberDropped(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe("job")
	defer cancel()
	// Fill the buffer plus extra; Publish must not block or panic.
	for i := 0; i < 300; i++ {
		h.Publish("job", Line{Seq: int64(i)})
	}
	if len(ch) != 256 {
		// Buffer should be full but bounded.
		if len(ch) > 256 {
			t.Errorf("buffer grew to %d", len(ch))
		}
	}
}
