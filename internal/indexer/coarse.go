package indexer

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Coarse vector scoring (sketch pre-selection + exact re-score) trades a small
// recall risk for reading a fraction of the TOASTed full vectors. It is
// approximate, so it is opt-in through system_settings:
//
//	vector_coarse_mode = off (default) | shadow | on
//	vector_coarse_n    = how many sketch-nearest chunks get exact scores
//
// shadow keeps results exact and re-runs the coarse path in the background,
// logging how much of the exact semantic top-rankDepth it would have kept;
// its timing is optimistic (the exact read just warmed the same pages).
const (
	defaultCoarseN = 1000
	minCoarseN     = 2 * rankDepth
)

func (s *Service) vectorCoarse(ctx context.Context) (mode string, n int) {
	settings := s.cachedSettings(ctx)
	mode = strings.TrimSpace(settings["vector_coarse_mode"])
	if mode != "shadow" && mode != "on" {
		mode = "off"
	}
	n, err := strconv.Atoi(strings.TrimSpace(settings["vector_coarse_n"]))
	if err != nil || n <= 0 {
		n = defaultCoarseN
	}
	return mode, max(n, minCoarseN)
}

// vectorScores is the semantic path's store read, routed by vector_coarse_mode.
// skipped lists chunks that have a vector but were not refined (on mode only).
func (s *Service) vectorScores(ctx context.Context, chunks []domain.Chunk, model string, vec []float32) (map[string]float64, []string, error) {
	mode, n := s.vectorCoarse(ctx)
	coarse, ok := s.store.(store.CoarseVectorScorer)
	if ok && mode == "on" {
		return coarse.CoarseVectorScores(ctx, chunks, model, vec, n)
	}
	start := time.Now()
	scores, err := s.store.VectorScores(ctx, chunks, model, vec)
	if err != nil || !ok || mode != "shadow" || len(chunks) <= n {
		return scores, nil, err
	}
	exactMS := time.Since(start).Milliseconds()
	exactTop := topScoreIDs(scores, rankDepth)
	go func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		coarseStart := time.Now()
		approx, skipped, err := coarse.CoarseVectorScores(sctx, chunks, model, vec, n)
		if err != nil {
			slog.Warn("vector coarse shadow failed", "err", err)
			return
		}
		approxTop := topScoreIDs(approx, rankDepth)
		slog.Info("vector coarse shadow", "candidates", len(chunks), "n", n, "skipped", len(skipped),
			"exact_ms", exactMS, "coarse_ms", time.Since(coarseStart).Milliseconds(),
			"top", len(exactTop), "recall100", overlapRatio(exactTop, approxTop),
			"recall10", overlapRatio(exactTop[:min(10, len(exactTop))], approxTop[:min(10, len(approxTop))]))
	}()
	return scores, nil, nil
}

// topScoreIDs mirrors the semantic rankBy: scores below minCosine never rank.
func topScoreIDs(scores map[string]float64, k int) []string {
	ids := make([]string, 0, len(scores))
	for id, v := range scores {
		if v >= minCosine {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		if scores[ids[i]] != scores[ids[j]] {
			return scores[ids[i]] > scores[ids[j]]
		}
		return ids[i] < ids[j]
	})
	return ids[:min(k, len(ids))]
}

// overlapRatio is the share of want found in got (1 when want is empty).
func overlapRatio(want, got []string) float64 {
	if len(want) == 0 {
		return 1
	}
	in := make(map[string]bool, len(got))
	for _, id := range got {
		in[id] = true
	}
	hit := 0
	for _, id := range want {
		if in[id] {
			hit++
		}
	}
	return float64(hit) / float64(len(want))
}
