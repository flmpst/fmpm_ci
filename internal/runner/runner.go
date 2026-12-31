package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"forgeci/internal/config"
	"forgeci/internal/recipe"
	"forgeci/internal/runner/oci"
	"forgeci/internal/runnerproto"
)

// Runner polls the control server and executes leased jobs in isolated OCI
// containers.
type Runner struct {
	cfg    *config.Runner
	log    *slog.Logger
	client *Client
	rt     oci.Runtime

	mu      sync.Mutex
	running map[string]*jobRun
	jobsWG  sync.WaitGroup
}

type jobRun struct {
	cancel   context.CancelCauseFunc
	canceled bool
}

// New prepares a runner (client + runtime). Pairing happens in Run.
func New(cfg *config.Runner, logger *slog.Logger) (*Runner, error) {
	if logger == nil {
		logger = slog.Default()
	}
	client, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	rt, err := oci.New(cfg.OCI.Runtime)
	if err != nil {
		return nil, err
	}
	return &Runner{cfg: cfg, log: logger, client: client, rt: rt, running: map[string]*jobRun{}}, nil
}

// Run starts the runner and blocks until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := r.rt.Check(checkCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("OCI runtime check: %w", err)
	}
	if err := r.ensurePaired(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(r.cfg.Workdir, 0o750); err != nil {
		return fmt.Errorf("create workdir: %w", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	go func() {
		defer wg.Done()
		r.heartbeatLoop(hbCtx)
	}()
	go func() {
		defer wg.Done()
		r.pollLoop(ctx)
	}()
	<-ctx.Done()
	hbCancel()
	wg.Wait()
	r.jobsWG.Wait()
	return nil
}

// RunningJobs returns currently executing job IDs (heartbeat payload).
func (r *Runner) RunningJobs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.running))
	for id := range r.running {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (r *Runner) ensurePaired(ctx context.Context) error {
	st, err := LoadState(r.cfg.StateFile)
	if err != nil {
		return fmt.Errorf("load runner state: %w", err)
	}
	if st != nil && st.APIKey != "" {
		r.client.SetKey(st.APIKey)
		r.log.Info("loaded paired runner credentials", "runner_id", st.RunnerID, "state_file", r.cfg.StateFile)
		return nil
	}
	if r.cfg.APIKey != "" {
		r.client.SetKey(r.cfg.APIKey)
		r.log.Info("using api_key from configuration")
		return nil
	}
	if r.cfg.PairToken == "" {
		return fmt.Errorf("runner is not paired: set pair_token once, or api_key, in the runner config")
	}
	r.log.Info("pairing with control server", "control", r.cfg.ControlURL, "name", r.cfg.Name)
	resp, err := r.client.Register(ctx, runnerproto.RegisterRequest{
		PairToken:    r.cfg.PairToken,
		Name:         r.cfg.Name,
		Labels:       r.cfg.Labels,
		Capabilities: r.cfg.Capabilities,
		Arch:         r.cfg.Arch,
	})
	if err != nil {
		return fmt.Errorf("pair runner: %w", err)
	}
	r.client.SetKey(resp.APIKey)
	if err := SaveState(r.cfg.StateFile, &State{RunnerID: resp.RunnerID, APIKey: resp.APIKey}); err != nil {
		return fmt.Errorf("save runner state: %w", err)
	}
	r.log.Info("pairing succeeded; credential saved", "runner_id", resp.RunnerID, "state_file", r.cfg.StateFile)
	return nil
}

func (r *Runner) heartbeatLoop(ctx context.Context) {
	interval := time.Duration(r.cfg.HeartbeatSeconds) * time.Second
	if interval <= 0 {
		interval = 15 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			hctx, cancel := context.WithTimeout(ctx, interval)
			resp, err := r.client.Heartbeat(hctx, r.RunningJobs())
			cancel()
			if err != nil {
				r.log.Warn("heartbeat failed", "err", err)
				continue
			}
			for _, jobID := range resp.CancelJobs {
				r.log.Info("cancel requested by server", "job", jobID)
				r.cancelJob(jobID)
			}
		}
	}
}

