package recipe

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

var (
	envKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	sha256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	archKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)
)

// normalizeAndValidate applies pkgbuilder defaults and validates the recipe.
func (r *Recipe) normalizeAndValidate() error {
	var errs ValidationErrors
	add := func(field, format string, args ...interface{}) {
		errs = append(errs, &ValidationError{Field: field, Message: fmt.Sprintf(format, args...)})
	}

	// --- defaults ---
	if r.Package.Release <= 0 {
		r.Package.Release = 1
	}
	if r.Package.Arch == "" {
		r.Package.Arch = HostArch()
	}
	if r.Package.MultiArch == "" {
		r.Package.MultiArch = "none"
	}
	if r.Package.Impact == "" {
		r.Package.Impact = "none"
	}
	if r.Build.System == "" {
		r.Build.System = "custom"
	}
	if r.Build.LibDir == "" {
		r.Build.LibDir = "/usr/lib"
	}
	if r.Depends.Build == nil {
		r.Depends.Build = []string{}
	}
	if r.Depends.Run == nil {
		r.Depends.Run = []string{}
	}

	// --- package ---
	name := strings.TrimSpace(r.Package.Name)
	if name == "" {
		add("package.name", "is required")
	} else {
		if len(name) > 128 {
			add("package.name", "must be at most 128 characters")
		}
		if strings.ContainsAny(name, " \t\r\n/:\\") || strings.ContainsRune(name, 0) {
			add("package.name", "%q contains invalid characters", name)
		}
	}
	if strings.TrimSpace(r.Package.Version) == "" {
		add("package.version", "is required")
	} else if len(r.Package.Version) > 128 || strings.ContainsAny(r.Package.Version, " \t\r\n") {
		add("package.version", "must be at most 128 characters without whitespace")
	}
	if len(r.Package.Description) > 4096 {
		add("package.description", "must be at most 4096 characters")
	}
	if !archKeyRe.MatchString(r.Package.Arch) {
		add("package.arch", "invalid architecture %q", r.Package.Arch)
	}
	if !containsStr(ValidMultiArch, r.Package.MultiArch) {
		add("package.multi_arch", "invalid value %q (allowed: %s)", r.Package.MultiArch,
			strings.Join(ValidMultiArch, ", "))
	}
	if !containsStr(ValidImpact, r.Package.Impact) {
		add("package.impact", "invalid value %q (allowed: %s)", r.Package.Impact,
			strings.Join(ValidImpact, ", "))
	}

	// --- build ---
	if !containsStr(ValidSystems, r.Build.System) {
		add("build.system", "invalid value %q (allowed: %s)", r.Build.System,
			strings.Join(ValidSystems, ", "))
	}
	if r.Build.Subdir != "" {
		if err := validateRelativePath(r.Build.Subdir); err != nil {
			add("build.subdir", "%s", err)
		}
	}
	if r.Build.LibDir != "" {
		if !strings.HasPrefix(r.Build.LibDir, "/") || strings.Contains(r.Build.LibDir, "..") {
			add("build.libdir", "must be an absolute path without ..")
		}
	}
	validateEnv(add, "build.env", r.Build.Env)

	// --- arch overrides ---
	for arch, ov := range r.Arch {
		field := "arch." + arch
		if !archKeyRe.MatchString(arch) {
			add(field, "invalid architecture name %q", arch)
		}
		if ov.LibDir != "" {
			if !strings.HasPrefix(ov.LibDir, "/") || strings.Contains(ov.LibDir, "..") {
				add(field+".libdir", "must be an absolute path without ..")
			}
		}
		validateEnv(add, field+".env", ov.Env)
	}

	// --- sources ---
	seenFiles := map[string]int{}
	for i, src := range r.Sources {
		field := fmt.Sprintf("sources[%d]", i)
		if strings.TrimSpace(src.URL) == "" {
			add(field+".url", "is required")
		} else if strings.ContainsAny(src.URL, "\r\n\t") {
			add(field+".url", "must not contain control characters")
		}
		isHTTP := strings.HasPrefix(src.URL, "http://") || strings.HasPrefix(src.URL, "https://")
		isGit := strings.HasPrefix(src.URL, "git+https://") || strings.HasPrefix(src.URL, "git+http://") || strings.HasPrefix(src.URL, "git://")
		isLocal := strings.TrimSpace(src.URL) != "" && !strings.Contains(src.URL, "://") && validateRelativePath(src.URL) == nil
		if strings.TrimSpace(src.URL) != "" && !isHTTP && !isGit && !isLocal {
			add(field+".url", "must use http://, https://, git+https://, git+http://, git:// scheme, or a relative local file path")
		}
		if isHTTP && !src.SkipVerify && strings.TrimSpace(src.SHA256) == "" {
			add(field+".sha256", "is required for HTTP/HTTPS sources (or set skip_verify = true)")
		}
		if src.SHA256 != "" {
			if !sha256Re.MatchString(strings.ToLower(src.SHA256)) {
				add(field+".sha256", "must be 64 hex characters")
			} else {
				r.Sources[i].SHA256 = strings.ToLower(src.SHA256)
			}
		}
		if src.Filename != "" {
			if err := validateRelativePath(src.Filename); err != nil {
				add(field+".filename", "%s", err)
			} else if prev, dup := seenFiles[src.Filename]; dup {
				add(field+".filename", "duplicate of sources[%d]", prev)
			} else {
				seenFiles[src.Filename] = i
			}
		}
	}

	// --- splits ---
	for splitName, sp := range r.Splits {
		field := "split." + splitName
		if strings.TrimSpace(splitName) == "" || strings.ContainsAny(splitName, " \t\r\n/:\\") {
			add(field, "invalid split name %q", splitName)
		}
		if splitName == r.Package.Name {
			add(field, "cannot have the same name as package.name")
		}
		if len(sp.Files) == 0 {
			add(field+".files", "must specify at least one file pattern")
		}
		for i, f := range sp.Files {
			if strings.TrimSpace(f) == "" {
				add(fmt.Sprintf("%s.files[%d]", field, i), "must not be empty")
			}
		}
		if sp.MultiArch != "" && !containsStr(ValidMultiArch, sp.MultiArch) {
			add(field+".multi_arch", "invalid value %q", sp.MultiArch)
		}
		if sp.Impact != "" && !containsStr(ValidImpact, sp.Impact) {
			add(field+".impact", "invalid value %q", sp.Impact)
		}
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

func validateEnv(add func(field, format string, args ...interface{}), prefix string, env map[string]string) {
	for k, v := range env {
		if !envKeyRe.MatchString(k) {
			add(prefix+"."+k, "invalid environment variable name")
		}
		if strings.ContainsRune(v, 0) {
			add(prefix+"."+k, "value must not contain NUL")
		}
		if strings.ContainsAny(v, "\r\n") {
			add(prefix+"."+k, "value must not contain newlines")
		}
	}
}

// validateRelativePath rejects absolute paths, traversal, backslashes and NUL
// bytes so workspace placement always stays inside the job workspace.
func validateRelativePath(p string) error {
	if p == "" {
		return fmt.Errorf("must not be empty")
	}
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("must not contain NUL")
	}
	if strings.Contains(p, "\\") {
		return fmt.Errorf("must use / separators")
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("must be relative (got absolute path %q)", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return fmt.Errorf("must not contain .. segments (got %q)", p)
		}
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("must stay inside the workspace (got %q)", p)
	}
	return nil
}
