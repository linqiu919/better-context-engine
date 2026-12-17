package indexer

import (
	"fmt"
	"slices"
	"strings"
)

// MaxExcludePaths bounds the exclude_paths filter list on a single search.
const MaxExcludePaths = 100

// SearchFilter narrows retrieval to a logical path prefix and/or excludes
// specific logical files or directory subtrees. A zero value is inactive and
// preserves the exact unfiltered pipeline behavior.
type SearchFilter struct {
	PathPrefix   string
	ExcludePaths []string
}

// Active reports whether any filter constraint is set.
func (f SearchFilter) Active() bool {
	return f.PathPrefix != "" || len(f.ExcludePaths) > 0
}

// CacheKey returns a deterministic cache-key fragment for the filter, or empty
// when no filter is active.
func (f SearchFilter) CacheKey() string {
	if !f.Active() {
		return ""
	}
	if len(f.ExcludePaths) == 0 {
		return "p:" + f.PathPrefix
	}
	return "p:" + f.PathPrefix + "|x:" + strings.Join(f.ExcludePaths, ",")
}

// NormalizeSearchFilter validates and normalizes optional path_prefix and
// exclude_paths inputs: backslashes become slashes, leading "./" and
// leading/trailing slashes are stripped, any ".." path segment is rejected,
// and exclude_paths are deduplicated and sorted.
func NormalizeSearchFilter(pathPrefix string, excludePaths []string) (SearchFilter, error) {
	if len(excludePaths) > MaxExcludePaths {
		return SearchFilter{}, fmt.Errorf("exclude_paths cannot exceed %d entries", MaxExcludePaths)
	}
	prefix, err := normalizeFilterPath(pathPrefix)
	if err != nil {
		return SearchFilter{}, fmt.Errorf("invalid path_prefix: %w", err)
	}
	var excludes []string
	if len(excludePaths) > 0 {
		seen := make(map[string]bool, len(excludePaths))
		excludes = make([]string, 0, len(excludePaths))
		for _, raw := range excludePaths {
			p, err := normalizeFilterPath(raw)
			if err != nil {
				return SearchFilter{}, fmt.Errorf("invalid exclude_paths entry %q: %w", raw, err)
			}
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			excludes = append(excludes, p)
		}
		slices.Sort(excludes)
	}
	return SearchFilter{PathPrefix: prefix, ExcludePaths: excludes}, nil
}

func normalizeFilterPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	p = strings.ReplaceAll(p, "\\", "/")
	parts := strings.Split(p, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("path must not contain '..'")
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/"), nil
}

func normalizeLogicalPath(raw string) string {
	p := strings.ReplaceAll(logicalPath(raw), "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.TrimLeft(p, "/")
	return strings.TrimRight(p, "/")
}

func pathMatchesRule(path, rule string) bool {
	return path == rule || strings.HasPrefix(path, rule+"/")
}

// Matches reports whether a raw (possibly pseudo) blob path satisfies the
// filter. An inactive filter matches everything.
func (f SearchFilter) Matches(rawPath string) bool {
	if !f.Active() {
		return true
	}
	p := normalizeLogicalPath(rawPath)
	if f.PathPrefix != "" && !pathMatchesRule(p, f.PathPrefix) {
		return false
	}
	for _, ex := range f.ExcludePaths {
		if pathMatchesRule(p, ex) {
			return false
		}
	}
	return true
}
