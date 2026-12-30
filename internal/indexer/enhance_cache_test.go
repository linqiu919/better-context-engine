package indexer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// enhanceFixture serves embeddings and chat from one fake provider. Every
// model call answers with its own number, so a repeated answer is a cached one.
type enhanceFixture struct {
	*Service
	embeds, chats atomic.Int32
	chat          http.HandlerFunc // replaces the numbered answer when set
}

func newEnhanceFixture(t *testing.T) *enhanceFixture {
	t.Helper()
	f := &enhanceFixture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			f.embeds.Add(1)
			var req struct {
				Input []string `json:"input"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			data := make([]any, len(req.Input))
			for i := range data {
				data[i] = map[string]any{"index": i, "embedding": []float32{1, 0}}
			}
			json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		}
		io.Copy(io.Discard, r.Body)
		n := f.chats.Add(1)
		if f.chat != nil {
			f.chat(w, r)
			return
		}
		sendEnhanced(w, fmt.Sprintf("answer %d", n), "stop")
	}))
	t.Cleanup(srv.Close)
	f.Service = New(store.NewMemory(), events.New(), ModelDefaults{
		EmbeddingProvider: "openai", EmbeddingURL: srv.URL, EmbeddingModel: "embed",
		EnhancerURL: srv.URL, EnhancerModel: "chat",
	})
	t.Cleanup(func() { f.Close(context.Background()) })
	return f
}

func sendEnhanced(w http.ResponseWriter, text, finish string) {
	json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": map[string]string{"content": text}}}})
}

// checkpoint makes files the workspace user "u" enhances from.
func (f *enhanceFixture) checkpoint(t *testing.T, files ...FileInput) {
	t.Helper()
	names, err := f.UploadBlobs(t.Context(), files)
	if err != nil {
		t.Fatal(err)
	}
	f.useBlobs(t, names)
}

func (f *enhanceFixture) useBlobs(t *testing.T, names []string) {
	t.Helper()
	id, _, err := f.ResolveCheckpoint(t.Context(), "", names, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetUserCheckpoint(t.Context(), "u", id); err != nil {
		t.Fatal(err)
	}
}

func (f *enhanceFixture) ask(t *testing.T, prompt string, history ...ChatTurn) string {
	t.Helper()
	text, err := f.EnhancePrompt(t.Context(), "u", WorkspaceMeta{}, prompt, history)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

var loginFile = FileInput{Path: "auth.go", Content: "package auth\nfunc Login() {}"}

func TestEnhanceCacheHit(t *testing.T) {
	f := newEnhanceFixture(t)
	f.checkpoint(t, loginFile)
	first := f.ask(t, "fix login")
	embeds := f.embeds.Load()
	f.queryEmbedCache.flush() // a second search would have to embed again
	f.embedShare.recent.flush()
	if again := f.ask(t, "fix login"); again != first || f.chats.Load() != 1 {
		t.Fatalf("got %q after %q with %d model calls", again, first, f.chats.Load())
	}
	if f.embeds.Load() != embeds {
		t.Fatal("cache hit still searched")
	}
}

func TestEnhanceCachePromptAndHistory(t *testing.T) {
	f := newEnhanceFixture(t)
	f.checkpoint(t, loginFile)
	asks := []func() string{
		func() string { return f.ask(t, "fix login") },
		func() string { return f.ask(t, "fix logout") },
		func() string { return f.ask(t, "fix login", ChatTurn{Role: "user", Content: "a"}) },
		func() string { return f.ask(t, "fix login", ChatTurn{Role: "user", Content: "b"}) },
		func() string { return f.ask(t, "fix login", ChatTurn{Role: "assistant", Content: "b"}) },
	}
	for round := range 2 {
		for i, ask := range asks {
			if got, want := ask(), fmt.Sprintf("answer %d", i+1); got != want {
				t.Fatalf("round %d, request %d: got %q, want %q", round, i, got, want)
			}
		}
	}
}

func TestEnhanceCacheSnapshot(t *testing.T) {
	f := newEnhanceFixture(t)
	f.checkpoint(t, loginFile)
	first := f.ask(t, "fix login")
	f.checkpoint(t, FileInput{Path: "auth.go", Content: "package auth\nfunc Login() error { return nil }"})
	if changed := f.ask(t, "fix login"); changed == first {
		t.Fatal("changed file answered from cache")
	}
	f.checkpoint(t, loginFile)
	if back := f.ask(t, "fix login"); back != first {
		t.Fatalf("restored file got %q, want %q", back, first)
	}
	// Someone without that snapshot must not get an answer written from it.
	other, err := f.EnhancePrompt(t.Context(), "other", WorkspaceMeta{}, "fix login", nil)
	if err != nil || other == first {
		t.Fatalf("other user got %q, %v", other, err)
	}
}

func TestEnhanceCacheConfig(t *testing.T) {
	f := newEnhanceFixture(t)
	f.checkpoint(t, loginFile)
	set := func(key, value string) {
		t.Helper()
		if err := f.store.SetSettings(t.Context(), map[string]string{key: value}); err != nil {
			t.Fatal(err)
		}
		f.InvalidateSettingsCache()
	}
	seen := map[string]string{f.ask(t, "fix login"): "defaults"}
	for _, c := range [][2]string{
		{"enhancer_url", f.defaults.EnhancerURL + "/v1"},
		{"enhancer_model", "other"},
		{"enhancer_providers", "some-provider"},
		{"enhancer_reasoning_effort", "low"},
		{"enhancer_reasoning_tokens", "99"},
		{"enhancer_overrides", `{"temperature":0.1}`},
		{"rrf_weights", `{"lexical":1,"structural":1,"semantic":2}`},
	} {
		set(c[0], c[1])
		got := f.ask(t, "fix login")
		if old, ok := seen[got]; ok {
			t.Fatalf("%s changed, still got the answer for %s", c[0], old)
		}
		seen[got] = c[0]
	}
	// Neither shapes the enhanced prompt.
	calls := f.chats.Load()
	set("enhancer_api_key", "new")
	set("summary_model", "new")
	f.ask(t, "fix login")
	if f.chats.Load() != calls {
		t.Fatal("unrelated setting missed the cache")
	}
}

func TestEnhanceCacheSkipsBadAnswers(t *testing.T) {
	f := newEnhanceFixture(t)
	f.checkpoint(t, loginFile)
	f.chat = func(w http.ResponseWriter, _ *http.Request) {
		switch f.chats.Load() {
		case 1:
			http.Error(w, "busy", 503)
		case 2:
			sendEnhanced(w, " ", "stop")
		case 3:
			sendEnhanced(w, "cut o", "length")
		default:
			sendEnhanced(w, "complete", "stop")
		}
	}
	for i := range 2 {
		if text, err := f.EnhancePrompt(t.Context(), "u", WorkspaceMeta{}, "fix login", nil); err == nil {
			t.Fatalf("request %d: got %q, want an error", i, text)
		}
	}
	for i, want := range []string{"cut o", "complete", "complete"} {
		if got := f.ask(t, "fix login"); got != want {
			t.Fatalf("answer %d: got %q, want %q", i, got, want)
		}
	}
	if f.chats.Load() != 4 {
		t.Fatalf("got %d model calls, want 4", f.chats.Load())
	}
}

// A checkpoint can name files that were never uploaded. Uploading them later
// keeps its ID, so an answer written without them must not stay.
func TestEnhanceCacheSkipsPartialContext(t *testing.T) {
	f := newEnhanceFixture(t)
	late := FileInput{Path: "logout.go", Content: "package auth\nfunc Logout() {}"}
	names, err := f.UploadBlobs(t.Context(), []FileInput{loginFile})
	if err != nil {
		t.Fatal(err)
	}
	f.useBlobs(t, append(names, BlobName(late.Path, late.Content)))
	first := f.ask(t, "fix login")
	if _, err := f.UploadBlobs(t.Context(), []FileInput{late}); err != nil {
		t.Fatal(err)
	}
	second := f.ask(t, "fix login")
	if second == first {
		t.Fatal("answer from partial context was cached")
	}
	if again := f.ask(t, "fix login"); again != second {
		t.Fatalf("got %q, want %q", again, second)
	}
}

func TestEnhanceSingleFlight(t *testing.T) {
	f := newEnhanceFixture(t)
	f.checkpoint(t, loginFile)
	started, release := make(chan struct{}), make(chan struct{})
	f.chat = func(w http.ResponseWriter, r *http.Request) {
		if f.chats.Load() == 1 {
			close(started)
		}
		select {
		case <-release:
			sendEnhanced(w, "shared", "stop")
		case <-r.Context().Done():
		}
	}
	type result struct {
		text string
		err  error
	}
	ask := func(ctx context.Context) <-chan result {
		ch := make(chan result, 1)
		go func() {
			text, err := f.EnhancePrompt(ctx, "u", WorkspaceMeta{}, "fix login", nil)
			ch <- result{text, err}
		}()
		return ch
	}
	wait := func(ch <-chan result) result {
		t.Helper()
		select {
		case r := <-ch:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("request still waiting")
			return result{}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	leader := ask(ctx)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no model call")
	}
	followers := []<-chan result{ask(t.Context()), ask(t.Context()), ask(t.Context())}
	// The first caller leaving must neither block nor take the others down.
	cancel()
	if r := wait(leader); r.err == nil {
		t.Fatalf("cancelled request got %q", r.text)
	}
	close(release)
	for _, ch := range followers {
		if r := wait(ch); r.err != nil || r.text != "shared" {
			t.Fatalf("got %+v", r)
		}
	}
	if f.chats.Load() != 1 {
		t.Fatalf("got %d model calls, want 1", f.chats.Load())
	}
}

func TestEnhanceStopsOnClose(t *testing.T) {
	f := newEnhanceFixture(t)
	started := make(chan struct{})
	f.chat = func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.EnhancePrompt(t.Context(), "u", WorkspaceMeta{}, "fix login", nil)
		done <- err
	}()
	<-started
	f.Close(t.Context())
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("got an answer after Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("model call still running after Close")
	}
	if _, err := f.EnhancePrompt(t.Context(), "u", WorkspaceMeta{}, "fix login", nil); err == nil {
		t.Fatal("closed service accepted a request")
	}
}
