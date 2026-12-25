package main

import (
	"bytes"
	"compress/gzip"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func newStaticTestHandler() http.HandlerFunc {
	sub := fstest.MapFS{
		"index.html":               {Data: []byte("<html>real-index</html>")},
		"styles.css":               {Data: []byte("body{color:#000}" + strings.Repeat(" ", 2000))},
		"app.js":                   {Data: []byte("console.log('app');" + strings.Repeat("\n", 1500))},
		"features.js":              {Data: []byte("console.log('features');")},
		"sw.js":                    {Data: []byte("self.addEventListener('fetch',()=>{});")},
		"manifest.webmanifest":     {Data: []byte(`{"name":"QQTV"}`)},
		"vendor/hls-1.6.13.min.js": {Data: []byte("window.Hls=function(){};")},
		"favicon.ico":              {Data: []byte("fakeicon")},
		"icons/icon-192.png":       {Data: []byte("\x89PNG\r\n\x1a\nfake")},
	}
	return staticHandler(sub, []byte("<!doctype html><html>shell-index</html>"))
}

func staticRequest(method, target, acceptEncoding string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	if acceptEncoding != "" {
		r.Header.Set("Accept-Encoding", acceptEncoding)
	}
	return r
}

func TestStaticIndexAndRouteShellNoCache(t *testing.T) {
	h := newStaticTestHandler()
	for _, path := range []string{"/", "/admin", "/admin/", "/index.html"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, staticRequest(http.MethodGet, path, "gzip"))
		if w.Code != 200 {
			t.Fatalf("%s status = %d", path, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s cache = %q", path, w.Header().Get("Cache-Control"))
		}
		if !strings.Contains(w.Body.String(), "shell-index") {
			t.Fatalf("%s did not serve SPA shell: %s", path, w.Body.String())
		}
		if strings.Contains(w.Header().Get("Content-Type"), "gzip") || w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s unexpectedly compressed HTML", path)
		}
	}
}

func TestStaticAssetsGzipETagAndImmutableCaching(t *testing.T) {
	h := newStaticTestHandler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/app.js?v=83", "br, gzip;q=0.8"))
	if w.Code != 200 {
		t.Fatalf("app.js status = %d", w.Code)
	}
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip, got %q", w.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Accept-Encoding") {
		t.Fatalf("Vary missing Accept-Encoding: %v", w.Header().Values("Vary"))
	}
	if w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("cache-control = %q", w.Header().Get("Cache-Control"))
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("content-type = %q", ct)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	if w.Body.Len() >= 1500 {
		t.Fatalf("response was not compressed: %d bytes", w.Body.Len())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "console.log('app');") {
		t.Fatalf("gzip payload mismatch: %q", raw[:30])
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/app.js?v=83", ""))
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatal("identity request must not receive gzip")
	}
	if !strings.HasPrefix(w.Body.String(), "console.log('app');") || w.Body.Len() < 1500 {
		t.Fatal("identity response did not serve raw file")
	}

	req := staticRequest(http.MethodGet, "/app.js?v=83", "gzip")
	req.Header.Set("If-None-Match", `W/`+etag)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Fatal("304 response must not include a body")
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/app.js?v=83", "gzip;q=0"))
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatal("gzip;q=0 must disable compression")
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodHead, "/app.js?v=83", "gzip"))
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("HEAD response code=%d body=%d encoding=%q", w.Code, w.Body.Len(), w.Header().Get("Content-Encoding"))
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodPost, "/app.js?v=83", ""))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") == "" {
		t.Fatalf("POST asset status=%d allow=%q", w.Code, w.Header().Get("Allow"))
	}
}

func TestStaticServiceWorkerAndManifestCaching(t *testing.T) {
	h := newStaticTestHandler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/sw.js", "gzip"))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw.js code=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("sw.js content-type=%q", w.Header().Get("Content-Type"))
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/manifest.webmanifest?v=83", ""))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("manifest code=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w.Header().Get("Content-Type") != "application/manifest+json; charset=utf-8" {
		t.Fatalf("manifest content-type=%q", w.Header().Get("Content-Type"))
	}
}

func TestStaticBlocksDirectoryListingAndUnknownPaths(t *testing.T) {
	h := newStaticTestHandler()
	for _, path := range []string{"/vendor/", "/vendor", "/icons/", "/icons", "/api/nope", "/g/tok/x", "/does-not-exist"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, staticRequest(http.MethodGet, path, ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d body=%s", path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "hls-1.6.13") || strings.Contains(w.Body.String(), "icon-192") {
			t.Fatalf("%s leaked directory listing: %s", path, w.Body.String())
		}
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/vendor/hls-1.6.13.min.js", ""))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("vendor asset code=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/icons/icon-192.png?v=83", ""))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("versioned icon code=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("icon content-type=%q", w.Header().Get("Content-Type"))
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, staticRequest(http.MethodGet, "/favicon.ico?v=83", ""))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("favicon code=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "icon") {
		t.Fatalf("favicon content-type=%q", ct)
	}
}

func TestIconAssetsAreNotBlank(t *testing.T) {
	cases := []struct {
		path string
		size int
	}{
		{"web/icons/icon-32.png", 32},
		{"web/icons/icon-180.png", 180},
		{"web/icons/icon-192.png", 192},
		{"web/icons/icon-512.png", 512},
		{"web/icons/icon-maskable-192.png", 192},
		{"web/icons/icon-maskable-512.png", 512},
	}
	for _, c := range cases {
		b, err := fs.ReadFile(webFS, c.path)
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s decode: %v", c.path, err)
		}
		bd := img.Bounds()
		if bd.Dx() != c.size || bd.Dy() != c.size {
			t.Fatalf("%s size = %dx%d", c.path, bd.Dx(), bd.Dy())
		}
		r, g, bl, _ := img.At(c.size*15/100, c.size*15/100).RGBA()
		if bl <= r || bl <= 0x8000 {
			t.Fatalf("%s background is not blue: rgb=%d,%d,%d", c.path, r>>8, g>>8, bl>>8)
		}
		r, g, bl, _ = img.At(c.size/2, c.size/2).RGBA()
		if r < 0xD000 || g < 0xD000 || bl < 0xD000 {
			t.Fatalf("%s play mark is not white: rgb=%d,%d,%d", c.path, r>>8, g>>8, bl>>8)
		}
	}
	ico, err := fs.ReadFile(webFS, "web/favicon.ico")
	if err != nil || len(ico) < 100 || ico[0] != 0 || ico[1] != 0 || ico[2] != 1 || ico[3] != 0 {
		t.Fatalf("invalid favicon.ico: len=%d err=%v", len(ico), err)
	}
}
