package runner

import (
	"fmt"
	"strings"
)

// stageMarkerPrefix identifies stage boundary lines in container output. The
// full marker is wrapped in ASCII record separators so normal build output is
// extremely unlikely to collide with it.
const stageMarkerPrefix = "FORGECI-STAGE:"

// buildStep is one command executed in the job container.
type buildStep struct {
	Name    string
	Command string
	Workdir string
}

// buildScript concatenates steps into a single shell script. Each step is
// preceded by a stage marker consumed by stageWriter, so all commands share one
// container (dependency installs and exported variables persist) while logs
// stay attributed to the stage that produced them.
//
// Every recipe stage starts in workdir, matching the previous behaviour where
// each stage ran in a fresh shell. Without this, a `cd` in one stage would
// silently change the working directory of later stages. The dependency step
// runs first from the container's initial workdir; environment variables
// exported by earlier steps still persist.
func buildScript(steps []buildStep, workdir string) string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	for i, s := range steps {
		fmt.Fprintf(&b, "printf '\\036%s%s\\036\\n'\n", stageMarkerPrefix, s.Name)
		stepDir := s.Workdir
		if stepDir == "" {
			stepDir = workdir
		}
		if stepDir != "" && (i > 0 || s.Workdir != "") {
			fmt.Fprintf(&b, "cd -- %s\n", shellQuote(stepDir))
		}
		b.WriteString(s.Command)
		b.WriteString("\n")
	}
	return b.String()
}
