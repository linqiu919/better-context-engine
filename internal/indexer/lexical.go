package indexer

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// BM25 lexical path over code-aware tokens. Identifiers are split on
// camelCase/snake_case boundaries and each long token also emits a 6-char
// prefix term ("authen*"), so morphological variants (authenticate vs.
// authentication) meet at a shared term without a stemmer.

const (
	bm25K1             = 1.2
	bm25B              = 0.75
	prefixTermMin      = 7
	prefixTermChars    = 6
	defaultTFCacheMB   = 192
	tfEntryOverhead    = 128
	tfTermEntryBytes   = 24
	tfParallelMinMiss  = 128
	tfParallelMaxWorks = 2
)

// tfTokSem bounds process-wide concurrent cold tokenization goroutines so a
// burst of cold searches after restart does not saturate a 2-core host.
// Separate from ingestSem to avoid any semaphore nesting.
var tfTokSem = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)))

type termTF struct {
	term string
	tf   uint32
}

type chunkStats struct {
	terms  []termTF // sorted by term; slices share one packed string
	length int
	bytes  int
}

// tfLRU is a byte-budgeted LRU cache of per-chunk token frequencies keyed by
// content hash (or chunk ID for hash-less chunks). Content-addressed entries
// are immutable, so no invalidation is needed across edits — unchanged chunks
// keep hitting across checkpoints without touching the 23 GB chunk_postings table.
type tfLRU struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	lru     *list.List
	size    int
	max     int // byte budget; 0 = defaultTFCacheMB
}

type tfLRUEntry struct {
	key   string
	stats *chunkStats
	size  int
}

func (c *tfLRU) getBatch(keys []string) []*chunkStats {
	out := make([]*chunkStats, len(keys))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return out
	}
	for i, k := range keys {
		if k == "" {
			continue
		}
		if el, ok := c.entries[k]; ok {
			c.lru.MoveToFront(el)
			out[i] = el.Value.(*tfLRUEntry).stats
		}
	}
	return out
}

func (c *tfLRU) putBatch(items []tfLRUEntry) {
	if len(items) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]*list.Element{}
		c.lru = list.New()
	}
	budget := c.max
	if budget <= 0 {
		budget = defaultTFCacheMB << 20
	}
	for _, item := range items {
		if item.key == "" || item.stats == nil {
			continue
		}
		sz := tfEntryOverhead + len(item.key) + item.stats.bytes
		if sz > budget {
			continue
		}
		if el, ok := c.entries[item.key]; ok {
			c.lru.MoveToFront(el)
			continue
		}
		entry := &tfLRUEntry{key: item.key, stats: item.stats, size: sz}
		c.entries[item.key] = c.lru.PushFront(entry)
		c.size += sz
		for c.size > budget {
			back := c.lru.Back()
			if back == nil {
				break
			}
			ev := back.Value.(*tfLRUEntry)
			c.lru.Remove(back)
			delete(c.entries, ev.key)
			c.size -= ev.size
		}
	}
}

// bm25Stats reports cache, tokenization, and scoring breakdown for structured logs.
type bm25Stats struct {
	Hits       int
	Misses     int
	TokenizeMS int
	ScoreMS    int
	Terms      int
	DBFallback bool
}

