package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
)

type blockedGitRemote struct{ started chan context.Context }

func (r blockedGitRemote) Fetch(ctx context.Context, _ gitsync.Remote, _ string) (gitsync.Checkout, error) {
	r.started <- ctx
	<-ctx.Done()
	return gitsync.Checkout{}, ctx.Err()
}

func TestGitHTTPDeleteCancelsRunningFetchAfterCommit(t *testing.T) {
	var runner *gitsync.Service
	var server *Server
	var repositoryID string
	h, st, idx := gitHTTPFixture(t, true, func(s *Server) { server = s }, WithGitSyncCancellation(func(id string) {
		if _, err := server.store.RepositoryByID(context.Background(), id); err == nil {
			t.Error("cancel invoked before deletion committed")
		}
		repositoryID = id
		runner.CancelRepository(id)
	}))
	repo, job, _ := seedGitHTTP(t, st, idx, false)
	reader := blockedGitRemote{started: make(chan context.Context, 1)}
	runner = gitsync.NewService(st, idx, reader, gitsync.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runner.ProcessJob(ctx, job.ID); close(done) }()
	defer func() { cancel(); <-done }()
	fetchCtx := <-reader.started
	w := gitRequest(t, h, "owner", "DELETE", "/api/v1/repositories/"+repo.ID, "")
	if w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if repositoryID != repo.ID {
		t.Fatal("deletion did not cancel runner")
	}
	select {
	case <-fetchCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("deleted project still fetching")
	}
}

type eventFrameRecorder struct {
	*httptest.ResponseRecorder
	frames chan string
}

func (w *eventFrameRecorder) Flush() {
	w.ResponseRecorder.Flush()
	w.frames <- w.Body.String()
	w.Body.Reset()
}

func TestGitDeleteSSEUsesConsoleRepositoryEvent(t *testing.T) {
	var server *Server
	h, st, idx := gitHTTPFixture(t, true, func(s *Server) { server = s })
	repo, _, _ := seedGitHTTP(t, st, idx, false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, userKey, domain.User{ID: "owner", Role: domain.RoleUser})
	w := &eventFrameRecorder{ResponseRecorder: httptest.NewRecorder(), frames: make(chan string, 32)}
	done := make(chan struct{})
	go func() {
		server.eventStream(w, httptest.NewRequest("GET", "/api/v1/events", nil).WithContext(ctx))
		close(done)
	}()
	defer func() { cancel(); <-done }()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	// Wait for an observed SSE frame so deletion cannot race subscription.
ready:
	for {
		select {
		case <-w.frames:
			break ready
		case <-tick.C:
			server.events.Publish("probe", nil)
		case <-ctx.Done():
			t.Fatal("SSE did not subscribe")
		}
	}
	response := gitRequest(t, h, "owner", "DELETE", "/api/v1/repositories/"+repo.ID, "")
	if response.Code != 204 {
		t.Fatalf("delete: %d %s", response.Code, response.Body.String())
	}
	for {
		select {
		case frame := <-w.frames:
			if strings.Contains(frame, "event: probe\n") {
				continue
			}
			if !strings.Contains(frame, "event: repository.updated\n") || !strings.Contains(frame, "data: {}\n") {
				t.Fatalf("console cannot consume SSE: %s", frame)
			}
			return
		case <-ctx.Done():
			t.Fatal("missing delete notification")
		}
	}
}
