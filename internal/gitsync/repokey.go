package gitsync

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// RepoKey fingerprints a repository by its remote address, so that every
// member's workspace of one repository is recognized whatever address it was
// cloned from. bce-tool-rs computes the same key and sends only that; keep both
// in step. name is the address without what differs between clones: "host/path"
// in lower case, no protocol, user, port or ".git".
func RepoKey(remote string) (key, name string, ok bool) {
	remote = strings.TrimSpace(remote)
	var host, path string
	if scheme, rest, found := strings.Cut(remote, "://"); found {
		if strings.EqualFold(scheme, "file") {
			return "", "", false
		}
		host, path, _ = strings.Cut(rest, "/")
		host = host[strings.LastIndexByte(host, '@')+1:]
		if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") {
			host = host[:i]
		}
	} else {
		// The short form of ssh: [user@]host:path.
		if host, path, found = strings.Cut(remote, ":"); !found || strings.ContainsAny(host, `/\`) {
			return "", "", false
		}
		host = host[strings.LastIndexByte(host, '@')+1:]
	}
	path = strings.TrimSuffix(strings.Trim(asciiLower(path), "/"), ".git")
	path = strings.TrimRight(path, "/")
	// A one-letter host is a Windows drive.
	if len(host) < 2 || path == "" {
		return "", "", false
	}
	name = asciiLower(host) + "/" + path
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:]), name, true
}

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, s)
}
