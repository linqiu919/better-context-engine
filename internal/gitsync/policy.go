package gitsync

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

// IndexProfile changes whenever the manifest selection contract changes. A
// caller must compare both the commit and this profile before skipping a sync.
const IndexProfile = "git-text-v1"

const maxFileBytes int64 = 1 << 20

// Error contains only a stable public category. Raw command output, remote
// addresses and credentials are deliberately never attached as wrapped causes.
type Error struct{ Code string }

func (e *Error) Error() string { return e.Code }

func gitError(code string) error { return &Error{Code: code} }

type readerLimits struct {
	treeEntries, files, branches int
	textBytes, tempBytes         int64
	timeout                      time.Duration
}

func defaultLimits() readerLimits {
	return readerLimits{treeEntries: 50000, files: 20000, branches: 10000,
		textBytes: 200 << 20, tempBytes: 1 << 30, timeout: 10 * time.Minute}
}

func contextError(ctx context.Context) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return gitError("git_timeout")
	case context.Canceled:
		return gitError("git_cancelled")
	default:
		return nil
	}
}

func validPath(name string) bool {
	if name == "" || len(name) > 4096 || !utf8.ValidString(name) || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	if len(name) > 1 && name[1] == ':' {
		return false
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func indexPath(name string) bool {
	if !validPath(name) {
		return false
	}
	segments := strings.Split(name, "/")
	for _, segment := range segments[:len(segments)-1] {
		switch strings.ToLower(segment) {
		case ".git", ".svn", ".hg", ".bce", "node_modules", "vendor", "dist", "build", "target",
			".claude", ".cursor", ".windsurf", ".trae", ".roo", ".idea", ".vscode", ".vs", ".fleet", ".zed":
			return false
		}
	}
	if path.Base(name) == "Dockerfile" {
		return true
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".java", ".rs", ".c", ".h", ".cpp",
		".md", ".json", ".yaml", ".yml", ".toml", ".sql", ".sh", ".css", ".html":
		return true
	}
	return false
}

func indexContent(raw []byte) bool {
	return utf8.Valid(raw) && !bytes.ContainsRune(raw, 0) &&
		!bytes.HasPrefix(raw, []byte("version https://git-lfs.github.com/spec/v1\n")) &&
		!bytes.HasPrefix(raw, []byte("version https://git-lfs.github.com/spec/v1\r\n"))
}

func validBranch(branch string) bool {
	if branch == "" || branch == "@" || len(branch) > 1024 || !utf8.ValidString(branch) ||
		strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "+") || strings.HasSuffix(branch, ".") ||
		strings.Contains(branch, "..") || strings.Contains(branch, "@{") || strings.ContainsAny(branch, " ~^:?*[\\") {
		return false
	}
	for _, c := range branch {
		if c < 32 || c == 127 {
			return false
		}
	}
	for _, segment := range strings.Split(branch, "/") {
		if segment == "" || strings.HasPrefix(segment, ".") || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	return true
}

// ValidateBranch is the local-only admission check shared with HTTP imports.
func ValidateBranch(branch string) error {
	if !validBranch(branch) {
		return gitError("git_invalid_ref")
	}
	return nil
}

func validOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	for _, c := range oid {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func canonicalHost(raw, scheme string) (string, bool) {
	u, err := url.Parse("https://" + raw)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" ||
		strings.ContainsAny(raw, "/*\\?#@% \t\r\n'\"`$;|&<>") || strings.HasPrefix(u.Hostname(), "-") || strings.HasSuffix(u.Hostname(), ".") || strings.HasSuffix(raw, ":") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	defaultPort := map[string]string{"https": "443", "http": "80", "ssh": "22"}[scheme]
	if port != "" && port != defaultPort {
		// url.Parse validates decimal syntax; enforce an actual TCP port.
		var n int
		for _, c := range port {
			n = n*10 + int(c-'0')
			if n > 65535 {
				return "", false
			}
		}
		if n < 1 {
			return "", false
		}
		return net.JoinHostPort(host, port), true
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host, true
}

// ValidateRemote validates a source without DNS or network I/O and returns the
// transport URL and stable identity key. All reachable Git hosts are accepted;
// only remote syntax, supported transports and credentials are checked here.
func (r *Reader) ValidateRemote(remote Remote) (address, key string, err error) {
	if strings.ContainsAny(remote.Username, "\x00\r\n") || strings.ContainsRune(remote.Token, 0) || len(remote.Token) > 128<<10 {
		return "", "", gitError("git_invalid_credentials")
	}
	raw := strings.TrimSpace(remote.URL)
	u, scpPath, err := parseGitRemote(raw)
	if err != nil || u.Opaque != "" || strings.ContainsAny(raw, "\\?#\x00\r\n\t") || !unambiguousEscapes(u.EscapedPath()) || !strings.HasPrefix(u.Path, "/") ||
		!validPath(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")) || strings.Contains(u.Path, "//") {
		return "", "", gitError("git_invalid_url")
	}
	if u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh" {
		return "", "", gitError("git_invalid_url")
	}
	host, ok := canonicalHost(u.Host, u.Scheme)
	if !ok {
		return "", "", gitError("git_invalid_url")
	}
	if u.Scheme == "ssh" {
		username := "git"
		if u.User != nil {
			if _, password := u.User.Password(); password {
				return "", "", gitError("git_invalid_url")
			}
			username = u.User.Username()
		}
		if !validSSHUsername(username) {
			return "", "", gitError("git_invalid_credentials")
		}
		u.User = url.User(username)
		if remote.Token != "" {
			if _, err := ssh.ParsePrivateKey([]byte(strings.ReplaceAll(remote.Token, "\r\n", "\n"))); err != nil {
				var passphrase *ssh.PassphraseMissingError
				if errors.As(err, &passphrase) {
					return "", "", gitError("git_key_passphrase_required")
				}
				return "", "", gitError("git_invalid_private_key")
			}
		}
	} else if u.User != nil {
		return "", "", gitError("git_invalid_url")
	} else if strings.ContainsAny(remote.Token, "\r\n") {
		return "", "", gitError("git_invalid_credentials")
	}
	u.Host = host
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	address = u.String()
	if scpPath != "" {
		remotePath := strings.TrimPrefix(u.Path, "/")
		if strings.HasPrefix(scpPath, "/") {
			remotePath = u.Path
		}
		address = u.User.Username() + "@" + host + ":" + remotePath
		return address, strings.TrimSuffix(address, ".git"), nil
	}
	u.Path = strings.TrimSuffix(u.Path, ".git")
	return address, u.String(), nil
}

func validSSHUsername(username string) bool {
	if username == "" || strings.HasPrefix(username, "-") {
		return false
	}
	for _, c := range username {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
			return false
		}
	}
	return true
}

// The second result retains the original scp path so home-relative and
// absolute paths remain distinct when reconstructing the transport address.
func parseGitRemote(raw string) (*url.URL, string, error) {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		return u, "", err
	}
	colon := strings.Index(raw, ":")
	if end := strings.Index(raw, "]:"); end >= 0 {
		colon = end + 1
	}
	if colon < 1 || strings.ContainsAny(raw[:colon], "/\\") || colon+1 >= len(raw) || raw[colon+1] == ':' {
		return nil, "", gitError("git_invalid_url")
	}
	remotePath := raw[colon+1:]
	path := remotePath
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u, err := url.Parse("ssh://" + raw[:colon] + path)
	return u, remotePath, err
}

// Encoded Unicode and spaces have one unambiguous path meaning. Encoded ASCII
// operators (slash, dot, percent, backslash, query, fragment) and double
// encoding are refused instead of being normalized differently by Git/curl.
func unambiguousEscapes(escaped string) bool {
	for i := 0; i < len(escaped); i++ {
		if escaped[i] != '%' {
			continue
		}
		if i+2 >= len(escaped) {
			return false
		}
		hi, lo := hexDigit(escaped[i+1]), hexDigit(escaped[i+2])
		if hi < 0 || lo < 0 {
			return false
		}
		value := hi*16 + lo
		if value != 32 && value < 128 {
			return false
		}
		i += 2
	}
	return true
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	default:
		return -1
	}
}

