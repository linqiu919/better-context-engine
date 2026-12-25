package store

import (
	"container/list"
	"slices"
	"strings"
	"sync"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// blobCache keeps the content-addressed, effectively immutable search inputs
// in process: decrypted blobs and their chunk lists (heavy, 256MiB LRU by default), plus
// the prefilter's per-blob manifest facts — path, chunk count, symbols
// (light, 64MiB LRU). Blob names are sha256(path+content), so a cached entry
// can only go stale through writes that touch an existing blob's rows:
// PutChunks/PutBlobWithChunks, UpdateChunkSummaries, and purge/GC deletions
// (a re-upload gets new chunk rids).
//
// Fill races are guarded by flushGen (whole-cache flush) plus 64-way sharded
// shardGen (per-blob invalidation): an upload invalidating one blob only
// blocks stale fills in 1/64 of the keyspace instead of discarding every
// concurrent search's cache fill across unrelated projects.
type blobCache struct {
	mu        sync.Mutex
	flushGen  uint64
	shardGen  [blobCacheShards]uint64
	heavy     map[string]*list.Element
	lru       *list.List
	heavySize int
	light     map[string]*list.Element
	lightLRU  *list.List
	lightSize int
	snaps     map[string]*list.Element
	snapLRU   *list.List
	snapSize  int
	snapGen   uint64
	// Byte budgets: heavy, light and snapshot entries (ratio 8:2:1).
	maxHeavy, maxLight, maxSnap int
}

type cacheSnap struct {
	flush uint64
	shard [blobCacheShards]uint64
}

type heavyEntry struct {
	name   string
	blob   *domain.Blob
	chunks []domain.Chunk // nil = not cached; never cached empty
	size   int
}

type lightEntry struct {
	name       string
	path       string
	hasPath    bool
	count      int
	hasCount   bool
	symbols    []string
	hasSymbols bool
	size       int
}

type snapEntry struct {
	snap domain.Snapshot
	size int
}

const (
	blobCacheShards    = 64
	defaultBlobCacheMB = 256 // light entries get 1/4 of it, snapshots 1/8
	chunkOverheadBytes = 192
	blobOverheadBytes  = 128
	lightOverheadBytes = 128
	snapOverheadBytes  = 128
)

func newBlobCache(budgetMB int) *blobCache {
	if budgetMB <= 0 {
		budgetMB = defaultBlobCacheMB
	}
	budget := budgetMB << 20
	return &blobCache{
		maxHeavy: budget,
		maxLight: budget / 4,
		maxSnap:  budget / 8,
		heavy:    map[string]*list.Element{},
		lru:      list.New(),
		light:    map[string]*list.Element{},
		lightLRU: list.New(),
		snaps:    map[string]*list.Element{},
		snapLRU:  list.New(),
	}
}

func blobShard(name string) int {
	var h uint32 = 2166136261
	for i := 0; i < len(name); i++ {
		h ^= uint32(name[i])
		h *= 16777619
	}
	return int(h & (blobCacheShards - 1))
}

func (c *blobCache) snapLocked() cacheSnap {
	return cacheSnap{flush: c.flushGen, shard: c.shardGen}
}

// blobs returns the cached blobs among names, the deduplicated misses, and the
// generation snapshot captured under the same lock acquisition.
func (c *blobCache) blobs(names []string) (hit []domain.Blob, miss []string, snap cacheSnap) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap = c.snapLocked()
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
	return hit, miss, snap
}

// chunks returns cloned cached chunk lists among names, deduplicated misses,
// and the generation snapshot captured under the same lock acquisition.
func (c *blobCache) chunks(names []string) (hit map[string][]domain.Chunk, miss []string, snap cacheSnap) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap = c.snapLocked()
	hit = map[string][]domain.Chunk{}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if el, ok := c.heavy[name]; ok {
			if e := el.Value.(*heavyEntry); e.chunks != nil {
				c.lru.MoveToFront(el)
				hit[name] = e.chunks // callers copy values into a fresh slice (ChunksByBlobNames)
				continue
			}
		}
		miss = append(miss, name)
	}
	return hit, miss, snap
}

