package main

import (
	"context"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func TestGitStartupDisabledStillRecoversInterruptedJobs(t *testing.T) {
	st := store.NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := st.CreateUser(ctx, domain.User{ID: "owner", Username: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveGitSource(ctx, domain.GitSource{ID: "src", OwnerID: "owner", RemoteURL: "https://github.com/example/repo.git", RemoteKey: "github.com/example/repo"}); err != nil {
		t.Fatal(err)
	}
	_, job, _, err := st.ImportGitRepository(ctx, "src", "owner", "main", "repo", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimGitJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	b := events.New()
	_, done := startGitSync(ctx, config.Config{}, st, indexer.New(st, b, indexer.ModelDefaults{}), b)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disabled recovery did not finish")
	}
	settled, _ := st.JobByID(ctx, job.ID)
	if settled.Status != domain.JobFailed {
		t.Fatalf("disabled startup left running task: %+v", settled)
	}
}

func TestGitStartupUsesExistingRepositoryUpdateEvent(t *testing.T) {
	st := store.NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = st.CreateUser(ctx, domain.User{ID: "owner", Username: "owner"})
	_ = st.SaveGitSource(ctx, domain.GitSource{ID: "src", OwnerID: "owner", RemoteURL: "https://github.com/example/repo.git", RemoteKey: "github.com/example/repo"})
	_, _, _, err := st.ImportGitRepository(ctx, "src", "owner", "main", "repo", 0)
	if err != nil {
		t.Fatal(err)
	}
	b := events.New()
	updates, unsubscribe := b.Subscribe()
	defer unsubscribe()
	// Reject this source locally, without making a network call.
	_, done := startGitSync(ctx, config.Config{GitEnabled: true}, st, indexer.New(st, b, indexer.ModelDefaults{}), b)
	defer func() { cancel(); <-done }()
	select {
	case event := <-updates:
		if event.Type != "repository.updated" {
			t.Fatalf("console cannot consume event %q", event.Type)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no repository event")
	}
}
