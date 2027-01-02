package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

type Memory struct {
	mu         sync.RWMutex
	users      map[string]domain.User
	sessions   map[string]domain.Session
	repos      map[string]domain.Repository
	blobs      map[string]domain.Blob
	files      map[string]map[string]domain.RepositoryFile
	chunks   map[string][]domain.Chunk
	postings map[string]map[string]int
	// embeddings is the legacy keyspace (modelID -> chunkID -> vector) for
	// hash-less chunks; hashEmb (modelID -> contentHash -> vector) is the
	// content-addressed keyspace shared across identical chunks. chunkHash
	// mirrors chunks' ID -> ContentHash for vector lookups by chunk ID.
	embeddings map[string]map[string][]float32
	hashEmb    map[string]map[string][]float32
	chunkHash  map[string]string
	snapshots  map[string]domain.Snapshot
	evalCases  map[string]domain.EvalCase
	jobs       map[string]domain.IndexJob
	metrics    []domain.MetricPoint
	audit      []domain.AuditEvent
	settings   map[string]string
	configRevs []domain.ConfigRevision // ID = index+1
	announces  map[string]domain.Announcement
	annDismiss map[string]string // userID -> dismissed announcement ID
	userCkpts  map[string]string
	bceUsage   map[string]*domain.BCEUsage             // key: userID|day|endpoint
	bceProjs   map[string]map[string]domain.BCEProject // userID -> bceKey(name, branch) -> archive
	quotaUsage map[string]int64                        // key: userID|day|kind
	passkeys   map[string]domain.Passkey               // credential ID -> passkey
	apiTokens  map[string]domain.APIToken              // token ID -> token
	managed        map[string]domain.ManagedProject        // project ID -> project (OwnerID set)
	projectUsage   map[[3]string]int64                     // user or team ID, project name, day -> searches
	managedGit     map[string]domain.ManagedProjectGit     // project ID -> remote Git sync config
	managedGitRuns map[string][]domain.ManagedGitSyncRun   // project ID -> newest-first sync history
	gitLease       map[string]time.Time                    // project ID -> active worker lease
	modelCalls     []domain.ModelCall                      // oldest first, see memoryModelCalls
	teams          map[string]*memoryTeam
	rules          map[string]*memoryRule
	ruleSources    map[string]domain.RuleSource
	notes          map[string]*memoryNote
	reviews        map[string]*domain.MemoryReview
	weekly         map[domain.MemoryOwner]bool
	suggestions    map[string]*domain.MemorySuggestion
	repoKeys       map[string]string                       // userID + "\x00" + bceKey -> BCEProjectRef.RepoKey
}

func NewMemory() *Memory {
	return &Memory{
		users: map[string]domain.User{}, sessions: map[string]domain.Session{},
		repos: map[string]domain.Repository{}, blobs: map[string]domain.Blob{},
		files: map[string]map[string]domain.RepositoryFile{}, jobs: map[string]domain.IndexJob{}, settings: map[string]string{},
		chunks: map[string][]domain.Chunk{}, postings: map[string]map[string]int{}, embeddings: map[string]map[string][]float32{}, snapshots: map[string]domain.Snapshot{},
		hashEmb: map[string]map[string][]float32{}, chunkHash: map[string]string{},
		evalCases: map[string]domain.EvalCase{}, userCkpts: map[string]string{}, bceUsage: map[string]*domain.BCEUsage{},
		bceProjs: map[string]map[string]domain.BCEProject{}, quotaUsage: map[string]int64{},
		announces: map[string]domain.Announcement{}, annDismiss: map[string]string{},
		apiTokens: map[string]domain.APIToken{}, passkeys: map[string]domain.Passkey{}, managed: map[string]domain.ManagedProject{}, projectUsage: map[[3]string]int64{},
		managedGit: map[string]domain.ManagedProjectGit{}, managedGitRuns: map[string][]domain.ManagedGitSyncRun{},
		gitLease: map[string]time.Time{}, teams: map[string]*memoryTeam{}, rules: map[string]*memoryRule{}, ruleSources: map[string]domain.RuleSource{}, notes: map[string]*memoryNote{}, reviews: map[string]*domain.MemoryReview{}, weekly: map[domain.MemoryOwner]bool{}, suggestions: map[string]*domain.MemorySuggestion{}, repoKeys: map[string]string{},
	}
}

func (m *Memory) Close() error { return nil }

func sortedUnique(names []string) []string {
	out := append([]string(nil), names...)
	slices.Sort(out)
	return slices.Compact(out)
}

