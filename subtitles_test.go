package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newSubtitleTestApp(t *testing.T) *App {
	t.Helper()
	a := newSecurityTestApp(t)
	a.db.mu.Lock()
	a.db.data.Titles["title-one"] = &Title{ID: "title-one", Title: "One"}
	a.db.data.Titles["title-two"] = &Title{ID: "title-two", Title: "Two"}
	a.db.mu.Unlock()
	return a
}

func subtitleTestUpload(t *testing.T, size int, extra int) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("titleId", "title-one"); err != nil {
		t.Fatal(err)
	}
	if extra > 0 {
		if err := mw.WriteField("extra", strings.Repeat("x", extra)); err != nil {
			t.Fatal(err)
		}
	}
	file, err := mw.CreateFormFile("file", "test.srt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(file, strings.NewReader(strings.Repeat("s", size))); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/subtitles", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func TestSubtitlesUploadSizeLimits(t *testing.T) {
	for _, tc := range []struct {
		name                string
		size, extra, status int
	}{
		{"small", 32, 0, 200},
		{"exact-file-limit", maxSubtitleBytes, 0, 200},
		{"file-limit-plus-one", maxSubtitleBytes + 1, 0, 413},
		{"request-limit", 32, maxSubtitleRequest, 413},
		{"large-file", maxSubtitleRequest + 1, 0, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newSubtitleTestApp(t)
			w := httptest.NewRecorder()
			a.handleSubtitles(w, subtitleTestUpload(t, tc.size, tc.extra))
			if w.Code != tc.status {
				t.Fatalf("upload status = %d, want %d", w.Code, tc.status)
			}
			list := a.db.SubtitlesFor("title-one")
			if tc.status == 200 {
				if len(list) != 1 || list[0].Size != tc.size {
					t.Fatal("upload was truncated or record missing")
				}
				info, err := os.Stat(filepath.Join(a.subtitlesDir(), list[0].File))
				if err != nil || info.Size() != int64(tc.size) {
					t.Fatal("saved subtitle size mismatch")
				}
			} else {
				if len(list) != 0 {
					t.Fatal("oversize upload created a record")
				}
				entries, err := os.ReadDir(a.subtitlesDir())
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatal("oversize upload created a file")
				}
			}
		})
	}
}

func TestSubtitlesChunkedBodyLimitIncludesEpilogue(t *testing.T) {
	for _, epilogue := range []bool{false, true} {
		a := newSubtitleTestApp(t)
		r := subtitleTestUpload(t, 32, maxSubtitleRequest)
		if epilogue {
			r = subtitleTestUpload(t, 32, 0)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), strings.NewReader(strings.Repeat("x", maxSubtitleRequest))))
		}
		r.ContentLength = -1
		w := httptest.NewRecorder()
		a.handleSubtitles(w, r)
		if w.Code != 413 {
			t.Fatalf("chunked oversize body status = %d", w.Code)
		}
		if len(a.db.SubtitlesFor("title-one")) != 0 {
			t.Fatal("chunked oversize body created a subtitle")
		}
	}
}

func TestSubtitlesDeleteWrongTitleKeepsFile(t *testing.T) {
	a := newSubtitleTestApp(t)
	w := httptest.NewRecorder()
	a.handleSubtitles(w, subtitleTestUpload(t, 32, 0))
	if w.Code != 200 {
		t.Fatalf("upload status = %d", w.Code)
	}
	rec := a.db.SubtitlesFor("title-one")[0]
	path := filepath.Join(a.subtitlesDir(), rec.File)
	w = httptest.NewRecorder()
	a.handleSubtitles(w, httptest.NewRequest(http.MethodDelete, "/api/subtitles?titleId=title-two&id="+rec.ID, nil))
	if w.Code != 404 {
		t.Fatalf("wrong title delete status = %d", w.Code)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("wrong title deletion removed file")
	}
	if len(a.db.SubtitlesFor("title-one")) != 1 {
		t.Fatal("wrong title deletion removed record")
	}
	w = httptest.NewRecorder()
	a.handleSubtitles(w, httptest.NewRequest(http.MethodDelete, "/api/subtitles?titleId=title-one&id="+rec.ID, nil))
	if w.Code != 200 {
		t.Fatalf("correct title delete status = %d", w.Code)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("correct deletion kept file")
	}
	if len(a.db.SubtitlesFor("title-one")) != 0 {
		t.Fatal("correct deletion kept record")
	}
}

func TestSubtitlesPersistenceFailureReturns500(t *testing.T) {
	for _, action := range []string{"upload", "external", "delete"} {
		t.Run(action, func(t *testing.T) {
			a := newSubtitleTestApp(t)
			var filePath, id string
			if action == "delete" {
				w := httptest.NewRecorder()
				a.handleSubtitles(w, subtitleTestUpload(t, 32, 0))
				if w.Code != 200 {
					t.Fatalf("upload status = %d", w.Code)
				}
				rec := a.db.SubtitlesFor("title-one")[0]
				id, filePath = rec.ID, filepath.Join(a.subtitlesDir(), rec.File)
			}
			// user.json is now a directory, so atomic persistence cannot replace it.
			if err := os.MkdirAll(a.db.dataDir, 0755); err != nil {
				t.Fatal(err)
			}
			userPath := filepath.Join(a.db.dataDir, "user.json")
			if err := os.Remove(userPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.Mkdir(userPath, 0755); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			switch action {
			case "upload":
				a.handleSubtitles(w, subtitleTestUpload(t, 32, 0))
			case "external":
				a.handleSubtitles(w, securityTestRequest(http.MethodPost, "/api/subtitles", `{"titleId":"title-one","url":"https://example.com/sub.srt"}`, ""))
			case "delete":
				a.handleSubtitles(w, httptest.NewRequest(http.MethodDelete, "/api/subtitles?titleId=title-one&id="+id, nil))
			}
			if w.Code != 500 {
				t.Fatalf("persistence failure status = %d", w.Code)
			}
			if strings.Contains(w.Body.String(), `"ok":true`) {
				t.Fatal("failed persistence reported success")
			}
			if action == "delete" {
				if _, err := os.Stat(filePath); err != nil {
					t.Fatal("failed record persistence deleted subtitle file")
				}
			}
		})
	}
}