func (r *Runner) pollLoop(ctx context.Context) {
	slots := make(chan struct{}, r.cfg.MaxParallel)
	for {
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		if ctx.Err() != nil {
			return
		}
		pctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		resp, err := r.client.Poll(pctx, 1)
		cancel()
		if err != nil {
			<-slots
			if ctx.Err() != nil {
				return
			}
			r.log.Warn("poll failed; retrying", "err", err)
			sleepCtx(ctx, 5*time.Second)
			continue
		}
		if resp.Job == nil {
			<-slots
			wait := time.Duration(resp.RetryAfterSeconds) * time.Second
			if wait <= 0 {
				wait = time.Duration(r.cfg.PollSeconds) * time.Second
			}
			sleepCtx(ctx, wait)
			continue
		}
		spec := resp.Job
		if err := r.startJob(ctx, spec, func() { <-slots }); err != nil {
			r.log.Error("could not start job", "job", spec.JobID, "err", err)
			<-slots
		}
	}
}

// runningCount returns how many jobs are executing (the in-flight poll holds
// one slot token, so subtract it).
func runningCount(slots chan struct{}) int {
	n := len(slots) - 1
	if n < 0 {
		n = 0
	}
	return n
}

func sleepCtx(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (r *Runner) startJob(parent context.Context, spec *runnerproto.JobSpec, release func()) error {
	jobCtx, cancel := context.WithCancelCause(parent)
	jobCtx, timeoutCancel := context.WithTimeout(jobCtx, time.Duration(effectiveTimeout(r.cfg, spec))*time.Second)
	var run *jobRun
	run = &jobRun{cancel: func(cause error) {
		cancel(cause)
		r.mu.Lock()
		run.canceled = true
		r.mu.Unlock()
	}}

	r.mu.Lock()
	if _, exists := r.running[spec.JobID]; exists {
		r.mu.Unlock()
		cancel(nil)
		timeoutCancel()
		return fmt.Errorf("job %s already running", spec.JobID)
	}
	r.running[spec.JobID] = run
	r.mu.Unlock()

	r.jobsWG.Add(1)
	go func() {
		defer func() {
			r.jobsWG.Done()
			timeoutCancel()
			cancel(nil)
			release()
			r.mu.Lock()
			delete(r.running, spec.JobID)
			r.mu.Unlock()
		}()
		r.executeJob(jobCtx, spec)
	}()
	return nil
}

func effectiveTimeout(cfg *config.Runner, spec *runnerproto.JobSpec) int {
	if spec.TimeoutSeconds > 0 {
		return spec.TimeoutSeconds
	}
	if cfg.JobTimeoutSeconds > 0 {
		return cfg.JobTimeoutSeconds
	}
	return 6 * 3600
}

func (r *Runner) cancelJob(jobID string) {
	r.mu.Lock()
	run, ok := r.running[jobID]
	r.mu.Unlock()
	if ok {
		run.cancel(errCanceled)
	}
}

var (
	errCanceled = errors.New("cancelled by user")
	errTimeout  = errors.New("job timed out")
)

// executeJob downloads inputs, runs the OCI build stages, uploads artifacts
// and reports the terminal state. All paths are per-job and removed after.
func (r *Runner) executeJob(ctx context.Context, spec *runnerproto.JobSpec) {
	started := time.Now()
	jobID := spec.JobID
	logBuf := NewLogBuffer(jobID, r.client.SendLogs, r.log)
	bufCtx, bufCancel := context.WithCancel(ctx)
	flushed := make(chan struct{})
	go func() {
		logBuf.Run(bufCtx, 2*time.Second)
		close(flushed)
	}()
	finish := func(status, errMsg string) {
		bufCancel()
		<-flushed
		req := runnerproto.CompleteRequest{
			Status:          status,
			Error:           errMsg,
			DurationSeconds: time.Since(started).Seconds(),
		}
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := r.client.Complete(cctx, jobID, req); err != nil {
			r.log.Error("could not report job completion", "job", jobID, "err", err)
		}
		r.log.Info("job finished", "job", jobID, "status", status, "duration", time.Since(started).Round(time.Millisecond))
	}

	fail := func(err error) {
		switch failureStatus(ctx) {
		case "cancelled":
			finish("cancelled", "")
		case "timeout":
			finish("timeout", "job exceeded its time limit")
		default:
			finish("failed", err.Error())
		}
	}

	r.setStatus(ctx, jobID, "preparing", "prepare", "")
	jobDir := filepath.Join(r.cfg.Workdir, "jobs", jobID)
	if err := os.MkdirAll(jobDir, 0o750); err != nil {
		fail(fmt.Errorf("create workspace: %w", err))
		return
	}
	defer os.RemoveAll(jobDir)

	parsed, err := recipe.Parse([]byte(spec.Recipe))
	if err != nil {
		logBuf.Add("prepare", "error", "recipe rejected by runner: "+err.Error())
		fail(fmt.Errorf("invalid recipe: %w", err))
		return
	}
	arch := r.recipeArch()
	target := parsed.ResolveTarget(arch)
	logBuf.Add("prepare", "info", fmt.Sprintf("building %s %s for %s with image %s",
		parsed.Name(), parsed.Version(), arch, spec.Image))

	// --- layout ---
	srcDir := filepath.Join(jobDir, "src")
	buildDir := srcDir
	if target.OutOfTree {
		buildDir = filepath.Join(jobDir, "build")
	}
	pkgDir := filepath.Join(jobDir, "pkg")
	for _, d := range []string{srcDir, buildDir, pkgDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			fail(fmt.Errorf("create workspace dir: %w", err))
			return
		}
	}

	// --- per-user build cache ---
	cacheDir := ""
	if !r.cfg.CacheDisabled {
		cacheDir = filepath.Join(r.cfg.CacheDir, cacheScope(spec.CacheScope))
		if err := os.MkdirAll(cacheDir, 0o750); err != nil {
			fail(fmt.Errorf("create build cache: %w", err))
			return
		}
	}

	// --- sources ---
	if err := r.fetchSources(ctx, jobDir, srcDir, parsed, logBuf); err != nil {
		logBuf.Add("prepare", "error", err.Error())
		fail(err)
		return
	}
	if err := r.placeAttachments(ctx, jobDir, spec, logBuf); err != nil {
		logBuf.Add("prepare", "error", err.Error())
		fail(err)
		return
	}
	// Source archives with one top-level directory use that directory.
	if target.Subdir != "" {
		srcDir = filepath.Join(srcDir, target.Subdir)
		if buildDir == filepath.Join(jobDir, "src") {
			buildDir = srcDir
		}
	} else if target.Subdir == "" {
		if top := singleTopDir(srcDir); top != "" {
			srcDir = top
			if !target.OutOfTree {
				buildDir = srcDir
			}
		}
	}

	workspace := func(host string) string {
		rel, err := filepath.Rel(jobDir, host)
		if err != nil || rel == "." {
			return "/workspace"
		}
		return path.Join("/workspace", filepath.ToSlash(rel))
	}

	env := map[string]string{
		"WORKSPACE": "/workspace",
		"SRCDIR":    workspace(srcDir),
		"BUILDDIR":  workspace(buildDir),
		"PKGDIR":    workspace(pkgDir),
		"DESTDIR":   workspace(pkgDir),
		"RECIPEDIR": "/workspace",
		"LIBDIR":    target.LibDir,
		"JOBS":      fmt.Sprintf("%d", effectiveJobs(r.cfg.OCI.CPUs)),
		"PKGNAME":   parsed.Name(),
		"PKGVER":    parsed.Version(),
		"PKGREL":    fmt.Sprintf("%d", parsed.Package.Release),
		"HOME":      "/tmp",
	}
	if cacheDir != "" {
		logBuf.Add("prepare", "info", "build cache enabled: /cache (isolated per user)")
		env["CACHE_DIR"] = "/cache"
		env["XDG_CACHE_HOME"] = "/cache"
		env["CCACHE_DIR"] = "/cache/ccache"
		env["GOCACHE"] = "/cache/go-build"
		env["GOMODCACHE"] = "/cache/go-mod"
	}
	for k, v := range target.Env {
		env[k] = v
	}
	for k, v := range spec.Env {
		env[k] = v
	}

	r.setStatus(ctx, jobID, "running", "build", "")
	stages := target.Stages()
	if len(stages) == 0 {
		logBuf.Add("build", "error", "recipe produced no build commands")
		fail(errors.New("recipe has no build commands"))
		return
	}

	depsScript, err := buildDepsScript(parsed, spec.DepsInstall, spec.DepsCommand)
	if err != nil {
		logBuf.Add("prepare", "error", err.Error())
		fail(err)
		return
	}
	steps := make([]buildStep, 0, len(stages)+1)
	if depsScript != "" {
		steps = append(steps, buildStep{Name: "deps", Command: depsScript})
		logBuf.Add("deps", "info", fmt.Sprintf(
			"installing build dependencies (mode=%s, %d declared in [depends].build)",
			spec.DepsInstall, len(parsed.Depends.Build)))
		if !spec.Network && !r.cfg.OCI.Network {
			logBuf.Add("deps", "warn", "network is disabled; installation only works from packages already in the image")
		}
	}
	for _, st := range stages {
		stepDir := workspace(srcDir)
		if target.OutOfTree && st.Name != "prepare" {
			stepDir = workspace(buildDir)
		}
		steps = append(steps, buildStep{Name: st.Name, Command: st.Command, Workdir: stepDir})
		logBuf.Add(st.Name, "info", st.Command)
	}
	if wantsFLPArtifact(spec.Artifacts) {
		if err := os.WriteFile(filepath.Join(jobDir, "recipe.toml"), []byte(spec.Recipe), 0o644); err != nil {
			fail(fmt.Errorf("write recipe.toml for pack stage: %w", err))
			return
		}
		packCmd := fmt.Sprintf(`mkdir -p "$WORKSPACE/out"
if ! command -v pkgbuilder >/dev/null 2>&1; then
  echo "forgeci: .flp artifact requested but pkgbuilder is not installed in the build image" >&2
  exit 1
fi
pkgbuilder pack --allow-root --pkgdir "$PKGDIR" --arch %s -o "$WORKSPACE/out" "$WORKSPACE/recipe.toml"`, shellQuote(target.Arch))
		steps = append(steps, buildStep{Name: "pack", Command: packCmd})
		logBuf.Add("pack", "info", packCmd)
	}

	mounts := []oci.Mount{{Source: jobDir, Target: "/workspace"}}
	if cacheDir != "" {
		mounts = append(mounts, oci.Mount{Source: cacheDir, Target: "/cache"})
	}

	// Every step runs in one container so dependency installs, exported
	// variables and any other rootfs changes persist across stages. Stage
	// markers in the script keep log attribution intact.
	tracker := newStageTracker(steps[0].Name)
	stdout := &stageWriter{buf: logBuf, tracker: tracker, level: "info"}
	stderr := &stageWriter{buf: logBuf, tracker: tracker, level: "error"}
	runErr := r.rt.Run(ctx, oci.Spec{
		Image:        spec.Image,
		Name:         containerName(jobID, "build"),
		Workdir:      workspace(srcDir),
		Commands:     []string{buildScript(steps, workspace(srcDir))},
		Env:          env,
		Network:      spec.Network || r.cfg.OCI.Network,
		CPUs:         r.cfg.OCI.CPUs,
		MemoryMB:     r.cfg.OCI.MemoryMB,
		PidsLimit:    r.cfg.OCI.PidsLimit,
		Mounts:       mounts,
		ReadOnlyRoot: depsScript == "",
		Stdout:       stdout,
		Stderr:       stderr,
	})
	stdout.Flush()
	stderr.Flush()
	if runErr != nil {
		runErr = fmt.Errorf("stage %s: %w", tracker.get(), runErr)
	}

	if runErr != nil {
		logBuf.Add(tracker.get(), "error", runErr.Error())
		fail(runErr)
		return
	}

	// --- artifacts ---
	var uploaded int
	if len(spec.Artifacts) > 0 {
		r.setStatus(ctx, jobID, "uploading", "upload", "")
		n, err := r.collectArtifacts(ctx, jobDir, spec, logBuf)
		uploaded = n
		if err != nil {
			logBuf.Add("upload", "error", err.Error())
			fail(fmt.Errorf("artifact upload: %w", err))
			return
		}
	}
	logBuf.Add("complete", "info", fmt.Sprintf("build succeeded (%d artifact(s) uploaded)", uploaded))
	finish("success", "")
}

