package indexer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// enhanceRunTTL bounds a shared run, which outlives the request that started
// it: the context search plus the model call (enhanceTTL).
const enhanceRunTTL = enhanceTTL + 20*time.Second

// enhancePool reuses enhanced prompts and merges identical requests in flight.
// Nothing invalidates it: the key covers everything the answer depends on, so
// a change makes old entries unreachable.
type enhancePool struct {
	mu     sync.Mutex
	active map[string]*enhanceCall
	cache  queryLRU[string]
}

type enhanceCall struct {
	done chan struct{}
	text string
	err  error
	op   *Operation // for the call log
}

// enhanceKey is a digest, so prompts and chat history are not retained. The
// snapshot ID is derived from the file contents; API keys do not change the
// answer and stay out.
func (s *Service) enhanceKey(ctx context.Context, cfg EnhanceConfig, snapshotID, prompt string, history []ChatTurn) string {
	raw, _ := json.Marshal([]any{
		snapshotID, s.RetrievalConfigFingerprint(ctx),
		cfg.URL, cfg.Model, cfg.Providers, cfg.Reasoning, cfg.EnhancerOverrides,
		history, prompt, rulesFrom(ctx), memoriesFrom(ctx),
	})
	digest := sha256.Sum256(raw)
	return string(digest[:])
}

// EnhancePrompt rewrites a raw user prompt via the configured chat model,
// grounding it in retrieval results from the caller's own snapshot (see
// contextSnapshot). The same request over unchanged code and settings is
// answered from memory. Retrieval failures degrade to enhancement without
// context; only a missing configuration or a failing chat model returns an
// error.
func (s *Service) EnhancePrompt(ctx context.Context, userID string, ws WorkspaceMeta, prompt string, history []ChatTurn) (string, error) {
	if operationFrom(ctx) == nil {
		ctx = WithOperation(ctx, NewOperation(userID, ws.Name))
	}
	cfg := s.enhanceConfig(ctx)
	snapshot, err := s.contextSnapshot(ctx, userID, ws)
	if err != nil {
		snapshot = domain.Snapshot{}
	}
	key := s.enhanceKey(ctx, cfg, snapshot.ID, prompt, history)
	p := &s.enhancements
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return "", err
	}
	if err := s.stopCtx.Err(); err != nil {
		p.mu.Unlock()
		return "", err
	}
	if text, ok := p.cache.get(key); ok {
		p.mu.Unlock()
		slog.Info("prompt enhance: cache hit")
		return text, nil
	}
	call := p.active[key]
	if call == nil {
		call = &enhanceCall{done: make(chan struct{}), op: operationFrom(ctx).part()}
		if p.active == nil {
			p.active = make(map[string]*enhanceCall)
		}
		p.active[key] = call
		// Close cancels stopCtx under this same lock before waiting on bgWG.
		s.bgWG.Add(1)
		// Others may be waiting for this run, so it must survive its first
		// caller going away.
		go s.runEnhance(WithOperation(context.WithoutCancel(ctx), call.op), key, call, cfg, snapshot, prompt, history)
	} else {
		call.op.Share(userID)
	}
	p.mu.Unlock()
	select {
	case <-call.done:
		return call.text, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Service) runEnhance(ctx context.Context, key string, call *enhanceCall, cfg EnhanceConfig, snapshot domain.Snapshot, prompt string, history []ChatTurn) {
	defer s.bgWG.Done()
	ctx, cancel := context.WithTimeout(ctx, enhanceRunTTL)
	defer cancel()
	defer context.AfterFunc(s.stopCtx, cancel)()
	out, err := s.enhancePrompt(ctx, cfg, snapshot, prompt, history)
	p := &s.enhancements
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, key)
	// A cut-off rewrite, or one written from partial context, is still an
	// answer, but asking again can give a better one.
	if err == nil && !out.partialContext && out.finish != "length" {
		p.cache.put(key, out.text)
	}
	call.text, call.err = out.text, err
	close(call.done)
}
