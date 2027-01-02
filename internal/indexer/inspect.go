package indexer

import (
	"context"
	"sort"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/store"
)

const (
	inspectMaxDirs      = 12
	inspectMaxPatterns  = 8
	inspectLargeDataMin = 256 * 1024 // 256 KB threshold for non-code data dumps
)

var inspectLockfiles = map[string]bool{
	"package-lock.json": true,
	"pnpm-lock.yaml":    true,
	"yarn.lock":         true,
	"bun.lock":          true,
	"bun.lockb":         true,
	"cargo.lock":        true,
	"composer.lock":     true,
	"poetry.lock":       true,
}

var inspectGeneratedDirs = map[string]bool{
	"dist":          true,
	"build":         true,
	"out":           true,
	"generated":     true,
	"__generated__": true,
	"vendor":        true,
	"node_modules":  true,
	".next":         true,
	".nuxt":         true,
	"coverage":      true,
	"target":        true,
}

var inspectMinifiedSuffixes = []string{
	".min.js",
	".min.css",
	".bundle.js",
	".js.map",
	".css.map",
}

var inspectDataExts = []string{
	".sql",
	".csv",
	".json",
	".xml",
	".log",
	".svg",
}

type ProjectDirStat struct {
	Path      string `json:"path"`
	FileCount int    `json:"file_count"`
	SizeBytes int64  `json:"size_bytes"`
	Noisy     bool   `json:"noisy,omitempty"`
	Note      string `json:"note,omitempty"`
}

type ProjectFileStat struct {
	Path          string `json:"path"`
	SizeBytes     int64  `json:"size_bytes"`
	ChunkCount    int    `json:"chunk_count"`
	EmbeddedCount int    `json:"embedded_count"`
	Noisy         bool   `json:"noisy,omitempty"`
	NoiseReason   string `json:"noise_reason,omitempty"`
}

// ProjectLanguage is what a snapshot holds of one language.
type ProjectLanguage struct {
	Name      string `json:"name"`
	FileCount int    `json:"file_count"`
	SizeBytes int64  `json:"size_bytes"`
}

type ProjectInspect struct {
	SnapshotID      string            `json:"snapshot_id"`
	ModelID         string            `json:"model_id"`
	FileCount       int               `json:"file_count"`
	StorageBytes    int64             `json:"storage_bytes"`
	ChunkCount      int               `json:"chunk_count"`
	EmbeddedCount   int               `json:"embedded_count"`
	NoisyFiles      int               `json:"noisy_files"`
	NoisyBytes      int64             `json:"noisy_bytes"`
	UnembeddedCount int               `json:"unembedded_count"`
	IgnorePatterns  []string          `json:"ignore_patterns,omitempty"`
	Directories     []ProjectDirStat  `json:"directories"`
	Languages       []ProjectLanguage `json:"languages"`
	Files           []ProjectFileStat `json:"files"`
}

// BCEProjectByName resolves one of the caller's archived BCE project rows by
// (name, branch).
func (s *Service) BCEProjectByName(ctx context.Context, userID, name, branch string) (domain.BCEProject, error) {
	projects, err := s.store.ListBCEProjects(ctx, userID, s.embeddingConfig(ctx).Model)
	if err != nil {
		return domain.BCEProject{}, err
	}
	for _, p := range projects {
		if p.Name == name && p.Branch == branch {
			return p, nil
		}
	}
	return domain.BCEProject{}, store.ErrNotFound
}

// InspectSnapshot summarizes a snapshot's indexed files, directory storage
// breakdown, embedding coverage and likely noisy/generated paths without
// decrypting blob contents.
func (s *Service) InspectSnapshot(ctx context.Context, snapshotID string) (ProjectInspect, error) {
	modelID := s.embeddingConfig(ctx).Model
	rawFiles, err := s.store.SnapshotFiles(ctx, snapshotID, modelID)
	if err != nil {
		return ProjectInspect{}, err
	}
	return buildProjectInspect(snapshotID, modelID, rawFiles), nil
}

