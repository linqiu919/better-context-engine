package store

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// userSnapshotIDs lists the snapshots the user or team holds through a project row
// (MCP-archived and published managed projects); callers hold m.mu.
func (m *Memory) userSnapshotIDs(userID string) []string {
	out := []string{}
	for _, pr := range m.bceProjs[userID] {
		out = append(out, pr.SnapshotID)
	}
	for _, mp := range m.managed {
		if mp.Holder() == userID && mp.SnapshotID != "" {
			out = append(out, mp.SnapshotID)
		}
	}
	return out
}

func (m *Memory) CreateAPIToken(_ context.Context, t domain.APIToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.apiTokens {
		if existing.TokenHash == t.TokenHash {
			return ErrConflict
		}
	}
	if t.ProjectIDs == nil {
		t.ProjectIDs = []string{}
	}
	t.Scopes = slices.Clone(t.Scopes)
	t.ProjectIDs = slices.Clone(t.ProjectIDs)
	m.apiTokens[t.ID] = t
	return nil
}

func (m *Memory) ListAPITokens(_ context.Context, holderID string) ([]domain.APIToken, error) {
	return m.listTokens(func(t domain.APIToken) bool { return tokenHolder(t) == holderID })
}

func (m *Memory) ListTeamTokensBy(_ context.Context, userID string) ([]domain.APIToken, error) {
	return m.listTokens(func(t domain.APIToken) bool { return t.OwnerID == userID && t.TeamID != "" })
}