func (c *blobCache) putBlobs(snap cacheSnap, blobs []domain.Blob) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if snap.flush != c.flushGen {
		return
	}
	for i := range blobs {
		b := blobs[i]
		sh := blobShard(b.Name)
		if snap.shard[sh] != c.shardGen[sh] {
			continue
		}
		e := c.heavyEntryLocked(b.Name)
		if e.blob == nil {
			copied := b
			e.blob = &copied
			c.growHeavyLocked(e, blobOverheadBytes+len(b.Name)+len(b.Path)+len(b.Content))
			c.evictHeavyLocked()
		}
		l := c.lightEntryLocked(b.Name)
		l.path, l.hasPath = b.Path, true
		c.recalcLightSizeLocked(l)
		c.evictLightLocked()
	}
}

// putChunks caches non-empty per-blob chunk lists (an empty list may just be
// a blob whose chunks are not written yet; the pipeline chunks those on the
// fly) and derives the chunk count from them.
func (c *blobCache) putChunks(snap cacheSnap, byBlob map[string][]domain.Chunk) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if snap.flush != c.flushGen {
		return
	}
	for name, chunks := range byBlob {
		if len(chunks) == 0 {
			continue
		}
		sh := blobShard(name)
		if snap.shard[sh] != c.shardGen[sh] {
			continue
		}
		e := c.heavyEntryLocked(name)
		if e.chunks == nil {
			cloned := slices.Clone(chunks)
			e.chunks = cloned
			size := 0
			for _, ch := range cloned {
				size += chunkOverheadBytes + len(ch.ID) + len(ch.BlobName) + len(ch.Symbol) + len(ch.SymbolKind) + len(ch.Language) + len(ch.Summary) + len(ch.ContentHash)
			}
			c.growHeavyLocked(e, size)
			c.evictHeavyLocked()
		}
		l := c.lightEntryLocked(name)
		l.count, l.hasCount = len(chunks), true
		c.recalcLightSizeLocked(l)
		c.evictLightLocked()
	}
}

// lightFacts returns copied light entries (with cloned symbol slices),
// deduplicated misses, and the generation snapshot captured under one lock.
func (c *blobCache) lightFacts(names []string, want func(*lightEntry) bool) (hit map[string]lightEntry, miss []string, snap cacheSnap) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap = c.snapLocked()
	hit = map[string]lightEntry{}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if el, ok := c.light[name]; ok {
			l := el.Value.(*lightEntry)
			if want(l) {
				c.lightLRU.MoveToFront(el)
				cp := *l
				if len(l.symbols) > 0 {
					cp.symbols = slices.Clone(l.symbols)
				}
				hit[name] = cp
				continue
			}
		}
		miss = append(miss, name)
	}
	return hit, miss, snap
}

func (c *blobCache) putLight(snap cacheSnap, names []string, set func(name string, l *lightEntry)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if snap.flush != c.flushGen {
		return
	}
	for _, name := range names {
		sh := blobShard(name)
		if snap.shard[sh] != c.shardGen[sh] {
			continue
		}
		l := c.lightEntryLocked(name)
		set(name, l)
		c.recalcLightSizeLocked(l)
		c.evictLightLocked()
	}
}

