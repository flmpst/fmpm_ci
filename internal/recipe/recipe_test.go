package recipe

import (
	"strings"
	"testing"
)

const validRecipe = `
[package]
name = "zlib"
version = "1.3.1"
release = 2
description = "Compression library implementing the deflate method"
homepage = "https://zlib.net/"
licenses = ["Zlib"]
tags = ["core", "libs"]
builder = "alhsk"
essential = true
multi_arch = "same"
impact = "reboot"

[[sources]]
url = "https://zlib.net/zlib-1.3.1.tar.xz"
sha256 = "38ef96b8dfe510d42707d9c781877914792541133e1870841463bfa73f883e32"

[[sources]]
url = "https://example.com/zlib.patch"
filename = "patches/fix.patch"
skip_verify = true

[depends]
build = ["gcc", "make"]
run = []

[build]
system = "custom"
out_of_tree = false
configure = "./configure --prefix=/usr --libdir=$LIBDIR"
compile = "make -j$JOBS"
install = "make DESTDIR=$PKGDIR install"
env = { CFLAGS = "-O2 -pipe" }

[arch.i386]
libdir = "/usr/lib32"
env = { CC = "gcc -m32" }

[split.zlib-devel]
description = "zlib headers"
files = ["/usr/include/zlib.h"]
tags = ["devel"]

post_commit = "echo packaged $PKGNAME"
`

func TestParseValid(t *testing.T) {
	r, err := Parse([]byte(validRecipe))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if r.Name() != "zlib" || r.Version() != "1.3.1" {
		t.Errorf("name/version = %s/%s", r.Name(), r.Version())
	}
	if r.Package.Release != 2 || r.Package.MultiArch != "same" {
		t.Errorf("package fields lost: %+v", r.Package)
	}
	if len(r.Sources) != 2 || len(r.Depends.Build) != 2 || len(r.Splits) != 1 {
		t.Fatalf("sections lost: %d/%d/%d", len(r.Sources), len(r.Depends.Build), len(r.Splits))
	}
	if r.Sources[1].SHA256 != "" || !r.Sources[1].SkipVerify {
		t.Error("skip_verify source mutated")
	}
	if got := r.SplitNames(); len(got) != 1 || got[0] != "zlib-devel" {
		t.Errorf("splits = %v", got)
	}

	base := r.ResolveTarget("x86_64")
	if base.LibDir != "/usr/lib" || base.Configure == "" || base.Compile == "" || base.Install == "" {
		t.Errorf("base target = %+v", base)
	}
	if base.Env["CFLAGS"] != "-O2 -pipe" {
		t.Errorf("build env lost: %v", base.Env)
	}
	stages := base.Stages()
	if len(stages) != 3 || stages[0].Name != "configure" || stages[2].Name != "install" {
		t.Errorf("stages = %+v", stages)
	}

	i386 := r.ResolveTarget("i386")
	if i386.LibDir != "/usr/lib32" {
		t.Errorf("i386 libdir = %q", i386.LibDir)
	}
	if i386.Env["CC"] != "gcc -m32" || i386.Env["CFLAGS"] != "-O2 -pipe" {
		t.Errorf("i386 env merge = %v", i386.Env)
	}
}

