package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"forgeci/internal/db"
	"forgeci/internal/rbac"
	"forgeci/internal/recipe"
)

type runDepsRequest struct {
	SkipPublished  *bool `json:"skip_published"`
	IncludeRunDeps bool  `json:"include_run_deps"`
	DryRun         bool  `json:"dry_run"`
}

func hasRecipeTag(tags []string, want string) bool {
	for _, t := range tags {
		if strings.EqualFold(strings.TrimSpace(t), want) {
			return true
		}
	}
	return false
}

type depChainPlanItem struct {
	Name       string `json:"name"`
	PipelineID string `json:"pipeline_id"`
	RecipeID   string `json:"recipe_id"`
	Wave       int    `json:"wave"`
}

type depChainPlan struct {
	Target           string             `json:"target"`
	Total            int                `json:"total"`
	Waves            [][]string         `json:"waves"`
	Order            []depChainPlanItem `json:"order"`
	SkippedPublished []string           `json:"skipped_published,omitempty"`
	MissingPipelines []string           `json:"missing_pipelines,omitempty"`
	BrokenCycles     []string           `json:"broken_cycles,omitempty"`
}

type depChainStatus struct {
	ID            string   `json:"id"`
	Target        string   `json:"target"`
	Status        string   `json:"status"` // running | success | failed
	CurrentWave   int      `json:"current_wave"`
	TotalWaves    int      `json:"total_waves"`
	Completed     int      `json:"completed"`
	Total         int      `json:"total"`
	ActivePkg     string   `json:"active_pkg,omitempty"`
	FailedPkg     string   `json:"failed_pkg,omitempty"`
	Error         string   `json:"error,omitempty"`
	StartedAt     string   `json:"started_at"`
	FinishedAt    string   `json:"finished_at,omitempty"`
	RecentSkipped []string `json:"skipped_published,omitempty"`
}

var (
	depChainsMu   sync.Mutex
	depChainsList []*depChainStatus
)

const maxStoredDepChains = 20

func recordDepChain(cs *depChainStatus) {
	depChainsMu.Lock()
	defer depChainsMu.Unlock()
	depChainsList = append([]*depChainStatus{cs}, depChainsList...)
	if len(depChainsList) > maxStoredDepChains {
		depChainsList = depChainsList[:maxStoredDepChains]
	}
}

func snapshotDepChains() []depChainStatus {
	depChainsMu.Lock()
	defer depChainsMu.Unlock()
	out := make([]depChainStatus, 0, len(depChainsList))
	for _, c := range depChainsList {
		out = append(out, *c)
	}
	return out
}

func updateDepChain(cs *depChainStatus, fn func(c *depChainStatus)) {
	depChainsMu.Lock()
	defer depChainsMu.Unlock()
	fn(cs)
}

// publishedPkgSet scans repo_publish_dir for *.flp files and extracts package
// names using the "<name>-<digit>..." convention so e.g. "kconfig-6.32.0..."
// matches "kconfig" without matching "kconfigwidgets".
func (s *Server) publishedPkgSet() map[string]bool {
	out := map[string]bool{}
	dir := s.repoPublishDir()
	if dir == "" {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".flp") {
			continue
		}
		pkg := extractFlpPkgName(name)
		if pkg != "" {
			out[pkg] = true
		}
	}
	return out
}

func extractFlpPkgName(filename string) string {
	base := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	for i := 0; i < len(base)-1; i++ {
		if base[i] == '-' && unicode.IsDigit(rune(base[i+1])) {
			return base[:i]
		}
	}
	return ""
}