// failureStatus classifies why a job stopped. Cancellation is checked via the
// context cause so it wins over a deadline that may also be set.
func failureStatus(ctx context.Context) string {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errCanceled), errors.Is(cause, context.Canceled):
		return "cancelled"
	case errors.Is(cause, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}

func (r *Runner) setStatus(ctx context.Context, jobID, status, stage, errMsg string) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := r.client.Status(cctx, jobID, status, stage, errMsg); err != nil {
		r.log.Warn("could not report job status", "job", jobID, "status", status, "err", err)
	}
}

// recipeArch maps the configured runner arch to a recipe arch name.
func (r *Runner) recipeArch() string {
	switch r.cfg.Arch {
	case "", "amd64", "x86_64":
		if r.cfg.Arch == "" {
			return recipe.HostArch()
		}
		return "x86_64"
	case "arm64", "aarch64":
		return "aarch64"
	case "386", "i386":
		return "i386"
	default:
		return r.cfg.Arch
	}
}

// fetchSources downloads every [[sources]] entry and extracts archives.
func (r *Runner) fetchSources(ctx context.Context, jobDir, srcDir string, parsed *recipe.Recipe, logs *LogBuffer) error {
	for i, src := range parsed.Sources {
		name := src.Filename
		if name == "" {
			name = sourceName(src.URL)
		}
		dest, ok := safeJoin(filepath.Join(jobDir, "downloads"), name)
		if !ok {
			return fmt.Errorf("source %d has an unsafe filename %q", i, name)
		}
		logs.Add("prepare", "info", fmt.Sprintf("fetching source %s", src.URL))
		sum, err := r.download(ctx, src.URL, dest, src.SHA256, src.SkipVerify)
		if err != nil {
			return fmt.Errorf("source %d (%s): %w", i, src.URL, err)
		}
		logs.Add("prepare", "info", fmt.Sprintf("source %s sha256 %s", name, sum))
		if src.NoExtract {
			dst := filepath.Join(srcDir, filepath.Base(dest))
			if err := copyFile(dest, dst, 0o640); err != nil {
				return err
			}
			continue
		}
		if err := extractArchive(ctx, dest, srcDir); err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
	}
	return nil
}

