package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func addPlaylistTestTitles(db *DB) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.data.Titles["t1"] = &Title{ID: "t1", Title: "第一部", Year: 2020, Poster: "https://img.test/1.jpg", Rating: 8.5}
	db.data.Titles["t2"] = &Title{ID: "t2", Title: "第二部", Year: 2024}
}

func TestPlaylistCRUDLimitsAndPersistence(t *testing.T) {
	db := newTestDB(t)
	addPlaylistTestTitles(db)
	p, err := db.CreatePlaylist("dev-a", " 周末片单 ", " 两部电影 ")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.Name != "周末片单" || p.Description != "两部电影" || p.Items == nil || len(p.Items) != 0 {
		t.Fatalf("unexpected created playlist: %+v", p)
	}
	if _, err := db.CreatePlaylist("dev-a", "周末片单", ""); err == nil {
		t.Fatal("duplicate playlist name accepted")
	}
	if _, err := db.CreatePlaylist("dev-a", strings.Repeat("长", maxPlaylistNameRunes+1), ""); err == nil {
		t.Fatal("overlong playlist name accepted")
	}
	if _, err := db.CreatePlaylist("dev-a", "bad\x00name", ""); err == nil {
		t.Fatal("control character accepted")
	}
	if _, err := db.CreatePlaylist("dev-b", "周末片单", ""); err != nil {
		t.Fatalf("other device should have its own names: %v", err)
	}

	added, err := db.AddPlaylistItem("dev-a", p.ID, "t1")
	if err != nil || !added {
		t.Fatalf("add t1: added=%v err=%v", added, err)
	}
	added, err = db.AddPlaylistItem("dev-a", p.ID, "t1")
	if err != nil || added {
		t.Fatalf("duplicate add should be idempotent: added=%v err=%v", added, err)
	}
	if _, err := db.AddPlaylistItem("dev-a", p.ID, "missing"); !errors.Is(err, errPlaylistTitleNotFound) {
		t.Fatalf("missing title err = %v", err)
	}
	if _, err := db.AddPlaylistItem("dev-a", "missing-playlist", "t1"); !errors.Is(err, errPlaylistNotFound) {
		t.Fatalf("missing playlist err = %v", err)
	}
	if added, err := db.AddPlaylistItem("dev-a", p.ID, "t2"); err != nil || !added {
		t.Fatalf("add t2: added=%v err=%v", added, err)
	}
	if _, err := db.AddPlaylistItem("dev-a", p.ID, strings.Repeat("x", maxPlaylistTitleID+1)); err == nil {
		t.Fatal("overlong titleId accepted")
	}

	got := db.PlaylistsFor("dev-a")
	if len(got) != 1 || len(got[0].Items) != 2 || got[0].Items[0].TitleID != "t1" || got[0].Items[1].TitleID != "t2" {
		t.Fatalf("stored playlists = %+v", got)
	}
	got[0].Name = "mutated"
	got[0].Items[0].TitleID = "mutated"
	if again := db.PlaylistsFor("dev-a"); again[0].Name != "周末片单" || again[0].Items[0].TitleID != "t1" {
		t.Fatal("PlaylistsFor exposed mutable state")
	}
	if other := db.PlaylistsFor("dev-b"); len(other) != 1 || len(other[0].Items) != 0 {
		t.Fatalf("other device changed: %+v", other)
	}

	updated, err := db.UpdatePlaylist("dev-a", p.ID, "周末片单 2", "")
	if err != nil || updated.Name != "周末片单 2" || updated.Description != "" || len(updated.Items) != 2 {
		t.Fatalf("update = %+v, err=%v", updated, err)
	}
	if _, err := db.UpdatePlaylist("dev-a", p.ID, "周末片单", ""); err != nil {
		t.Fatalf("rename back failed: %v", err)
	}
	if _, err := db.UpdatePlaylist("dev-a", "missing", "x", ""); !errors.Is(err, errPlaylistNotFound) {
		t.Fatalf("update missing err = %v", err)
	}
	other, err := db.CreatePlaylist("dev-a", "另一个", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdatePlaylist("dev-a", other.ID, "周末片单", ""); err == nil {
		t.Fatal("rename to duplicate name accepted")
	}
	removed, err := db.RemovePlaylistItem("dev-a", p.ID, "t1")
	if err != nil || !removed {
		t.Fatalf("remove item: removed=%v err=%v", removed, err)
	}
	removed, err = db.RemovePlaylistItem("dev-a", p.ID, "t1")
	if err != nil || removed {
		t.Fatalf("second remove should be idempotent: removed=%v err=%v", removed, err)
	}
	if _, err := db.RemovePlaylistItem("dev-a", "missing", "t1"); !errors.Is(err, errPlaylistNotFound) {
		t.Fatalf("remove from missing playlist err = %v", err)
	}
	if db.DeletePlaylist("dev-b", p.ID) {
		t.Fatal("delete crossed device boundary")
	}
	if db.DeletePlaylist("dev-a", "missing") {
		t.Fatal("deleted missing playlist")
	}
	if err := db.FlushPersistence(); err != nil {
		t.Fatal(err)
	}
	files, err := db.SnapshotFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateBackupJSON("data/user.json", files["data/user.json"]); err != nil {
		t.Fatalf("backup validation rejected playlists: %v", err)
	}
	var shard userShard
	if err := json.Unmarshal(files["data/user.json"], &shard); err != nil {
		t.Fatal(err)
	}
	if len(shard.Playlists["dev-a"]) != 2 || shard.Playlists["dev-a"][0].Name != "另一个" || len(shard.Playlists["dev-a"][1].Items) != 1 {
		t.Fatalf("snapshot lost playlists: %+v", shard.Playlists)
	}
	reopened, err := OpenDB(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restored := reopened.PlaylistsFor("dev-a")
	if len(restored) != 2 || restored[0].Name != "另一个" || len(restored[1].Items) != 1 || restored[1].Items[0].TitleID != "t2" {
		t.Fatalf("reopen lost playlists: %+v", restored)
	}
	if !db.DeletePlaylist("dev-a", p.ID) {
		t.Fatal("delete playlist failed")
	}
	if got := db.PlaylistsFor("dev-a"); len(got) != 1 {
		t.Fatalf("playlist not deleted: %+v", got)
	}
}

func TestPlaylistCapsAndLegacyShard(t *testing.T) {
	dir := t.TempDir()
	raw := `{"favorites":{"old":[{"titleId":"t1","at":"2024-01-02T03:04:05Z"}]}}`
	if err := atomicWrite(filepath.Join(dir, "data", "user.json"), []byte(raw)); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if db.data.Playlists == nil {
		t.Fatal("legacy shard left nil playlists map")
	}
	if len(db.FavoritesFor("old")) != 1 {
		t.Fatal("legacy favorites changed")
	}
	addPlaylistTestTitles(db)
	for i := 0; i < maxPlaylistsPerDevice; i++ {
		if _, err := db.CreatePlaylist("cap", "片单"+string(rune('A'+i%26))+string(rune('a'+i/26)), ""); err != nil {
			t.Fatalf("playlist %d: %v", i, err)
		}
	}
	if _, err := db.CreatePlaylist("cap", "超出上限", ""); err == nil {
		t.Fatal("playlist cap not enforced")
	}
	if _, _, _, err := db.ImportPlaylist("cap", "导入", "", []string{"t1"}); err == nil {
		t.Fatal("import ignored playlist cap")
	}
	if _, err := db.CreatePlaylist("other", "空间", ""); err != nil {
		t.Fatalf("cap leaked across devices: %v", err)
	}
	p, err := db.CreatePlaylist("items", "列表", "")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, maxPlaylistItems)
	for i := range ids {
		ids[i] = "t" + strings.Repeat("x", i+1)
	}
	db.mu.Lock()
	for _, id := range ids {
		db.data.Titles[id] = &Title{ID: id, Title: id}
	}
	db.mu.Unlock()
	for i, id := range ids {
		if added, err := db.AddPlaylistItem("items", p.ID, id); err != nil || !added {
			t.Fatalf("item %d: added=%v err=%v", i, added, err)
		}
	}
	db.mu.Lock()
	db.data.Titles["overflow"] = &Title{ID: "overflow", Title: "overflow"}
	db.mu.Unlock()
	if _, err := db.AddPlaylistItem("items", p.ID, "overflow"); err == nil {
		t.Fatal("playlist item cap not enforced")
	}
	if len(db.PlaylistsFor("items")[0].Items) != maxPlaylistItems {
		t.Fatal("item cap evicted an existing entry")
	}
}

func TestPlaylistImportAndHydrationHandlers(t *testing.T) {
	a := &App{db: newTestDB(t)}
	addPlaylistTestTitles(a.db)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/playlists", a.handlePlaylists)
	mux.HandleFunc("PUT /api/playlists/{id}", a.handlePlaylistUpdate)
	mux.HandleFunc("DELETE /api/playlists/{id}", a.handlePlaylistDelete)
	mux.HandleFunc("POST /api/playlists/{id}/items", a.handlePlaylistItems)
	mux.HandleFunc("DELETE /api/playlists/{id}/items/{titleId}", a.handlePlaylistItems)
	mux.HandleFunc("POST /api/playlists/import", a.handlePlaylistImport)
	do := func(method, path, body string, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s = %d body=%s; want %d", method, path, w.Code, w.Body.String(), want)
		}
		var out map[string]any
		if w.Body.Len() > 0 {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode response %s: %v", w.Body.String(), err)
			}
		}
		return out
	}
	do("GET", "/api/playlists", "", 400)
	for _, body := range []string{`{`, `null`, `{}`, `{"deviceId":"a"}`, `{"deviceId":"a","name":"  "}`, `{"deviceId":"a","name":"x\u0001y"}`} {
		do("POST", "/api/playlists", body, 400)
	}
	created := do("POST", "/api/playlists", `{"deviceId":"a","name":"我的片单","description":"简介"}`, 200)
	pl := created["playlist"].(map[string]any)
	id := pl["id"].(string)
	if id == "" || pl["name"] != "我的片单" || pl["count"].(float64) != 0 {
		t.Fatalf("created response = %+v", created)
	}
	do("POST", "/api/playlists", `{"deviceId":"a","name":"我的片单"}`, 400)
	do("POST", "/api/playlists/"+id+"/items", `{"deviceId":"a","titleId":"t1"}`, 200)
	itemAdd := do("POST", "/api/playlists/"+id+"/items", `{"deviceId":"a","titleId":"t1"}`, 200)
	if itemAdd["added"] != false {
		t.Fatalf("duplicate add response = %+v", itemAdd)
	}
	do("POST", "/api/playlists/"+id+"/items", `{"deviceId":"a","titleId":"missing"}`, 404)
	do("POST", "/api/playlists/no-such/items", `{"deviceId":"a","titleId":"t1"}`, 404)
	do("POST", "/api/playlists/"+id+"/items", `{"deviceId":"a","titleId":"t2"}`, 200)
	list := do("GET", "/api/playlists?deviceId=a", "", 200)
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list = %+v", list)
	}
	pv := items[0].(map[string]any)
	pitems := pv["items"].([]any)
	if len(pitems) != 2 || pitems[0].(map[string]any)["title"] != "第一部" || pitems[0].(map[string]any)["year"].(float64) != 2020 || pitems[0].(map[string]any)["sourceCount"].(float64) != 0 {
		t.Fatalf("hydrated items = %+v", pitems)
	}
	do("PUT", "/api/playlists/"+id, `{"deviceId":"a","name":"改名","description":"新简介"}`, 200)
	do("PUT", "/api/playlists/"+id, `{"deviceId":"a","name":""}`, 400)
	do("PUT", "/api/playlists/missing", `{"deviceId":"a","name":"x"}`, 404)
	do("DELETE", "/api/playlists/"+id+"/items/t1?deviceId=a", "", 200)
	removed := do("DELETE", "/api/playlists/"+id+"/items/t1?deviceId=a", "", 200)
	if removed["removed"] != false {
		t.Fatalf("second item delete = %+v", removed)
	}
	do("DELETE", "/api/playlists/"+id+"/items/t1", "", 400)
	do("DELETE", "/api/playlists/missing?deviceId=a", "", 404)
	do("GET", "/api/playlists?deviceId=b", "", 200)

	imported := do("POST", "/api/playlists/import", `{"deviceId":"a","playlist":{"name":"改名","description":"导入","items":[{"titleId":"t1"},{"titleId":"t1"},{"titleId":"missing"},{"titleId":"t2"}]}}`, 200)
	if imported["added"].(float64) != 2 || imported["skipped"].(float64) != 2 || imported["name"] != "改名 (导入)" {
		t.Fatalf("import response = %+v", imported)
	}
	imported2 := do("POST", "/api/playlists/import", `{"deviceId":"a","playlist":{"name":"改名","items":[]}}`, 200)
	if imported2["name"] != "改名 (导入 2)" {
		t.Fatalf("second import name = %+v", imported2)
	}
	do("POST", "/api/playlists/import", `{"deviceId":"a","playlist":{"name":"","items":[]}}`, 400)
	tooMany := `{"deviceId":"a","playlist":{"name":"太多","items":[` + strings.TrimSuffix(strings.Repeat(`{"titleId":"t1"},`, maxPlaylistItems+1), ",") + `]}}`
	do("POST", "/api/playlists/import", tooMany, 400)
	do("POST", "/api/playlists/import", strings.Repeat(" ", 600<<10)+`{"deviceId":"a","playlist":{"name":"x"}}`, 400)
	do("DELETE", "/api/playlists/"+id+"?deviceId=a", "", 200)
	do("DELETE", "/api/playlists/"+id+"?deviceId=a", "", 404)
	if got := a.db.PlaylistsFor("b"); len(got) != 0 {
		t.Fatalf("device b gained data: %+v", got)
	}
	// Missing titles stay visible instead of disappearing silently.
	do("POST", "/api/playlists/import", `{"deviceId":"a","playlist":{"name":"导入","items":[{"titleId":"t1"}]}}`, 200)
	a.db.mu.Lock()
	delete(a.db.data.Titles, "t1")
	a.db.mu.Unlock()
	list = do("GET", "/api/playlists?deviceId=a", "", 200)
	foundMissing := false
	for _, raw := range list["items"].([]any) {
		for _, it := range raw.(map[string]any)["items"].([]any) {
			m := it.(map[string]any)
			if m["titleId"] == "t1" && m["missing"] == true && m["title"] == "t1" {
				foundMissing = true
			}
		}
	}
	if !foundMissing {
		t.Fatalf("missing title not reported: %+v", list)
	}
}

func TestPlaylistPersistenceFailureIsRetained(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	db := &DB{path: filepath.Join(dir, "store.json"), dataDir: blocked, data: newDBData()}
	addPlaylistTestTitles(db)
	p, err := db.CreatePlaylist("a", "片单", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddPlaylistItem("a", p.ID, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := db.FlushPersistence(); err == nil || db.PersistenceError() == nil {
		t.Fatal("persistence failure was not reported")
	}
	if got := db.PlaylistsFor("a"); len(got) != 1 || len(got[0].Items) != 1 {
		t.Fatalf("in-memory playlist lost after persistence failure: %+v", got)
	}
	db.mu.Lock()
	if db.data.Playlists["a"][0].UpdatedAt.Before(time.Now().Add(-time.Minute)) {
		t.Fatal("unexpected playlist timestamp")
	}
	db.mu.Unlock()
}
