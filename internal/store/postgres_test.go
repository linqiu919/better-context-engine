package store_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/linqiu919/better-context-engine/internal/store"
	"github.com/linqiu919/better-context-engine/internal/store/storetest"
)

func adminTestDatabaseURL(dsn string) (string, error) {
	baseURL, err := url.Parse(dsn)
	if err != nil {
		return "", errors.New("BCE_TEST_DATABASE_URL is not a valid URL")
	}
	if baseURL.Scheme != "postgres" && baseURL.Scheme != "postgresql" {
		return "", fmt.Errorf("BCE_TEST_DATABASE_URL must use postgres or postgresql scheme, got %q", baseURL.Scheme)
	}
	normalized := baseURL.String()
	if _, err := pgx.ParseConfig(normalized); err != nil {
		return "", errors.New("invalid PostgreSQL test connection URL")
	}
	return normalized, nil
}

func scopedTestDatabaseURL(dsn, dbName string) (string, error) {
	baseURL, err := url.Parse(dsn)
	if err != nil {
		return "", errors.New("BCE_TEST_DATABASE_URL is not a valid URL")
	}
	if baseURL.Scheme != "postgres" && baseURL.Scheme != "postgresql" {
		return "", fmt.Errorf("BCE_TEST_DATABASE_URL must use postgres or postgresql scheme, got %q", baseURL.Scheme)
	}
	scopedURL := *baseURL
	scopedURL.Path = "/" + dbName
	q := scopedURL.Query()
	for k := range q {
		switch strings.ToLower(k) {
		case "dbname", "database", "search_path":
			q.Del(k)
		}
	}
	scopedURL.RawQuery = q.Encode()

	cfg, err := pgx.ParseConfig(scopedURL.String())
	if err != nil {
		return "", errors.New("invalid PostgreSQL test connection URL")
	}
	if cfg.Database != dbName {
		return "", fmt.Errorf("resolved database %q does not match isolated test database %q", cfg.Database, dbName)
	}
	if cfg.RuntimeParams["search_path"] != "" {
		return "", fmt.Errorf("expected empty search_path for isolated test database, got %q", cfg.RuntimeParams["search_path"])
	}
	return scopedURL.String(), nil
}

func TestScopedTestDatabaseURL(t *testing.T) {
	const dbName = "bce_test_isolated"
	cases := []struct {
		name string
		dsn  string
	}{
		{"plain", "postgres://user:pass@127.0.0.1:5432/postgres?sslmode=disable"},
		{"dbname override", "postgres://user:pass@127.0.0.1:5432/ignored?sslmode=disable&dbname=prod"},
		{"database override", "postgres://user:pass@127.0.0.1:5432/ignored?sslmode=disable&database=prod"},
		{"search_path stripped", "postgres://user:pass@127.0.0.1:5432/postgres?sslmode=disable&search_path=public"},
		{"mixed case overrides", "postgresql://user:pass@127.0.0.1:5432/ignored?DBNAME=prod&Database=prod&Search_Path=public"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := scopedTestDatabaseURL(tc.dsn, dbName)
			if err != nil {
				t.Fatalf("scopedTestDatabaseURL: %v", err)
			}
			cfg, err := pgx.ParseConfig(got)
			if err != nil {
				t.Fatalf("pgx.ParseConfig: %v", err)
			}
			if cfg.Database != dbName {
				t.Fatalf("resolved database %q, want %q", cfg.Database, dbName)
			}
			if sp := cfg.RuntimeParams["search_path"]; sp != "" {
				t.Fatalf("expected search_path cleared, got %q", sp)
			}
		})
	}

	t.Run("invalid URL error omits password", func(t *testing.T) {
		const secret = "super-secret-pw"
		_, err := scopedTestDatabaseURL("postgres://user:"+secret+"@localhost:5432/%zz", dbName)
		if err == nil {
			t.Fatal("expected error for invalid URL")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked password: %v", err)
		}
	})

	t.Run("admin DSN normalizes uppercase scheme with colon password", func(t *testing.T) {
		const raw = "POSTGRES://testuser:fake_secret_marker:tail@127.0.0.1:1/postgres"
		got, err := adminTestDatabaseURL(raw)
		if err != nil {
			t.Fatalf("adminTestDatabaseURL: %v", err)
		}
		if !strings.HasPrefix(got, "postgres://") {
			t.Fatalf("expected lowercase postgres:// scheme, got %q", strings.SplitN(got, "@", 2)[0])
		}
		if _, err := pgx.ParseConfig(got); err != nil {
			t.Fatalf("pgx.ParseConfig on normalized admin DSN failed: %v", err)
		}
	})

	t.Run("admin DSN invalid URL error omits password", func(t *testing.T) {
		const secretMarker = "fake_secret_marker"
		const secretTail = "tail"
		_, err := adminTestDatabaseURL("POSTGRES://testuser:" + secretMarker + ":" + secretTail + "@127.0.0.1:1/%zz")
		if err == nil {
			t.Fatal("expected error for invalid admin URL")
		}
		if strings.Contains(err.Error(), secretMarker) || strings.Contains(err.Error(), secretTail) {
			t.Fatalf("admin DSN error leaked password: %v", err)
		}
	})
}

func TestPostgresStoreContract(t *testing.T) {
	dsn := os.Getenv("BCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BCE_TEST_DATABASE_URL is not set; skipping Postgres contract tests")
	}
	adminDSN, err := adminTestDatabaseURL(dsn)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if _, err := scopedTestDatabaseURL(adminDSN, "bce_test_validate"); err != nil {
		t.Fatalf("%v", err)
	}

	storetest.RunAll(t, func(t *testing.T) store.Store {
		t.Helper()
		ctx := context.Background()
		admin, err := sql.Open("pgx", adminDSN)
		if err != nil {
			t.Fatal("open admin postgres failed")
		}
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			_ = admin.Close()
			t.Fatalf("rand database suffix: %v", err)
		}
		dbName := "bce_test_" + hex.EncodeToString(raw[:])
		if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
			_ = admin.Close()
			t.Fatalf("create database %s: %v", dbName, err)
		}

		var st *store.Postgres
		t.Cleanup(func() {
			if st != nil {
				if err := st.Close(); err != nil {
					t.Errorf("close store %s: %v", dbName, err)
				}
			}
			if _, err := admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)"); err != nil {
				t.Errorf("drop database %s: %v", dbName, err)
			}
			_ = admin.Close()
		})

		scopedDSN, err := scopedTestDatabaseURL(adminDSN, dbName)
		if err != nil {
			t.Fatalf("%v", err)
		}
		st, err = store.NewPostgres(ctx, scopedDSN, "test-encryption-key-at-least-20-chars")
		if err != nil {
			t.Fatalf("NewPostgres(%s): %v", dbName, err)
		}
		return st
	})
}
