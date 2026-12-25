package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestXptxSourcePageURL(t *testing.T) {
	cms := &XptxSite{Type: 1, API: "https://cms.example/api.php/provide/vod/"}
	if got := xptxSourcePageURL(cms, "42"); got != "https://cms.example/" {
		t.Fatalf("cms page url = %q", got)
	}
	js := &XptxSite{Type: 3, API: "csp_demo", Ext: "https://raw.githubusercontent.com/Owner/Repo/refs/heads/main/ext/demo.js"}
	if got := xptxSourcePageURL(js, ""); got != "https://github.com/Owner/Repo/blob/main/ext/demo.js" {
		t.Fatalf("js page url = %q", got)
	}
	jsOther := &XptxSite{Type: 3, API: "csp_demo", Ext: "https://ext.example/site/info"}
	if got := xptxSourcePageURL(jsOther, ""); got != "https://ext.example/site/info" {
		t.Fatalf("js external page url = %q", got)
	}
	if got := xptxSourcePageURL(&XptxSite{Type: 3, API: "csp_only"}, ""); got != "" {
		t.Fatalf("page url without http target = %q", got)
	}
}

func TestMonitorEndpointReportsResourcesAndTasks(t *testing.T) {
	a := newLifecycleTestApp(t)
	skill := &XptxSkill{ID: "mock", Name: "模拟源"}
	skill.Sites = []*XptxSite{
		{
			Key: "mock:1", SkillID: "mock", SkillName: "模拟源", Name: "一号站", Type: 1,
			API: "https://cms.example/api.php/provide/vod/", Enabled: true, Supported: true, Searchable: true, TimeoutSec: 5,
		},
		{
			Key: "mock:js", SkillID: "mock", SkillName: "模拟源", Name: "JS 资源", Type: 3,
			API: "csp_demo", Ext: "https://raw.githubusercontent.com/Owner/Repo/refs/heads/main/ext/demo.js",
			Enabled: true, Supported: true, Searchable: true, TimeoutSec: 5,
		},
	}
	a.setXptxSkills(map[string]*XptxSkill{"mock": skill})
	a.recordSiteSearchResult("mock:1", false, 0, 0)
	a.recordSiteSearchResult("mock:1", false, 0, 0)

	rec := httptest.NewRecorder()
	a.handleMonitor(rec, httptest.NewRequest(http.MethodGet, "/api/monitor", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("monitor status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Version   string `json:"version"`
		Resources struct {
			Xptx struct {
				Sites          int `json:"sites"`
				EnabledSites   int `json:"enabledSites"`
				AttentionSites int `json:"attentionSites"`
			} `json:"xptx"`
		} `json:"resources"`
		Sites struct {
			Attention []monitorAttentionSite `json:"attention"`
		} `json:"sites"`
		Tasks struct {
			Items []monitorTaskView `json:"items"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Version != appVersion || out.Resources.Xptx.Sites != 2 || out.Resources.Xptx.EnabledSites != 2 || out.Resources.Xptx.AttentionSites != 1 {
		t.Fatalf("monitor summary = %+v", out)
	}
	if len(out.Sites.Attention) != 1 || !out.Sites.Attention[0].Skipped || out.Sites.Attention[0].PageURL != "https://cms.example/" {
		t.Fatalf("attention sites = %+v", out.Sites.Attention)
	}
	if len(out.Tasks.Items) == 0 {
		t.Fatal("monitor returned no scheduled tasks")
	}
	if !strings.Contains(rec.Body.String(), `"siteKey"`) && !strings.Contains(rec.Body.String(), `"attention"`) {
		t.Fatal("monitor response missing attention detail")
	}
}
