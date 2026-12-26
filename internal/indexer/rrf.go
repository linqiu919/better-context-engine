package indexer

import (
	"encoding/json"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

func defaultRRFWeights() domain.RRFWeights {
	return domain.RRFWeights{Lexical: 1, Structural: 1, Semantic: 1}
}

func RRFWeightsValue(raw string) domain.RRFWeights {
	weights := defaultRRFWeights()
	if raw == "" || json.Unmarshal([]byte(raw), &weights) != nil || !weights.Valid() {
		return defaultRRFWeights()
	}
	return weights
}

// A disabled channel must not add even a zero-score candidate to buildOrder.
func addRank(fused map[int]float64, rank []int, weight float64) {
	if weight == 0 {
		return
	}
	for r, idx := range rank {
		fused[idx] += weight / float64(rrfK+r+1)
	}
}
