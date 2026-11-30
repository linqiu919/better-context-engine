package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

type gitJobContextKey struct{}

// WithGitJob scopes the existing blob preparation pipeline to an admitted Git
// job. Blob writes then serialize with settlement/deletion under the owner
// lock, so a cancelled producer cannot write after its reservation is refunded.
func WithGitJob(ctx context.Context, jobID string) context.Context {
	return context.WithValue(ctx, gitJobContextKey{}, jobID)
}

func gitJobFromContext(ctx context.Context) string {
	id, _ := ctx.Value(gitJobContextKey{}).(string)
	return id
}

const gitRetention = 24 * time.Hour
const gitQueryGrace = 10 * time.Minute

// MCP uploads and checkpoint archival are separate requests. Keep the owner's
// accepted blobs reserved across that gap, including a failed archival, until
// the normal orphan grace has elapsed. Missing bytes are refunded on their
// original quota day; accepted request counts are never refunded.
const aceUploadRetention = 24 * time.Hour

type aceUploadReservation struct {
	Bytes, ChargedBytes int64
	QuotaDay            string
	UpdatedAt           time.Time
}

func gitID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}
func cloneGitJob(j domain.IndexJob) domain.IndexJob {
	if j.GitMetadata != nil {
		v := *j.GitMetadata
		v.IngestSizes = cloneSizes(v.IngestSizes)
		j.GitMetadata = &v
	}
	return j
}
func cloneSizes(v map[string]int64) map[string]int64 {
	if v == nil {
		return nil
	}
	out := make(map[string]int64, len(v))
	for k, n := range v {
		out[k] = n
	}
	return out
}
func gitMetadataJSON(j domain.IndexJob) any {
	if j.GitMetadata == nil {
		return nil
	}
	v, _ := json.Marshal(j.GitMetadata)
	return string(v)
}
func validGitInterval(n int) bool { return n == 0 || n == 300 || n == 900 || n == 3600 }
func validateSizes(sizes map[string]int64) error {
	var sum int64
	for n, b := range sizes {
		if n == "" || b < 0 || b > math.MaxInt64-sum {
			return ErrConflict
		}
		sum += b
	}
	return nil
}
func sortedSizeNames(sizes map[string]int64) []string {
	out := make([]string, 0, len(sizes))
	for k := range sizes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func validateCandidate(s domain.Snapshot, sizes map[string]int64) error {
	if s.ID == "" || s.SourceRevision == "" || s.IndexProfile == "" || !s.PublishedAt.IsZero() || !s.RetiredAt.IsZero() {
		return ErrConflict
	}
	if err := validateSizes(sizes); err != nil {
		return err
	}
	if len(s.BlobNames) != len(sizes) {
		return ErrConflict
	}
	seen := map[string]bool{}
	for _, n := range s.BlobNames {
		if _, ok := sizes[n]; !ok || seen[n] {
			return ErrConflict
		}
		seen[n] = true
	}
	return nil
}
func validateGitFiles(s domain.Snapshot, files []domain.RepositoryFile) error {
	if len(s.BlobNames) != len(files) {
		return ErrConflict
	}
	names := map[string]bool{}
	for _, n := range s.BlobNames {
		names[n] = true
	}
	paths := map[string]bool{}
	for _, f := range files {
		if !names[f.BlobName] || f.Path == "" || paths[f.Path] || (f.RepositoryID != "" && f.RepositoryID != s.RepositoryID) {
			return ErrConflict
		}
		delete(names, f.BlobName)
		paths[f.Path] = true
	}
	if len(names) > 0 {
		return ErrConflict
	}
	return nil
}
func gitNextSync(s domain.GitRepositorySync, now time.Time) time.Time {
	if s.AutoSyncPaused || s.IntervalSeconds == 0 {
		return time.Time{}
	}
	delay := time.Duration(s.IntervalSeconds) * time.Second
	if s.FailureCount > 0 {
		backoff := time.Minute * time.Duration(1<<min(s.FailureCount, 6))
		delay = max(delay, min(backoff, time.Hour))
		var jitter [1]byte
		if _, err := rand.Read(jitter[:]); err == nil {
			delay += delay * time.Duration(jitter[0]) / 2550
		}
	}
	return now.Add(delay)
}
func newGitJob(r domain.Repository, trigger string, now time.Time) domain.IndexJob {
	return domain.IndexJob{ID: gitID("job_"), RepositoryID: r.ID, Repository: r.Name, OwnerID: r.OwnerID, Revision: r.CurrentRevision + 1, Status: domain.JobQueued, Stage: domain.StageFetch, Priority: trigger, CreatedAt: now, GitMetadata: &domain.GitJobMetadata{Trigger: trigger}}
}
func checkAdmission(u domain.User, held, pending, dailyBytes, calls, added int64, limits domain.QuotaSettings) error {
	if u.Disabled {
		return ErrDisabled
	}
	if u.Role == domain.RoleAdmin || u.ID == "" {
		return nil
	}
	if limits.StorageLimitMB > 0 {
		cap := int64(limits.StorageLimitMB) * 1024 * 1024
		if added > cap || held > cap-added || pending > cap-added-held || dailyBytes > cap-added {
			return ErrStorageLimit
		}
	}
	if added > 0 && limits.DailyUpload > 0 && calls >= int64(limits.DailyUpload) {
		return ErrQuotaExhausted
	}
	return nil
}
func gitVersionConflict() error { return fmt.Errorf("git_config_changed: %w", ErrConflict) }
