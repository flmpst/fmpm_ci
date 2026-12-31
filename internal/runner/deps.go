package runner

import (
	"fmt"
	"strings"

	"forgeci/internal/recipe"
)

// Dependency install modes understood by the runner.
const (
	depsNone    = "none"
	depsAuto    = "auto"
	depsCommand = "command"
)

// buildDepsScript returns the shell command that installs the recipe's build
// dependencies before the first stage, or "" when nothing is configured.
//
//	auto    - install [depends].build with whichever package manager the OCI
//	          image provides. Package names must match that distribution; use
//	          command mode when they do not.
//	command - run the pipeline's deps_command verbatim.
func buildDepsScript(parsed *recipe.Recipe, mode, command string) (string, error) {
	switch strings.TrimSpace(mode) {
	case "", depsNone:
		return "", nil
	case depsCommand:
		if strings.TrimSpace(command) == "" {
			return "", fmt.Errorf("deps_install is %q but deps_command is empty", depsCommand)
		}
		return command, nil
	case depsAuto:
		pkgs := parsed.Depends.Build
		if len(pkgs) == 0 {
			return "", nil
		}
		quoted := make([]string, len(pkgs))
		for i, p := range pkgs {
			quoted[i] = shellQuote(p)
		}
		list := strings.Join(quoted, " ")
		return fmt.Sprintf(`if command -v fmpm >/dev/null 2>&1; then
  if [ -n "${FORGECI_REPO_URL:-}" ]; then
    mkdir -p /etc/fmpm/repos.d
    cat > /etc/fmpm/repos.d/forgeci.toml <<'REPOEOF'
name = "forgeci"
channel = "main"
priority = 50
enabled = true
arches = ["x86_64", "i386"]
mirrors = ["__FORGECI_REPO_URL__"]
REPOEOF
    sed -i "s|__FORGECI_REPO_URL__|${FORGECI_REPO_URL}|g" /etc/fmpm/repos.d/forgeci.toml
  fi
  installed=$(fmpm list 2>/dev/null | awk '{print $1}' | cut -d: -f1 | sort -u)
  missing=""
  for pkg in %[1]s; do
    if ! printf '%%s\n' "$installed" | grep -Fxq "$pkg"; then
      missing="$missing $pkg"
    fi
  done
  if [ -z "$missing" ]; then
    echo "forgeci: all build dependencies already installed"
  else
    fmpm update
    fmpm install -y --force-online $missing
  fi
elif command -v apk >/dev/null 2>&1; then
  apk add --no-cache %[1]s
elif command -v apt-get >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y --no-install-recommends %[1]s
elif command -v dnf >/dev/null 2>&1; then
  dnf install -y %[1]s
elif command -v microdnf >/dev/null 2>&1; then
  microdnf install -y %[1]s
elif command -v yum >/dev/null 2>&1; then
  yum install -y %[1]s
elif command -v pacman >/dev/null 2>&1; then
  pacman -Sy --noconfirm --needed %[1]s
elif command -v zypper >/dev/null 2>&1; then
  zypper --non-interactive install %[1]s
else
  echo "forgeci: no supported package manager found (fmpm, apk, apt-get, dnf, microdnf, yum, pacman, zypper)" >&2
  echo "forgeci: install dependencies in [build] prepare or set deps_install = \"command\"" >&2
  exit 1
fi`, list), nil
	default:
		return "", fmt.Errorf("unknown deps_install mode %q", mode)
	}
}

// shellQuote wraps s in single quotes for POSIX shells.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
