package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Retrieval cache. The checkpoint ID is derived from the sorted blob-name set
// and blob names are content-addressed, so the ID is a fingerprint of the
// entire workspace content: the same (checkpoint, query, output cap) triple
// deterministically describes the same retrieval. Any file change produces a
// different checkpoint ID, so stale entries become unreachable instead of
// needing invalidation. The resolved reranker fingerprint also isolates
// connection/model changes, including single-flight requests already running.
// The TTL bounds staleness against other retrieval-settings changes.
//
// Redis-only by design: a cache is an optional accelerator, so there is no
// in-process fallback; without Redis every search just runs the pipeline.
const searchCacheTTL = 6 * time.Hour

type searchCacheEntry struct {
	Formatted string `json:"f"`
	Tokens    int64  `json:"t"`
}

// Bump when retrieval semantics change so stale results cannot hide the new
// behavior for another six hours. v2: cliff-shaped rerank heads stay focused
// instead of engaging broad mode, and broad answers keep full head excerpts.
// The same key also isolates the single-flight group used by aceSearch.
const searchCacheRevision = "broad-shape-v2"

// Omitting the fingerprint preserves the key format used by legacy callers.
func searchCacheKey(checkpointID, query string, maxOutput int, rerankerFingerprint ...string) string {
	raw := fmt.Sprintf("%s|%s|%d|%s", searchCacheRevision, checkpointID, maxOutput, query)
	if len(rerankerFingerprint) > 0 {
		raw += "|" + rerankerFingerprint[0]
	}
	h := sha256.Sum256([]byte(raw))
	return redisKeyPrefix + "scache:" + hex.EncodeToString(h[:])
}

func (s *Server) searchCacheGet(ctx context.Context, key string) (searchCacheEntry, bool) {
	if !s.redisUsable() {
		return searchCacheEntry{}, false
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	raw, err := s.redis.Get(rctx, key).Result()
	if err != nil {
		if err != redis.Nil {
			s.noteRedisError("search-cache", err)
		}
		return searchCacheEntry{}, false
	}
	var entry searchCacheEntry
	if json.Unmarshal([]byte(raw), &entry) != nil || entry.Formatted == "" {
		return searchCacheEntry{}, false
	}
	return entry, true
}

func (s *Server) searchCachePut(ctx context.Context, key string, entry searchCacheEntry) {
	if !s.redisUsable() {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	if err := s.redis.Set(rctx, key, raw, searchCacheTTL).Err(); err != nil {
		s.noteRedisError("search-cache", err)
	}
}