func TestParseMinimalDefaults(t *testing.T) {
	r, err := Parse([]byte(`
[package]
name = "hello"
version = "1.0"
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if r.Package.Release != 1 {
		t.Errorf("release = %d", r.Package.Release)
	}
	if r.Package.Arch != HostArch() {
		t.Errorf("arch = %q, want %q", r.Package.Arch, HostArch())
	}
	if r.Package.MultiArch != "none" || r.Package.Impact != "none" {
		t.Errorf("defaults not applied: %+v", r.Package)
	}
	if r.Build.System != "custom" || r.Build.LibDir != "/usr/lib" {
		t.Errorf("build defaults not applied: %+v", r.Build)
	}
	if r.EffectiveImage("") != "alpine:3.20" {
		t.Error("default image missing")
	}
	if r.EffectiveImage("archlinux:base-devel") != "archlinux:base-devel" {
		t.Error("pipeline image should win")
	}
}

func TestPresetCommands(t *testing.T) {
	r, err := Parse([]byte(`
[package]
name = "t"
version = "1"
arch = "x86_64"

[build]
system = "autotools"
out_of_tree = true
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	target := r.ResolveTarget("x86_64")
	if !strings.HasPrefix(target.Configure, "$SRCDIR/configure") {
		t.Errorf("configure = %q", target.Configure)
	}
	if !target.OutOfTree {
		t.Error("out_of_tree lost")
	}

	// i386 gets the multilib libdir by default.
	r2, err := Parse([]byte(`
[package]
name = "t2"
version = "1"
arch = "i386"
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := r2.ResolveTarget("i386").LibDir; got != "/usr/lib32" {
		t.Errorf("i386 default libdir = %q", got)
	}
}

func TestParseTOMLSyntaxError(t *testing.T) {
	_, err := Parse([]byte("package = [broken"))
	if err == nil {
		t.Fatal("expected error")
	}
	if _, ok := err.(*ParseError); !ok {
		t.Errorf("err type = %T", err)
	}
	if !strings.Contains(err.Error(), "invalid recipe TOML") {
		t.Errorf("err = %v", err)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	cases := []string{
		`[package]
name = "x"
version = "1"
bogus_key = true`,
		`[package]
name = "x"
version = "1"
[build]
system = "custom"
not_a_field = 1`,
		`[package]
name = "x"
version = "1"
[[sources]]
url = "https://example.com/a"
sha256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
unknown = "x"`,
	}
	for i, doc := range cases {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("case %d: unknown field accepted", i)
		}
	}
}

func TestValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want string
	}{
		{"missing name", `
[package]
version = "1"`, "package.name: is required"},
		{"missing version", `
[package]
name = "x"`, "package.version: is required"},
		{"name with colon", `
[package]
name = "a:b"
version = "1"`, "contains invalid characters"},
		{"bad multi_arch", `
[package]
name = "x"
version = "1"
multi_arch = "bogus"`, "package.multi_arch: invalid value"},
		{"bad impact", `
[package]
name = "x"
version = "1"
impact = "world"`, "package.impact: invalid value"},
		{"bad system", `
[package]
name = "x"
version = "1"
[build]
system = "makefile"`, "build.system: invalid value"},
		{"source without sha", `
[package]
name = "x"
version = "1"
[[sources]]
url = "https://example.com/a.tar.gz"`, "sha256: is required"},
		{"source bad sha", `
[package]
name = "x"
version = "1"
[[sources]]
url = "https://example.com/a.tar.gz"
sha256 = "xyz"`, "must be 64 hex"},
		{"source filename traversal", `
[package]
name = "x"
version = "1"
[[sources]]
url = "https://example.com/a.tar.gz"
sha256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
filename = "../../etc/passwd"`, ".. segments"},
		{"relative libdir", `
[package]
name = "x"
version = "1"
[build]
libdir = "usr/lib"`, "must be an absolute path"},
		{"subdir traversal", `
[package]
name = "x"
version = "1"
[build]
subdir = "../outside"`, ".. segments"},
		{"bad env key", `
[package]
name = "x"
version = "1"
[build.env]
"BAD-KEY" = "1"`, "invalid environment variable name"},
		{"split without files", `
[package]
name = "x"
version = "1"
[split.x-devel]
description = "no files"`, "must specify at least one file pattern"},
		{"split same as package", `
[package]
name = "x"
version = "1"
[split.x]
files = ["/usr/bin/x"]`, "cannot have the same name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.toml))
			if err == nil {
				t.Fatalf("expected validation error containing %q", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %q, want substring %q", err.Error(), c.want)
			}
		})
	}
}

func TestStructuredErrors(t *testing.T) {
	_, err := Parse([]byte(`
[package]
name = "x"`))
	ve, ok := err.(ValidationErrors)
	if !ok {
		t.Fatalf("err type = %T", err)
	}
	if len(ve) != 1 || ve[0].Field != "package.version" {
		t.Errorf("structured errors = %+v", ve)
	}
}

func TestValidateRelativePathUnit(t *testing.T) {
	good := []string{"a", "a/b", "dir/file.txt", "patches/fix.patch", ".config"}
	for _, p := range good {
		if err := validateRelativePath(p); err != nil {
			t.Errorf("good path %q rejected: %v", p, err)
		}
	}
	bad := []string{"", "/abs", "../up", "a/../../b", "a\\b", "a/./../b", "."}
	for _, p := range bad {
		if err := validateRelativePath(p); err == nil {
			t.Errorf("bad path %q accepted", p)
		}
	}
}
