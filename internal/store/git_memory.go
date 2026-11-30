package store

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

var _ GitStore = (*Memory)(nil)

func (m *Memory) GitSnapshotStats(_ context.Context, id, model string) (domain.GitSnapshotStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.snapshots[id]
	if !ok || s.SourceRevision == "" || s.PublishedAt.IsZero() {
		return domain.GitSnapshotStats{}, ErrNotFound
	}
	out := domain.GitSnapshotStats{FileCount: len(s.BlobNames)}
	for _, n := range s.BlobNames {
		if b, ok := m.blobs[n]; ok {
			out.StorageBytes += EstimatedStoredSize(int64(len(b.Content)))
		}
		for _, c := range m.chunks[n] {
			out.ChunkCount++
			if len(m.embeddings[model][c.ID]) > 0 || (c.ContentHash != "" && len(m.hashEmb[model][c.ContentHash]) > 0) {
				out.EmbeddedCount++
			}
		}
	}
	return out, nil
}

func (m *Memory) RepositoryJobs(_ context.Context, repoID string, limit int, before *RepositoryJobCursor) ([]domain.IndexJob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.IndexJob{}
	for _, j := range m.jobs {
		if j.RepositoryID == repoID && (before == nil || j.CreatedAt.Before(before.CreatedAt) || (j.CreatedAt.Equal(before.CreatedAt) && j.ID < before.ID)) {
			out = append(out, cloneGitJob(j))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Memory) ListGitSources(_ context.Context, owner string) ([]domain.GitSource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.GitSource{}
	for _, s := range m.gitSources {
		if s.OwnerID == owner {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func (m *Memory) GitSourceByID(_ context.Context, id string) (domain.GitSource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.gitSources[id]
	if !ok {
		return s, ErrNotFound
	}
	return s, nil
}
func (m *Memory) SaveGitSource(_ context.Context, s domain.GitSource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.ID == "" || s.OwnerID == "" || s.RemoteURL == "" || s.RemoteKey == "" {
		return ErrConflict
	}
	if _, ok := m.users[s.OwnerID]; !ok {
		return ErrNotFound
	}
	now := time.Now()
	if old, ok := m.gitSources[s.ID]; ok {
		if old.OwnerID != s.OwnerID {
			return ErrNotFound
		}
		if old.RemoteURL != s.RemoteURL || old.RemoteKey != s.RemoteKey || old.ConfigVersion != s.ConfigVersion {
			return ErrConflict
		}
		s.CreatedAt = old.CreatedAt
		if old.CredentialUsername != s.CredentialUsername || old.CredentialToken != s.CredentialToken {
			s.ConfigVersion++
		}
	} else {
		for _, old := range m.gitSources {
			if old.OwnerID == s.OwnerID && old.RemoteKey == s.RemoteKey {
				return ErrConflict
			}
		}
		s.ConfigVersion = 1
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	m.gitSources[s.ID] = s
	return nil
}
func (m *Memory) DeleteGitSource(_ context.Context, id, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.gitSources[id]
	if !ok || s.OwnerID != owner {
		return ErrNotFound
	}
	for _, sync := range m.gitSyncs {
		if sync.GitSourceID == id {
			return ErrConflict
		}
	}
	delete(m.gitSources, id)
	return nil
}
func (m *Memory) ImportGitRepository(_ context.Context, sourceID, owner, branch, name string, interval int) (domain.Repository, domain.IndexJob, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src, ok := m.gitSources[sourceID]
	if !ok || src.OwnerID != owner {
		return domain.Repository{}, domain.IndexJob{}, false, ErrNotFound
	}
	u := m.users[owner]
	if u.Disabled {
		return domain.Repository{}, domain.IndexJob{}, false, ErrDisabled
	}
	for _, s := range m.gitSyncs {
		if s.GitSourceID == sourceID && s.Branch == branch {
			return m.repos[s.RepositoryID], cloneGitJob(m.jobs[s.ActiveJobID]), true, nil
		}
	}
	if branch == "" || !validGitInterval(interval) {
		return domain.Repository{}, domain.IndexJob{}, false, ErrConflict
	}
	if err := m.gitQueueAvailable(owner); err != nil {
		return domain.Repository{}, domain.IndexJob{}, false, err
	}
	now := time.Now()
	r := domain.Repository{ID: gitID("repo_"), OwnerID: owner, Name: name, Branch: branch, Status: domain.RepositoryIndexing, CreatedAt: now, UpdatedAt: now}
	j := newGitJob(r, "manual", now)
	s := domain.GitRepositorySync{RepositoryID: r.ID, GitSourceID: sourceID, Branch: branch, IntervalSeconds: interval, ActiveJobID: j.ID, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}
	s.NextSyncAt = gitNextSync(s, now)
	m.repos[r.ID] = r
	m.gitSyncs[r.ID] = s
	m.jobs[j.ID] = j
	return r, cloneGitJob(j), false, nil
}
func (m *Memory) GitRepositorySyncByID(_ context.Context, id string) (domain.GitRepositorySync, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.gitSyncs[id]
	if !ok {
		return s, ErrNotFound
	}
	return s, nil
}
func (m *Memory) ListGitRepositorySyncs(_ context.Context, owner string) ([]domain.GitRepositorySync, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.GitRepositorySync{}
	for id, s := range m.gitSyncs {
		if owner == "" || m.repos[id].OwnerID == owner {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RepositoryID < out[j].RepositoryID })
	return out, nil
}
func (m *Memory) UpdateGitRepositorySync(_ context.Context, id, owner, name string, interval int, paused bool) (domain.GitRepositorySync, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.gitSyncs[id]
	r := m.repos[id]
	if !ok || r.OwnerID != owner {
		return s, ErrNotFound
	}
	if !validGitInterval(interval) {
		return s, ErrConflict
	}
	s.IntervalSeconds = interval
	s.AutoSyncPaused = paused
	s.UpdatedAt = time.Now()
	s.NextSyncAt = gitNextSync(s, s.UpdatedAt)
	r.Name = name
	if paused {
		j := m.jobs[s.ActiveJobID]
		if j.Status == domain.JobQueued && j.GitMetadata != nil && j.GitMetadata.Trigger == "scheduled" {
			j.Status = domain.JobCancelled
			j.Stage = domain.StageCancelled
			j.CompletedAt = s.UpdatedAt
			j.Error = "cancelled"
			m.jobs[j.ID] = j
			s.ActiveJobID = ""
		}
	}
	m.repos[id] = r
	m.gitSyncs[id] = s
	return s, nil
}
func (m *Memory) gitQueueAvailable(owner string) error {
	var total, own int
	for _, j := range m.jobs {
		if j.GitMetadata != nil && j.Status == domain.JobQueued {
			total++
			if j.OwnerID == owner {
				own++
			}
		}
	}
	if total >= 200 || own >= 20 {
		return ErrQuotaExhausted
	}
	return nil
}
func (m *Memory) EnqueueGitSync(_ context.Context, id, owner, trigger string) (domain.IndexJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.gitSyncs[id]
	r := m.repos[id]
	if !ok || r.OwnerID != owner {
		return domain.IndexJob{}, ErrNotFound
	}
	if m.users[owner].Disabled {
		return domain.IndexJob{}, ErrDisabled
	}
	if j, ok := m.jobs[s.ActiveJobID]; ok && !j.Status.Terminal() {
		return cloneGitJob(j), nil
	}
	if trigger != "manual" && trigger != "scheduled" && trigger != "retry" {
		return domain.IndexJob{}, ErrConflict
	}
	now := time.Now()
	if trigger == "scheduled" && (s.AutoSyncPaused || s.IntervalSeconds == 0 || s.NextSyncAt.After(now)) {
		return domain.IndexJob{}, ErrConflict
	}
	if err := m.gitQueueAvailable(owner); err != nil {
		return domain.IndexJob{}, err
	}
	j := newGitJob(r, trigger, now)
	s.ActiveJobID = j.ID
	s.UpdatedAt = now
	m.gitSyncs[id] = s
	m.jobs[j.ID] = j
	return cloneGitJob(j), nil
}
func (m *Memory) ClaimGitJob(_ context.Context, id string) (domain.IndexJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok || j.GitMetadata == nil {
		return j, ErrNotFound
	}
	s, ok := m.gitSyncs[j.RepositoryID]
	r := m.repos[j.RepositoryID]
	if !ok || s.ActiveJobID != id || j.Status != domain.JobQueued {
		return domain.IndexJob{}, ErrConflict
	}
	if m.users[j.OwnerID].Disabled {
		return domain.IndexJob{}, ErrDisabled
	}
	for _, other := range m.jobs {
		if other.GitMetadata != nil && other.OwnerID == j.OwnerID && other.Status == domain.JobRunning {
			return domain.IndexJob{}, ErrConflict
		}
	}
	j = cloneGitJob(j)
	j.GitMetadata.CapturedSourceVersion = m.gitSources[s.GitSourceID].ConfigVersion
	j.GitMetadata.CapturedSyncVersion = s.ConfigVersion
	j.GitMetadata.BaseSnapshotID = r.SnapshotID
	j.Status = domain.JobRunning
	j.StartedAt = time.Now()
	j.QueueMS = j.StartedAt.Sub(j.CreatedAt).Milliseconds()
	m.jobs[id] = j
	return cloneGitJob(j), nil
}
func (m *Memory) gitCheckJob(j domain.IndexJob) error {
	s, ok := m.gitSyncs[j.RepositoryID]
	r, exists := m.repos[j.RepositoryID]
	if !ok || !exists {
		return ErrNotFound
	}
	if m.users[j.OwnerID].Disabled {
		return ErrDisabled
	}
	if j.GitMetadata == nil || j.Status != domain.JobRunning || s.ActiveJobID != j.ID || r.OwnerID != j.OwnerID {
		return ErrConflict
	}
	meta := j.GitMetadata
	if meta.CapturedSourceVersion != m.gitSources[s.GitSourceID].ConfigVersion || meta.CapturedSyncVersion != s.ConfigVersion || meta.BaseSnapshotID != r.SnapshotID {
		return gitVersionConflict()
	}
	return nil
}
func (m *Memory) gitHeld(owner string, now time.Time) map[string]bool {
	held := map[string]bool{}
	for n := range m.aceUploads[owner] {
		held[n] = true
	}
	add := func(id string) {
		for _, n := range m.snapshots[id].BlobNames {
			held[n] = true
		}
	}
	for _, pr := range m.aceProjs[owner] {
		add(pr.SnapshotID)
	}
	for _, s := range m.snapshots {
		if s.SourceRevision == "" {
			continue
		}
		r, ok := m.repos[s.RepositoryID]
		if ok && r.OwnerID == owner && (r.SnapshotID == s.ID || (!s.RetiredAt.IsZero() && now.Before(s.RetiredAt.Add(gitRetention)))) {
			add(s.ID)
		}
	}
	for _, j := range m.jobs {
		if j.OwnerID == owner && j.GitMetadata != nil && !j.GitMetadata.QuotaSettled {
			add(j.GitMetadata.CandidateSnapshotID)
		}
	}
	return held
}
func (m *Memory) gitUsage(owner string) (int64, int64) {
	held := m.gitHeld(owner, time.Now())
	var stored, pending int64
	for n := range held {
		if b, ok := m.blobs[n]; ok {
			stored += EstimatedStoredSize(int64(len(b.Content)))
		}
	}
	missing := map[string]int64{}
	for n, r := range m.aceUploads[owner] {
		missing[n] = r.Bytes
	}
	for _, j := range m.jobs {
		if j.OwnerID == owner && j.GitMetadata != nil && !j.GitMetadata.QuotaSettled {
			for n, size := range j.GitMetadata.IngestSizes {
				missing[n] = max(missing[n], size)
			}
		}
	}
	for n, size := range missing {
		if _, exists := m.blobs[n]; !exists {
			pending += size
		}
	}
	return stored, pending
}

func (m *Memory) expireACEUploads(owner string, now time.Time) {
	for n, r := range m.aceUploads[owner] {
		if !r.UpdatedAt.Before(now.Add(-aceUploadRetention)) {
			continue
		}
		active := false
		for _, j := range m.jobs {
			if j.OwnerID == owner && j.GitMetadata != nil && !j.GitMetadata.QuotaSettled {
				for _, name := range m.snapshots[j.GitMetadata.CandidateSnapshotID].BlobNames {
					if name == n {
						active = true
					}
				}
			}
		}
		if active {
			continue
		}
		if _, exists := m.blobs[n]; !exists {
			key := owner + "|" + r.QuotaDay + "|upload_bytes"
			m.quotaUsage[key] = max(m.quotaUsage[key]-r.ChargedBytes, 0)
		}
		delete(m.aceUploads[owner], n)
	}
}

func (m *Memory) gitLimits() (domain.QuotaSettings, error) {
	limits := domain.QuotaSettings{StorageLimitMB: 100, DailyUpload: 500}
	for key, target := range map[string]*int{"quota_storage_mb": &limits.StorageLimitMB, "quota_daily_upload": &limits.DailyUpload} {
		if v, ok := m.settings[key]; ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return limits, err
			}
			*target = n
		}
	}
	return limits, nil
}
func (m *Memory) gitAdmit(owner string, sizes map[string]int64, limits domain.QuotaSettings) (map[string]int64, int64, error) {
	if err := validateSizes(sizes); err != nil {
		return nil, 0, err
	}
	u, ok := m.users[owner]
	if !ok && owner != "" {
		return nil, 0, ErrNotFound
	}
	m.expireACEUploads(owner, time.Now())
	held := m.gitHeld(owner, time.Now())
	increment := map[string]int64{}
	var added int64
	for n, size := range sizes {
		if !held[n] {
			increment[n] = size
			added += size
		}
	}
	stored, pending := m.gitUsage(owner)
	prefix := quotaDayPrefix(owner)
	if err := checkAdmission(u, stored, pending, m.quotaUsage[prefix+"upload_bytes"], m.quotaUsage[prefix+"upload"], added, limits); err != nil {
		return nil, 0, err
	}
	return increment, added, nil
}
func (m *Memory) PrepareGitSnapshot(_ context.Context, id string, s domain.Snapshot, sizes map[string]int64, limits domain.QuotaSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	if err := m.gitCheckJob(j); err != nil {
		return err
	}
	if err := validateCandidate(s, sizes); err != nil {
		return err
	}
	if s.RepositoryID != j.RepositoryID || j.GitMetadata.CandidateSnapshotID != "" {
		return ErrConflict
	}
	if _, exists := m.snapshots[s.ID]; exists {
		return ErrConflict
	}
	increment, added, err := m.gitAdmit(j.OwnerID, sizes, limits)
	if err != nil {
		return err
	}
	j = cloneGitJob(j)
	g := j.GitMetadata
	g.IngestSizes = increment
	g.ReservedBytes = added
	g.QuotaDay = QuotaDay(time.Now()).Format("2006-01-02")
	g.CandidateSnapshotID = s.ID
	g.SourceRevision = s.SourceRevision
	g.IndexProfile = s.IndexProfile
	s.ParentID = g.BaseSnapshotID
	s.BlobNames = append([]string(nil), s.BlobNames...)
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now()
	}
	prefix := j.OwnerID + "|" + g.QuotaDay + "|"
	if added > 0 {
		m.quotaUsage[prefix+"upload"]++
		m.quotaUsage[prefix+"upload_bytes"] += added
	}
	j.Stage = domain.StageDiff
	m.snapshots[s.ID] = s
	m.jobs[id] = j
	return nil
}
func (m *Memory) ReserveACEUpload(_ context.Context, owner string, sizes map[string]int64, limits domain.QuotaSettings) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	increment, added, err := m.gitAdmit(owner, sizes, limits)
	if err != nil {
		return 0, err
	}
	u := m.users[owner]
	exempt := u.Role == domain.RoleAdmin || owner == ""
	prefix := quotaDayPrefix(owner)
	if !exempt && limits.DailyUpload > 0 && m.quotaUsage[prefix+"upload"] >= int64(limits.DailyUpload) {
		return 0, ErrQuotaExhausted
	}
	if owner != "" {
		if m.aceUploads[owner] == nil {
			m.aceUploads[owner] = map[string]aceUploadReservation{}
		}
		archived := map[string]bool{}
		for _, pr := range m.aceProjs[owner] {
			for _, n := range m.snapshots[pr.SnapshotID].BlobNames {
				archived[n] = true
			}
		}
		for n, size := range sizes {
			if archived[n] {
				continue
			}
			r, exists := m.aceUploads[owner][n]
			if !exists {
				r = aceUploadReservation{Bytes: size, QuotaDay: QuotaDay(time.Now()).Format("2006-01-02")}
				if !exempt {
					r.ChargedBytes = increment[n]
				}
			}
			r.UpdatedAt = time.Now()
			m.aceUploads[owner][n] = r
		}
	}
	if exempt {
		return added, nil
	}
	m.quotaUsage[prefix+"upload"]++
	m.quotaUsage[prefix+"upload_bytes"] += added
	return added, nil
}
func (m *Memory) gitSettle(j *domain.IndexJob) {
	g := j.GitMetadata
	if g.QuotaSettled {
		return
	}
	var charged int64
	for n, size := range g.IngestSizes {
		if _, ok := m.blobs[n]; ok {
			charged += size
		} else if r, accepted := m.aceUploads[j.OwnerID][n]; accepted {
			// MCP took a reference to this Git reservation. Transfer its
			// unmaterialized charge so later MCP cleanup can refund it once.
			r.ChargedBytes += size
			r.QuotaDay = g.QuotaDay
			m.aceUploads[j.OwnerID][n] = r
			charged += size
		}
	}
	prefix := j.OwnerID + "|" + g.QuotaDay + "|"
	refund := max(g.ReservedBytes-charged, 0)
	m.quotaUsage[prefix+"upload_bytes"] = max(m.quotaUsage[prefix+"upload_bytes"]-refund, 0)
	if g.ReservedBytes > 0 && charged == 0 {
		m.quotaUsage[prefix+"upload"] = max(m.quotaUsage[prefix+"upload"]-1, 0)
	}
	g.ChargedBytes = charged
	g.ReservedBytes = 0
	g.QuotaSettled = true
}
func (m *Memory) gitFinish(j *domain.IndexJob, code string, now time.Time) {
	j.CompletedAt = now
	if !j.StartedAt.IsZero() {
		j.DurationMS = now.Sub(j.StartedAt).Milliseconds()
	}
	j.Error = code
	if code == "" {
		j.Status = domain.JobCompleted
		j.Stage = domain.StageCommit
	} else if code == "cancelled" {
		j.Status = domain.JobCancelled
		j.Stage = domain.StageCancelled
	} else {
		j.Status = domain.JobFailed
	}
	m.gitSettle(j)
	s, ok := m.gitSyncs[j.RepositoryID]
	if ok && s.ActiveJobID == j.ID {
		s.ActiveJobID = ""
		s.UpdatedAt = now
		if code == "" {
			s.LastCheckedAt = now
			s.LastErrorCode = ""
			s.LastErrorAt = time.Time{}
			s.FailureCount = 0
		} else if code != "cancelled" {
			s.LastErrorCode = code
			s.LastErrorAt = now
			s.FailureCount++
		}
		s.NextSyncAt = gitNextSync(s, now)
		m.gitSyncs[j.RepositoryID] = s
		r := m.repos[j.RepositoryID]
		if code == "" {
			r.Settle(domain.RepositoryHealthy)
		} else if code != "cancelled" {
			r.Settle(domain.RepositoryFailed)
		}
		m.repos[r.ID] = r
	}
	m.jobs[j.ID] = cloneGitJob(*j)
}
func (m *Memory) PublishGitSnapshot(_ context.Context, id string, files []domain.RepositoryFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	if err := m.gitCheckJob(j); err != nil {
		return err
	}
	j = cloneGitJob(j)
	s, ok := m.snapshots[j.GitMetadata.CandidateSnapshotID]
	if !ok || !s.PublishedAt.IsZero() {
		return ErrConflict
	}
	if err := validateGitFiles(s, files); err != nil {
		return err
	}
	for _, n := range s.BlobNames {
		if _, ok := m.blobs[n]; !ok {
			return ErrConflict
		}
	}
	limits, err := m.gitLimits()
	if err != nil {
		return err
	}
	stored, pending := m.gitUsage(j.OwnerID)
	prefix := quotaDayPrefix(j.OwnerID)
	if err = checkAdmission(m.users[j.OwnerID], stored, pending, m.quotaUsage[prefix+"upload_bytes"], m.quotaUsage[prefix+"upload"], 0, limits); err != nil {
		return err
	}
	now := time.Now()
	r := m.repos[j.RepositoryID]
	if r.SnapshotID != "" {
		old := m.snapshots[r.SnapshotID]
		old.RetiredAt = now
		m.snapshots[old.ID] = old
	}
	s.PublishedAt = now
	m.snapshots[s.ID] = s
	m.files[r.ID] = map[string]domain.RepositoryFile{}
	var bytes int64
	chunks := 0
	for _, f := range files {
		f.RepositoryID = r.ID
		f.UpdatedAt = now
		m.files[r.ID][f.Path] = f
		bytes += EstimatedStoredSize(int64(len(m.blobs[f.BlobName].Content)))
		chunks += len(m.chunks[f.BlobName])
	}
	r.BaseSnapshot = r.SnapshotID
	r.SnapshotID = s.ID
	r.CurrentRevision++
	r.IndexedRevision = r.CurrentRevision
	r.FileCount = len(files)
	r.ChunkCount = chunks
	r.StorageBytes = bytes
	r.LastSyncedAt = now
	r.UpdatedAt = now
	m.repos[r.ID] = r
	j.GitMetadata.Outcome = "changed"
	m.gitFinish(&j, "", now)
	return nil
}
func (m *Memory) FinishGitJob(_ context.Context, id, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok || j.GitMetadata == nil {
		return ErrNotFound
	}
	if j.Status.Terminal() {
		return nil
	}
	if code == "cancelled" && j.Status != domain.JobQueued {
		return ErrConflict
	}
	j = cloneGitJob(j)
	if code == "" {
		if err := m.gitCheckJob(j); err != nil {
			return err
		}
		if j.GitMetadata.CandidateSnapshotID != "" {
			return ErrConflict
		}
		j.GitMetadata.Outcome = "unchanged"
	}
	m.gitFinish(&j, code, time.Now())
	if code != "" && j.GitMetadata.CandidateSnapshotID != "" {
		s := m.snapshots[j.GitMetadata.CandidateSnapshotID]
		if s.PublishedAt.IsZero() {
			delete(m.snapshots, s.ID)
		}
	}
	return nil
}
func (m *Memory) DeleteGitRepository(_ context.Context, id, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.repos[id]
	if !ok || r.OwnerID != owner {
		return ErrNotFound
	}
	if _, ok := m.gitSyncs[id]; !ok {
		return ErrNotFound
	}
	before, _ := m.gitUsage(owner)
	now := time.Now()
	for key, j := range m.jobs {
		if j.RepositoryID == id && j.GitMetadata != nil && !j.Status.Terminal() {
			j = cloneGitJob(j)
			m.gitFinish(&j, "cancelled", now)
			m.jobs[key] = j
		}
	}
	for key, s := range m.snapshots {
		if s.RepositoryID == id && s.SourceRevision != "" {
			s.RetiredAt = now
			m.snapshots[key] = s
		}
	}
	delete(m.gitSyncs, id)
	delete(m.files, id)
	delete(m.repos, id)
	after, _ := m.gitUsage(owner)
	prefix := quotaDayPrefix(owner)
	m.quotaUsage[prefix+"upload_bytes"] = max(m.quotaUsage[prefix+"upload_bytes"]-max(before-after, 0), 0)
	return nil
}
func (m *Memory) ResolveGitSnapshot(_ context.Context, owner, id string) (domain.Snapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.snapshots[id]
	r, exists := m.repos[s.RepositoryID]
	_, managed := m.gitSyncs[s.RepositoryID]
	if !ok || !exists || !managed || r.OwnerID != owner || s.SourceRevision == "" || s.PublishedAt.IsZero() || (r.SnapshotID != id && (s.RetiredAt.IsZero() || !time.Now().Before(s.RetiredAt.Add(gitRetention)))) {
		return domain.Snapshot{}, ErrNotFound
	}
	if m.users[owner].Disabled {
		return domain.Snapshot{}, ErrDisabled
	}
	s.BlobNames = append([]string(nil), s.BlobNames...)
	return s, nil
}