func buildProjectInspect(snapshotID, modelID string, rawFiles []domain.SnapshotFileInfo) ProjectInspect {
	res := ProjectInspect{
		SnapshotID:  snapshotID,
		ModelID:     modelID,
		FileCount:   len(rawFiles),
		Directories: []ProjectDirStat{},
		Languages:   []ProjectLanguage{},
		Files:       make([]ProjectFileStat, 0, len(rawFiles)),
	}

	type dirAcc struct {
		path        string
		files       int
		bytes       int64
		noisyBytes  int64
		reasonBytes map[string]int64
	}
	dirs := map[string]*dirAcc{}
	patternBytes := map[string]int64{}
	languages := map[string]ProjectLanguage{}

	for _, f := range rawFiles {
		norm := normalizeInspectPath(f.Path)
		reason, pattern := classifyNoisyFile(norm, f.SizeBytes)
		noisy := reason != ""

		res.StorageBytes += f.SizeBytes
		res.ChunkCount += f.ChunkCount
		res.EmbeddedCount += f.EmbeddedCount
		if missing := f.ChunkCount - f.EmbeddedCount; missing > 0 {
			res.UnembeddedCount += missing
		}
		if noisy {
			res.NoisyFiles++
			res.NoisyBytes += f.SizeBytes
			if pattern != "" {
				patternBytes[pattern] += f.SizeBytes
			}
		}

		res.Files = append(res.Files, ProjectFileStat{
			Path:          norm,
			SizeBytes:     f.SizeBytes,
			ChunkCount:    f.ChunkCount,
			EmbeddedCount: f.EmbeddedCount,
			Noisy:         noisy,
			NoiseReason:   reason,
		})

		lang := languages[language(norm)]
		lang.FileCount++
		lang.SizeBytes += f.SizeBytes
		languages[language(norm)] = lang

		dk := topDirKey(norm)
		acc := dirs[dk]
		if acc == nil {
			acc = &dirAcc{path: dk, reasonBytes: map[string]int64{}}
			dirs[dk] = acc
		}
		acc.files++
		acc.bytes += f.SizeBytes
		if noisy {
			acc.noisyBytes += f.SizeBytes
			acc.reasonBytes[reason] += f.SizeBytes
		}
	}

	dirList := make([]ProjectDirStat, 0, len(dirs))
	for _, acc := range dirs {
		st := ProjectDirStat{
			Path:      acc.path,
			FileCount: acc.files,
			SizeBytes: acc.bytes,
		}
		if acc.noisyBytes > 0 && acc.noisyBytes*2 >= acc.bytes {
			st.Noisy = true
			var bestReason string
			var bestBytes int64
			for r, b := range acc.reasonBytes {
				if b > bestBytes || (b == bestBytes && r < bestReason) {
					bestReason, bestBytes = r, b
				}
			}
			st.Note = bestReason
		}
		dirList = append(dirList, st)
	}
	sort.Slice(dirList, func(i, j int) bool {
		if dirList[i].SizeBytes != dirList[j].SizeBytes {
			return dirList[i].SizeBytes > dirList[j].SizeBytes
		}
		return dirList[i].Path < dirList[j].Path
	})
	if len(dirList) > inspectMaxDirs {
		dirList = dirList[:inspectMaxDirs]
	}
	res.Directories = dirList
	for name, lang := range languages {
		lang.Name = name
		res.Languages = append(res.Languages, lang)
	}
	sort.Slice(res.Languages, func(i, j int) bool {
		a, b := res.Languages[i], res.Languages[j]
		return a.SizeBytes > b.SizeBytes || a.SizeBytes == b.SizeBytes && a.Name < b.Name
	})

	if len(patternBytes) > 0 {
		type patScore struct {
			pattern string
			bytes   int64
		}
		pats := make([]patScore, 0, len(patternBytes))
		for p, b := range patternBytes {
			pats = append(pats, patScore{pattern: p, bytes: b})
		}
		sort.Slice(pats, func(i, j int) bool {
			if pats[i].bytes != pats[j].bytes {
				return pats[i].bytes > pats[j].bytes
			}
			return pats[i].pattern < pats[j].pattern
		})
		if len(pats) > inspectMaxPatterns {
			pats = pats[:inspectMaxPatterns]
		}
		res.IgnorePatterns = make([]string, len(pats))
		for i, p := range pats {
			res.IgnorePatterns[i] = p.pattern
		}
	}

	return res
}

func normalizeInspectPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	return strings.TrimPrefix(p, "/")
}

func topDirKey(norm string) string {
	parts := strings.Split(norm, "/")
	if len(parts) <= 1 {
		return "./"
	}
	if len(parts) == 2 {
		return parts[0] + "/"
	}
	return parts[0] + "/" + parts[1] + "/"
}

func classifyNoisyFile(norm string, sizeBytes int64) (reason, pattern string) {
	parts := strings.Split(norm, "/")
	base := parts[len(parts)-1]
	lowerBase := strings.ToLower(base)

	// 1. Common generated/build/dependency directory segments.
	for i := 0; i < len(parts)-1; i++ {
		seg := strings.ToLower(parts[i])
		if inspectGeneratedDirs[seg] {
			return "generated", strings.Join(parts[:i+1], "/") + "/**"
		}
	}

	// 2. Package lockfiles.
	if inspectLockfiles[lowerBase] {
		return "lockfile", base
	}

	// 3. Minified bundles and source maps.
	for _, suf := range inspectMinifiedSuffixes {
		if strings.HasSuffix(lowerBase, suf) {
			return "minified", "**/*" + suf
		}
	}

	// 4. Oversized non-code data dumps / fixtures.
	if sizeBytes >= inspectLargeDataMin {
		for _, ext := range inspectDataExts {
			if strings.HasSuffix(lowerBase, ext) {
				if len(parts) > 1 {
					return "large_data", strings.Join(parts[:len(parts)-1], "/") + "/*" + ext
				}
				return "large_data", "*" + ext
			}
		}
	}

	return "", ""
}
