package gitsync

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// syncProxy is an ephemeral loopback HTTP/CONNECT proxy that forces git
// subprocesses through Policy.DialContext on every connection and redirect hop.
// It binds 127.0.0.1:0 for the duration of one sync and authenticates requests
// with a one-time random proxy credential.
type syncProxy struct {
	policy    Policy
	authHdr   string
	proxyURL  string
	listener  net.Listener
	server    *http.Server
	transport *http.Transport
}

func startSyncProxy(policy Policy) (*syncProxy, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return nil, err
	}
	pass := hex.EncodeToString(buf[:])
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &syncProxy{
		policy:   policy,
		authHdr:  "Basic " + base64.StdEncoding.EncodeToString([]byte("bce:"+pass)),
		proxyURL: "http://bce:" + pass + "@" + ln.Addr().String(),
		listener: ln,
		transport: &http.Transport{
			DialContext:           policy.DialContext,
			ForceAttemptHTTP2:     false,
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       15 * time.Second,
		},
	}
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() { _ = p.server.Serve(ln) }()
	return p, nil
}

func (p *syncProxy) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.server.Shutdown(ctx)
	p.transport.CloseIdleConnections()
}

func (p *syncProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	got := r.Header.Get("Proxy-Authorization")
	if subtle.ConstantTimeCompare([]byte(got), []byte(p.authHdr)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="bce"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTP(w, r)
}

func (p *syncProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || host == "" || port == "" {
		http.Error(w, "invalid connect target", http.StatusBadRequest)
		return
	}
	up, err := p.policy.DialContext(r.Context(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = client.Close()
		_ = up.Close()
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(up, buf)
		if tc, ok := up.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, up)
		if tc, ok := client.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
	_ = client.Close()
	_ = up.Close()
}

func (p *syncProxy) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.policy.AllowHTTP {
		http.Error(w, ErrHTTPNotAllowed.Error(), http.StatusForbidden)
		return
	}
	if !strings.EqualFold(r.URL.Scheme, "http") || r.URL.Host == "" {
		http.Error(w, "invalid proxy target", http.StatusBadRequest)
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.Header.Del("Proxy-Authorization")
	outReq.Header.Del("Proxy-Connection")
	// RoundTrip never follows redirects, so git receives 3xx and sends every
	// redirect target back through this proxy for full SSRF re-validation.
	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
