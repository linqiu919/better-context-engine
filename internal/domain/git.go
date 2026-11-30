package domain

import "time"

type GitSnapshotStats struct {
	FileCount     int   `json:"file_count"`
	ChunkCount    int   `json:"chunk_count"`
	EmbeddedCount int   `json:"embedded_count"`
	StorageBytes  int64 `json:"storage_bytes"`
}

type GitSource struct {
	ID                 string    `json:"id"`
	OwnerID            string    `json:"owner_id"`
	Name               string    `json:"name"`
	RemoteURL          string    `json:"remote_url"`
	RemoteKey          string    `json:"remote_key"`
	CredentialUsername string    `json:"credential_username"`
	CredentialToken    string    `json:"-"`
	ConfigVersion      int64     `json:"config_version"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type GitRepositorySync struct {
	RepositoryID    string    `json:"repository_id"`
	GitSourceID     string    `json:"git_source_id"`
	Branch          string    `json:"branch"`
	ActiveJobID     string    `json:"active_job_id,omitempty"`
	LastErrorCode   string    `json:"last_error_code,omitempty"`
	IntervalSeconds int       `json:"interval_seconds"`
	AutoSyncPaused  bool      `json:"auto_sync_paused"`
	ConfigVersion   int64     `json:"config_version"`
	NextSyncAt      time.Time `json:"next_sync_at,omitempty"`
	LastCheckedAt   time.Time `json:"last_checked_at,omitempty"`
	LastErrorAt     time.Time `json:"last_error_at,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	FailureCount    int       `json:"failure_count"`
}

type GitJobMetadata struct {
	Trigger               string           `json:"trigger"`
	CapturedSourceVersion int64            `json:"captured_source_version"`
	CapturedSyncVersion   int64            `json:"captured_sync_version"`
	BaseSnapshotID        string           `json:"base_snapshot_id"`
	CandidateSnapshotID   string           `json:"candidate_snapshot_id"`
	SourceRevision        string           `json:"source_revision"`
	IndexProfile          string           `json:"index_profile"`
	Outcome               string           `json:"outcome"`
	QuotaDay              string           `json:"quota_day"`
	IngestSizes           map[string]int64 `json:"ingest_sizes,omitempty"`
	ReservedBytes         int64            `json:"reserved_bytes"`
	ChargedBytes          int64            `json:"charged_bytes"`
	QuotaSettled          bool             `json:"quota_settled"`
}

const (
	StageFetch   JobStage = "fetch"
	StageDiff    JobStage = "diff"
	StagePublish JobStage = "publish"
)
