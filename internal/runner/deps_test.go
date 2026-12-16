package runner

import (
	"strings"
	"testing"

	"forgeci/internal/recipe"
)

func parseTestRecipe(t *testing.T, buildDeps string) *recipe.Recipe {
	t.Helper()
	doc := `
[package]
name = "deps-demo"
version = "1.0"
arch = "x86_64"

[depends]
build = [` + buildDeps + `]
run = []

[build]
system = "custom"
compile = "echo hi"
`
	r, err := recipe.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("parse recipe: %v", err)
	}
	return r
}

func TestBuildDepsScriptModes(t *testing.T) {
	r := parseTestRecipe(t, `"gcc", "make"`)

	if s, err := buildDepsScript(r, "", ""); err != nil || s != "" {
		t.Errorf("empty mode = %q, %v", s, err)
	}
	if s, err := buildDepsScript(r, "none", "ignored"); err != nil || s != "" {
		t.Errorf("none mode = %q, %v", s, err)
	}

	// Command mode passes the pipeline command through untouched.
	if s, err := buildDepsScript(r, "command", "apk add --no-cache zlib-dev"); err != nil ||
		s != "apk add --no-cache zlib-dev" {
		t.Errorf("command mode = %q, %v", s, err)
	}
	if _, err := buildDepsScript(r, "command", "   "); err == nil {
		t.Error("empty deps_command accepted")
	}

	// Auto mode covers the common package managers and quotes packages.
	s, err := buildDepsScript(r, "auto", "")
	if err != nil {
		t.Fatalf("auto mode: %v", err)
	}
	for _, want := range []string{"apk add", "apt-get install", "dnf install", "microdnf install",
		"yum install", "pacman -Sy", "zypper --non-interactive install", "'gcc' 'make'"} {
		if !strings.Contains(s, want) {
			t.Errorf("auto script missing %q:\n%s", want, s)
		}
	}

	// Unknown modes are rejected instead of silently skipping installation.
	if _, err := buildDepsScript(r, "apt", ""); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestBuildDepsScriptEmptyDependsAndQuoting(t *testing.T) {
	empty := parseTestRecipe(t, ``)
	if s, err := buildDepsScript(empty, "auto", ""); err != nil || s != "" {
		t.Errorf("auto with no deps = %q, %v", s, err)
	}

	// Shell metacharacters in a recipe must not escape the package list.
	nasty := parseTestRecipe(t, `"gcc", "foo'; touch /tmp/pwned; '"`)
	s, err := buildDepsScript(nasty, "auto", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s, `'foo'\''; touch /tmp/pwned; '\'''`) {
		t.Errorf("package name not shell-quoted:\n%s", s)
	}
}
