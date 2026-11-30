package gitsync

import (
	"context"
	"testing"
)

func TestReaderAcceptsReachableGitTransportsAndOptionalUsername(t *testing.T) {
	r := NewReader(t.TempDir())
	for _, remote := range []Remote{
		{URL: "https://git.corp.test/team/repo", Token: "fake-pat"},
		{URL: "https://git.corp.test/team/repo.git", Token: "fake-pat"},
		{URL: "http://127.0.0.1:8080/team/repo", Token: "fake-pat"},
		{URL: "http://git.corp.test/team/repo.git"},
		{URL: "git@git.corp.test:team/repo"},
		{URL: "git@git.corp.test:team/repo.git"},
		{URL: "ssh://git@git.corp.test:2222/team/repo.git"},
	} {
		t.Run(remote.URL, func(t *testing.T) {
			if _, _, err := r.ValidateRemote(remote); err != nil {
				t.Fatalf("valid transport rejected: %v", err)
			}
		})
	}
	for _, variants := range [][]string{
		{"https://git.corp.test/team/repo", "https://git.corp.test/team/repo.git/"},
		{"http://git.corp.test:80/team/repo", "http://git.corp.test/team/repo.git"},
		{"git@git.corp.test:team/repo", "git@git.corp.test:team/repo.git"},
		{"ssh://git@git.corp.test:22/team/repo", "ssh://git@git.corp.test/team/repo.git"},
	} {
		_, first, _ := r.ValidateRemote(Remote{URL: variants[0]})
		_, second, err := r.ValidateRemote(Remote{URL: variants[1]})
		if err != nil || first == "" || first != second {
			t.Fatalf("optional suffix/default port changed identity: %q %q %v", first, second, err)
		}
	}
}

func TestReaderTokenOnlyFetchUsesExistingPipeline(t *testing.T) {
	bare, commit := fixtureBare(t, map[string]fixtureBlob{"main.go": {"package main\n", ""}})
	r := localReader(t, bare)
	got, err := r.Fetch(context.Background(), Remote{URL: readerTestURL, Token: "fake-pat"}, "main")
	if err != nil || got.Commit != commit {
		t.Fatalf("token-only fetch: %v", err)
	}
	assertReaderClean(t, r)
}

func TestReaderSCPAbsoluteAndRelativePathsKeepDistinctSemantics(t *testing.T) {
	r := NewReader(t.TempDir())
	keys := make(map[string]string)
	for _, path := range []string{"srv/git/repo", "/srv/git/repo"} {
		for _, suffix := range []string{"", ".git"} {
			raw := "git@git.corp.test:" + path + suffix
			address, key, err := r.ValidateRemote(Remote{URL: raw})
			if err != nil || address != raw || key != "git@git.corp.test:"+path {
				t.Fatalf("scp path semantics lost: address=%q key=%q err=%v", address, key, err)
			}
			keys[path] = key
		}
	}
	if keys["srv/git/repo"] == keys["/srv/git/repo"] {
		t.Fatal("absolute and home-relative SSH paths must remain distinct")
	}
}
