package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

func TestSQLitePath(t *testing.T) {
	wd, _ := os.Getwd()
	for in, want := range map[string]string{
		"sqlite:///data/bce.db": "/data/bce.db",
		"sqlite://data/bce.db":  filepath.Join(wd, "data/bce.db"),
		"sqlite:data/bce.db":    filepath.Join(wd, "data/bce.db"),
		"sqlite:///a b/ü#.db":   "/a b/ü#.db",
	} {
		equal(t, in, val(sqlitePath(in))(t), want)
	}
	for _, bad := range []string{"sqlite:", "sqlite://", "sqlite::memory:", "sqlite:///x.db?mode=ro"} {
		if _, err := sqlitePath(bad); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	if !IsSQLite("sqlite:///x") || IsSQLite("postgres://x") || IsSQLite("") {
		t.Fatal("IsSQLite")
	}
}

func TestSQLiteReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub dir#1", "bce.db")
	s := openTestSQLite(t, path)
	u := domain.User{ID: "u1", Username: "alice", BCEToken: "bce_secret-token", CreatedAt: now(), LastActiveAt: now()}
	must(t, s.CreateUser(ctx, u))
	addBlob(t, s, "b1", 2, now())
	addSnapshot(t, s, "s1", now(), "b1")
	must(t, s.SaveBCEProject(ctx, "u1", domain.BCEProjectRef{Name: "p", SnapshotID: "s1"}))
	must(t, s.Close())

	info, err := os.Stat(path)
	must(t, err)
	equal(t, "file mode", info.Mode().Perm(), os.FileMode(0o600))
	raw, err := os.ReadFile(path)
	must(t, err)
	for _, secret := range []string{"bce_secret-token", "content of b1"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("%q is stored in clear text", secret)
		}
	}

	s = openTestSQLite(t, path)
	equal(t, "token", val(s.UserByID(ctx, "u1"))(t).BCEToken, "bce_secret-token")
	equal(t, "content", val(s.BlobsByNames(ctx, []string{"b1"}))(t)[0].Content, "content of b1")
	equal(t, "detached", val(s.DetachBCEProject(ctx, "u1", "p", ""))(t), "s1") // DELETE ... RETURNING commits
	_, err = s.w.Exec(`PRAGMA user_version=99`)
	must(t, err)
	must(t, s.Close())
	if _, err := NewSQLite(ctx, "sqlite://"+path, testSecret, 0); err == nil || !strings.Contains(err.Error(), "schema version 99") {
		t.Fatalf("newer schema: %v", err)
	}
	if _, err := NewSQLite(ctx, "sqlite://"+path, "", 0); err == nil {
		t.Fatal("opened without an encryption key")
	}
}

func TestSQLiteReclaimsSpace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bce.db")
	s := openTestSQLite(t, path)
	names := []string{}
	for i := range 300 {
		name := fmt.Sprintf("b%03d", i)
		names = append(names, name)
		must(t, s.PutBlobWithChunks(ctx, domain.Blob{Name: name, Path: name, Content: strings.Repeat(name, 8000), CreatedAt: now()}, nil, nil))
	}
	addSnapshot(t, s, "s1", now(), names...)
	pages := func() (n, free int) {
		must(t, s.r.QueryRow(`PRAGMA page_count`).Scan(&n))
		must(t, s.r.QueryRow(`PRAGMA freelist_count`).Scan(&free))
		return n, free
	}
	before, _ := pages()
	must(t, s.PurgeBCESnapshot(ctx, "", "s1"))
	after, free := pages()
	if free != 0 || after > before/10 {
		t.Fatalf("pages %d -> %d, %d still free", before, after, free)
	}
}
