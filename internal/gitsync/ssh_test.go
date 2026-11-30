package gitsync

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func testSSHKey(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	return signer, string(pem.EncodeToMemory(block))
}

func TestReaderSSHPrivateKeyFetchAndHostIdentity(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH client is not installed")
	}
	bare, commit := fixtureBare(t, map[string]fixtureBlob{"main.go": {"package main\n", ""}})
	clientKey, private := testSSHKey(t)
	hostKey, _ := testSSHKey(t)
	var config atomic.Pointer[ssh.ServerConfig]
	makeConfig := func(key ssh.Signer) *ssh.ServerConfig {
		cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() != "git" || !reflect.DeepEqual(key.Marshal(), clientKey.PublicKey().Marshal()) {
				return nil, os.ErrPermission
			}
			return &ssh.Permissions{}, nil
		}}
		cfg.AddHostKey(key)
		return cfg
	}
	config.Store(makeConfig(hostKey))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var connections sync.WaitGroup
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			go func() {
				defer connections.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				session, channels, requests, err := ssh.NewServerConn(conn, config.Load())
				if err != nil {
					return
				}
				defer session.Close()
				go ssh.DiscardRequests(requests)
				for request := range channels {
					if request.ChannelType() != "session" {
						_ = request.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					channel, requests, err := request.Accept()
					if err != nil {
						return
					}
					for req := range requests {
						var command struct{ Command string }
						if req.Type != "exec" || ssh.Unmarshal(req.Payload, &command) != nil || (command.Command != "git-upload-pack '"+filepath.ToSlash(bare)+"'" && command.Command != "git-upload-pack 'team/repo'" && command.Command != "git-upload-pack 'team/repo.git'") {
							_ = req.Reply(false, nil)
							continue
						}
						_ = req.Reply(true, nil)
						cmd := exec.CommandContext(ctx, "git", "upload-pack", bare)
						cmd.Stdin, cmd.Stdout, cmd.Stderr = channel, channel, channel.Stderr()
						status := uint32(0)
						if cmd.Run() != nil {
							status = 1
						}
						_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
						_ = channel.Close()
						break
					}
				}
			}()
		}
	}()
	defer func() { listener.Close(); <-stopped; connections.Wait() }()
	r := NewReader(t.TempDir())
	remote := Remote{URL: "ssh://git@" + listener.Addr().String() + filepath.ToSlash(bare), Token: private}
	for _, key := range []string{"GIT_SSH_COMMAND", "SSH_AUTH_SOCK"} {
		t.Setenv(key, "invalid-inherited-setting")
	}
	branches, err := r.Branches(ctx, remote)
	if err != nil || !reflect.DeepEqual(branches.Branches, []string{"main"}) {
		t.Fatalf("SSH branches: %+v %v", branches, err)
	}
	got, err := r.Fetch(ctx, remote, "main")
	if err != nil || got.Commit != commit || len(got.Files) != 1 {
		t.Fatalf("SSH fetch: %v", err)
	}
	// Route scp-style URLs to the fixture's ephemeral SSH port while leaving
	// Git's actual scp parsing and the production SSH wrapper in use.
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	originalCommand := r.command
	r.command = func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", append([]string{"-c", `core.sshCommand="$GIT_SSH" -p ` + port}, args...)...)
	}
	for _, address := range []string{"git@127.0.0.1:team/repo", "git@127.0.0.1:team/repo.git", "git@127.0.0.1:" + filepath.ToSlash(bare)} {
		scp := Remote{URL: address, Token: private}
		branches, err := r.Branches(ctx, scp)
		if err != nil || !reflect.DeepEqual(branches.Branches, []string{"main"}) {
			t.Fatalf("scp branches: %+v %v", branches, err)
		}
		got, err := r.Fetch(ctx, scp, "main")
		if err != nil || got.Commit != commit {
			t.Fatalf("scp fetch: %v", err)
		}
	}
	r.command = originalCommand
	entries, err := os.ReadDir(r.tempDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "known_hosts" {
		t.Fatal("SSH plaintext key/task was not cleaned up")
	}
	known, _ := os.ReadFile(filepath.Join(r.tempDir, "known_hosts"))
	if strings.Contains(string(known), "PRIVATE KEY") {
		t.Fatal("private key persisted in known hosts")
	}
	wrongKey, _ := testSSHKey(t)
	config.Store(makeConfig(wrongKey))
	_, err = r.Branches(ctx, remote)
	requireCode(t, err, "git_host_key_failed")
	_, err = r.Branches(ctx, Remote{URL: remote.URL, Token: "fake-pat"})
	requireCode(t, err, "git_invalid_private_key")
}
