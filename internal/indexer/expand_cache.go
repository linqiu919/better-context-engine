package indexer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"sync"
)

// A positive limit opts in to reusing late results across snapshots. The
// pool is per service, not per tenant. Saturation must never queue searches.
type expansionPool struct {
	mu         sync.Mutex
	generation uint64
	active     map[string]*expansionCall
	cache      queryLRU[queryExpansion]
}

type expansionCall struct {
	done   chan struct{}
	result queryExpansion
	op     *Operation // for the call log
}

func (p *expansionPool) invalidate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation++
	p.cache.flush()
}

// Do not retain raw queries in the cache key. The generation also isolates
// credential changes and prevents a late response from undoing invalidation.
func (s *Service) sharedExpansion(ctx context.Context, query string) queryExpansion {
	p := &s.expansions
	p.mu.Lock()
	gen := p.generation
	p.mu.Unlock()
	cfg := s.enhanceConfig(ctx)
	if !cfg.enabled() {
		return queryExpansion{}
	}
	raw, _ := json.Marshal([]any{gen, cfg.URL, cfg.Model, cfg.Providers, cfg.QueryOverrides, query})
	digest := sha256.Sum256(raw)
	key := string(digest[:])
	p.mu.Lock()
	if gen != p.generation || ctx.Err() != nil || s.stopCtx.Err() != nil {
		p.mu.Unlock()
		return queryExpansion{}
	}
	if v, ok := p.cache.get(key); ok {
		p.mu.Unlock()
		slog.Debug("term expand: cache hit")
		return v
	}
	if call := p.active[key]; call != nil {
		call.op.Share(operationFrom(ctx).userID())
		p.mu.Unlock()
		select {
		case <-call.done:
			return call.result
		case <-ctx.Done():
			return queryExpansion{}
		}
	}
	if len(p.active) >= s.defaults.ExpansionConcurrency {
		p.mu.Unlock()
		slog.Debug("term expand: concurrency limit reached")
		return queryExpansion{}
	}
	if p.active == nil {
		p.active = make(map[string]*expansionCall)
	}
	call := &expansionCall{done: make(chan struct{}), op: operationFrom(ctx).part()}
	p.active[key] = call
	// Close cancels stopCtx under this same lock before waiting on bgWG.
	s.bgWG.Add(1)
	p.mu.Unlock()
	defer s.bgWG.Done()

	// The search never waits for this call. Bound its total lifetime to one
	// search budget, even if the initiating search has already returned.
	work, cancel := context.WithTimeout(WithOperation(s.stopCtx, call.op), searchBudget)
	defer cancel()
	result, ok := requestExpansion(work, cfg, query)
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, key)
	if ok && p.generation == gen {
		p.cache.put(key, result)
	}
	call.result = result
	close(call.done)
	return result
}