func (r *Runner) placeAttachments(ctx context.Context, jobDir string, spec *runnerproto.JobSpec, logs *LogBuffer) error {
	for _, a := range spec.Attachments {
		target := a.Path
		if target == "" {
			target = a.Name
		}
		dest, ok := safeJoin(jobDir, target)
		if !ok {
			if a.Required {
				return fmt.Errorf("attachment %q has an unsafe path %q", a.Name, target)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
			return err
		}
		logs.Add("prepare", "info", "placing attachment "+target)
		tmp := dest + ".part"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
		if err != nil {
			return err
		}
		h := sha256.New()
		err = r.client.DownloadAttachment(ctx, a.SHA256, io.MultiWriter(f, h))
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			got := hex.EncodeToString(h.Sum(nil))
			if !strings.EqualFold(got, a.SHA256) {
				err = fmt.Errorf("attachment %q sha256 mismatch (got %s)", a.Name, got)
			}
		}
		if err == nil {
			mode := os.FileMode(0o640)
			if a.Executable {
				mode = 0o750
			}
			if err = os.Chmod(tmp, mode); err == nil {
				err = os.Rename(tmp, dest)
			}
		}
		if err != nil {
			os.Remove(tmp)
			if a.Required {
				return err
			}
			logs.Add("prepare", "warn", "optional attachment failed: "+err.Error())
		}
	}
	return nil
}