func (r *Reader) remote(ctx context.Context, remote Remote) (string, error) {
	address, _, err := r.resolveRemote(ctx, remote)
	return address, err
}

func (r *Reader) resolveRemote(ctx context.Context, remote Remote) (string, string, error) {
	if err := contextError(ctx); err != nil {
		return "", "", err
	}
	address, _, err := r.ValidateRemote(remote)
	if err != nil {
		return "", "", err
	}
	u, _, _ := parseGitRemote(address)
	if u.Scheme == "ssh" {
		return address, "", nil
	}
	hostname := u.Hostname()
	var addresses []net.IPAddr
	if ip := net.ParseIP(hostname); ip != nil {
		addresses = []net.IPAddr{{IP: ip}}
	} else {
		addresses, err = r.lookupIP(ctx, hostname)
		if err != nil {
			if err := contextError(ctx); err != nil {
				return "", "", err
			}
			return "", "", gitError("git_network_failed")
		}
	}
	if len(addresses) == 0 {
		return "", "", gitError("git_network_failed")
	}
	if len(addresses) > 64 {
		return "", "", gitError("git_resource_limit")
	}
	ips := make([]string, 0, len(addresses))
	for _, address := range addresses {
		ip := address.IP
		if ip == nil {
			return "", "", gitError("git_network_failed")
		}
		literal := ip.String()
		if ip.To4() == nil {
			literal = "[" + literal + "]"
		}
		ips = append(ips, literal)
	}
	// Numeric URLs already fix the endpoint and never perform DNS. For hostnames
	// pass every validated address to curl's DNS cache, preserving the original
	// URL hostname for SNI, certificate verification and HTTP Host.
	if net.ParseIP(hostname) != nil {
		return address, "", nil
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	pin := net.JoinHostPort(hostname, port) + ":" + strings.Join(ips, ",")
	return address, pin, nil
}
