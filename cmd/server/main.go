package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/linqiu919/better-context-engine/internal/auth"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/events"
	"github.com/linqiu919/better-context-engine/internal/gitsync"
	"github.com/linqiu919/better-context-engine/internal/httpapi"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

func main() {
	cfg := config.Load()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var st store.Store
	var err error
	if cfg.DatabaseURL != "" {
		st, err = store.NewPostgres(ctx, cfg.DatabaseURL, cfg.EncryptionKey)
		if err != nil {
			logger.Error("connect database", "error", err)
			os.Exit(1)
		}
	} else {
		st = store.NewMemory()
		logger.Warn("using in-memory store; set BCE_DATABASE_URL for persistence")
	}
	defer st.Close()
	password := cfg.BootstrapAdminPassword
	if password == "" {
		password = identity.NewToken(15)
		logger.Warn("generated one-time bootstrap administrator password", "username", cfg.BootstrapAdminUsername, "password", password)
	}
	admin := ensureUser(ctx, st, cfg.BootstrapAdminUsername, password, domain.RoleAdmin)
	broker := events.New()
	idx := indexer.New(st, broker, indexer.ModelDefaults{EmbeddingProvider: cfg.EmbeddingProvider, EmbeddingURL: cfg.EmbeddingURL, EmbeddingModel: cfg.EmbeddingModel, EmbeddingDimensions: cfg.EmbeddingDimensions, RerankerModel: cfg.RerankerModel, RerankerTopK: cfg.RerankerTopK, EnhancerURL: cfg.EnhancerURL, EnhancerModel: cfg.EnhancerModel, SummaryModel: cfg.SummaryModel, ModelAPIKey: cfg.ModelAPIKey})
	if cfg.DemoData {
		seedDemo(ctx, st, idx, admin)
	}
	idx.ReconcileInterruptedJobs(ctx)
	idx.StartEmbeddingBackfill()
	idx.StartOrphanGC()
	appCtx, appCancel := context.WithCancel(ctx)
	defer appCancel()
	gitRunner, gitDone := startGitSync(appCtx, cfg, st, idx, broker)
	// Expired session rows are already invisible to reads; this loop keeps
	// them from accumulating in the table forever.
	sessionDone := make(chan struct{})
	go func() {
		defer close(sessionDone)
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := st.DeleteExpiredSessions(appCtx); err != nil && appCtx.Err() == nil {
					logger.Warn("expired session cleanup", "error", err)
				}
			case <-appCtx.Done():
				return
			}
		}
	}()
	authService := auth.New(st, cfg.SessionTTL)
	srv := httpapi.New(cfg, st, authService, idx, broker, logger, httpapi.WithGitSyncCancellation(gitRunner.CancelRepository))
	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	go func() {
		logger.Info("better context engine listening", "address", cfg.Addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server stopped", "error", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Close long-lived SSE streams first so server.Shutdown drains promptly
	// instead of blocking for the full timeout on open browser tabs.
	srv.CloseStreams()
	appCancel()
	_ = server.Shutdown(shutdown)
	srv.Close(shutdown)
	idx.Close(shutdown)
	<-sessionDone
	<-gitDone
}

func startGitSync(ctx context.Context, cfg config.Config, st store.Store, idx *indexer.Service, broker *events.Broker) (*gitsync.Service, <-chan struct{}) {
	runner := gitsync.NewService(st, idx, gitsync.NewReader(cfg.GitTempDir), gitsync.Options{Concurrency: cfg.GitSyncConcurrency, Timeout: cfg.GitSyncTimeout, Published: func(owner string) {
		broker.Publish("repository.updated", map[string]any{"owner_id": owner})
	}})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if cfg.GitEnabled {
			runner.Run(ctx)
		} else {
			runner.RecoverInterrupted(ctx)
		}
	}()
	return runner, done
}

func ensureUser(ctx context.Context, st store.Store, username, password string, role domain.Role) domain.User {
	if user, err := st.UserByUsername(ctx, username); err == nil {
		return user
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		panic(err)
	}
	now := time.Now()
	user := domain.User{ID: identity.NewID("user"), Username: username, Role: role, PasswordHash: hash, AutoPurgeDays: domain.DefaultAutoPurgeDays, CreatedAt: now, LastActiveAt: now}
	if err := st.CreateUser(ctx, user); err != nil {
		panic(err)
	}
	return user
}
func seedDemo(ctx context.Context, st store.Store, idx *indexer.Service, admin domain.User) {
	users, _ := st.ListUsers(ctx)
	if len(users) > 1 {
		return
	}
	developer := ensureUser(ctx, st, "developer", "developer-demo-password", domain.RoleUser)
	now := time.Now()
	repos := []domain.Repository{{ID: identity.NewID("repo"), OwnerID: admin.ID, Name: "better-context-engine", RootPath: "/workspace/better-context-engine", Branch: "main", BaseSnapshot: "4f2a9c1", Status: domain.RepositoryHealthy, EmbeddingModel: "qwen3-embedding-0.6b", CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}, {ID: identity.NewID("repo"), OwnerID: developer.ID, Name: "payments-service", RootPath: "/workspace/payments-service", Branch: "feature/telemetry", BaseSnapshot: "a91ce20", Status: domain.RepositoryHealthy, EmbeddingModel: "qwen3-embedding-0.6b", CreatedAt: now, UpdatedAt: now, LastSyncedAt: now}}
	for _, repo := range repos {
		_ = st.CreateRepository(ctx, repo)
		_, _ = idx.SyncRepository(ctx, repo, indexer.SyncRequest{Branch: repo.Branch, BaseSnapshot: repo.BaseSnapshot, Priority: "realtime", Files: []indexer.FileInput{{Path: "internal/server/server.go", Content: "package server\n\nfunc Start() error { return nil }\n"}, {Path: "internal/auth/service.go", Content: "package auth\n\nfunc Authenticate(token string) bool { return token != \"\" }\n"}, {Path: "README.md", Content: "# " + repo.Name + "\n\nA service indexed by Better Context Engine.\n"}}})
	}
}
