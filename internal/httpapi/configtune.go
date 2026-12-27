package httpapi

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

// Tuning compares candidate configurations with the current one on labeled
// searches, without saving anything. Runs live in memory: after a restart the
// evidence is gone and the comparison has to be run again.

const (
	maxPendingConfig   = 10
	maxTuneCases       = 20
	maxTuneCandidates  = 3
	minTuneCases       = 5 // fewer cases inform, but do not justify a change
	maxConfigTestsDay  = 100
	maxTuneSearchesDay = 500
	tuneTTL            = 15 * time.Minute
	tuneWait           = 45 * time.Second // below common proxy timeouts
	tuneEvidenceTTL    = 24 * time.Hour
)

// configJobs is the in-process state of the configuration tools.
type configJobs struct {
	mu       sync.Mutex
	day      string
	tests    int
	searches int
	running  bool
	runs     map[string]*tuneRun
}

type tuneRun struct {
	id      string
	ownerID string
	base    string // configuration version compared against
	cases   int
	created time.Time
	done    chan struct{}

	// Guarded by configJobs.mu until done is closed, immutable afterwards.
	searchesDone, searchesTotal int
	err                         string
	baseline                    map[string]any
	candidates                  []tuneCandidateResult
}

type tuneCandidateResult struct {
	Name    string                         `json:"name"`
	Changes map[string]domain.ConfigChange `json:"changes"`
	Metrics map[string]any                 `json:"metrics"`
	// Delta is candidate minus current for every shared metric.
	Delta    map[string]float64 `json:"delta"`
	Passed   bool               `json:"passed"`
	CanApply bool               `json:"can_apply"`
	Problems []string           `json:"problems,omitempty"`
	Worse    []tuneCaseDiff     `json:"worse_cases,omitempty"`
	Better   []tuneCaseDiff     `json:"better_cases,omitempty"`
}

type tuneCaseDiff struct {
	Query  string   `json:"query"`
	Lost   []string `json:"lost,omitempty"`
	Gained []string `json:"gained,omitempty"`
}

type tuneGroup struct {
	name    string
	state   configState
	changes map[string]domain.ConfigChange
}

// takeConfigBudget charges the daily allowance that keeps a looping agent
// from running up the provider bill.
func (s *Server) takeConfigBudget(tests, searches int) error {
	j := &s.configJobs
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.take(tests, searches)
}

func (j *configJobs) take(tests, searches int) error {
	if day := time.Now().Format(time.DateOnly); day != j.day {
		j.day, j.tests, j.searches = day, 0, 0
	}
	if j.tests+tests > maxConfigTestsDay {
		return badConfig("the daily limit of %d model tests is used up; try again tomorrow", maxConfigTestsDay)
	}
	if j.searches+searches > maxTuneSearchesDay {
		return badConfig("this run needs %d searches but only %d of today's %d are left; use fewer cases or candidates", searches, maxTuneSearchesDay-j.searches, maxTuneSearchesDay)
	}
	j.tests += tests
	j.searches += searches
	return nil
}

func (s *Server) startTune(ownerID string, st configState, groups []tuneGroup, cases []evalCaseInput, filters []indexer.SearchFilter, snap domain.Snapshot, maxOutput int) (*tuneRun, error) {
	groups = append([]tuneGroup{{name: "current", state: st}}, groups...)
	run := &tuneRun{
		id: identity.NewID("tune"), ownerID: ownerID, base: st.version(), cases: len(cases),
		created: time.Now(), done: make(chan struct{}), searchesTotal: len(cases) * len(groups),
	}
	j := &s.configJobs
	j.mu.Lock()
	defer j.mu.Unlock()
	if s.stopCtx.Err() != nil {
		return nil, conflictConfig("the server is shutting down")
	}
	if j.running {
		return nil, conflictConfig("another tuning run is in progress; wait for it to finish")
	}
	if err := j.take(0, run.searchesTotal); err != nil {
		return nil, err
	}
	if j.runs == nil {
		j.runs = map[string]*tuneRun{}
	}
	maps.DeleteFunc(j.runs, func(_ string, old *tuneRun) bool { return time.Since(old.created) > tuneEvidenceTTL })
	j.runs[run.id] = run
	j.running = true
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ctx, cancel := context.WithTimeout(indexer.WithMetricUser(s.stopCtx, ownerID), tuneTTL)
		defer cancel()
		results, unreranked, err := s.tuneSearches(ctx, run, groups, cases, filters, snap, maxOutput)
		j.mu.Lock()
		defer j.mu.Unlock()
		if err != nil {
			run.err = err.Error()
		} else {
			run.compare(groups, cases, results, unreranked, maxOutput, snap.ID)
		}
		j.running = false
		close(run.done)
	}()
	return run, nil
}

// tuneSearches runs every case under every group, one search at a time. The
// group order rotates per case so no group always meets warm caches. The
// current configuration also runs as a trial, so all groups take the same path.
func (s *Server) tuneSearches(ctx context.Context, run *tuneRun, groups []tuneGroup, cases []evalCaseInput, filters []indexer.SearchFilter, snap domain.Snapshot, maxOutput int) ([][]evalCaseResult, []int, error) {
	results := make([][]evalCaseResult, len(groups))
	for g := range results {
		results[g] = make([]evalCaseResult, len(cases))
	}
	unreranked := make([]int, len(groups))
	for i, c := range cases {
		for offset := range groups {
			g := (i + offset) % len(groups)
			search, err := s.indexer.SearchBlobNamesWithFilter(indexer.WithTrialSettings(ctx, groups[g].state.raw), c.Query, snap.BlobNames, maxOutput, filters[i])
			if err == nil {
				err = ctx.Err()
			}
			if err != nil {
				return nil, nil, fmt.Errorf("case %d with %s: %w", i+1, groups[g].name, err)
			}
			results[g][i] = scoreEvalCase(c, search)
			if !search.Stages.Reranked {
				unreranked[g]++
			}
			s.configJobs.mu.Lock()
			run.searchesDone++
			s.configJobs.mu.Unlock()
		}
	}
	return results, unreranked, nil
}