const maxSourceDownloadBytes int64 = 4 << 30 // 4 GiB

func effectiveJobs(ociCPUs float64) int {
	if ociCPUs >= 1 {
		return int(ociCPUs)
	}
	if ociCPUs > 0 {
		return 1
	}
	if n := runtime.NumCPU(); n > 0 {
		return n
	}
	return 1
}

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		if isBlockedIP(ip.IP) {
			return nil, fmt.Errorf("blocked download address %s (%s)", host, ip.IP)
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no routable address for %s", host)
}

// download streams url to dest, verifying sha256 unless skipVerify.
func (r *Runner) download(ctx context.Context, rawURL, dest, wantSHA string, skipVerify bool) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("unsupported source URL scheme: %q", rawURL)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "curl/8.12.1")
	req.Header.Set("Accept", "*/*")
	resp, err := r.downloadClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	lowerDest := strings.ToLower(dest)
	if strings.HasPrefix(ct, "text/html") && !strings.HasSuffix(lowerDest, ".html") && !strings.HasSuffix(lowerDest, ".htm") {
		return "", fmt.Errorf("unexpected HTML response (%s) for %s", ct, filepath.Base(dest))
	}
	tmp := dest + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxSourceDownloadBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxSourceDownloadBytes {
		err = fmt.Errorf("source download exceeded %d byte limit", maxSourceDownloadBytes)
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if !skipVerify && wantSHA != "" && !strings.EqualFold(sum, wantSHA) {
		os.Remove(tmp)
		return sum, fmt.Errorf("sha256 mismatch: expected %s, got %s", wantSHA, sum)
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return sum, err
	}
	return sum, nil
}

