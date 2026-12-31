// Package recipe implements the pkgbuilder-compatible recipe.toml schema
// (meta version 2): [package], [[sources]], [depends], [build],
// [arch.<arch>], [split.<name>] and post_commit.
//
// ForgeCI deliberately keeps the recipe format identical to pkgbuilder so an
// existing recipe can be submitted unchanged. Scheduling concerns (OCI image,
// runner labels, attachments, artifact globs, timeout) live on the pipeline,
// not in the recipe.
package recipe

import (
	"bytes"
	"fmt"
	"runtime"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// CurrentMetaVersion is the recipe meta version understood by this package.
const CurrentMetaVersion = 2

// Allowed enum values, matching pkgbuilder meta v2.
var (
	ValidMultiArch = []string{"none", "same", "foreign"}
	ValidImpact    = []string{"none", "session", "reboot", "critical_runtime"}
	ValidSystems   = []string{"autotools", "cmake", "meson", "go", "cargo", "custom"}
)

// Recipe is a parsed recipe.toml.
type Recipe struct {
	Package    PackageSpec             `toml:"package"`
	Sources    []SourceSpec            `toml:"sources"`
	Depends    DependsSpec             `toml:"depends"`
	Build      BuildSpec               `toml:"build"`
	Arch       map[string]ArchOverride `toml:"arch"`
	Splits     map[string]SplitSpec    `toml:"split"`
	PostCommit string                  `toml:"post_commit"`
}

// PackageSpec is the [package] table.
type PackageSpec struct {
	Name        string   `toml:"name"`
	Version     string   `toml:"version"`
	Release     int      `toml:"release"`
	Arch        string   `toml:"arch"`
	Description string   `toml:"description"`
	Homepage    string   `toml:"homepage"`
	Licenses    []string `toml:"licenses"`
	Tags        []string `toml:"tags"`
	Provides    []string `toml:"provides"`
	Builder     string   `toml:"builder"`
	Essential   bool     `toml:"essential"`
	MultiArch   string   `toml:"multi_arch"`
	Impact      string   `toml:"impact"`
	Backup      []string `toml:"backup"`
	Notices     []string `toml:"notices"`
}

// SourceSpec is one [[sources]] entry.
type SourceSpec struct {
	URL        string `toml:"url"`
	SHA256     string `toml:"sha256"`
	Ref        string `toml:"ref"`
	Filename   string `toml:"filename"`
	NoExtract  bool   `toml:"no_extract"`
	SkipVerify bool   `toml:"skip_verify"`
}

// DependsSpec is the [depends] table.
type DependsSpec struct {
	Build     []string    `toml:"build"`
	Run       []string    `toml:"run"`
	Opt       []OptDepend `toml:"opt"`
	Provides  []string    `toml:"provides"`
	Conflicts []string    `toml:"conflicts"`
	Replaces  []string    `toml:"replaces"`
}

// OptDepend describes an optional dependency.
type OptDepend struct {
	Pkg    string `toml:"pkg" json:"pkg"`
	Reason string `toml:"reason" json:"reason"`
}

// BuildSpec is the [build] table.
type BuildSpec struct {
	System      string            `toml:"system"`
	OutOfTree   bool              `toml:"out_of_tree"`
	Subdir      string            `toml:"subdir"`
	Strip       *bool             `toml:"strip"`
	StripNonLib *bool             `toml:"strip_non_lib"`
	AutoELFDeps *bool             `toml:"auto_elf_deps"`
	LibDir      string            `toml:"libdir"`
	Env         map[string]string `toml:"env"`
	Prepare     string            `toml:"prepare"`
	Configure   string            `toml:"configure"`
	Compile     string            `toml:"compile"`
	Check       string            `toml:"check"`
	Install     string            `toml:"install"`
}

// ArchOverride is one [arch.<arch>] table.
type ArchOverride struct {
	LibDir      string            `toml:"libdir"`
	StripNonLib *bool             `toml:"strip_non_lib"`
	Env         map[string]string `toml:"env"`
	Prepare     string            `toml:"prepare"`
	Configure   string            `toml:"configure"`
	Compile     string            `toml:"compile"`
	Install     string            `toml:"install"`
}

// SplitSpec is one [split.<name>] table.
type SplitSpec struct {
	Description string      `toml:"description"`
	Files       []string    `toml:"files"`
	Tags        []string    `toml:"tags"`
	Essential   *bool       `toml:"essential"`
	MultiArch   string      `toml:"multi_arch"`
	Impact      string      `toml:"impact"`
	AutoELFDeps *bool       `toml:"auto_elf_deps"`
	Depends     []string    `toml:"depends"`
	OptDepends  []OptDepend `toml:"opt"`
	Provides    []string    `toml:"provides"`
	Conflicts   []string    `toml:"conflicts"`
	Replaces    []string    `toml:"replaces"`
	Backup      []string    `toml:"backup"`
	Notices     []string    `toml:"notices"`
	PostCommit  string      `toml:"post_commit"`
}

// ResolvedTarget is the effective build configuration for one architecture
// after defaults, [arch.*] overrides and system presets are applied.
type ResolvedTarget struct {
	Arch        string
	LibDir      string
	StripNonLib bool
	Strip       bool
	AutoELFDeps bool
	OutOfTree   bool
	Subdir      string
	Env         map[string]string
	Prepare     string
	Configure   string
	Compile     string
	Check       string
	Install     string
}

// HostArch returns the pkgbuilder-style arch name for the current host.
func HostArch() string { return ArchFromGOARCH(runtime.GOARCH) }

// ArchFromGOARCH maps a Go GOARCH value (e.g. amd64) to a pkgbuilder arch
// name (e.g. x86_64).
func ArchFromGOARCH(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "386":
		return "i386"
	case "arm64":
		return "aarch64"
	case "arm":
		return "armv7l"
	default:
		return goarch
	}
}

