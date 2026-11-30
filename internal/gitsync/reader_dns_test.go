package gitsync

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// This fixture is addressed by an unresolvable DNS name whose certificate has
// only that name. Its actual endpoint uses a non-loopback private IP.
// A successful handshake therefore requires both pinning and normal TLS name
// validation; replacing the URL hostname with the IP would fail the test.
func TestReaderDNSPinsValidatedAddressForAllHTTP(t *testing.T) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var address net.IP
	for _, entry := range addresses {
		ip, _, err := net.ParseCIDR(entry.String())
		if err == nil && ip.To4() != nil && ip.IsPrivate() && !ip.IsLoopback() {
			address = ip
			break
		}
	}
	if address == nil {
		t.Skip("requires a non-loopback private interface for real TLS transport")
	}
	bare, commit := fixtureBare(t, map[string]fixtureBlob{"a.go": {"package pinned\n", ""}})
	binary, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: binary, Args: []string{"http-backend"}, Dir: filepath.Dir(bare), Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(bare), "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}}
	server := httptest.NewUnstartedServer(backend)
	_ = server.Listener.Close()
	server.Listener, err = net.Listen("tcp", net.JoinHostPort(address.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	const hostname = "bce-reader-dns-fixture.invalid"
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: hostname}, DNSNames: []string{hostname}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	remoteURL := "https://" + net.JoinHostPort(hostname, strconv.Itoa(port)) + "/remote.git"
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"branches", "fetch"} {
		t.Run(operation, func(t *testing.T) {
			r := NewReader(t.TempDir())
			var lookups atomic.Int32
			r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
				// A second resolution would observe a different endpoint.
				if lookups.Add(1) > 1 {
					return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
				}
				return []net.IPAddr{{IP: address}}, nil
			}
			r.command = func(ctx context.Context, args ...string) *exec.Cmd {
				actual := []string{"-c", "http.sslCAInfo=" + filepath.ToSlash(ca)}
				if runtime.GOOS == "windows" {
					actual = append(actual, "-c", "http.schannelUseSSLCAInfo=true")
				}
				actual = append(actual, args...)
				return exec.CommandContext(ctx, binary, actual...)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if operation == "branches" {
				got, err := r.Branches(ctx, Remote{URL: remoteURL})
				if err != nil || !reflect.DeepEqual(got.Branches, []string{"main"}) || got.DefaultBranch != "main" {
					t.Fatalf("validated DNS endpoint was not pinned: %+v %v", got, err)
				}
			} else {
				got, err := r.Fetch(ctx, Remote{URL: remoteURL}, "main")
				if err != nil || got.Commit != commit || !reflect.DeepEqual(got.Files, []File{{Path: "a.go", Content: "package pinned\n"}}) {
					t.Fatalf("fetch did not use pinned DNS endpoint: %+v %v", got, err)
				}
			}
			if lookups.Load() != 1 {
				t.Fatalf("DNS preflight repeated %d times", lookups.Load())
			}
			assertReaderClean(t, r)
		})
	}
}

func TestReaderResolveRetainsAllResolvedAddresses(t *testing.T) {
	r := NewReader(t.TempDir())
	r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.1.2.3")}, {IP: net.ParseIP("fd00::2")}}, nil
	}
	address, pin, err := r.resolveRemote(context.Background(), Remote{URL: "https://git.corp.test:8443/a.git"})
	if err != nil || address != "https://git.corp.test:8443/a.git" || pin != "git.corp.test:8443:10.1.2.3,[fd00::2]" {
		t.Fatalf("address=%s pin=%s err=%v", address, pin, err)
	}
	r.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.1.2.3")}, {IP: net.ParseIP("127.0.0.1")}}, nil
	}
	_, pin, err = r.resolveRemote(context.Background(), Remote{URL: "https://git.corp.test:8443/a.git"})
	if err != nil || pin != "git.corp.test:8443:10.1.2.3,127.0.0.1" {
		t.Fatalf("reachable mixed DNS addresses rejected: %s %v", pin, err)
	}
}

// Older Git silently ignores unknown configuration. Refuse a Git capability
// without curloptResolve instead of silently falling back to DNS resolution.
func TestReaderDNSPinRequiresGitCapability(t *testing.T) {
	bare, _ := fixtureBare(t, map[string]fixtureBlob{"a.go": {"a", ""}})
	for _, operation := range []string{"branches", "fetch"} {
		t.Run(operation, func(t *testing.T) {
			r := localReader(t, bare)
			base := r.command
			var network atomic.Int32
			r.command = func(ctx context.Context, args ...string) *exec.Cmd {
				if containsArgument(args, "help") && containsArgument(args, "--config") {
					return exec.CommandContext(ctx, "git", "--version")
				}
				if containsArgument(args, "fetch") || containsArgument(args, "ls-remote") {
					network.Add(1)
				}
				return base(ctx, args...)
			}
			var err error
			if operation == "branches" {
				_, err = r.Branches(context.Background(), Remote{URL: readerTestURL})
			} else {
				_, err = r.Fetch(context.Background(), Remote{URL: readerTestURL}, "main")
			}
			requireCode(t, err, "git_unavailable")
			if network.Load() != 0 {
				t.Fatal("Git without DNS pin capability reached transport")
			}
			assertReaderClean(t, r)
		})
	}
}