func (s *Server) planDepWaves(target *db.Pipeline, skipPublished, includeRunDeps bool) (*depChainPlan, map[string]*db.Pipeline, [][]*db.Pipeline, error) {
	allRecipes, err := s.store.ListRecipes()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list recipes: %w", err)
	}
	allPipes, err := s.store.ListPipelines()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list pipelines: %w", err)
	}

	recipeByID := make(map[string]*db.Recipe, len(allRecipes))
	recipeByName := make(map[string]*db.Recipe, len(allRecipes))
	for _, r := range allRecipes {
		recipeByID[r.ID] = r
		if _, exists := recipeByName[r.Name]; !exists {
			recipeByName[r.Name] = r
		}
	}
	pipeByRecipeID := make(map[string]*db.Pipeline, len(allPipes))
	pipeByName := make(map[string]*db.Pipeline, len(allPipes))
	for _, p := range allPipes {
		if _, exists := pipeByRecipeID[p.RecipeID]; !exists {
			pipeByRecipeID[p.RecipeID] = p
		}
		pipeByName[p.Name] = p
	}

	targetRec, ok := recipeByID[target.RecipeID]
	if !ok {
		return nil, nil, nil, fmt.Errorf("target recipe not found")
	}

	published := map[string]bool{}
	if skipPublished {
		published = s.publishedPkgSet()
	}

	depsCache := map[string][]string{}
	getDeps := func(rec *db.Recipe) []string {
		if d, ok := depsCache[rec.ID]; ok {
			return d
		}
		parsed, err := recipe.Parse([]byte(rec.Content))
		if err != nil {
			depsCache[rec.ID] = nil
			return nil
		}
		out := make([]string, 0, len(parsed.Depends.Build))
		seen := map[string]bool{}
		appendUnique := func(items []string) {
			for _, item := range items {
				if item == "" || seen[item] {
					continue
				}
				seen[item] = true
				out = append(out, item)
			}
		}
		appendUnique(parsed.Depends.Build)
		if includeRunDeps || hasRecipeTag(parsed.Package.Tags, "meta") {
			appendUnique(parsed.Depends.Run)
		}
		depsCache[rec.ID] = out
		return out
	}

	visited := map[string]bool{}
	visiting := map[string]bool{}
	skippedSet := map[string]bool{}
	missingSet := map[string]bool{}
	cycleSet := map[string]bool{}
	included := map[string]*db.Pipeline{}
	waveOf := map[string]int{}

	var visit func(name string, isRoot bool) int
	visit = func(name string, isRoot bool) int {
		if visited[name] {
			return waveOf[name]
		}
		if visiting[name] {
			cycleSet[name] = true
			return -1
		}
		if !isRoot && published[name] {
			skippedSet[name] = true
			visited[name] = true
			waveOf[name] = -1
			return -1
		}
		rec := recipeByName[name]
		var pipe *db.Pipeline
		if isRoot {
			rec = targetRec
			pipe = target
		} else if rec != nil {
			pipe = pipeByRecipeID[rec.ID]
			if pipe == nil {
				pipe = pipeByName[name]
			}
		}
		if rec == nil || pipe == nil {
			missingSet[name] = true
			visited[name] = true
			waveOf[name] = -1
			return -1
		}

		visiting[name] = true
		maxDepWave := -1
		for _, dep := range getDeps(rec) {
			if dep == name {
				cycleSet[name] = true
				continue
			}
			w := visit(dep, false)
			if w > maxDepWave {
				maxDepWave = w
			}
		}
		delete(visiting, name)
		w := maxDepWave + 1
		visited[name] = true
		waveOf[name] = w
		included[name] = pipe
		return w
	}

	targetWave := visit(targetRec.Name, true)
	maxWave := targetWave
	for _, w := range waveOf {
		if w > maxWave {
			maxWave = w
		}
	}

	plan := &depChainPlan{
		Target: targetRec.Name,
		Waves:  make([][]string, maxWave+1),
	}
	wavePipes := make([][]*db.Pipeline, maxWave+1)

	names := make([]string, 0, len(included))
	for n := range included {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if waveOf[names[i]] != waveOf[names[j]] {
			return waveOf[names[i]] < waveOf[names[j]]
		}
		return names[i] < names[j]
	})

	for _, n := range names {
		w := waveOf[n]
		p := included[n]
		plan.Waves[w] = append(plan.Waves[w], n)
		wavePipes[w] = append(wavePipes[w], p)
		plan.Order = append(plan.Order, depChainPlanItem{
			Name:       n,
			PipelineID: p.ID,
			RecipeID:   p.RecipeID,
			Wave:       w,
		})
	}
	plan.Total = len(plan.Order)

	for n := range skippedSet {
		plan.SkippedPublished = append(plan.SkippedPublished, n)
	}
	sort.Strings(plan.SkippedPublished)
	for n := range missingSet {
		plan.MissingPipelines = append(plan.MissingPipelines, n)
	}
	sort.Strings(plan.MissingPipelines)
	for n := range cycleSet {
		plan.BrokenCycles = append(plan.BrokenCycles, n)
	}
	sort.Strings(plan.BrokenCycles)

	return plan, included, wavePipes, nil
}