// literalTokens extracts route/URL-like literals as whole terms: runs of
// path characters containing at least one '/' and one letter become a single
// lowercased token ("/api/v1/overview" -> "api/v1/overview"), so an exact
// path in the query lands on its handler with full-term precision instead of
// dissolving into the generic api/overview word soup. Both index and query
// sides pass through codeTokens, so the normalization stays symmetric.
func literalTokens(value string) []string {
	out := []string{}
	var run []rune
	hasSlash, hasLetter := false, false
	flush := func() {
		if hasSlash && hasLetter && len(run) >= 4 {
			tok := strings.Trim(strings.ToLower(string(run)), "/.:*")
			if strings.Contains(tok, "/") {
				out = append(out, tok)
			}
		}
		run = run[:0]
		hasSlash, hasLetter = false, false
	}
	for _, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_-.{}:*", r):
			if unicode.IsLetter(r) {
				hasLetter = true
			}
			run = append(run, r)
		case r == '/':
			hasSlash = true
			run = append(run, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

// codeTokens lowercases and splits text into identifier-aware terms: the full
// identifier, its camel/snake subwords, a prefix term for long tokens, and
// whole-path literal terms for route/URL-like sequences. Spaceless-script
// spans (Han/kana/Thai — see spacelessScripts) carry no word boundaries, so
// they additionally emit overlapping bigrams (the classic CJK-analyzer move):
// that is what lets a Chinese query meet a Chinese comment at a shared term
// instead of both collapsing into distinct opaque whole-run tokens.
func codeTokens(value string) []string {
	out := []string{}
	emit := func(token string) {
		if len([]rune(token)) < 2 {
			return
		}
		out = append(out, token)
		runes := []rune(token)
		if len(runes) >= prefixTermMin {
			out = append(out, string(runes[:prefixTermChars])+"*")
		}
	}
	// emitWord: identifier segment — whole term + camelCase/digit subwords.
	emitWord := func(word []rune) {
		whole := strings.ToLower(string(word))
		emit(whole)
		start := 0
		for i := 1; i <= len(word); i++ {
			boundary := i == len(word) ||
				(unicode.IsUpper(word[i]) && !unicode.IsUpper(word[i-1])) ||
				(unicode.IsDigit(word[i]) != unicode.IsDigit(word[i-1]))
			if !boundary {
				continue
			}
			sub := strings.ToLower(string(word[start:i]))
			if sub != whole {
				emit(sub)
			}
			start = i
		}
	}
	// emitSpaceless: bigrams do the matching; the whole run is kept (no
	// prefix term) so exact whole-run terms in pre-bigram postings still hit.
	emitSpaceless := func(word []rune) {
		if len(word) < 2 {
			return
		}
		if len(word) > 2 {
			out = append(out, string(word))
		}
		for i := 0; i+2 <= len(word); i++ {
			out = append(out, string(word[i:i+2]))
		}
	}
	spaceless := func(r rune) bool { return unicode.In(r, spacelessScripts...) }
	var word []rune
	flush := func() {
		if len(word) == 0 {
			return
		}
		// Split the run at script boundaries: "处理login" is one letter run
		// but two vocabularies.
		segStart := 0
		segSpaceless := spaceless(word[0])
		for i := 1; i <= len(word); i++ {
			if i < len(word) && spaceless(word[i]) == segSpaceless {
				continue
			}
			if seg := word[segStart:i]; segSpaceless {
				emitSpaceless(seg)
			} else {
				emitWord(seg)
			}
			if i < len(word) {
				segStart = i
				segSpaceless = spaceless(word[i])
			}
		}
		word = word[:0]
	}
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word = append(word, r)
			continue
		}
		flush()
	}
	flush()
	return append(out, literalTokens(value)...)
}

