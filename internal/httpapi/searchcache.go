package httpapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/redis/go-redis/v9"
)

// Retrieval cache. The checkpoint ID is derived from the sorted blob-name set
// and blob names are content-addressed, so the ID is a fingerprint of the
// entire workspace content: the same (checkpoint, query, output cap) triple
// deterministically describes the same retrieval. Any file change produces a
// different checkpoint ID, so stale entries become unreachable instead of
// needing invalidation. The TTL only bounds staleness against things outside
// the key — model or retrieval-settings changes in the admin console.
//
// Redis-only by design: a cache is an optional accelerator, so there is no
// in-process fallback; without Redis every search just runs the pipeline.
const searchCacheTTL = 6 * time.Hour

type searchCacheEntry struct {
	Formatted string `json:"f"`
	Tokens    int64  `json:"t"`
	// Files are the ones the development rules are matched against; the rules
	// themselves are the caller's and never cached here.
	Files []string `json:"p"`
	// Spans are the places found, for the project memories about them.
	Spans []indexer.CodeSpan `json:"s"`
}

// Bump when retrieval semantics or output shape change so stale results cannot
// hide the new behavior for another six hours. v4 separates encrypted
// entries from legacy JSON during rolling upgrades; v5 drops answers cached
// while part of the workspace still had no vectors; v6 names the files found, v7 the
// places in them.
// The same key also isolates the single-flight group used by bceSearch.
const searchCacheRevision = "encrypted-v7"

func searchCacheKey(checkpointID, query string, maxOutput int, configFP string, filter indexer.SearchFilter) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%s|%s", searchCacheRevision, configFP, checkpointID, maxOutput, filter.CacheKey(), query)))
	return redisKeyPrefix + "scache:" + hex.EncodeToString(h[:])
}

// The shared Redis instance must not hold plaintext source snippets.
func searchCacheCipher(secret string) cipher.AEAD {
	if secret == "" {
		return nil
	}
	key := sha256.Sum256([]byte("bce-search-cache-v1\x00" + secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return aead
}

func (s *Server) searchCacheGet(ctx context.Context, key string) (searchCacheEntry, bool) {
	if !s.redisUsable() || s.cacheCipher == nil {
		return searchCacheEntry{}, false
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	raw, err := s.redis.Get(rctx, key).Result()
	if err != nil {
		if err != redis.Nil {
			s.noteRedisError(ctx, "search-cache", err)
		}
		return searchCacheEntry{}, false
	}
	var entry searchCacheEntry
	plain, err := s.cacheCipher.Open(nil, nil, []byte(raw), []byte(key))
	if err != nil || json.Unmarshal(plain, &entry) != nil || entry.Formatted == "" {
		return searchCacheEntry{}, false
	}
	return entry, true
}

func (s *Server) searchCachePut(ctx context.Context, key string, entry searchCacheEntry) {
	if !s.redisUsable() || s.cacheCipher == nil {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	sealed := s.cacheCipher.Seal(nil, nil, raw, []byte(key))
	if err := s.redis.Set(rctx, key, sealed, searchCacheTTL).Err(); err != nil {
		s.noteRedisError(ctx, "search-cache", err)
	}
}
