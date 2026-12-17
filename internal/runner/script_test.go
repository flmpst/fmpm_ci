package runner

import (
	"strings"
	"testing"
)

func TestBuildScriptEmitsStageMarkers(t *testing.T) {
	script := buildScript([]buildStep{
		{Name: "deps", Command: "echo deps"},
		{Name: "compile", Command: "echo build"},
	}, "/workspace/src")
	if !strings.HasPrefix(script, "set -eu\n") {
		t.Fatalf("script must fail fast:\n%s", script)
	}
	for _, want := range []string{
		"printf '\\036FORGECI-STAGE:deps\\036\\n'",
		"echo deps",
		"printf '\\036FORGECI-STAGE:compile\\036\\n'",
		"echo build",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
	// Recipe stages reset cwd to the source tree; deps runs in the initial cwd.
	if strings.Contains(script, "cd -- '/workspace/src'\nprintf '\\036FORGECI-STAGE:deps") {
		t.Errorf("deps step should not cd:\n%s", script)
	}
	wantCD := "printf '\\036FORGECI-STAGE:compile\\036\\n'\ncd -- '/workspace/src'\necho build"
	if !strings.Contains(script, wantCD) {
		t.Errorf("compile step missing cwd reset %q:\n%s", wantCD, script)
	}
}

func TestStageWriterFollowsMarkers(t *testing.T) {
	buf := NewLogBuffer("job-1", nil, nil)
	tracker := newStageTracker("prepare")
	w := &stageWriter{buf: buf, tracker: tracker, level: "info"}

	// Simulate the shell output of a deps step followed by a compile step,
	// including a split write and a trailing line without a newline.
	input := "\x1eFORGECI-STAGE:deps\x1e\ninstalling gcc\n" +
		"\x1eFORGECI-STAGE:comp" + "ile\x1e\nbuilding\nlast line"
	if _, err := w.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}
	w.Flush()

	want := []struct {
		stage string
		line  string
	}{
		{"deps", "=== stage: deps ==="},
		{"deps", "installing gcc"},
		{"compile", "=== stage: compile ==="},
		{"compile", "building"},
		{"compile", "last line"},
	}
	if len(buf.pending) != len(want) {
		t.Fatalf("got %d lines, want %d: %+v", len(buf.pending), len(want), buf.pending)
	}
	for i, w := range want {
		if buf.pending[i].Stage != w.stage || buf.pending[i].Line != w.line {
			t.Errorf("line %d = %s/%q, want %s/%q", i,
				buf.pending[i].Stage, buf.pending[i].Line, w.stage, w.line)
		}
	}
	if tracker.get() != "compile" {
		t.Errorf("tracker stage = %q", tracker.get())
	}
}

func TestStageWriterIgnoresSpoofedMarkers(t *testing.T) {
	buf := NewLogBuffer("job-2", nil, nil)
	tracker := newStageTracker("prepare")
	w := &stageWriter{buf: buf, tracker: tracker, level: "info"}
	if _, err := w.Write([]byte("\x1eFORGECI-STAGE:../../etc\x1e\nhello\n")); err != nil {
		t.Fatal(err)
	}
	if len(buf.pending) != 2 {
		t.Fatalf("lines = %+v", buf.pending)
	}
	if buf.pending[0].Stage != "prepare" || buf.pending[0].Line != "\x1eFORGECI-STAGE:../../etc\x1e" {
		t.Errorf("spoofed marker was treated as a stage: %+v", buf.pending[0])
	}
}
