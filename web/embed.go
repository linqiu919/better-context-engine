// Package web is not a second frontend: it only exists to hold the console's
// build output so it can be compiled into the server binary. The actual
// frontend source lives in ui/; Vite writes its bundle to web/dist (outDir
// ../web/dist), which go:embed below picks up — go:embed cannot reference
// files outside the package directory, hence this container package.
package web

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed dist/*
var assets embed.FS

// Embedded files carry no modification time, so http.FileServer could never
// negotiate 304s — every visit re-downloaded the full ~1MB bundle, and nothing
// was gzipped. Instead the whole dist tree (~1MB) is held in memory with a
// pre-gzipped variant, served with negotiated Content-Encoding plus long-lived
// immutable caching for the hash-named /assets/* files.
type asset struct {
	raw, gz     []byte
	contentType string
}

func loadAssets() map[string]*asset {
	sub, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	out := map[string]*asset{}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		a := &asset{raw: raw, contentType: mime.TypeByExtension(path.Ext(p))}
		if a.contentType == "" {
			a.contentType = http.DetectContentType(raw)
		}
		switch path.Ext(p) {
		case ".js", ".css", ".html", ".svg", ".json", ".txt", ".map":
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			zw.Write(raw)
			zw.Close()
			if buf.Len() < len(raw) {
				a.gz = buf.Bytes()
			}
		}
		out[p] = a
		return nil
	})
	if err != nil {
		panic(err)
	}
	return out
}

func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		enc, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(enc), "gzip") {
			continue
		}
		if params == "" {
			return true
		}
		qZero := false
		for _, p := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f <= 0 {
					qZero = true
				}
			}
		}
		if !qZero {
			return true
		}
	}
	return false
}

func Handler() http.Handler {
	files := loadAssets()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(clean, "/api/") || clean == "/api" ||
			strings.HasPrefix(clean, "/batch-upload") ||
			strings.HasPrefix(clean, "/blobs/") ||
			strings.HasPrefix(clean, "/agents/") ||
			strings.HasPrefix(clean, "/prompt-enhancer") ||
			clean == "/health" {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(clean, "/")
		if p == "" {
			p = "index.html"
		}
		a, ok := files[p]
		if !ok {
			// Never serve index.html for missing hashed assets — a 200 HTML
			// response breaks script/CSS loaders and poisons caches.
			if strings.HasPrefix(p, "assets/") {
				http.NotFound(w, r)
				return
			}
			p = "index.html"
			a = files[p]
		}
		if a == nil {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", a.contentType)
		if strings.HasPrefix(p, "assets/") {
			// Vite emits content-hashed names; safe to cache forever.
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		body := a.raw
		if a.gz != nil {
			h.Set("Vary", "Accept-Encoding")
			if acceptsGzip(r.Header.Get("Accept-Encoding")) {
				h.Set("Content-Encoding", "gzip")
				body = a.gz
			}
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(body)
	})
}
