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
}

// buildScript concatenates steps into a single shell script. Each step is
// preceded by a stage marker consumed by stageWriter, so all commands share one
// container (dependency installs and exported variables persist) while logs
// stay attributed to the stage that produced them.
func buildScript(steps []buildStep) string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	for _, s := range steps {
		fmt.Fprintf(&b, "printf '\\036%s%s\\036\\n'\n", stageMarkerPrefix, s.Name)
		b.WriteString(s.Command)
		b.WriteString("\n")
	}
	return b.String()
}