// downloadClient returns the SSRF-hardened HTTP client used for source downloads.
func (r *Runner) downloadClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Minute,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           safeDialContext,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("blocked redirect to scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}
}

// collectArtifacts uploads files matching the pipeline's globs.
func (r *Runner) collectArtifacts(ctx context.Context, jobDir string, spec *runnerproto.JobSpec, logs *LogBuffer) (int, error) {
	seen := map[string]bool{}
	var files []string
	for _, pattern := range spec.Artifacts {
		matches, err := doublestar.FilepathGlob(filepath.Join(jobDir, filepath.FromSlash(pattern)))
		if err != nil {
			return 0, fmt.Errorf("invalid artifact pattern %q: %w", pattern, err)
		}
		for _, m := range matches {
			if !inside(jobDir, m) {
				continue
			}
			st, err := os.Lstat(m)
			if err != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if !seen[m] {
				seen[m] = true
				files = append(files, m)
			}
		}
	}
	sort.Strings(files)
	for _, file := range files {
		rel, err := filepath.Rel(jobDir, file)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		sum, size, err := hashFile(file)
		if err != nil {
			return 0, err
		}
		logs.Add("upload", "info", fmt.Sprintf("uploading artifact %s (%d bytes)", rel, size))
		f, err := os.Open(file)
		if err != nil {
			return 0, err
		}
		err = r.client.UploadArtifact(ctx, spec.JobID, rel, f, size, sum)
		f.Close()
		if err != nil {
			return 0, err
		}
	}
	return len(files), nil
}

func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// sourceName derives a download filename from a URL.
func sourceName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err == nil && u.Path != "" {
		if b := path.Base(u.Path); b != "" && b != "." && b != "/" {
			return b
		}
	}
	return "source.bin"
}

// singleTopDir returns the only directory directly under root (ignoring
// co-staged no_extract files such as patches or configs, matching pkgbuilder).
func singleTopDir(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	var dir string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if dir != "" {
			return ""
		}
		dir = e.Name()
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(root, dir)
}

func extractArchive(ctx context.Context, file, dest string) error {
	absFile, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	lower := strings.ToLower(absFile)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return runExtract(ctx, "unzip", "-q", "-o", "--", absFile, "-d", absDest)
	case strings.HasSuffix(lower, ".tar"), strings.Contains(lower, ".tar."), strings.HasSuffix(lower, ".tgz"),
		strings.HasSuffix(lower, ".txz"), strings.HasSuffix(lower, ".tbz2"):
		return runExtract(ctx, "tar", "--no-same-owner", "--no-same-permissions", "-xf", absFile, "-C", absDest)
	default:
		// Unknown archive type: keep the file in the source directory.
		return copyFile(absFile, filepath.Join(absDest, filepath.Base(absFile)), 0o640)
	}
}

func runExtract(ctx context.Context, bin string, args ...string) error {
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", bin, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// inside reports whether p is inside root (after cleaning).
func inside(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(filepath.Separator))
}

// safeJoin joins a user-supplied relative path under root, rejecting absolute
// paths, traversal segments, backslashes and NUL bytes.
func safeJoin(root, rel string) (string, bool) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return "", false
	}
	rel = filepath.FromSlash(rel)
	if filepath.IsAbs(rel) || (len(rel) > 1 && rel[1] == ':') {
		return "", false
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.Join(root, clean), true
}

// cacheScope turns the job's user identifier into a safe, stable directory
// name. The hash suffix prevents collisions between distinct identifiers
// that sanitize to the same text (e.g. "a/b" and "a_b").
func cacheScope(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "anonymous"
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
		if b.Len() >= 32 {
			break
		}
	}
	prefix := b.String()
	if prefix == "" {
		prefix = "user"
	}
	sum := sha256.Sum256([]byte(raw))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

func containerName(jobID, stage string) string {
	stage = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(stage))
	return fmt.Sprintf("forgeci-%s-%s", jobID, stage)
}

func wantsFLPArtifact(patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(strings.ToLower(p), ".flp") {
			return true
		}
	}
	return false
}
