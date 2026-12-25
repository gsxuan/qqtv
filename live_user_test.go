package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func equalLiveVisits(a, b []LiveVisit) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ChannelID != b[i].ChannelID || !a[i].At.Equal(b[i].At) {
			return false
		}
	}
	return true
}

func TestLiveUserPersistenceAndSnapshot(t *testing.T) {
	db := newTestDB(t)
	db.AddFavorite("a", "movie")
	if err := db.AddLiveFavorite("a", "news"); err != nil {
		t.Fatal(err)
	}
	if err := db.AddLiveFavorite("b", "sports"); err != nil {
		t.Fatal(err)
	}
	db.RecordLiveHistory("a", "news")
	db.RecordLiveHistory("a", "sports")
	db.RecordLiveHistory("b", "news")
	if err := db.FlushPersistence(); err != nil {
		t.Fatal(err)
	}
	files, err := db.SnapshotFiles()
	if err != nil {
		t.Fatal(err)
	}
	var snapshot userShard
	if err := json.Unmarshal(files["data/user.json"], &snapshot); err != nil {
		t.Fatal(err)
	}
	if !equalLiveVisits(snapshot.LiveFavorites["a"], db.LiveFavoritesFor("a")) ||
		!equalLiveVisits(snapshot.LiveHistory["a"], db.LiveHistoryFor("a")) {
		t.Fatalf("snapshot lost live data: %+v", snapshot)
	}
	if err := validateBackupJSON("data/user.json", files["data/user.json"]); err != nil {
		t.Fatalf("restore validation rejected live data: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(db.dataDir, "user.json"))
	if err != nil || !reflect.DeepEqual(raw, files["data/user.json"]) {
		t.Fatalf("persisted shard differs from snapshot: %v", err)
	}

	// Reopen the actual persisted files, before Close could save them again.
	reopened, err := OpenDB(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, dev := range []string{"a", "b"} {
		if !equalLiveVisits(reopened.LiveFavoritesFor(dev), db.LiveFavoritesFor(dev)) ||
			!equalLiveVisits(reopened.LiveHistoryFor(dev), db.LiveHistoryFor(dev)) {
			t.Fatalf("reopen lost data for %s", dev)
		}
	}
	if got := reopened.FavoritesFor("a"); len(got) != 1 || got[0].TitleID != "movie" {
		t.Fatalf("existing favorites changed: %+v", got)
	}

	// A real snapshot restore round trip must preserve both device maps as well.
	dir := t.TempDir()
	for name, data := range files {
		if err := atomicWrite(filepath.Join(dir, filepath.FromSlash(name)), data); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := OpenDB(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := restored.Close(); err != nil {
			t.Error(err)
		}
	})
	if !equalLiveVisits(restored.LiveFavoritesFor("b"), db.LiveFavoritesFor("b")) ||
		!equalLiveVisits(restored.LiveHistoryFor("a"), db.LiveHistoryFor("a")) {
		t.Fatal("snapshot restore lost live preferences")
	}
}

func TestLiveUserLegacyShards(t *testing.T) {
	for _, extra := range []string{"", `,"liveFavorites":null,"liveHistory":null`} {
		t.Run(fmt.Sprintf("extra=%s", extra), func(t *testing.T) {
			dir := t.TempDir()
			raw := `{"favorites":{"old":[{"titleId":"movie","at":"2024-01-02T03:04:05Z"}]}` + extra + `}`
			if err := atomicWrite(filepath.Join(dir, "data", "user.json"), []byte(raw)); err != nil {
				t.Fatal(err)
			}
			db, err := OpenDB(filepath.Join(dir, "store.json"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			if db.data.LiveFavorites == nil || db.data.LiveHistory == nil {
				t.Fatal("legacy shard left nil maps")
			}
			if got := db.FavoritesFor("old"); len(got) != 1 || got[0].TitleID != "movie" {
				t.Fatalf("legacy favorites changed: %+v", got)
			}
			if got := db.LiveFavoritesFor("old"); got == nil || len(got) != 0 {
				t.Fatalf("legacy live favorites: %+v", got)
			}
			files, err := db.SnapshotFiles()
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(files["data/user.json"], &fields); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"liveFavorites", "liveHistory"} {
				if string(fields[field]) != "{}" {
					t.Fatalf("%s should be an empty map: %s", field, fields[field])
				}
			}
			if err := db.AddLiveFavorite("old", "news"); err != nil {
				t.Fatal(err)
			}
			db.RecordLiveHistory("old", "news")
		})
	}
}

func TestLiveUserLimitsDedupAndCopies(t *testing.T) {
	db := newTestDB(t)
	for i := 0; i < maxLiveFavorites; i++ {
		if err := db.AddLiveFavorite("a", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	before := db.LiveFavoritesFor("a")
	if err := db.AddLiveFavorite("a", "0"); err != nil || !reflect.DeepEqual(before, db.LiveFavoritesFor("a")) {
		t.Fatalf("duplicate add must succeed without changing order/timestamp: %v", err)
	}
	if err := db.AddLiveFavorite("a", "overflow"); !errors.Is(err, errLiveFavoritesFull) {
		t.Fatalf("missing favorites cap: %v", err)
	}
	if err := db.AddLiveFavorite("b", "overflow"); err != nil {
		t.Fatal("favorites cap applied across devices:", err)
	}
	before[0].ChannelID = "mutated"
	before[0].At = time.Time{}
	if got := db.LiveFavoritesFor("a")[0]; got.ChannelID != "499" || got.At.IsZero() {
		t.Fatal("favorites exposed mutable state")
	}
	if !db.RemoveLiveFavorite("a", "0") || db.RemoveLiveFavorite("a", "0") {
		t.Fatal("favorite removal not idempotent")
	}
	if err := db.AddLiveFavorite("a", "replacement"); err != nil || len(db.LiveFavoritesFor("a")) != maxLiveFavorites {
		t.Fatal("removal did not free capacity:", err)
	}
	if len(db.LiveFavoritesFor("b")) != 1 {
		t.Fatal("favorite removal touched another device")
	}

	for i := 0; i < 55; i++ {
		db.RecordLiveHistory("a", fmt.Sprint(i))
	}
	db.RecordLiveHistory("b", "25")
	history := db.LiveHistoryFor("a")
	if len(history) != maxLiveHistory || history[0].ChannelID != "54" || history[49].ChannelID != "5" {
		t.Fatalf("wrong capped history: %+v", history)
	}
	for i, visit := range history {
		if visit.At.IsZero() || (i > 0 && visit.At.After(history[i-1].At)) {
			t.Fatal("history not newest first")
		}
	}
	db.RecordLiveHistory("a", "25")
	got := db.LiveHistoryFor("a")
	if len(got) != maxLiveHistory || got[0].ChannelID != "25" || got[1].ChannelID != "54" || got[0].At.Before(history[0].At) {
		t.Fatalf("repeat visit not moved to front: %+v", got)
	}
	seen := map[string]bool{}
	for _, visit := range got {
		if seen[visit.ChannelID] {
			t.Fatal("duplicate history entry")
		}
		seen[visit.ChannelID] = true
	}
	got[0].ChannelID = "mutated"
	got[0].At = time.Time{}
	if visit := db.LiveHistoryFor("a")[0]; visit.ChannelID != "25" || visit.At.IsZero() {
		t.Fatal("history exposed mutable state")
	}
	if !db.RemoveLiveHistory("a", "25") || db.RemoveLiveHistory("a", "25") || len(db.LiveHistoryFor("a")) != 49 {
		t.Fatal("incorrect history removal")
	}
	db.ClearLiveHistory("a")
	db.ClearLiveHistory("a")
	if got := db.LiveHistoryFor("a"); got == nil || len(got) != 0 {
		t.Fatalf("clear did not return an empty array: %+v", got)
	}
	if len(db.LiveHistoryFor("b")) != 1 || len(db.LiveFavoritesFor("a")) != maxLiveFavorites {
		t.Fatal("history clear affected another device or favorites")
	}
}

func liveUserRequest(t *testing.T, handler http.HandlerFunc, method, target, body, headerDevice string, code int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if headerDevice != "" {
		r.Header.Set("X-Device-Id", headerDevice)
	}
	w := httptest.NewRecorder()
	handler(w, r)
	if w.Code != code {
		t.Fatalf("%s %s: got %d, want %d: %s", method, target, w.Code, code, w.Body.String())
	}
	if code >= 400 {
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result["error"] == nil {
			t.Fatalf("missing JSON error: %s", w.Body.String())
		}
	}
	return w
}

func TestLiveUserHandlerContracts(t *testing.T) {
	a := &App{db: newTestDB(t), live: newLiveState()}
	a.live.channels = []*LiveChannel{{ID: "news"}, {ID: "sports"}}
	w := liveUserRequest(t, a.handleLivePreferences, "GET", "/api/live/preferences", "", "a", 200)
	if strings.TrimSpace(w.Body.String()) != `{"favorites":[],"recent":[]}` {
		t.Fatal("preferences must return non-null arrays:", w.Body.String())
	}
	body := `{"deviceId":"a!","channelId":" news "}`
	for i := 0; i < 2; i++ {
		w = liveUserRequest(t, a.handleLiveFavorites, "POST", "/api/live/favorites", body, "b", 200)
		if strings.TrimSpace(w.Body.String()) != `{"added":true,"ok":true}` {
			t.Fatal("wrong add response:", w.Body.String())
		}
	}
	if len(a.db.LiveFavoritesFor("a")) != 1 || len(a.db.LiveFavoritesFor("b")) != 0 {
		t.Fatal("add toggled favorite or used header instead of body device")
	}
	liveUserRequest(t, a.handleLiveHistory, "POST", "/api/live/history", body, "", 200)
	liveUserRequest(t, a.handleLiveHistory, "POST", "/api/live/history", `{"deviceId":"a","channelId":"sports"}`, "", 200)
	liveUserRequest(t, a.handleLiveHistory, "POST", "/api/live/history", body, "", 200)
	liveUserRequest(t, a.handleLiveHistory, "POST", "/api/live/history", `{"deviceId":"b","channelId":"news"}`, "", 200)
	w = liveUserRequest(t, a.handleLivePreferences, "GET", "/api/live/preferences?deviceId=a", "", "b", 200)
	var prefs struct {
		Favorites []LiveVisit `json:"favorites"`
		Recent    []LiveVisit `json:"recent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &prefs); err != nil || len(prefs.Favorites) != 1 || len(prefs.Recent) != 2 || prefs.Recent[0].ChannelID != "news" {
		t.Fatalf("wrong preferences: %s (%v)", w.Body.String(), err)
	}
	// Direct handlers must have flushed their writes before reporting success.
	raw, err := os.ReadFile(filepath.Join(a.db.dataDir, "user.json"))
	var persisted userShard
	if err != nil || json.Unmarshal(raw, &persisted) != nil || len(persisted.LiveHistory["a"]) != 2 || len(persisted.LiveFavorites["a"]) != 1 {
		t.Fatalf("success before durable write: %s (%v)", raw, err)
	}
	liveUserRequest(t, a.handleLiveHistory, "DELETE", "/api/live/history?deviceId=a&channelId=news", "", "", 200)
	if got := a.db.LiveHistoryFor("a"); len(got) != 1 || got[0].ChannelID != "sports" {
		t.Fatal("delete-one did not preserve other visits")
	}
	liveUserRequest(t, a.handleLiveHistory, "DELETE", "/api/live/history?deviceId=a", "", "", 200)
	liveUserRequest(t, a.handleLiveHistory, "DELETE", "/api/live/history?deviceId=a", "", "", 200)
	for i := 0; i < 2; i++ {
		liveUserRequest(t, a.handleLiveFavorites, "DELETE", "/api/live/favorites?deviceId=a&channelId=news", "", "", 200)
	}
	if len(a.db.LiveHistoryFor("a")) != 0 || len(a.db.LiveFavoritesFor("a")) != 0 || len(a.db.LiveHistoryFor("b")) != 1 {
		t.Fatal("delete/clear was not device scoped")
	}
	if err := a.db.ReloadFromDisk(); err != nil {
		t.Fatal(err)
	}
	if len(a.db.LiveHistoryFor("a")) != 0 || len(a.db.LiveFavoritesFor("a")) != 0 || len(a.db.LiveHistoryFor("b")) != 1 {
		t.Fatal("delete/clear was not persisted")
	}
}

func TestLiveUserHandlerValidation(t *testing.T) {
	a := &App{db: newTestDB(t), live: newLiveState()}
	a.live.channels = []*LiveChannel{nil, {ID: "news"}}
	liveUserRequest(t, a.handleLivePreferences, "GET", "/api/live/preferences", "", "", 400)
	liveUserRequest(t, a.handleLivePreferences, "GET", "/api/live/preferences?deviceId=%21", "", "", 400)
	liveUserRequest(t, a.handleLivePreferences, "POST", "/api/live/preferences", "{}", "a", 405)
	for name, h := range map[string]http.HandlerFunc{"favorites": a.handleLiveFavorites, "history": a.handleLiveHistory} {
		t.Run(name, func(t *testing.T) {
			path := "/api/live/" + name
			for _, body := range []string{
				`{`, `null`, `[]`, `{} {}`, `{"deviceId":1,"channelId":"news"}`,
				`{"channelId":"news"}`, `{"deviceId":"!!!","channelId":"news"}`,
				`{"deviceId":"a"}`, `{"deviceId":"a","channelId":" "}`,
				`{"deviceId":"a","channelId":"news"}` + strings.Repeat(" ", 1<<16),
				`{"deviceId":"` + strings.Repeat("a", 1<<16) + `","channelId":"news"}`,
			} {
				liveUserRequest(t, h, "POST", path+"?deviceId=a", body, "a", 400)
			}
			liveUserRequest(t, h, "POST", path, `{"deviceId":"a","channelId":"missing"}`, "", 404)
			liveUserRequest(t, h, "DELETE", path+"?channelId=news", "", "a", 400)
			liveUserRequest(t, h, "DELETE", path+"?deviceId=%21&channelId=news", "", "", 400)
			for _, method := range []string{"GET", "PUT", "PATCH", "HEAD"} {
				liveUserRequest(t, h, method, path+"?deviceId=a", "{}", "", 405)
			}
		})
	}
	liveUserRequest(t, a.handleLiveFavorites, "DELETE", "/api/live/favorites?deviceId=a", "", "", 400)
	if len(a.db.LiveFavoritesFor("a")) != 0 || len(a.db.LiveHistoryFor("a")) != 0 {
		t.Fatal("invalid request mutated live data")
	}
	a.live = nil
	liveUserRequest(t, a.handleLiveFavorites, "POST", "/api/live/favorites", `{"deviceId":"a","channelId":"news"}`, "", 404)
}

func TestLiveUserFavoriteHandlerCap(t *testing.T) {
	a := &App{db: newTestDB(t), live: newLiveState()}
	a.live.channels = []*LiveChannel{{ID: "0"}, {ID: "overflow"}}
	for i := 0; i < maxLiveFavorites; i++ {
		if err := a.db.AddLiveFavorite("a", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	liveUserRequest(t, a.handleLiveFavorites, "POST", "/api/live/favorites", `{"deviceId":"a","channelId":"overflow"}`, "", 400)
	liveUserRequest(t, a.handleLiveFavorites, "POST", "/api/live/favorites", `{"deviceId":"a","channelId":"0"}`, "", 200)
	if len(a.db.LiveFavoritesFor("a")) != maxLiveFavorites {
		t.Fatal("cap silently evicted an existing favorite")
	}
}

func TestLiveUserPersistenceFailure(t *testing.T) {
	for _, name := range []string{"favorite-add", "favorite-remove", "history-record", "history-remove", "history-clear"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			blocked := filepath.Join(dir, "blocked")
			if err := os.WriteFile(blocked, []byte("file"), 0644); err != nil {
				t.Fatal(err)
			}
			db := &DB{path: filepath.Join(dir, "store.json"), dataDir: blocked, data: newDBData()}
			a := &App{db: db, live: newLiveState()}
			a.live.channels = []*LiveChannel{{ID: "news"}}
			db.data.LiveFavorites["a"] = []LiveVisit{{ChannelID: "news", At: time.Now()}}
			db.data.LiveHistory["a"] = []LiveVisit{{ChannelID: "news", At: time.Now()}}
			method, path, body := "POST", "/api/live/history", `{"deviceId":"a","channelId":"news"}`
			h := http.HandlerFunc(a.handleLiveHistory)
			switch name {
			case "favorite-add":
				delete(db.data.LiveFavorites, "a")
				h, path = a.handleLiveFavorites, "/api/live/favorites"
			case "favorite-remove":
				h, method, path = a.handleLiveFavorites, "DELETE", "/api/live/favorites?deviceId=a&channelId=news"
			case "history-remove":
				method, path = "DELETE", "/api/live/history?deviceId=a&channelId=news"
			case "history-clear":
				method, path = "DELETE", "/api/live/history?deviceId=a"
			}
			liveUserRequest(t, h, method, path, body, "", 500)
			if db.PersistenceError() == nil {
				t.Fatal("lost persistence error")
			}
		})
	}
}

func TestLiveUserConcurrentAccess(t *testing.T) {
	db := newTestDB(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dev := fmt.Sprint(i % 2)
			for j := 0; j < 15; j++ {
				channel := fmt.Sprint(j)
				if err := db.AddLiveFavorite(dev, channel); err != nil {
					t.Error(err)
				}
				db.RecordLiveHistory(dev, channel)
				favs, history := db.LiveFavoritesFor(dev), db.LiveHistoryFor(dev)
				if len(favs) > 0 {
					favs[0].ChannelID = "copy"
				}
				if len(history) > 0 {
					history[0].ChannelID = "copy"
				}
				db.RemoveLiveFavorite(dev, channel)
				db.RemoveLiveHistory(dev, channel)
				if j%5 == 0 {
					db.ClearLiveHistory(dev)
				}
			}
		}(i)
	}
	wg.Wait()
}