// invalidate drops everything cached about the given blobs and bumps only
// their shards' generations.
func (c *blobCache) invalidate(names ...string) {
	if len(names) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, name := range names {
		c.shardGen[blobShard(name)]++
		if el, ok := c.heavy[name]; ok {
			c.removeHeavyLocked(el)
		}
		if el, ok := c.light[name]; ok {
			c.removeLightLocked(el)
		}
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

func (c *blobCache) snapshotGen() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapGen
}

func (c *blobCache) snapshot(id string) (domain.Snapshot, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	gen := c.snapGen
	el, ok := c.snaps[id]
	if !ok {
		return domain.Snapshot{}, false, gen
	}
	c.snapLRU.MoveToFront(el)
	s := el.Value.(*snapEntry).snap
	s.BlobNames = slices.Clone(s.BlobNames)
	return s, true, gen
}

func (c *blobCache) putSnapshot(gen uint64, s domain.Snapshot) {
	if s.ID == "" {
		return
	}
	size := snapOverheadBytes + len(s.ID) + len(s.RepositoryID) + len(s.ParentID) + len(s.BlobNames)*16
	for _, n := range s.BlobNames {
		size += len(n)
	}
	if size > c.maxSnap {
		return
	}
	copied := s
	copied.BlobNames = slices.Clone(s.BlobNames)
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.snapGen {
		return
	}
	if el, ok := c.snaps[s.ID]; ok {
		e := el.Value.(*snapEntry)
		c.snapSize += size - e.size
		e.snap = copied
		e.size = size
		c.snapLRU.MoveToFront(el)
	} else {
		e := &snapEntry{snap: copied, size: size}
		c.snaps[s.ID] = c.snapLRU.PushFront(e)
		c.snapSize += size
	}
	for c.snapSize > c.maxSnap {
		el := c.snapLRU.Back()
		if el == nil {
			break
		}
		e := el.Value.(*snapEntry)
		c.snapLRU.Remove(el)
		delete(c.snaps, e.snap.ID)
		c.snapSize -= e.size
	}
}

func (c *blobCache) invalidateSnapshots(ids ...string) {
	if len(ids) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snapGen++
	for _, id := range ids {
		if el, ok := c.snaps[id]; ok {
			e := el.Value.(*snapEntry)
			c.snapLRU.Remove(el)
			delete(c.snaps, id)
			c.snapSize -= e.size
		}
	}
}

func (c *blobCache) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushGen++
	c.snapGen++
	c.heavy = map[string]*list.Element{}
	c.lru.Init()
	c.heavySize = 0
	c.light = map[string]*list.Element{}
	c.lightLRU.Init()
	c.lightSize = 0
	c.snaps = map[string]*list.Element{}
	c.snapLRU.Init()
	c.snapSize = 0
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

func (c *blobCache) lightEntryLocked(name string) *lightEntry {
	if el, ok := c.light[name]; ok {
		c.lightLRU.MoveToFront(el)
		return el.Value.(*lightEntry)
	}
	l := &lightEntry{name: name, size: lightOverheadBytes + len(name)}
	c.light[name] = c.lightLRU.PushFront(l)
	c.lightSize += l.size
	return l
}

func (c *blobCache) recalcLightSizeLocked(l *lightEntry) {
	newSize := lightOverheadBytes + len(l.name) + len(l.path) + len(l.symbols)*16
	for _, s := range l.symbols {
		newSize += len(s)
	}
	c.lightSize += newSize - l.size
	l.size = newSize
}

func (c *blobCache) growHeavyLocked(e *heavyEntry, n int) {
	e.size += n
	c.heavySize += n
}

func (c *blobCache) removeHeavyLocked(el *list.Element) {
	e := el.Value.(*heavyEntry)
	c.lru.Remove(el)
	delete(c.heavy, e.name)
	c.heavySize -= e.size
}

func (c *blobCache) removeLightLocked(el *list.Element) {
	l := el.Value.(*lightEntry)
	c.lightLRU.Remove(el)
	delete(c.light, l.name)
	c.lightSize -= l.size
}

func (c *blobCache) evictHeavyLocked() {
	for c.heavySize > c.maxHeavy {
		el := c.lru.Back()
		if el == nil {
			return
		}
		c.removeHeavyLocked(el)
	}
}

func (c *blobCache) evictLightLocked() {
	for c.lightSize > c.maxLight {
		el := c.lightLRU.Back()
		if el == nil {
			return
		}
		c.removeLightLocked(el)
	}
}
