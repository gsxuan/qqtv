package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBundledGithubExtensionSkillParses(t *testing.T) {
	raw, err := fs.ReadFile(defaultSkillsFS, "default_skills/xptx-github.json")
	if err != nil {
		t.Fatal(err)
	}
	var sf SkillFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatal(err)
	}
	if sf.ID != "xptx-github" || sf.Type != "xptx" || len(sf.Sites) == 0 {
		t.Fatalf("unexpected bundled skill: %+v", sf)
	}
	a := newLifecycleTestApp(t)
	sk, err := a.loadXptxSkill(context.Background(), &sf)
	if err != nil {
		t.Fatal(err)
	}
	if len(sk.Sites) != len(sf.Sites) {
		t.Fatalf("loaded sites = %d, want %d", len(sk.Sites), len(sf.Sites))
	}
	ads, cms := 0, 0
	for _, s := range sk.Sites {
		if !s.Supported || !s.Searchable || s.Adult {
			t.Fatalf("unexpected bundled site flags: %+v", s)
		}
		if s.Ads {
			ads++
		}
		if s.Type == 1 {
			cms++
			if !s.Ads {
				t.Fatalf("public CMS site should be marked as ad-supported: %+v", s)
			}
		}
	}
	if cms < 20 || ads < 20 {
		t.Fatalf("bundled github skill cms=%d ads=%d", cms, ads)
	}
}

func TestXptxLoadAdsFlagAndAutoDetect(t *testing.T) {
	a := newLifecycleTestApp(t)
	sf := &SkillFile{
		ID: "ads-test", Name: "广告测试", Type: "xptx",
		Sites: []xptxRawSite{
			{Name: "普通资源", Type: 1, API: "https://normal.example/api.php/provide/vod/"},
			{Name: "带标记资源", Type: 1, API: "https://marked.example/api.php/provide/vod/", Ads: true},
			{Name: "推广专区", Type: 1, API: "https://promo.example/api.php/provide/vod/"},
			{Name: "download-center", Type: 1, API: "https://download.example/api.php/provide/vod/"},
		},
	}
	sk, err := a.loadXptxSkill(context.Background(), sf)
	if err != nil {
		t.Fatal(err)
	}
	if len(sk.Sites) != 4 {
		t.Fatalf("sites = %d", len(sk.Sites))
	}
	for i, want := range []bool{false, true, true, false} {
		if sk.Sites[i].Ads != want {
			t.Fatalf("site %d (%s) ads = %v, want %v", i, sk.Sites[i].Name, sk.Sites[i].Ads, want)
		}
	}
}

func TestSiteAdsBulkToggleAndListing(t *testing.T) {
	a := newLifecycleTestApp(t)
	skills := map[string]*XptxSkill{
		"mock": {
			ID: "mock", Name: "模拟源", Sites: []*XptxSite{
				{Key: "k-ad1", SkillID: "mock", Name: "广告一", Type: 1, Ads: true, Enabled: true, Supported: true, Searchable: true},
				{Key: "k-normal", SkillID: "mock", Name: "普通源", Type: 1, Ads: false, Enabled: true, Supported: true, Searchable: true},
				{Key: "k-ad2", SkillID: "mock", Name: "广告二", Type: 3, Ads: true, Enabled: true, Supported: true, Searchable: true, Pinned: true, Weight: 20},
			},
		},
	}
	a.setXptxSkills(skills)
	a.putSearchCache("warm", []byte(`{"query":"warm","groups":[]}`))

	rec := httptest.NewRecorder()
	a.handleSiteAdsToggle(rec, httptest.NewRequest(http.MethodPost, "/api/sites/ads-toggle", strings.NewReader(`{"enabled":false}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"changed":2`) {
		t.Fatalf("disable ads status=%d body=%s", rec.Code, rec.Body.String())
	}
	_, s1, _ := a.findXptxSite("k-ad1")
	_, s2, _ := a.findXptxSite("k-ad2")
	_, normal, _ := a.findXptxSite("k-normal")
	if s1.Enabled || s2.Enabled || !normal.Enabled {
		t.Fatalf("enabled state after ads off: %v/%v/%v", s1.Enabled, s2.Enabled, normal.Enabled)
	}
	if !s2.Pinned || s2.Weight != 20 {
		t.Fatalf("ads toggle lost pinned/weight: %+v", s2)
	}
	if _, ok := a.getSearchCache("warm"); ok {
		t.Fatal("ads toggle did not invalidate search cache")
	}
	if ov, ok := a.db.GetSiteOverride("k-ad1"); !ok || ov.Enabled {
		t.Fatalf("ads override not persisted: %+v ok=%v", ov, ok)
	}

	rec = httptest.NewRecorder()
	a.handleSitesList(rec, httptest.NewRequest(http.MethodGet, "/api/sites", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("sites list status=%d", rec.Code)
	}
	var listed struct {
		Sites []struct {
			Key     string `json:"key"`
			Ads     bool   `json:"ads"`
			Enabled bool   `json:"enabled"`
		} `json:"sites"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	adsMarked := 0
	for _, s := range listed.Sites {
		if s.Ads {
			adsMarked++
			if s.Enabled {
				t.Fatalf("ads site still enabled: %+v", s)
			}
		}
	}
	if adsMarked != 2 {
		t.Fatalf("ads marked in sites API = %d", adsMarked)
	}

	rec = httptest.NewRecorder()
	a.handleSiteAdsToggle(rec, httptest.NewRequest(http.MethodPost, "/api/sites/ads-toggle", strings.NewReader(`{"enabled":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enable ads status=%d body=%s", rec.Code, rec.Body.String())
	}
	_, s1, _ = a.findXptxSite("k-ad1")
	_, s2, _ = a.findXptxSite("k-ad2")
	if !s1.Enabled || !s2.Enabled {
		t.Fatalf("ads sites not re-enabled: %v/%v", s1.Enabled, s2.Enabled)
	}

	rec = httptest.NewRecorder()
	a.handleSiteAdsToggle(rec, httptest.NewRequest(http.MethodPost, "/api/sites/ads-toggle", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled status=%d", rec.Code)
	}
}