// Parse decodes and validates a recipe document. Unknown fields are
// rejected so typos never silently change a build.
func Parse(data []byte) (*Recipe, error) {
	var r Recipe
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, &ParseError{Cause: err}
	}
	if err := r.normalizeAndValidate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// ParseError wraps a TOML decoding failure.
type ParseError struct {
	Cause error
}

func (e *ParseError) Error() string { return fmt.Sprintf("invalid recipe TOML: %v", e.Cause) }

func (e *ParseError) Unwrap() error { return e.Cause }

// ValidationError is a structured, user-facing validation failure.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

// ValidationErrors aggregates multiple validation problems.
type ValidationErrors []*ValidationError

func (e ValidationErrors) Error() string {
	if len(e) == 1 {
		return e[0].Error()
	}
	s := fmt.Sprintf("%d validation errors:", len(e))
	for _, v := range e {
		s += "; " + v.Error()
	}
	return s
}

// Errors implements the errors.As-friendly interface used by the API.
func (e ValidationErrors) Errors() []*ValidationError { return e }

// Name returns package.name.
func (r *Recipe) Name() string { return r.Package.Name }

// Version returns package.version.
func (r *Recipe) Version() string { return r.Package.Version }

// Description returns package.description.
func (r *Recipe) Description() string { return r.Package.Description }

// DefaultArch returns package.arch after defaults (always set by Parse).
func (r *Recipe) DefaultArch() string { return r.Package.Arch }

// TargetArches returns package.arch plus every [arch.*] key, sorted.
func (r *Recipe) TargetArches() []string {
	arches := []string{r.Package.Arch}
	for arch := range r.Arch {
		if !containsStr(arches, arch) {
			arches = append(arches, arch)
		}
	}
	sort.Strings(arches)
	return arches
}