func (m *Memory) CreateUser(_ context.Context, user domain.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.users[user.ID]; exists {
		return ErrConflict
	}
	for _, existing := range m.users {
		if existing.Username == user.Username ||
			(user.Email != "" && existing.Email == user.Email) ||
			(user.LinuxDoID != 0 && existing.LinuxDoID == user.LinuxDoID) ||
			(user.OAuthID != "" && existing.OAuthID == user.OAuthID) ||
			(user.BCETokenHash != "" && existing.BCETokenHash == user.BCETokenHash) {
			return ErrConflict
		}
	}
	m.users[user.ID] = user
	return nil
}
func (m *Memory) UpdateUser(_ context.Context, user domain.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[user.ID]; !ok {
		return ErrNotFound
	}
	for id, existing := range m.users {
		if id != user.ID && user.Email != "" && existing.Email == user.Email {
			return ErrConflict
		}
	}
	m.users[user.ID] = user
	return nil
}
func (m *Memory) TouchUser(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	user, ok := m.users[id]
	if !ok {
		return ErrNotFound
	}
	user.LastActiveAt = at
	m.users[id] = user
	return nil
}
func (m *Memory) UserByUsername(_ context.Context, username string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, user := range m.users {
		if user.Username == username {
			return user, nil
		}
	}
	return domain.User{}, ErrNotFound
}
func (m *Memory) UserByBCETokenHash(_ context.Context, hash string) (domain.User, error) {
	if hash == "" {
		return domain.User{}, ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, user := range m.users {
		if user.BCETokenHash == hash {
			return user, nil
		}
	}
	return domain.User{}, ErrNotFound
}
func (m *Memory) UserByEmail(_ context.Context, email string) (domain.User, error) {
	if email == "" {
		return domain.User{}, ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, user := range m.users {
		if user.Email == email {
			return user, nil
		}
	}
	return domain.User{}, ErrNotFound
}
func (m *Memory) UserByLinuxDoID(_ context.Context, id int64) (domain.User, error) {
	if id == 0 {
		return domain.User{}, ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, user := range m.users {
		if user.LinuxDoID == id {
			return user, nil
		}
	}
	return domain.User{}, ErrNotFound
}
func (m *Memory) UserByOAuthID(_ context.Context, id string) (domain.User, error) {
	if id == "" {
		return domain.User{}, ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, user := range m.users {
		if user.OAuthID == id {
			return user, nil
		}
	}
	return domain.User{}, ErrNotFound
}
func (m *Memory) UserByID(_ context.Context, id string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	user, ok := m.users[id]
	if !ok {
		return domain.User{}, ErrNotFound
	}
	return user, nil
}
func (m *Memory) ListUsers(_ context.Context) ([]domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.User, 0, len(m.users))
	for _, v := range m.users {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
func (m *Memory) CreateSession(_ context.Context, s domain.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.TokenHash] = s
	return nil
}
func (m *Memory) SessionByTokenHash(_ context.Context, hash string) (domain.Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[hash]
	if !ok || s.ExpiresAt.Before(time.Now()) {
		return domain.Session{}, ErrNotFound
	}
	return s, nil
}
func (m *Memory) DeleteSession(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hash)
	return nil
}
func (m *Memory) DeleteUserSessions(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.sessions {
		if v.UserID == userID {
			delete(m.sessions, k)
		}
	}
	return nil
}
func (m *Memory) DeleteOtherSessions(_ context.Context, userID, keep string) (n int64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.sessions {
		if v.UserID == userID && k != keep && v.ExpiresAt.After(time.Now()) {
			delete(m.sessions, k)
			n++
		}
	}
	return n, nil
}
func (m *Memory) DeleteExpiredSessions(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, v := range m.sessions {
		if v.ExpiresAt.Before(now) {
			delete(m.sessions, k)
		}
	}
	return nil
}

func (m *Memory) CreateRepository(_ context.Context, repo domain.Repository) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.repos[repo.ID]; ok {
		return ErrConflict
	}
	m.repos[repo.ID] = repo
	m.files[repo.ID] = map[string]domain.RepositoryFile{}
	return nil
}
func (m *Memory) UpdateRepository(_ context.Context, repo domain.Repository) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.repos[repo.ID]; !ok {
		return ErrNotFound
	}
	m.repos[repo.ID] = repo
	return nil
}
func (m *Memory) SettleRepository(_ context.Context, id string, status domain.RepositoryStatus, updatedAt time.Time) (domain.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo, ok := m.repos[id]
	if !ok {
		return domain.Repository{}, ErrNotFound
	}
	if !repo.Paused {
		repo.Status = status
	}
	repo.UpdatedAt = updatedAt
	m.repos[id] = repo
	if u, ok := m.users[repo.OwnerID]; ok {
		repo.OwnerUsername = u.Username
	}
	return repo, nil
}
func (m *Memory) UpdateRepositoryLatency(_ context.Context, id string, p95 float64, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo, ok := m.repos[id]
	if !ok {
		return ErrNotFound
	}
	repo.SearchP95MS = p95
	repo.UpdatedAt = updatedAt
	m.repos[id] = repo
	return nil
}
func (m *Memory) RepositoryByID(_ context.Context, id string) (domain.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.repos[id]
	if !ok {
		return domain.Repository{}, ErrNotFound
	}
	if u, ok := m.users[v.OwnerID]; ok {
		v.OwnerUsername = u.Username
	}
	return v, nil
}
func (m *Memory) ListRepositories(_ context.Context, ownerID string, all bool) ([]domain.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Repository{}
	for _, v := range m.repos {
		if all || v.OwnerID == ownerID {
			if u, ok := m.users[v.OwnerID]; ok {
				v.OwnerUsername = u.Username
			}
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}
func (m *Memory) PutBlobWithChunks(_ context.Context, b domain.Blob, chunks []domain.Chunk, postings []domain.ChunkPosting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.blobs[b.Name]; !ok {
		m.blobs[b.Name] = b
	} else if b.CreatedAt.After(existing.CreatedAt) {
		existing.CreatedAt = b.CreatedAt
		m.blobs[b.Name] = existing
	}
	if len(chunks) == 0 {
		return nil
	}
	if _, ok := m.chunks[b.Name]; ok {
		return nil
	}
	m.chunks[b.Name] = append([]domain.Chunk(nil), chunks...)
	for _, c := range chunks {
		if c.ContentHash != "" {
			m.chunkHash[c.ID] = c.ContentHash
		}
	}
	for _, p := range postings {
		if m.postings[p.Term] == nil {
			m.postings[p.Term] = map[string]int{}
		}
		m.postings[p.Term][p.ChunkID] = p.TF
	}
	return nil
}
func (m *Memory) ExistingBlobNames(_ context.Context, names []string) (map[string]bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]bool{}
	for _, name := range names {
		if _, ok := m.blobs[name]; ok {
			out[name] = true
		}
	}
	return out, nil
}
func (m *Memory) BlobsByNames(_ context.Context, names []string) ([]domain.Blob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Blob, 0, len(names))
	for _, name := range sortedUnique(names) {
		if b, ok := m.blobs[name]; ok {
			out = append(out, b)
		}
	}
	return out, nil
}
func (m *Memory) ReplaceRepositoryFiles(_ context.Context, repoID string, upserts []domain.RepositoryFile, deleted []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[repoID]; !ok {
		m.files[repoID] = map[string]domain.RepositoryFile{}
	}
	for _, p := range deleted {
		delete(m.files[repoID], p)
	}
	for _, f := range upserts {
		m.files[repoID][f.Path] = f
	}
	return nil
}
func (m *Memory) RepositoryFiles(_ context.Context, repoID string) ([]domain.RepositoryFile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items, ok := m.files[repoID]
	if !ok {
		return nil, ErrNotFound
	}
	out := make([]domain.RepositoryFile, 0, len(items))
	for _, v := range items {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}
func (m *Memory) PutChunks(_ context.Context, blobName string, chunks []domain.Chunk, postings []domain.ChunkPosting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.chunks[blobName]; ok {
		return nil
	}
	m.chunks[blobName] = append([]domain.Chunk(nil), chunks...)
	for _, c := range chunks {
		if c.ContentHash != "" {
			m.chunkHash[c.ID] = c.ContentHash
		}
	}
	for _, p := range postings {
		if m.postings[p.Term] == nil {
			m.postings[p.Term] = map[string]int{}
		}
		m.postings[p.Term][p.ChunkID] = p.TF
	}
	return nil
}
func (m *Memory) ChunkPostings(_ context.Context, terms []string, chunks []domain.Chunk) (map[string]map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	allowed := make(map[string]bool, len(chunks))
	for _, c := range chunks {
		allowed[c.ID] = true
	}
	out := map[string]map[string]int{}
	for _, term := range terms {
		for chunkID, tf := range m.postings[term] {
			if !allowed[chunkID] {
				continue
			}
			if out[term] == nil {
				out[term] = map[string]int{}
			}
			out[term][chunkID] = tf
		}
	}
	return out, nil
}
func (m *Memory) ChunksByBlobNames(_ context.Context, names []string) ([]domain.Chunk, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Chunk{}
	for _, name := range sortedUnique(names) {
		start := len(out)
		out = append(out, m.chunks[name]...)
		blob := out[start:]
		sort.SliceStable(blob, func(i, j int) bool { return blob[i].Seq < blob[j].Seq })
	}
	return out, nil
}
func (m *Memory) UpdateChunkSummaries(_ context.Context, summaries map[string]string) error {
	if len(summaries) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, chunks := range m.chunks {
		for i := range chunks {
			if summary, ok := summaries[chunks[i].ID]; ok {
				chunks[i].Summary = summary
			}
		}
		m.chunks[name] = chunks
	}
	return nil
}
func (m *Memory) PutEmbeddings(_ context.Context, embeddings []domain.ChunkEmbedding) error {
	for _, e := range embeddings {
		if !validVector(e.Vector, e.Dims) {
			return fmt.Errorf("invalid embedding vector for chunk %s (dims=%d len=%d)", e.ChunkID, e.Dims, len(e.Vector))
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range embeddings {
		if e.ContentHash != "" {
			if m.hashEmb[e.ModelID] == nil {
				m.hashEmb[e.ModelID] = map[string][]float32{}
			}
			m.hashEmb[e.ModelID][e.ContentHash] = append([]float32(nil), e.Vector...)
			continue
		}
		if m.embeddings[e.ModelID] == nil {
			m.embeddings[e.ModelID] = map[string][]float32{}
		}
		m.embeddings[e.ModelID][e.ChunkID] = append([]float32(nil), e.Vector...)
	}
	return nil
}

// vectorForChunk resolves a chunk's vector dual-track (callers hold m.mu).
func (m *Memory) vectorForChunk(chunkID, modelID string) ([]float32, bool) {
	if hash := m.chunkHash[chunkID]; hash != "" {
		v, ok := m.hashEmb[modelID][hash]
		return v, ok
	}
	v, ok := m.embeddings[modelID][chunkID]
	return v, ok
}
func (m *Memory) EmbeddingsByChunkIDs(_ context.Context, chunkIDs []string, modelID string) (map[string][]float32, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string][]float32{}
	for _, id := range chunkIDs {
		if v, ok := m.vectorForChunk(id, modelID); ok {
			out[id] = v
		}
	}
	return out, nil
}
// VectorScores mirrors the in-database pgvector scoring with a plain Go inner
// product; the memory store has no separation between storage and compute.
func (m *Memory) VectorScores(_ context.Context, chunks []domain.Chunk, modelID string, query []float32) (map[string]float64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]float64{}
	for _, c := range chunks {
		id := c.ID
		v, ok := m.embeddings[modelID][id]
		if c.ContentHash != "" {
			v, ok = m.hashEmb[modelID][c.ContentHash]
		}
		if !ok || len(v) != len(query) {
			continue
		}
		var sum float64
		for i := range v {
			sum += float64(v[i]) * float64(query[i])
		}
		out[id] = sum
	}
	return out, nil
}
func (m *Memory) BlobPaths(_ context.Context, names []string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]string, len(names))
	for _, n := range names {
		if b, ok := m.blobs[n]; ok {
			out[n] = b.Path
		}
	}
	return out, nil
}
func (m *Memory) BlobChunkCounts(_ context.Context, names []string) (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, n := range names {
		if chunks := m.chunks[n]; len(chunks) > 0 {
			out[n] = len(chunks)
		}
	}
	return out, nil
}
func (m *Memory) BlobSymbols(_ context.Context, names []string) (map[string][]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string][]string{}
	for _, n := range sortedUnique(names) {
		seen := map[string]bool{}
		for _, c := range m.chunks[n] {
			if c.Symbol != "" && !seen[c.Symbol] {
				seen[c.Symbol] = true
				out[n] = append(out[n], c.Symbol)
			}
		}
	}
	return out, nil
}
func (m *Memory) TopVectorBlobs(_ context.Context, names []string, modelID string, query []float32, k int) ([]string, error) {
	if len(names) == 0 || len(query) == 0 || k <= 0 {
		return []string{}, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	best := map[string]float64{}
	for _, n := range names {
		for _, c := range m.chunks[n] {
			if c.Seq >= 4 {
				continue
			}
			v, ok := m.vectorForChunk(c.ID, modelID)
			if !ok || len(v) != len(query) {
				continue
			}
			var sum float64
			for i := range v {
				sum += float64(v[i]) * float64(query[i])
			}
			if cur, seen := best[n]; !seen || sum > cur {
				best[n] = sum
			}
		}
	}
	return topKeysByScore(best, k), nil
}

// topKeysByScore returns the k keys with the highest scores, descending.
func topKeysByScore[V int | float64](scores map[string]V, k int) []string {
	keys := make([]string, 0, len(scores))
	for key := range scores {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if scores[keys[i]] != scores[keys[j]] {
			return scores[keys[i]] > scores[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > k {
		keys = keys[:k]
	}
	return keys
}
func (m *Memory) BlobsMissingEmbeddings(_ context.Context, modelID string, dims, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := []string{}
	for blobName, chunks := range m.chunks {
		for _, c := range chunks {
			if v, ok := m.vectorForChunk(c.ID, modelID); !ok || (dims > 0 && len(v) != dims) {
				names = append(names, blobName)
				break
			}
		}
		if len(names) >= limit {
			break
		}
	}
	return names, nil
}
func (m *Memory) CreateEvalCase(_ context.Context, c domain.EvalCase) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evalCases[c.ID] = c
	return nil
}
func (m *Memory) ListEvalCases(_ context.Context, repoID string) ([]domain.EvalCase, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.EvalCase{}
	for _, c := range m.evalCases {
		if c.RepositoryID == repoID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
func (m *Memory) DeleteEvalCase(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.evalCases, id)
	return nil
}
func (m *Memory) EvalCaseByID(_ context.Context, id string) (domain.EvalCase, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.evalCases[id]
	if !ok {
		return domain.EvalCase{}, ErrNotFound
	}
	return c, nil
}
func (m *Memory) CreateSnapshot(_ context.Context, s domain.Snapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.BlobNames = sortedUnique(s.BlobNames)
	// Checkpoint IDs are content-addressed: minting one again only refreshes
	// its timestamp (and adds names, though equal IDs mean equal names).
	if old, ok := m.snapshots[s.ID]; ok {
		old.BlobNames = sortedUnique(append(append([]string(nil), old.BlobNames...), s.BlobNames...))
		if s.CreatedAt.After(old.CreatedAt) {
			old.CreatedAt = s.CreatedAt
		}
		s = old
	}
	m.snapshots[s.ID] = s
	return nil
}
func (m *Memory) SnapshotByID(_ context.Context, id string) (domain.Snapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.snapshots[id]
	if !ok {
		return domain.Snapshot{}, ErrNotFound
	}
	s.BlobNames = append([]string(nil), s.BlobNames...)
	return s, nil
}
func (m *Memory) SnapshotExists(_ context.Context, id string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.snapshots[id]
	return ok, nil
}
func (m *Memory) SnapshotFiles(_ context.Context, snapshotID, modelID string) ([]domain.SnapshotFileInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.snapshots[snapshotID]
	if !ok {
		return nil, ErrNotFound
	}
	byPath := map[string]*domain.SnapshotFileInfo{}
	for _, name := range s.BlobNames {
		b, ok := m.blobs[name]
		if !ok {
			continue
		}
		lp := b.Path
		if i := strings.IndexByte(lp, '#'); i >= 0 {
			lp = lp[:i]
		}
		entry := byPath[lp]
		if entry == nil {
			entry = &domain.SnapshotFileInfo{Path: lp}
			byPath[lp] = entry
		}
		entry.SizeBytes += int64(len(b.Content))
		for _, c := range m.chunks[name] {
			entry.ChunkCount++
			if _, ok := m.vectorForChunk(c.ID, modelID); ok {
				entry.EmbeddedCount++
			}
		}
	}
	out := make([]domain.SnapshotFileInfo, 0, len(byPath))
	for _, f := range byPath {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SizeBytes != out[j].SizeBytes {
			return out[i].SizeBytes > out[j].SizeBytes
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func (m *Memory) SetUserCheckpoint(_ context.Context, userID, snapshotID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.userCkpts[userID] = snapshotID
	return nil
}
func (m *Memory) UserCheckpoint(_ context.Context, userID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if id, ok := m.userCkpts[userID]; ok {
		return id, nil
	}
	return "", ErrNotFound
}
func (m *Memory) UserOwnsSnapshot(_ context.Context, userID, snapshotID string) (bool, error) {
	if snapshotID == "" {
		return false, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.userCkpts[userID] == snapshotID {
		return true, nil
	}
	for _, pr := range m.bceProjs[userID] {
		if pr.SnapshotID == snapshotID {
			return true, nil
		}
	}
	return false, nil
}
// bceKey is the per-user map key of one project row: (name, branch).
func bceKey(name, branch string) string { return name + "\x00" + branch }

func (m *Memory) BCEProjectRefs(_ context.Context, userID string) ([]domain.BCEProjectRef, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	refs := []domain.BCEProjectRef{}
	for _, pr := range m.bceProjs[userID] {
		refs = append(refs, domain.BCEProjectRef{Name: pr.Name, Branch: pr.Branch, Worktree: pr.Worktree, Protected: pr.Protected, SnapshotID: pr.SnapshotID, RepoKey: m.repoKeys[userID+"\x00"+bceKey(pr.Name, pr.Branch)]})
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Name != refs[j].Name {
			return refs[i].Name < refs[j].Name
		}
		return refs[i].Branch < refs[j].Branch
	})
	return refs, nil
}
func (m *Memory) DeleteBCEProject(_ context.Context, userID, name, branch string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.bceProjs[userID], bceKey(name, branch))
	return nil
}
func (m *Memory) SetBCEProjectProtected(_ context.Context, userID, name, branch string, protected bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pr, ok := m.bceProjs[userID][bceKey(name, branch)]
	if !ok {
		return ErrNotFound
	}
	pr.Protected = protected
	m.bceProjs[userID][bceKey(name, branch)] = pr
	return nil
}
func (m *Memory) UserHeldBlobNames(_ context.Context, userID string, names []string) (map[string]bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	held := map[string]bool{}
	for _, snapID := range m.userSnapshotIDs(userID) {
		for _, name := range m.snapshots[snapID].BlobNames {
			if _, exists := m.blobs[name]; exists {
				held[name] = true
			}
		}
	}
	out := map[string]bool{}
	for _, name := range names {
		if held[name] {
			out[name] = true
		}
	}
	return out, nil
}
func (m *Memory) RenameBCEJobs(_ context.Context, userID, from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, j := range m.jobs {
		if j.OwnerID == userID && j.Repository == from && j.RepositoryID == "" {
			j.Repository = to
			m.jobs[id] = j
		}
	}
	return nil
}
func (m *Memory) UserStorageBytes(_ context.Context, userID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[string]bool{}
	var total int64
	for _, snapID := range m.userSnapshotIDs(userID) {
		for _, name := range m.snapshots[snapID].BlobNames {
			if seen[name] {
				continue
			}
			seen[name] = true
			total += int64(len(m.blobs[name].Content))
		}
	}
	return total, nil
}
func (m *Memory) DetachBCEProject(_ context.Context, userID, name, branch string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pr, ok := m.bceProjs[userID][bceKey(name, branch)]
	if !ok {
		return "", ErrNotFound
	}
	delete(m.bceProjs[userID], bceKey(name, branch))
	label := domain.BCEProjectLabel(name, branch)
	for id, j := range m.jobs {
		if j.OwnerID == userID && j.Repository == label && j.RepositoryID == "" {
			delete(m.jobs, id)
		}
	}
	return pr.SnapshotID, nil
}

func (m *Memory) PurgeBCESnapshot(_ context.Context, userID, snapID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := map[string]bool{}
	for _, n := range m.snapshots[snapID].BlobNames {
		target[n] = true
	}
	// Snapshots something else still needs: surviving project rows (the
	// detached one is already gone) and other users' checkpoint pointers.
	keep := map[string]bool{}
	for _, projects := range m.bceProjs {
		for _, p := range projects {
			keep[p.SnapshotID] = true
		}
	}
	for _, mp := range m.managed {
		keep[mp.SnapshotID] = true
	}
	for uid, snap := range m.userCkpts {
		if uid != userID || snap != snapID {
			keep[snap] = true
		}
	}
	doomed := map[string]bool{}
	for id, s := range m.snapshots {
		if s.RepositoryID != "" || keep[id] {
			continue
		}
		if id == snapID {
			doomed[id] = true
			continue
		}
		shared := 0
		for _, n := range s.BlobNames {
			if target[n] {
				shared++
			}
		}
		smaller := min(len(s.BlobNames), len(target))
		if shared > 0 && smaller > 0 && float64(shared)/float64(smaller) >= 0.5 {
			doomed[id] = true
		}
	}
	candidates := map[string]bool{}
	for id := range doomed {
		for _, n := range m.snapshots[id].BlobNames {
			candidates[n] = true
		}
		delete(m.snapshots, id)
	}
	if m.userCkpts[userID] == snapID && doomed[snapID] {
		delete(m.userCkpts, userID)
	}
	for _, s := range m.snapshots {
		for _, n := range s.BlobNames {
			delete(candidates, n)
		}
	}
	for _, files := range m.files {
		for _, f := range files {
			delete(candidates, f.BlobName)
		}
	}
	for blobName := range candidates {
		for _, c := range m.chunks[blobName] {
			for _, byChunk := range m.postings {
				delete(byChunk, c.ID)
			}
			for _, byModel := range m.embeddings {
				delete(byModel, c.ID)
			}
			// Hash-keyed vectors stay: they are shared across identical
			// chunks and a later re-upload of the same content reuses them.
			delete(m.chunkHash, c.ID)
		}
		delete(m.chunks, blobName)
		delete(m.blobs, blobName)
	}
	return nil
}
func (m *Memory) SaveBCEProject(_ context.Context, userID string, ref domain.BCEProjectRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bceProjs[userID] == nil {
		m.bceProjs[userID] = map[string]domain.BCEProject{}
	}
	key := bceKey(ref.Name, ref.Branch)
	if ref.RepoKey != "" {
		m.repoKeys[userID+"\x00"+key] = ref.RepoKey
	}
	m.bceProjs[userID][key] = domain.BCEProject{Name: ref.Name, Branch: ref.Branch, Worktree: ref.Worktree, Protected: m.bceProjs[userID][key].Protected, SnapshotID: ref.SnapshotID, UpdatedAt: time.Now()}
	return nil
}
func (m *Memory) EnsureBCEProject(_ context.Context, userID string, ref domain.BCEProjectRef) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bceProjs[userID] == nil {
		m.bceProjs[userID] = map[string]domain.BCEProject{}
	}
	if _, ok := m.bceProjs[userID][bceKey(ref.Name, ref.Branch)]; ok {
		return false, nil
	}
	if ref.RepoKey != "" {
		m.repoKeys[userID+"\x00"+bceKey(ref.Name, ref.Branch)] = ref.RepoKey
	}
	m.bceProjs[userID][bceKey(ref.Name, ref.Branch)] = domain.BCEProject{Name: ref.Name, Branch: ref.Branch, Worktree: ref.Worktree, UpdatedAt: time.Now()}
	return true, nil
}
func (m *Memory) ListBCEProjects(_ context.Context, userID, modelID string) ([]domain.BCEProject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.BCEProject{}
	for _, pr := range m.bceProjs[userID] {
		out = append(out, m.bceProjectStats(pr, userID, modelID))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}
func (m *Memory) ListAllBCEProjects(_ context.Context, modelID string) ([]domain.BCEProject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.BCEProject{}
	for userID, projects := range m.bceProjs {
		for _, pr := range projects {
			out = append(out, m.bceProjectStats(pr, userID, modelID))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (m *Memory) BCEProjectTotals(ctx context.Context, modelID string) (map[string]domain.BCEProjectTotals, error) {
	projects, _ := m.ListAllBCEProjects(ctx, modelID)
	managed, _ := m.ListAllManagedProjects(ctx, modelID)
	for _, mp := range managed {
		mp.OwnerID = mp.Holder()
		projects = append(projects, mp.BCEProject)
	}
	out := map[string]domain.BCEProjectTotals{}
	for _, p := range projects {
		t := out[p.OwnerID]
		t.Projects++
		t.StorageBytes += p.StorageBytes
		out[p.OwnerID] = t
	}
	return out, nil
}

// bceProjectStats computes snapshot-derived stats; callers hold m.mu.
func (m *Memory) bceProjectStats(pr domain.BCEProject, userID, modelID string) domain.BCEProject {
	pr.OwnerID = userID
	pr.OwnerUsername = m.users[userID].Username
	s := m.snapshots[pr.SnapshotID]
	files := map[string]bool{}
	for _, name := range s.BlobNames {
		b, ok := m.blobs[name]
		if !ok {
			continue
		}
		path := b.Path
		// Large files arrive as path#chunkNofM pseudo-path blobs.
		if i := strings.IndexByte(path, '#'); i >= 0 {
			path = path[:i]
		}
		files[path] = true
		pr.StorageBytes += int64(len(b.Content))
		for _, c := range m.chunks[name] {
			pr.ChunkCount++
			if _, ok := m.vectorForChunk(c.ID, modelID); ok {
				pr.EmbeddedCount++
			}
		}
	}
	pr.FileCount = len(files)
	return pr
}
// QuotaZone is where the daily quota and usage day rolls over: Beijing time
// (fixed UTC+8, no DST), matching sqlToday on the Postgres side.
var QuotaZone = time.FixedZone("Asia/Shanghai", 8*60*60)

// QuotaDay returns now's calendar day in QuotaZone as UTC midnight — the
// same shape a Postgres date column scans into.
func QuotaDay(now time.Time) time.Time {
	y, mo, d := now.In(QuotaZone).Date()
	return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
}

func (m *Memory) RecordBCEUsage(_ context.Context, userID, endpoint string, units int64) error {
	day := QuotaDay(time.Now())
	key := userID + "|" + day.Format("2006-01-02") + "|" + endpoint
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.bceUsage[key]
	if !ok {
		row = &domain.BCEUsage{UserID: userID, Endpoint: endpoint, LastDay: day}
		m.bceUsage[key] = row
	}
	row.Calls++
	row.Units += units
	return nil
}
func (m *Memory) ListBCEUsage(_ context.Context, days int) ([]domain.BCEUsage, error) {
	if days <= 0 {
		days = 30
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	m.mu.RLock()
	defer m.mu.RUnlock()
	agg := map[string]*domain.BCEUsage{}
	for _, row := range m.bceUsage {
		if row.LastDay.Before(cutoff) {
			continue
		}
		key := row.UserID + "|" + row.Endpoint
		out, ok := agg[key]
		if !ok {
			out = &domain.BCEUsage{UserID: row.UserID, Endpoint: row.Endpoint}
			agg[key] = out
		}
		out.Calls += row.Calls
		out.Units += row.Units
		if row.LastDay.After(out.LastDay) {
			out.LastDay = row.LastDay
		}
	}
	result := make([]domain.BCEUsage, 0, len(agg))
	for _, row := range agg {
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Calls > result[j].Calls })
	return result, nil
}
func (m *Memory) BCEUsageDaily(_ context.Context, userID string, days int) ([]domain.BCEUsageDay, error) {
	if days <= 0 {
		days = 30
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	m.mu.RLock()
	defer m.mu.RUnlock()
	agg := map[string]*domain.BCEUsageDay{}
	for _, row := range m.bceUsage {
		if row.LastDay.Before(cutoff) || (userID != "" && row.UserID != userID) {
			continue
		}
		key := row.LastDay.Format("2006-01-02") + "|" + row.Endpoint
		out, ok := agg[key]
		if !ok {
			out = &domain.BCEUsageDay{Day: row.LastDay, Endpoint: row.Endpoint}
			agg[key] = out
		}
		out.Calls += row.Calls
		out.Units += row.Units
	}
	result := make([]domain.BCEUsageDay, 0, len(agg))
	for _, row := range agg {
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].Day.Equal(result[j].Day) {
			return result[i].Day.Before(result[j].Day)
		}
		return result[i].Endpoint < result[j].Endpoint
	})
	return result, nil
}
func quotaDayPrefix(userID string) string {
	return userID + "|" + QuotaDay(time.Now()).Format("2006-01-02") + "|"
}
func (m *Memory) AddQuotaUsage(_ context.Context, userID, kind string, n int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quotaUsage[quotaDayPrefix(userID)+kind] = max(m.quotaUsage[quotaDayPrefix(userID)+kind]+n, 0)
	return nil
}
func (m *Memory) TryConsumeQuota(_ context.Context, userID, kind string, delta, limit int64) (bool, int64, error) {
	if delta < 0 {
		delta = 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := quotaDayPrefix(userID) + kind
	cur := m.quotaUsage[key]
	if cur+delta > limit {
		return false, cur, nil
	}
	m.quotaUsage[key] = cur + delta
	return true, cur + delta, nil
}
func (m *Memory) QuotaUsageToday(_ context.Context, userID string) (map[string]int64, error) {
	prefix := quotaDayPrefix(userID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int64{}
	for key, used := range m.quotaUsage {
		if kind, ok := strings.CutPrefix(key, prefix); ok {
			out[kind] = used
		}
	}
	return out, nil
}
func (m *Memory) QuotaUsageTodayAll(_ context.Context) (map[string]map[string]int64, error) {
	day := QuotaDay(time.Now()).Format("2006-01-02")
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]map[string]int64{}
	for key, used := range m.quotaUsage {
		parts := strings.SplitN(key, "|", 3)
		if len(parts) != 3 || parts[1] != day {
			continue
		}
		if out[parts[0]] == nil {
			out[parts[0]] = map[string]int64{}
		}
		out[parts[0]][parts[2]] = used
	}
	return out, nil
}
func (m *Memory) ResetQuotaUsage(_ context.Context, userID string) error {
	prefix := quotaDayPrefix(userID)
	m.mu.Lock()
	defer m.mu.Unlock()
	for key := range m.quotaUsage {
		if strings.HasPrefix(key, prefix) {
			delete(m.quotaUsage, key)
		}
	}
	return nil
}
func (m *Memory) CreateJob(_ context.Context, j domain.IndexJob) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = j
	return nil
}
func (m *Memory) UpdateJob(_ context.Context, j domain.IndexJob) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.jobs[j.ID]; !ok {
		return ErrNotFound
	}
	m.jobs[j.ID] = j
	return nil
}
func (m *Memory) JobByID(_ context.Context, id string) (domain.IndexJob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	if !ok {
		return domain.IndexJob{}, ErrNotFound
	}
	return j, nil
}
func (m *Memory) ListJobs(_ context.Context, ownerID string, all bool, limit int) ([]domain.IndexJob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.IndexJob{}
	for _, v := range m.jobs {
		if all || v.OwnerID == ownerID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (m *Memory) JobsByStatus(_ context.Context, status domain.JobStatus) ([]domain.IndexJob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.IndexJob{}
	for _, v := range m.jobs {
		if v.Status == status {
			out = append(out, v)
		}
	}
	return out, nil
}
func (m *Memory) RecordMetric(_ context.Context, p domain.MetricPoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.metrics = append(m.metrics, p)
	if len(m.metrics) > 10000 {
		m.metrics = m.metrics[len(m.metrics)-10000:]
	}
	return nil
}
func (m *Memory) Metrics(_ context.Context, repoID, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.MetricPoint{}
	for _, v := range m.metrics {
		if !v.Timestamp.Before(since) && (repoID == "" || v.RepositoryID == repoID) && (name == "" || v.Name == name) {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}
func (m *Memory) UserMetrics(_ context.Context, userID, name string, since time.Time, limit int) ([]domain.MetricPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.MetricPoint{}
	for _, v := range m.metrics {
		if userID != "" && v.UserID == userID && v.Name == name && !v.Timestamp.Before(since) {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}
func (m *Memory) CreateAudit(_ context.Context, e domain.AuditEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audit = append(m.audit, e)
	return nil
}
func (m *Memory) CreateAnnouncement(_ context.Context, a domain.Announcement) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.announces[a.ID] = a
	return nil
}
func (m *Memory) ListAnnouncements(_ context.Context, limit int) ([]domain.Announcement, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Announcement, 0, len(m.announces))
	for _, a := range m.announces {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (m *Memory) LatestAnnouncement(ctx context.Context) (domain.Announcement, error) {
	all, _ := m.ListAnnouncements(ctx, 1)
	if len(all) == 0 {
		return domain.Announcement{}, ErrNotFound
	}
	return all[0], nil
}
func (m *Memory) UpdateAnnouncement(_ context.Context, a domain.Announcement, renotify bool) (domain.Announcement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.announces[a.ID]
	if !ok {
		return domain.Announcement{}, ErrNotFound
	}
	stored.Title, stored.Content, stored.UpdatedAt = a.Title, a.Content, a.UpdatedAt
	m.announces[a.ID] = stored
	if renotify {
		maps.DeleteFunc(m.annDismiss, func(_, id string) bool { return id == a.ID })
	}
	return stored, nil
}
func (m *Memory) DeleteAnnouncement(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.announces[id]; !ok {
		return ErrNotFound
	}
	delete(m.announces, id)
	return nil
}
func (m *Memory) DismissAnnouncement(_ context.Context, userID, announcementID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.annDismiss[userID] = announcementID
	return nil
}
func (m *Memory) DismissedAnnouncement(_ context.Context, userID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.annDismiss[userID], nil
}
func (m *Memory) GetSettings(_ context.Context) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]string, len(m.settings))
	for k, v := range m.settings {
		out[k] = v
	}
	return out, nil
}
func (m *Memory) SetSettings(_ context.Context, values map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range values {
		m.settings[k] = v
	}
	return nil
}