var tuneQualityMetrics = []string{"path_recall", "avg_path_coverage", "symbol_recall", "keyword_recall", "complete_rate"}

func (run *tuneRun) compare(groups []tuneGroup, cases []evalCaseInput, results [][]evalCaseResult, unreranked []int, maxOutput int, snapshotID string) {
	metrics := func(g int) map[string]any {
		m := summarizeEval(cases, results[g], maxOutput, snapshotID)
		m["unreranked_cases"] = unreranked[g]
		delete(m, "snapshot_id")
		delete(m, "max_output")
		return m
	}
	run.baseline = metrics(0)
	for g := 1; g < len(groups); g++ {
		c := tuneCandidateResult{Name: groups[g].name, Changes: groups[g].changes, Metrics: metrics(g), Delta: map[string]float64{}}
		for name, v := range c.Metrics {
			if d := metricValue(v) - metricValue(run.baseline[name]); d != 0 {
				c.Delta[name] = math.Round(d*1e4) / 1e4
			}
		}
		for _, name := range tuneQualityMetrics {
			if metricValue(c.Metrics[name]) < metricValue(run.baseline[name])-1e-9 {
				c.Problems = append(c.Problems, name+" is lower")
			}
		}
		if metricValue(c.Metrics["degraded_cases"]) > metricValue(run.baseline["degraded_cases"]) {
			c.Problems = append(c.Problems, "more searches were degraded")
		}
		if groups[g].state.settings.RerankerEnabled && unreranked[g] > unreranked[0] {
			c.Problems = append(c.Problems, "more searches were not reranked")
		}
		for i := range cases {
			diff := tuneCaseDiff{Query: cases[i].Query}
			was, now := missedExpectations(results[0][i]), missedExpectations(results[g][i])
			for _, m := range now {
				if !slices.Contains(was, m) {
					diff.Lost = append(diff.Lost, m)
				}
			}
			for _, m := range was {
				if !slices.Contains(now, m) {
					diff.Gained = append(diff.Gained, m)
				}
			}
			if d := results[g][i].KeywordRecall - results[0][i].KeywordRecall; d < 0 {
				diff.Lost = append(diff.Lost, fmt.Sprintf("keyword recall %.2f", d))
			} else if d > 0 {
				diff.Gained = append(diff.Gained, fmt.Sprintf("keyword recall +%.2f", d))
			}
			if len(diff.Lost) > 0 {
				c.Worse = append(c.Worse, diff)
			} else if len(diff.Gained) > 0 {
				c.Better = append(c.Better, diff)
			}
		}
		c.Passed = len(c.Problems) == 0
		c.CanApply = c.Passed && len(cases) >= minTuneCases
		if c.Passed && !c.CanApply {
			c.Problems = append(c.Problems, fmt.Sprintf("at least %d cases are needed before it can be applied", minTuneCases))
		}
		run.candidates = append(run.candidates, c)
	}
}

func missedExpectations(r evalCaseResult) []string {
	return slices.Concat(r.MissedPaths, r.MissedSymbols)
}

func metricValue(v any) float64 {
	switch v := v.(type) {
	case int:
		return float64(v)
	case float64:
		return v
	}
	return 0
}

func (s *Server) tuneRunFor(id, ownerID string) (*tuneRun, error) {
	s.configJobs.mu.Lock()
	defer s.configJobs.mu.Unlock()
	run := s.configJobs.runs[id]
	if run == nil || run.ownerID != ownerID || time.Since(run.created) > tuneEvidenceTTL {
		return nil, badConfig("tuning run %q was not found; runs are kept for 24 hours and lost on a restart", id)
	}
	return run, nil
}

// tuneEvidence checks that a finished run compared exactly this change with
// the configuration still in effect, and summarizes it for the record.
func (s *Server) tuneEvidence(id, ownerID, version string, changes map[string]domain.ConfigChange) (string, error) {
	if id == "" {
		return "", badConfig("this changes search ranking: run config_tune with the same changes first and pass its tune_id")
	}
	run, err := s.tuneRunFor(id, ownerID)
	if err != nil {
		return "", err
	}
	select {
	case <-run.done:
	default:
		return "", badConfig("tuning run %s has not finished", id)
	}
	if run.err != "" {
		return "", badConfig("tuning run %s failed: %s", id, run.err)
	}
	if run.base != version {
		return "", conflictConfig("the configuration changed since tuning run %s; run it again", id)
	}
	for _, c := range run.candidates {
		if !maps.Equal(c.Changes, changes) {
			continue
		}
		if !c.CanApply {
			return "", badConfig("tuning run %s does not support this change: %s", id, strings.Join(c.Problems, "; "))
		}
		parts := []string{fmt.Sprintf("%s: %d cases", id, run.cases)}
		for _, name := range tuneQualityMetrics {
			if v, ok := c.Metrics[name]; ok {
				parts = append(parts, fmt.Sprintf("%s %.3f → %.3f", name, metricValue(run.baseline[name]), metricValue(v)))
			}
		}
		return strings.Join(parts, ", "), nil
	}
	return "", badConfig("tuning run %s did not compare exactly these changes", id)
}