// SplitNames returns sorted subpackage names declared under [split.*].
func (r *Recipe) SplitNames() []string {
	if len(r.Splits) == 0 {
		return nil
	}
	names := make([]string, 0, len(r.Splits))
	for name := range r.Splits {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ResolveTarget merges the base [build] table with [arch.<arch>] overrides
// and the effective build-system preset commands.
func (r *Recipe) ResolveTarget(arch string) ResolvedTarget {
	if arch == "" {
		arch = r.Package.Arch
	}
	strip := true
	if r.Build.Strip != nil {
		strip = *r.Build.Strip
	}
	autoELF := true
	if r.Build.AutoELFDeps != nil {
		autoELF = *r.Build.AutoELFDeps
	}
	stripNonLib := false
	if r.Build.StripNonLib != nil {
		stripNonLib = *r.Build.StripNonLib
	}

	env := make(map[string]string, len(r.Build.Env)+4)
	for k, v := range r.Build.Env {
		env[k] = v
	}
	configure, compile, install := presetCommands(r.Build.System, r.Build.OutOfTree)
	if r.Build.Configure != "" {
		configure = r.Build.Configure
	}
	if r.Build.Compile != "" {
		compile = r.Build.Compile
	}
	if r.Build.Install != "" {
		install = r.Build.Install
	}

	t := ResolvedTarget{
		Arch:        arch,
		LibDir:      r.Build.LibDir,
		StripNonLib: stripNonLib,
		Strip:       strip,
		AutoELFDeps: autoELF,
		OutOfTree:   r.Build.OutOfTree,
		Subdir:      r.Build.Subdir,
		Env:         env,
		Prepare:     r.Build.Prepare,
		Configure:   configure,
		Compile:     compile,
		Check:       r.Build.Check,
		Install:     install,
	}

	if arch == "i386" && t.LibDir == "/usr/lib" {
		t.LibDir = "/usr/lib32"
	}

	if ov, ok := r.Arch[arch]; ok {
		if ov.LibDir != "" {
			t.LibDir = ov.LibDir
		}
		if ov.StripNonLib != nil {
			t.StripNonLib = *ov.StripNonLib
		}
		for k, v := range ov.Env {
			t.Env[k] = v
		}
		if ov.Prepare != "" {
			t.Prepare = ov.Prepare
		}
		if ov.Configure != "" {
			t.Configure = ov.Configure
		}
		if ov.Compile != "" {
			t.Compile = ov.Compile
		}
		if ov.Install != "" {
			t.Install = ov.Install
		}
	}
	return t
}

// Stages returns the ordered command stages for a resolved target. Empty
// commands are omitted. Stage names are used for log classification.
func (t ResolvedTarget) Stages() []Stage {
	all := []Stage{
		{Name: "prepare", Command: t.Prepare},
		{Name: "configure", Command: t.Configure},
		{Name: "compile", Command: t.Compile},
		{Name: "check", Command: t.Check},
		{Name: "install", Command: t.Install},
	}
	out := make([]Stage, 0, len(all))
	for _, s := range all {
		if strings.TrimSpace(s.Command) != "" {
			out = append(out, s)
		}
	}
	return out
}

// Stage is one named build command.
type Stage struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// EffectiveImage returns the OCI image to use: the pipeline override when
// set, otherwise a minimal default. Recipes carry no image in pkgbuilder
// format, so pipeline authors should normally set one.
func (r *Recipe) EffectiveImage(pipelineImage string) string {
	if pipelineImage != "" {
		return pipelineImage
	}
	return "alpine:3.20"
}

func presetCommands(system string, outOfTree bool) (configure, compile, install string) {
	switch system {
	case "autotools":
		src := "."
		if outOfTree {
			src = "$SRCDIR"
		}
		return src + "/configure --prefix=/usr --libdir=$LIBDIR",
			"make -j$JOBS",
			"make DESTDIR=$PKGDIR install"
	case "cmake":
		return "cmake -S $SRCDIR -B $BUILDDIR -DCMAKE_INSTALL_PREFIX=/usr -DCMAKE_INSTALL_LIBDIR=${LIBDIR#/usr/} -DCMAKE_BUILD_TYPE=Release",
			"cmake --build $BUILDDIR -j$JOBS",
			"DESTDIR=$PKGDIR cmake --install $BUILDDIR"
	case "meson":
		return "meson setup $BUILDDIR $SRCDIR --prefix=/usr --libdir=$LIBDIR --buildtype=release",
			"ninja -C $BUILDDIR -j$JOBS",
			"DESTDIR=$PKGDIR ninja -C $BUILDDIR install"
	case "go":
		return "",
			"go build -trimpath -o $BUILDDIR/$PKGNAME .",
			"install -Dm755 $BUILDDIR/$PKGNAME $PKGDIR/usr/bin/$PKGNAME"
	case "cargo":
		return "",
			"cargo build --release --locked",
			"install -Dm755 target/release/$PKGNAME $PKGDIR/usr/bin/$PKGNAME"
	default: // custom
		return "", "", ""
	}
}

func containsStr(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}