func newChunkStats(text string) *chunkStats {
	toks := codeTokens(text)
	if len(toks) == 0 {
		return &chunkStats{}
	}
	counts := make(map[string]int, len(toks)/2+1)
	totalBytes := 0
	for _, t := range toks {
		if counts[t] == 0 {
			totalBytes += len(t)
		}
		counts[t]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf strings.Builder
	buf.Grow(totalBytes)
	for _, k := range keys {
		buf.WriteString(k)
	}
	packed := buf.String()
	terms := make([]termTF, len(keys))
	off := 0
	for i, k := range keys {
		end := off + len(k)
		terms[i] = termTF{term: packed[off:end], tf: uint32(counts[k])}
		off = end
	}
	return &chunkStats{
		terms:  terms,
		length: len(toks),
		bytes:  len(terms)*tfTermEntryBytes + len(packed),
	}
}

func chunkStatsKey(c *candidate) string {
	if c.chunk.ContentHash != "" {
		return c.chunk.ContentHash
	}
	return c.chunk.ID
}

// stampChunks fingerprints freshly chunked blob content with each chunk's
// content hash (path + chunk text) and TokenCount, and returns pre-built
// tfLRUEntry items so the caller can warm tfCache right after ingest.
// Content hashes let edits that leave a chunk untouched reuse both its
// embedding vector and its cached BM25 term frequencies without writing the
// legacy multi-gigabyte chunk_postings table.
func stampChunks(path, content string, chunks []domain.Chunk) ([]domain.Chunk, []tfLRUEntry) {
	lines := strings.Split(content, "\n")
	tfEntries := make([]tfLRUEntry, 0, len(chunks))
	for i := range chunks {
		text := chunkTextLines(lines, chunks[i])
		chunks[i].ContentHash = chunkContentHash(path, text)
		stats := newChunkStats(text)
		chunks[i].TokenCount = stats.length
		if chunks[i].ContentHash != "" {
			tfEntries = append(tfEntries, tfLRUEntry{key: chunks[i].ContentHash, stats: stats})
		}
	}
	return chunks, tfEntries
}

// chunkContentHash fingerprints (path, chunk text). The path is part of the
// key because the embedding document embeds the logical path; the same text
// under a different path is a different embedding input. Line numbers and
// blob names deliberately are not part of the key: moving a chunk within a
// file or editing elsewhere in the file must not invalidate its vector.
func chunkContentHash(path, text string) string {
	sum := sha256.Sum256([]byte(path + "\x00" + text))
	return hex.EncodeToString(sum[:])
}

// bm25Score fills each candidate's lexical score for the query terms and
// returns cache/tokenization diagnostics for the server log.
func (s *Service) bm25Score(ctx context.Context, candidates []*candidate, queryTerms []string) bm25Stats {
	scores, stats := s.bm25Batch(ctx, candidates, [][]string{queryTerms})
	if len(scores) > 0 {
		for i, v := range scores[0] {
			candidates[i].lex = v
		}
	}
	return stats
}

// bm25Values computes BM25 scores for one query term slice without clobbering
// candidate.lex.
func (s *Service) bm25Values(ctx context.Context, candidates []*candidate, queryTerms []string) []float64 {
	scores, _ := s.bm25Batch(ctx, candidates, [][]string{queryTerms})
	if len(scores) == 0 {
		return make([]float64, len(candidates))
	}
	return scores[0]
}

// bm25Batch computes BM25 scores for one or more query term sets in a single
// pass over the candidate corpus. Per-chunk term frequencies come from the
// byte-budgeted in-process tfCache (keyed by content_hash/chunk_id and filled
// via codeTokens on miss), eliminating search-time random I/O against the
// multi-gigabyte chunk_postings table while remaining mathematically identical
// to indexPostings. Candidates with empty content and TokenCount > 0 (e.g.
// synthetic test fixtures) fall back to one batched ChunkPostings read.
func (s *Service) bm25Batch(ctx context.Context, candidates []*candidate, termSets [][]string) ([][]float64, bm25Stats) {
	var diag bm25Stats
	if len(termSets) == 0 {
		return nil, diag
	}
	results := make([][]float64, len(termSets))
	for i := range termSets {
		results[i] = make([]float64, len(candidates))
	}
	if len(candidates) == 0 {
		return results, diag
	}
	dedupSets := make([][]string, len(termSets))
	allSeen := map[string]bool{}
	allTerms := []string{}
	anyNonEmpty := false
	for si, raw := range termSets {
		if len(raw) == 0 {
			for i := range results[si] {
				results[si][i] = .1
			}
			continue
		}
		anyNonEmpty = true
		seen := make(map[string]bool, len(raw))
		list := make([]string, 0, len(raw))
		for _, t := range raw {
			if !seen[t] {
				seen[t] = true
				list = append(list, t)
			}
			if !allSeen[t] {
				allSeen[t] = true
				allTerms = append(allTerms, t)
			}
		}
		dedupSets[si] = list
	}
	if !anyNonEmpty {
		return results, diag
	}
	diag.Terms = len(allTerms)

	keys := make([]string, len(candidates))
	for i, c := range candidates {
		if c.content != "" {
			keys[i] = chunkStatsKey(c)
		}
	}
	cached := s.tfCache.getBatch(keys)

	type missItem struct {
		key     string
		content string
		stats   *chunkStats
	}
	misses := []missItem{}
	missByKey := map[string]int{}
	missIdx := make([]int, len(candidates))
	dbFallbackChunks := []domain.Chunk{}
	for i, c := range candidates {
		missIdx[i] = -1
		if cached[i] != nil {
			diag.Hits++
			continue
		}
		if c.content == "" && c.chunk.TokenCount > 0 {
			dbFallbackChunks = append(dbFallbackChunks, c.chunk)
			continue
		}
		diag.Misses++
		k := keys[i]
		if k != "" {
			if idx, ok := missByKey[k]; ok {
				missIdx[i] = idx
				continue
			}
			idx := len(misses)
			missByKey[k] = idx
			missIdx[i] = idx
			misses = append(misses, missItem{key: k, content: c.content})
		} else {
			idx := len(misses)
			missIdx[i] = idx
			misses = append(misses, missItem{content: c.content})
		}
	}

	if len(misses) > 0 {
		tokStart := time.Now()
		workers := min(runtime.GOMAXPROCS(0), tfParallelMaxWorks)
		if len(misses) >= tfParallelMinMiss && workers > 1 {
			var wg sync.WaitGroup
			chunkSize := (len(misses) + workers - 1) / workers
			for w := 0; w < workers; w++ {
				start := w * chunkSize
				if start >= len(misses) {
					break
				}
				end := min(start+chunkSize, len(misses))
				wg.Add(1)
				go func(start, end int) {
					defer wg.Done()
					tfTokSem <- struct{}{}
					defer func() { <-tfTokSem }()
					for j := start; j < end; j++ {
						misses[j].stats = newChunkStats(misses[j].content)
					}
				}(start, end)
			}
			wg.Wait()
		} else {
			for j := range misses {
				misses[j].stats = newChunkStats(misses[j].content)
			}
		}
		diag.TokenizeMS = int(time.Since(tokStart).Milliseconds())
		putItems := make([]tfLRUEntry, 0, len(misses))
		for j := range misses {
			if misses[j].key != "" {
				putItems = append(putItems, tfLRUEntry{key: misses[j].key, stats: misses[j].stats})
			}
		}
		s.tfCache.putBatch(putItems)
		for i := range candidates {
			if missIdx[i] >= 0 {
				cached[i] = misses[missIdx[i]].stats
			}
		}
	}

	var postings map[string]map[string]int
	if len(dbFallbackChunks) > 0 {
		if fetched, err := s.store.ChunkPostings(ctx, allTerms, dbFallbackChunks); err == nil {
			postings = fetched
			diag.DBFallback = true
		}
	}

	scoreStart := time.Now()
	lengths := make([]int, len(candidates))
	totalLength := 0
	for i, c := range candidates {
		if cached[i] != nil {
			lengths[i] = cached[i].length
		} else if postings != nil && c.chunk.TokenCount > 0 {
			lengths[i] = c.chunk.TokenCount
		}
		totalLength += lengths[i]
	}
	avgLength := float64(totalLength) / float64(len(candidates))
	if avgLength == 0 {
		avgLength = 1
	}
	n := float64(len(candidates))
	k1Base := bm25K1 * (1 - bm25B)
	k1LenScale := bm25K1 * bm25B / avgLength

	type termHit struct {
		idx int
		tf  int
	}
	for si, termList := range dedupSets {
		if len(termList) == 0 {
			continue
		}
		sort.Strings(termList)
		hitsByTerm := make([][]termHit, len(termList))
		for i := range candidates {
			if cs := cached[i]; cs != nil {
				terms := cs.terms
				m := len(terms)
				if m == 0 {
					continue
				}
				// Both terms and termList are sorted lexicographically, so each
				// chunk's term slice enters L1 cache once and the lower bound
				// advances monotonically across query terms.
				lastTerm := terms[m-1].term
				lo := 0
				for ti, q := range termList {
					if lo >= m || q > lastTerm {
						break
					}
					if q < terms[lo].term {
						continue
					}
					if terms[lo].term == q {
						hitsByTerm[ti] = append(hitsByTerm[ti], termHit{idx: i, tf: int(terms[lo].tf)})
						lo++
						continue
					}
					l, r := lo+1, m
					for l < r {
						mid := int(uint(l+r) >> 1)
						if terms[mid].term < q {
							l = mid + 1
						} else {
							r = mid
						}
					}
					lo = l
					if lo < m && terms[lo].term == q {
						hitsByTerm[ti] = append(hitsByTerm[ti], termHit{idx: i, tf: int(terms[lo].tf)})
						lo++
					}
				}
			} else if postings != nil {
				cid := candidates[i].chunk.ID
				for ti, q := range termList {
					if tf := postings[q][cid]; tf > 0 {
						hitsByTerm[ti] = append(hitsByTerm[ti], termHit{idx: i, tf: tf})
					}
				}
			}
		}
		values := results[si]
		for ti := range termList {
			hits := hitsByTerm[ti]
			df := len(hits)
			if df == 0 {
				continue
			}
			idf := math.Log(1 + (n-float64(df)+0.5)/(float64(df)+0.5))
			for _, h := range hits {
				tf := float64(h.tf)
				norm := tf * (bm25K1 + 1) / (tf + k1Base + k1LenScale*float64(lengths[h.idx]))
				values[h.idx] += idf * norm
			}
		}
	}
	diag.ScoreMS = int(time.Since(scoreStart).Milliseconds())
	return results, diag
}