func (m *Memory) listTokens(which func(domain.APIToken) bool) ([]domain.APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.APIToken{}
	for _, t := range m.apiTokens {
		if which(t) && t.RevokedAt == nil {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) RevokeAPIToken(_ context.Context, holderID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.apiTokens[id]
	if !ok || tokenHolder(t) != holderID || t.RevokedAt != nil {
		return ErrNotFound
	}
	now := time.Now()
	t.RevokedAt = &now
	m.apiTokens[id] = t
	return nil
}

func (m *Memory) APITokenByHash(_ context.Context, hash string) (domain.APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if hash == "" {
		return domain.APIToken{}, ErrNotFound
	}
	for _, t := range m.apiTokens {
		if t.TokenHash == hash {
			return t, nil
		}
	}
	return domain.APIToken{}, ErrNotFound
}

func (m *Memory) TouchAPIToken(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.apiTokens[id]; ok {
		t.LastUsedAt = &at
		m.apiTokens[id] = t
	}
	return nil
}

func tokenHolder(t domain.APIToken) string {
	if t.TeamID != "" {
		return t.TeamID
	}
	return t.OwnerID
}

// managedTaken reports whether another project of the owner or the team has the
// name and branch; callers hold m.mu.
func (m *Memory) managedTaken(mp domain.ManagedProject) bool {
	for _, other := range m.managed {
		if other.ID != mp.ID && other.Name == mp.Name && other.Branch == mp.Branch &&
			(other.OwnerID == mp.OwnerID || mp.TeamID != "" && other.TeamID == mp.TeamID) {
			return true
		}
	}
	return false
}

func (m *Memory) CreateManagedProject(_ context.Context, mp domain.ManagedProject) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.managedTaken(mp) {
		return ErrConflict
	}
	mp.Kind = "managed"
	mp.UpdatedAt = mp.CreatedAt
	m.managed[mp.ID] = mp
	return nil
}

func (m *Memory) sanitizeManagedGit(id string) *domain.ManagedProjectGit {
	g, ok := m.managedGit[id]
	if !ok {
		return nil
	}
	g.HasCredential = g.Credential != ""
	g.HasWebhook = g.WebhookSecret != ""
	g.Credential = ""
	g.WebhookSecret = ""
	return &g
}

func (m *Memory) CreateManagedProjectWithGit(_ context.Context, mp domain.ManagedProject, g domain.ManagedProjectGit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.managedTaken(mp) {
		return ErrConflict
	}
	mp.Kind = "managed"
	mp.UpdatedAt = mp.CreatedAt
	mp.Git = nil
	g.ProjectID = mp.ID
	if g.Status == "" {
		g.Status = domain.GitSyncQueued
	}
	if g.SyncTrigger == "" && g.SyncRequestedAt != nil {
		g.SyncTrigger = domain.GitTriggerInitial
	}
	g.HasCredential = g.Credential != ""
	g.HasWebhook = g.WebhookSecret != ""
	m.managed[mp.ID] = mp
	m.managedGit[mp.ID] = g
	return nil
}

func (m *Memory) UpdateManagedProjectGit(_ context.Context, ownerID, projectID, branch string, g domain.ManagedProjectGit, updateCred, updateWebhook bool) (domain.ManagedProject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mp, ok := m.managed[projectID]
	if !ok || mp.OwnerID != ownerID {
		return domain.ManagedProject{}, ErrNotFound
	}
	cur, ok := m.managedGit[projectID]
	if !ok {
		return domain.ManagedProject{}, ErrNotFound
	}
	if branch != "" && branch != mp.Branch {
		mp.Branch = branch
		if m.managedTaken(mp) {
			return domain.ManagedProject{}, ErrConflict
		}
	}
	cur.RemoteURL = g.RemoteURL
	cur.AuthType = g.AuthType
	cur.SyncIntervalMin = g.SyncIntervalMin
	cur.NextSyncAt = g.NextSyncAt
	if updateCred {
		cur.Credential = g.Credential
	}
	if updateWebhook {
		cur.WebhookSecret = g.WebhookSecret
	}
	cur.HasCredential = cur.Credential != ""
	cur.HasWebhook = cur.WebhookSecret != ""
	mp.UpdatedAt = time.Now()
	m.managed[projectID] = mp
	m.managedGit[projectID] = cur
	mp.OwnerUsername = m.users[mp.OwnerID].Username
	mp.Git = m.sanitizeManagedGit(projectID)
	return mp, nil
}

func (m *Memory) ManagedProjectGitByID(_ context.Context, projectID string) (domain.ManagedProject, domain.ManagedProjectGit, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mp, ok := m.managed[projectID]
	if !ok {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, ErrNotFound
	}
	g, ok := m.managedGit[projectID]
	if !ok {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, ErrNotFound
	}
	g.HasCredential = g.Credential != ""
	g.HasWebhook = g.WebhookSecret != ""
	mp.OwnerUsername = m.users[mp.OwnerID].Username
	mp.Git = m.sanitizeManagedGit(projectID)
	return mp, g, nil
}

func (m *Memory) RequestManagedGitSync(_ context.Context, projectID, trigger string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.managedGit[projectID]
	if !ok {
		return ErrNotFound
	}
	if trigger == "" {
		trigger = domain.GitTriggerManual
	}
	now := time.Now()
	g.SyncRequestedAt = &now
	g.SyncTrigger = trigger
	if g.Status != domain.GitSyncRunning {
		g.Status = domain.GitSyncQueued
	}
	m.managedGit[projectID] = g
	return nil
}

func (m *Memory) ClaimNextManagedGitSync(_ context.Context, lease time.Duration) (domain.ManagedProject, domain.ManagedProjectGit, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var bestID string
	var bestTime time.Time
	for id, g := range m.managedGit {
		if until, ok := m.gitLease[id]; ok && until.After(now) {
			continue
		}
		var due time.Time
		if g.SyncRequestedAt != nil {
			due = *g.SyncRequestedAt
		} else if g.NextSyncAt != nil && !g.NextSyncAt.After(now) {
			due = *g.NextSyncAt
		} else if g.Status == domain.GitSyncRunning {
			due = now
		} else {
			continue
		}
		if bestID == "" || due.Before(bestTime) {
			bestID, bestTime = id, due
		}
	}
	if bestID == "" {
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, nil
	}
	mp, ok := m.managed[bestID]
	if !ok {
		delete(m.managedGit, bestID)
		return domain.ManagedProject{}, domain.ManagedProjectGit{}, false, nil
	}
	g := m.managedGit[bestID]
	trigger := domain.GitTriggerSchedule
	if g.SyncRequestedAt != nil {
		trigger = g.SyncTrigger
		if trigger == "" {
			trigger = domain.GitTriggerManual
		}
	} else if g.Status == domain.GitSyncRunning {
		trigger = domain.GitTriggerRecovery
	}
	g.Status = domain.GitSyncRunning
	g.SyncRequestedAt = nil
	g.SyncTrigger = ""
	m.managedGit[bestID] = g
	m.gitLease[bestID] = now.Add(lease)
	g.SyncTrigger = trigger
	g.HasCredential = g.Credential != ""
	g.HasWebhook = g.WebhookSecret != ""
	mp.OwnerUsername = m.users[mp.OwnerID].Username
	mp.Git = m.sanitizeManagedGit(bestID)
	return mp, g, true, nil
}

func (m *Memory) FinishManagedGitSync(_ context.Context, projectID, status, lastErr string, nextSyncAt *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.managedGit[projectID]
	if !ok {
		return nil
	}
	now := time.Now()
	g.LastSyncAt = &now
	g.LastError = lastErr
	g.NextSyncAt = nextSyncAt
	if g.SyncRequestedAt != nil {
		g.Status = domain.GitSyncQueued
	} else {
		g.Status = status
	}
	m.managedGit[projectID] = g
	delete(m.gitLease, projectID)
	return nil
}

func (m *Memory) RecordManagedGitSyncRun(_ context.Context, run domain.ManagedGitSyncRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.managed[run.ProjectID]; !ok {
		return nil
	}
	runs := append([]domain.ManagedGitSyncRun{run}, m.managedGitRuns[run.ProjectID]...)
	if len(runs) > maxManagedGitSyncRuns {
		runs = runs[:maxManagedGitSyncRuns]
	}
	m.managedGitRuns[run.ProjectID] = runs
	return nil
}

func (m *Memory) ListManagedGitSyncRuns(_ context.Context, projectID string, page, pageSize int) ([]domain.ManagedGitSyncRun, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	all := m.managedGitRuns[projectID]
	total := len(all)
	start := (page - 1) * pageSize
	if start >= total {
		return []domain.ManagedGitSyncRun{}, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	out := make([]domain.ManagedGitSyncRun, end-start)
	copy(out, all[start:end])
	return out, total, nil
}

func (m *Memory) ManagedProjectByID(_ context.Context, holderID, id string) (domain.ManagedProject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mp, ok := m.managed[id]
	if !ok || holderID != "" && mp.Holder() != holderID {
		return domain.ManagedProject{}, ErrNotFound
	}
	mp.OwnerUsername = m.users[mp.OwnerID].Username
	mp.Git = m.sanitizeManagedGit(id)
	return mp, nil
}

func (m *Memory) ListManagedProjects(_ context.Context, holderID, modelID string) ([]domain.ManagedProject, error) {
	return m.listManaged(holderID, modelID), nil
}

func (m *Memory) ListAllManagedProjects(_ context.Context, modelID string) ([]domain.ManagedProject, error) {
	return m.listManaged("", modelID), nil
}

func (m *Memory) listManaged(holderID, modelID string) []domain.ManagedProject {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.ManagedProject{}
	for _, mp := range m.managed {
		if holderID != "" && mp.Holder() != holderID {
			continue
		}
		mp.BCEProject = m.bceProjectStats(mp.BCEProject, mp.OwnerID, modelID)
		mp.Git = m.sanitizeManagedGit(mp.ID)
		out = append(out, mp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (m *Memory) PublishManagedProject(_ context.Context, ownerID, id, snapshotID, commit string) (domain.ManagedProject, domain.ManagedProject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mp, ok := m.managed[id]
	if !ok || mp.OwnerID != ownerID {
		return domain.ManagedProject{}, domain.ManagedProject{}, ErrNotFound
	}
	prev := mp
	now := time.Now()
	mp.SnapshotID, mp.Commit, mp.PublishedAt, mp.UpdatedAt = snapshotID, commit, &now, now
	m.managed[id] = mp
	mp.OwnerUsername = m.users[ownerID].Username
	mp.Git = m.sanitizeManagedGit(id)
	return prev, mp, nil
}

func (m *Memory) RestoreManagedProject(_ context.Context, ownerID, id, expectedSnapID, prevSnapID, prevCommit string, prevPublishedAt *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mp, ok := m.managed[id]
	if !ok || mp.OwnerID != ownerID || mp.SnapshotID != expectedSnapID {
		return nil
	}
	mp.SnapshotID, mp.Commit, mp.PublishedAt, mp.UpdatedAt = prevSnapID, prevCommit, prevPublishedAt, time.Now()
	m.managed[id] = mp
	return nil
}

func (m *Memory) DeleteManagedProject(_ context.Context, ownerID, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mp, ok := m.managed[id]
	if !ok || mp.OwnerID != ownerID {
		return "", ErrNotFound
	}
	delete(m.managed, id)
	delete(m.managedGit, id)
	delete(m.managedGitRuns, id)
	delete(m.gitLease, id)
	return mp.SnapshotID, nil
}
