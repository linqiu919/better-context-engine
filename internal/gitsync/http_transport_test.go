package gitsync

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReaderHTTPOptionalSuffixAndTokenOnlyAuthentication(t *testing.T) {
	bare, commit := fixtureBare(t, map[string]fixtureBlob{"main.go": {"package main\n", ""}})
	binary, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: binary, Args: []string{"http-backend"}, Dir: filepath.Dir(bare), Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(bare), "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}}
	var authenticated atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/remote/") {
			http.Redirect(w, req, strings.Replace(req.URL.RequestURI(), "/remote/", "/remote.git/", 1), http.StatusMovedPermanently)
			return
		}
		u, p, ok := req.BasicAuth()
		if !ok || u != "oauth2" || p != "fake-pat" {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authenticated.Add(1)
		backend.ServeHTTP(w, req)
	}))
	defer server.Close()
	for _, suffix := range []string{"", ".git"} {
		t.Run("suffix="+suffix, func(t *testing.T) {
			r := NewReader(t.TempDir())
			remote := Remote{URL: server.URL + "/remote" + suffix, Token: "fake-pat"}
			branches, err := r.Branches(context.Background(), remote)
			if err != nil || len(branches.Branches) != 1 || branches.DefaultBranch != "main" {
				t.Fatalf("HTTP branch enumeration failed: %+v %v", branches, err)
			}
			got, err := r.Fetch(context.Background(), remote, "main")
			if err != nil || got.Commit != commit || len(got.Files) != 1 {
				t.Fatalf("HTTP fetch failed: %v", err)
			}
			assertReaderClean(t, r)
		})
	}
	if authenticated.Load() == 0 {
		t.Fatal("token-only authentication was not exercised")
	}
}

func TestReaderRedirectDoesNotSendCredentialsToAnotherOrigin(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="other-origin"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer target.Close()
	var sourceAuthenticated atomic.Bool
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, p, ok := r.BasicAuth()
		if !ok || p != "fake-pat" {
			w.Header().Set("WWW-Authenticate", `Basic realm="original"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		sourceAuthenticated.Store(true)
		http.Redirect(w, r, target.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer source.Close()
	r := NewReader(t.TempDir())
	_, err := r.Branches(context.Background(), Remote{URL: source.URL + "/repo.git", Token: "fake-pat"})
	if err == nil || leaked.Load() || !sourceAuthenticated.Load() {
		t.Fatalf("redirect authentication isolation: err=%v leaked=%v source-authenticated=%v", err, leaked.Load(), sourceAuthenticated.Load())
	}
	assertReaderClean(t, r)
}
