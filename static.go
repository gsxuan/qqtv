package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type staticAsset struct {
	raw, gz      []byte
	contentType  string
	etag, gzETag string
	cacheControl string
}

func compressStatic(b []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		return nil
	}
	if err := zw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}

func staticETag(b []byte, suffix string) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + suffix + `"`
}

func buildStaticAssets(sub fs.FS) map[string]staticAsset {
	specs := []struct {
		name, contentType string
		immutable         bool
	}{
		{"styles.css", "text/css; charset=utf-8", true},
		{"app.js", "text/javascript; charset=utf-8", true},
		{"features.js", "text/javascript; charset=utf-8", true},
		{"vendor/hls-1.6.13.min.js", "text/javascript; charset=utf-8", true},
		{"manifest.webmanifest", "application/manifest+json; charset=utf-8", true},
		{"sw.js", "text/javascript; charset=utf-8", false},
	}
	assets := make(map[string]staticAsset, len(specs))
	for _, spec := range specs {
		b, err := fs.ReadFile(sub, spec.name)
		if err != nil {
			continue
		}
		cc := "no-cache"
		if spec.immutable {
			cc = "public, max-age=31536000, immutable"
		}
		assets[spec.name] = staticAsset{
			raw: b, gz: compressStatic(b), contentType: spec.contentType,
			etag: staticETag(b, ""), gzETag: staticETag(b, "-gzip"), cacheControl: cc,
		}
	}
	return assets
}

func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		reject := false
		for _, kv := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
				continue
			}
			q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || q <= 0 {
				reject = true
			}
		}
		return !reject
	}
	return false
}

func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || p == etag || strings.TrimPrefix(p, "W/") == etag {
			return true
		}
	}
	return false
}

func (a staticAsset) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, etag := a.raw, a.etag
	w.Header().Set("Cache-Control", a.cacheControl)
	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("Vary", "Accept-Encoding")
	if len(a.gz) > 0 && acceptsGzip(r.Header.Get("Accept-Encoding")) {
		data, etag = a.gz, a.gzETag
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("ETag", etag)
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func staticHandler(sub fs.FS, indexHTML []byte) http.HandlerFunc {
	assets := buildStaticAssets(sub)
	fileServer := http.FileServer(http.FS(sub))
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/g/") {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" || p == "admin" || p == "admin/" || p == "index.html" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(indexHTML)
			}
			return
		}
		if asset, ok := assets[p]; ok {
			asset.serve(w, r)
			return
		}
		info, err := fs.Stat(sub, p)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("v") != "" || strings.HasPrefix(p, "vendor/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		switch {
		case strings.HasSuffix(p, ".webmanifest"):
			w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
		case strings.HasSuffix(p, ".js"):
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		fileServer.ServeHTTP(w, r)
	}
}
