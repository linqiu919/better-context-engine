package store

import (
	"container/list"
	"strings"
	"sync"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// blobCache keeps the content-addressed, effectively immutable search inputs
// in process: decrypted blobs and their chunk lists (heavy, byte-bounded
// LRU), plus the prefilter's per-blob manifest facts — path, chunk count,
// symbols (light, entry-bounded). Blob names are sha256(path+content), so a
// cached entry can only go stale through the few writes that touch an
// existing blob's rows: PutChunks inserting its chunks, UpdateChunkSummaries
// rewriting chunk summaries, and purge/GC deleting blobs (a re-upload would
// get new chunk rids). Those writes invalidate; nothing else needs a TTL.
//
// Production searches re-read the same 2-3k-file workspace on every query
// (one decrypt per blob, one chunk row per chunk); serving repeats from here
// removes the bulk of the pre-rerank wall clock without touching ranking.
//
// gen guards the fill race: a reader that fetched from the database before an
// invalidation must not write its (possibly pre-insert) answer back after it.
type blobCache struct {
	mu        sync.Mutex
	gen       uint64
	heavy     map[string]*list.Element
	lru       *list.List
	heavySize int
	light     map[string]*lightEntry
}

type heavyEntry struct {
	name   string
	blob   *domain.Blob
	chunks []domain.Chunk // nil = not cached; never cached empty
	size   int
}

type lightEntry struct {
	path       string
	hasPath    bool
	count      int
	hasCount   bool
	symbols    []string
	hasSymbols bool
}

const (
	blobCacheMaxBytes  = 256 << 20
	blobCacheMaxLight  = 500_000
	chunkOverheadBytes = 160
	blobOverheadBytes  = 96
)

func newBlobCache() *blobCache {
	return &blobCache{heavy: map[string]*list.Element{}, lru: list.New(), light: map[string]*lightEntry{}}
}

func (c *blobCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// blobs returns the cached blobs among names and the names still to fetch.
func (c *blobCache) blobs(names []string) (hit []domain.Blob, miss []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if el, ok := c.heavy[name]; ok {
			if e := el.Value.(*heavyEntry); e.blob != nil {
				c.lru.MoveToFront(el)
				hit = append(hit, *e.blob)
				continue
			}
		}
		miss = append(miss, name)
	}
	return hit, miss
}

// chunks returns the cached chunk lists among names and the names to fetch.
func (c *blobCache) chunks(names []string) (hit map[string][]domain.Chunk, miss []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hit = map[string][]domain.Chunk{}
	for _, name := range names {
		if el, ok := c.heavy[name]; ok {
			if e := el.Value.(*heavyEntry); e.chunks != nil {
				c.lru.MoveToFront(el)
				hit[name] = e.chunks
				continue
			}
		}
		miss = append(miss, name)
	}
	return hit, miss
}

func (c *blobCache) putBlobs(gen uint64, blobs []domain.Blob) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	for i := range blobs {
		b := blobs[i]
		e := c.heavyEntryLocked(b.Name)
		if e.blob == nil {
			e.blob = &b
			c.growLocked(e, blobOverheadBytes+len(b.Name)+len(b.Path)+len(b.Content))
		}
		l := c.lightLocked(b.Name)
		l.path, l.hasPath = b.Path, true
	}
	c.evictLocked()
}

// putChunks caches non-empty per-blob chunk lists (an empty list may just be
// a blob whose chunks are not written yet; the pipeline chunks those on the
// fly) and derives the chunk count from them.
func (c *blobCache) putChunks(gen uint64, byBlob map[string][]domain.Chunk) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	for name, chunks := range byBlob {
		if len(chunks) == 0 {
			continue
		}
		e := c.heavyEntryLocked(name)
		if e.chunks == nil {
			e.chunks = chunks
			size := 0
			for _, ch := range chunks {
				size += chunkOverheadBytes + len(ch.ID) + len(ch.Symbol) + len(ch.Summary) + len(ch.ContentHash)
			}
			c.growLocked(e, size)
		}
		l := c.lightLocked(name)
		l.count, l.hasCount = len(chunks), true
	}
	c.evictLocked()
}

// light returns the light entries for names (copied) and the names whose
// requested fact is missing.
func (c *blobCache) lightFacts(names []string, want func(*lightEntry) bool) (hit map[string]lightEntry, miss []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hit = map[string]lightEntry{}
	for _, name := range names {
		if l, ok := c.light[name]; ok && want(l) {
			hit[name] = *l
			continue
		}
		miss = append(miss, name)
	}
	return hit, miss
}

func (c *blobCache) putLight(gen uint64, names []string, set func(name string, l *lightEntry)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	for _, name := range names {
		set(name, c.lightLocked(name))
	}
}

// invalidate drops everything cached about the given blobs.
func (c *blobCache) invalidate(names ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for _, name := range names {
		if el, ok := c.heavy[name]; ok {
			c.removeLocked(el)
		}
		delete(c.light, name)
	}
}

// invalidateChunkIDs drops the blobs owning the given chunk IDs (blobName:seq).
func (c *blobCache) invalidateChunkIDs(ids []string) {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		if i := strings.LastIndexByte(id, ':'); i > 0 {
			names = append(names, id[:i])
		}
	}
	c.invalidate(names...)
}

func (c *blobCache) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.heavy = map[string]*list.Element{}
	c.lru.Init()
	c.heavySize = 0
	c.light = map[string]*lightEntry{}
}

func (c *blobCache) heavyEntryLocked(name string) *heavyEntry {
	if el, ok := c.heavy[name]; ok {
		c.lru.MoveToFront(el)
		return el.Value.(*heavyEntry)
	}
	e := &heavyEntry{name: name}
	c.heavy[name] = c.lru.PushFront(e)
	return e
}

func (c *blobCache) lightLocked(name string) *lightEntry {
	l, ok := c.light[name]
	if !ok {
		if len(c.light) >= blobCacheMaxLight {
			c.light = map[string]*lightEntry{}
		}
		l = &lightEntry{}
		c.light[name] = l
	}
	return l
}

func (c *blobCache) growLocked(e *heavyEntry, n int) {
	e.size += n
	c.heavySize += n
}

func (c *blobCache) removeLocked(el *list.Element) {
	e := el.Value.(*heavyEntry)
	c.lru.Remove(el)
	delete(c.heavy, e.name)
	c.heavySize -= e.size
}

func (c *blobCache) evictLocked() {
	for c.heavySize > blobCacheMaxBytes {
		el := c.lru.Back()
		if el == nil {
			return
		}
		c.removeLocked(el)
	}
}
