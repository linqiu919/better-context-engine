package indexer

import (
	"context"
	"strconv"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Coarse vector scoring (sketch pre-selection + exact re-score) trades a small
// recall risk for reading a fraction of the TOASTed full vectors. Controlled
// through system_settings:
//
//	vector_coarse_mode = on (default) | off
//	vector_coarse_n    = how many sketch-nearest chunks get exact scores
const (
	DefaultVectorCoarseMode = "on"
	DefaultVectorCoarseN    = 1000
	MinVectorCoarseN        = 2 * rankDepth
	MaxVectorCoarseN        = 20000
)

// VectorCoarseModes lists the accepted vector_coarse_mode setting values.
var VectorCoarseModes = []string{"on", "off"}

// NormalizeVectorCoarseMode resolves a stored vector_coarse_mode value;
// unset or unrecognized values default to "on". Releases up to v0.5.5 also had
// "shadow", which returned exact results just as "off" does.
func NormalizeVectorCoarseMode(raw string) string {
	switch strings.TrimSpace(raw) {
	case "off", "shadow":
		return "off"
	default:
		return DefaultVectorCoarseMode
	}
}

// VectorCoarseNValue resolves a stored vector_coarse_n value, clamping to at
// least MinVectorCoarseN and falling back to DefaultVectorCoarseN when unset.
func VectorCoarseNValue(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		n = DefaultVectorCoarseN
	}
	return max(n, MinVectorCoarseN)
}

func (s *Service) vectorCoarse(ctx context.Context) (mode string, n int) {
	settings := s.cachedSettings(ctx)
	return NormalizeVectorCoarseMode(settings["vector_coarse_mode"]), VectorCoarseNValue(settings["vector_coarse_n"])
}

// vectorScores is the semantic path's store read, routed by vector_coarse_mode.
// skipped lists chunks that have a vector but were not refined (on mode only).
func (s *Service) vectorScores(ctx context.Context, chunks []domain.Chunk, model string, vec []float32) (map[string]float64, []string, error) {
	if mode, n := s.vectorCoarse(ctx); mode == "on" {
		if coarse, ok := s.store.(store.CoarseVectorScorer); ok {
			return coarse.CoarseVectorScores(ctx, chunks, model, vec, n)
		}
	}
	scores, err := s.store.VectorScores(ctx, chunks, model, vec)
	return scores, nil, err
}
