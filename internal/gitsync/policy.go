package gitsync

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	ErrHostPolicyForbidden = errors.New("only administrators can add remote Git projects until BCE_GIT_ALLOWED_HOSTS is configured")
	ErrHostNotAllowed      = errors.New("remote host is not in BCE_GIT_ALLOWED_HOSTS")
	ErrPrivateHostBlocked  = errors.New("remote address resolves to a private or loopback IP (set BCE_GIT_ALLOW_PRIVATE_HOSTS=true for internal deployments)")
	ErrMetadataBlocked     = errors.New("cloud metadata addresses are blocked")
	ErrHTTPNotAllowed      = errors.New("only https:// remote URLs are allowed (set BCE_GIT_ALLOW_HTTP=true for internal HTTP remotes)")
)

// Policy bounds which remote Git repositories the server may contact and how
// much time and disk space a single sync may consume.
type Policy struct {
	AllowedHosts      []string
	AllowPrivateHosts bool
	AllowHTTP         bool
	MaxRepoMB         int
	Timeout           time.Duration
}

// ParseAllowedHosts splits a comma- or whitespace-separated host allowlist.
func ParseAllowedHosts(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (p Policy) maxRepoBytes() int64 {
	mb := p.MaxRepoMB
	if mb <= 0 {
		mb = 200
	}
	return int64(mb) * 1024 * 1024
}

func (p Policy) syncTimeout() time.Duration {
	if p.Timeout <= 0 {
		return 3 * time.Minute
	}
	return p.Timeout
}

func (p Policy) hostAllowed(host string) bool {
	if len(p.AllowedHosts) == 0 {
		return true
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, pat := range p.AllowedHosts {
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".example.com"
			if len(h) > len(suffix) && strings.HasSuffix(h, suffix) {
				return true
			}
		} else if h == pat {
			return true
		}
	}
	return false
}

// ValidateURL parses and checks a remote Git URL against the active policy.
// It rejects embedded credentials, non-HTTP(S) schemes, flag-like prefixes,
// disallowed hosts and blocked IP literals.
func (p Policy) ValidateURL(raw string, isAdmin bool) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("remote URL is required")
	}
	if len(s) > 2048 || strings.HasPrefix(s, "-") {
		return "", errors.New("invalid remote URL")
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return "", errors.New("remote URL cannot contain whitespace or control characters")
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", errors.New("invalid remote URL")
	}
	if u.User != nil {
		return "", errors.New("do not embed credentials in the remote URL; use the access token field")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !p.AllowHTTP {
			return "", ErrHTTPNotAllowed
		}
	default:
		if p.AllowHTTP {
			return "", errors.New("only http:// and https:// remote URLs are supported")
		}
		return "", ErrHTTPNotAllowed
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("invalid remote host")
	}
	if !isAdmin && len(p.AllowedHosts) == 0 {
		return "", ErrHostPolicyForbidden
	}
	if !p.hostAllowed(host) {
		return "", ErrHostNotAllowed
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if err := p.CheckAddr(addr); err != nil {
			return "", err
		}
	}
	u.Scheme = scheme
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Fragment = ""
	return u.String(), nil
}

// ValidateBranch rejects ref names that could confuse git CLI flags or carry
// control characters.
func ValidateBranch(branch string) error {
	if branch == "" || len(branch) > 128 || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
		return errors.New("invalid branch name")
	}
	for _, r := range branch {
		if r <= 0x20 || r == 0x7f || r == '~' || r == '^' || r == ':' || r == '?' || r == '*' || r == '[' || r == '\\' {
			return errors.New("invalid branch name")
		}
	}
	return nil
}

// CheckAddr enforces IP-level SSRF protections. Cloud metadata endpoints and
// multicast/unspecified addresses are always denied; private/loopback ranges
// are blocked unless AllowPrivateHosts is explicitly enabled for internal
// self-hosted deployments.
func (p Policy) CheckAddr(addr netip.Addr) error {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() {
		return ErrPrivateHostBlocked
	}
	if isCloudMetadata(addr) {
		return ErrMetadataBlocked
	}
	if p.AllowPrivateHosts {
		return nil
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return ErrPrivateHostBlocked
	}
	for _, prefix := range blockedExtraPrefixes {
		if prefix.Contains(addr) {
			return ErrPrivateHostBlocked
		}
	}
	return nil
}

var (
	metadataAddrs = []netip.Addr{
		netip.MustParseAddr("169.254.169.254"), // AWS/GCP/Azure/DO IMDS
		netip.MustParseAddr("169.254.170.2"),   // AWS ECS task metadata
		netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud metadata
		netip.MustParseAddr("fd00:ec2::254"),   // AWS IMDS IPv6
	}
	blockedExtraPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"), // CGNAT / shared address space
		netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
		netip.MustParsePrefix("198.18.0.0/15"), // benchmark testing
		netip.MustParsePrefix("240.0.0.0/4"),   // reserved
		netip.MustParsePrefix("100::/64"),      // IPv6 discard-only
	}
)

func isCloudMetadata(addr netip.Addr) bool {
	for _, m := range metadataAddrs {
		if addr == m {
			return true
		}
	}
	return false
}

// DialContext resolves hostnames and checks every resolved IP against the
// policy before connecting directly to a validated IP literal, preventing DNS
// rebinding and redirect-to-internal SSRF.
func (p Policy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if !p.hostAllowed(host) {
		return nil, ErrHostNotAllowed
	}
	var addrs []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		if err := p.CheckAddr(literal); err != nil {
			return nil, err
		}
		addrs = []netip.Addr{literal.Unmap()}
	} else {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses resolved for %s", host)
		}
		addrs = make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			a, ok := netip.AddrFromSlice(ip.IP)
			if !ok {
				continue
			}
			if err := p.CheckAddr(a); err != nil {
				return nil, err
			}
			addrs = append(addrs, a.Unmap())
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("no valid IP addresses resolved for %s", host)
		}
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, a := range addrs {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// Redact strips plaintext credentials (and their encoded forms) from error
// messages and caps length to 500 runes before persisting to the database.
func Redact(msg string, secrets ...string) string {
	out := strings.TrimSpace(msg)
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		out = strings.ReplaceAll(out, sec, "[REDACTED]")
		out = strings.ReplaceAll(out, url.QueryEscape(sec), "[REDACTED]")
		out = strings.ReplaceAll(out, base64.StdEncoding.EncodeToString([]byte("git:"+sec)), "[REDACTED]")
	}
	if r := []rune(out); len(r) > 500 {
		out = string(r[:500]) + "…"
	}
	return out
}