func (s *Server) handleListDepChains(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"chains": snapshotDepChains(),
	})
}

func (s *Server) handleRunPipelineWithDeps(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermTrigger) {
		return
	}
	p, err := s.store.GetPipeline(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	var req runDepsRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	skipPublished := true
	if req.SkipPublished != nil {
		skipPublished = *req.SkipPublished
	}

	plan, _, wavePipes, err := s.planDepWaves(p, skipPublished, req.IncludeRunDeps)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "plan dependencies: %v", err)
		return
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"dry_run": true,
			"plan":    plan,
		})
		return
	}

	cs := &depChainStatus{
		ID:            uuid.NewString(),
		Target:        plan.Target,
		Status:        "running",
		CurrentWave:   0,
		TotalWaves:    len(wavePipes),
		Total:         plan.Total,
		StartedAt:     s.now().Format(time.RFC3339),
		RecentSkipped: plan.SkippedPublished,
	}
	recordDepChain(cs)

	go s.executeDepChain(cs, plan.Waves, wavePipes, u.ID)

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"chain": cs,
		"plan":  plan,
	})
}

func (s *Server) executeDepChain(cs *depChainStatus, waveNames [][]string, wavePipes [][]*db.Pipeline, userID string) {
	defer func() {
		updateDepChain(cs, func(c *depChainStatus) {
			if c.FinishedAt == "" {
				c.FinishedAt = s.now().Format(time.RFC3339)
			}
		})
	}()

	for wi, pipes := range wavePipes {
		if len(pipes) == 0 {
			continue
		}
		updateDepChain(cs, func(c *depChainStatus) {
			c.CurrentWave = wi + 1
			c.ActivePkg = strings.Join(waveNames[wi], ", ")
		})

		type queuedItem struct {
			pkg   string
			jobID string
		}
		var queued []queuedItem
		for i, p := range pipes {
			pkg := waveNames[wi][i]
			job, err := s.createJobFromPipeline(p, userID, nil, nil)
			if err != nil {
				msg := fmt.Sprintf("enqueue %s failed: %v", pkg, err)
				s.log.Warn("dep chain failed", "chain", cs.ID, "target", cs.Target, "error", msg)
				updateDepChain(cs, func(c *depChainStatus) {
					c.Status = "failed"
					c.FailedPkg = pkg
					c.Error = msg
				})
				return
			}
			queued = append(queued, queuedItem{pkg: pkg, jobID: job.ID})
		}

		// Wait for every job in this wave to complete (and publish if configured).
		done := map[string]bool{}
		for len(done) < len(queued) {
			time.Sleep(2 * time.Second)
			for _, item := range queued {
				if done[item.jobID] {
					continue
				}
				job, err := s.store.GetJob(item.jobID)
				if err != nil {
					msg := fmt.Sprintf("poll %s (%s): %v", item.pkg, item.jobID, err)
					updateDepChain(cs, func(c *depChainStatus) {
						c.Status = "failed"
						c.FailedPkg = item.pkg
						c.Error = msg
					})
					return
				}
				switch job.Status {
				case db.JobSuccess:
					if s.repoPublishDir() != "" {
						// Ensure repo publish + index update finished before next wave starts.
						waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
						s.waitForJobPublish(waitCtx, item.jobID)
						cancel()
					}
					done[item.jobID] = true
					updateDepChain(cs, func(c *depChainStatus) {
						c.Completed++
					})
				case db.JobFailed, db.JobCancelled, db.JobTimeout, db.JobLost:
					msg := fmt.Sprintf("%s finished with status %s", item.pkg, job.Status)
					if job.ErrorMsg != "" {
						msg += ": " + job.ErrorMsg
					}
					s.log.Warn("dep chain stopped", "chain", cs.ID, "target", cs.Target, "error", msg)
					updateDepChain(cs, func(c *depChainStatus) {
						c.Status = "failed"
						c.FailedPkg = item.pkg
						c.Error = msg
					})
					return
				}
			}
		}
	}

	s.log.Info("dep chain succeeded", "chain", cs.ID, "target", cs.Target, "total", cs.Total)
	updateDepChain(cs, func(c *depChainStatus) {
		c.Status = "success"
		c.ActivePkg = ""
	})
}
