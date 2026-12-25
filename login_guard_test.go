package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func loginAttemptResponse(a *App, remote, body string) *httptest.ResponseRecorder {
	r := securityTestRequest(http.MethodPost, "/api/auth/login", body, "")
	r.RemoteAddr = remote + ":4321"
	w := httptest.NewRecorder()
	a.handleAuthLogin(w, r)
	return w
}

func TestLoginGuardDefaultTwoFailsOneYearPersists(t *testing.T) {
	a := newSecurityTestApp(t)
	securityTestSetup(t, a)
	view := a.securityView()
	if view["loginMaxFails"] != defaultLoginMaxFails || view["loginBanDays"] != defaultLoginBanDays {
		t.Fatalf("unexpected defaults: %v", view)
	}
	if bans, _ := view["loginBans"].([]loginBanView); len(bans) != 0 {
		t.Fatalf("fresh bans = %v", view["loginBans"])
	}
	const ip = "203.0.113.10"
	first := loginAttemptResponse(a, ip, `{"username":"admin","password":"wrong"}`)
	if first.Code != 401 || !strings.Contains(first.Body.String(), "再失败 1 次") {
		t.Fatalf("first failure = %d %s", first.Code, first.Body.String())
	}
	if bans := a.db.GetSecurity().LoginBans; len(bans) != 0 {
		t.Fatalf("first failure should not ban: %v", bans)
	}
	second := loginAttemptResponse(a, ip, `{"username":"admin","password":"wrong"}`)
	if second.Code != 401 || !strings.Contains(second.Body.String(), "已封禁 365 天") {
		t.Fatalf("second failure = %d %s", second.Code, second.Body.String())
	}
	if second.Header().Get("Retry-After") != "31536000" {
		t.Fatalf("second failure Retry-After = %q", second.Header().Get("Retry-After"))
	}
	until := a.db.GetSecurity().LoginBans[ip]
	wantUntil := time.Now().Add(365 * 24 * time.Hour).Unix()
	if until < wantUntil-5 || until > wantUntil+5 {
		t.Fatalf("ban until = %d, want about %d", until, wantUntil)
	}
	third := loginAttemptResponse(a, ip, `{"username":"admin","password":"test-password"}`)
	if third.Code != 429 {
		t.Fatalf("banned correct login status = %d body=%s", third.Code, third.Body.String())
	}
	if !strings.Contains(third.Body.String(), "封禁") {
		t.Fatalf("banned response message = %s", third.Body.String())
	}
	badJSON := loginAttemptResponse(a, ip, `{`)
	if badJSON.Code != 429 {
		t.Fatalf("banned malformed request status = %d", badJSON.Code)
	}
	other := loginAttemptResponse(a, "203.0.113.11", `{"username":"admin","password":"test-password"}`)
	if other.Code != 200 {
		t.Fatalf("other IP login blocked: %d %s", other.Code, other.Body.String())
	}
	view = a.securityView()
	bans, _ := view["loginBans"].([]loginBanView)
	if len(bans) != 1 || bans[0].IP != ip || bans[0].RemainingDays != 365 {
		t.Fatalf("security view bans = %+v", view["loginBans"])
	}

	reloaded, err := OpenDB(a.db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	a2 := &App{db: reloaded}
	afterRestart := loginAttemptResponse(a2, ip, `{"username":"admin","password":"test-password"}`)
	if afterRestart.Code != 429 {
		t.Fatalf("ban did not survive restart: %d %s", afterRestart.Code, afterRestart.Body.String())
	}
	if bans := reloaded.GetSecurity().LoginBans; bans[ip] == 0 {
		t.Fatal("persisted ban missing after reload")
	}
	reloaded.UpdateSecurity(func(c *SecurityConfig) { c.LoginBans[ip] = time.Now().Add(-time.Minute).Unix() })
	expired := loginAttemptResponse(a2, ip, `{"username":"admin","password":"test-password"}`)
	if expired.Code != 200 {
		t.Fatalf("expired ban still blocked login: %d %s", expired.Code, expired.Body.String())
	}
}

func TestLoginGuardSuccessResetsFailures(t *testing.T) {
	a := newSecurityTestApp(t)
	securityTestSetup(t, a)
	const ip = "198.51.100.7"
	if w := loginAttemptResponse(a, ip, `{"username":"admin","password":"wrong"}`); w.Code != 401 {
		t.Fatalf("first failure status = %d", w.Code)
	}
	if w := loginAttemptResponse(a, ip, `{"username":"admin","password":"test-password"}`); w.Code != 200 {
		t.Fatalf("correct login after one failure status = %d %s", w.Code, w.Body.String())
	}
	if w := loginAttemptResponse(a, ip, `{"username":"missing-user","password":"wrong"}`); w.Code != 401 || strings.Contains(w.Body.String(), "已封禁") {
		t.Fatalf("failure after reset should not ban: %d %s", w.Code, w.Body.String())
	}
	if w := loginAttemptResponse(a, ip, `{"username":"","password":"wrong"}`); w.Code != 401 || !strings.Contains(w.Body.String(), "已封禁") {
		t.Fatalf("second consecutive failure should ban: %d %s", w.Code, w.Body.String())
	}
	if w := loginAttemptResponse(a, ip, `{"username":"admin","password":"test-password"}`); w.Code != 429 {
		t.Fatalf("banned IP status = %d", w.Code)
	}
	if w := loginAttemptResponse(a, "198.51.100.8", `{"username":"admin","password":"test-password"}`); w.Code != 200 {
		t.Fatalf("unrelated IP status = %d", w.Code)
	}
}

func TestLoginGuardConfigurableBansAndUnban(t *testing.T) {
	a := newSecurityTestApp(t)
	adminTok := securityTestSetup(t, a)
	const ipA = "203.0.113.20"
	const ipB = "203.0.113.21"
	const ipC = "203.0.113.22"
	for i := 0; i < 2; i++ {
		if w := loginAttemptResponse(a, ipA, `{"username":"admin","password":"wrong"}`); w.Code != 401 {
			t.Fatalf("ipA failure %d status = %d", i+1, w.Code)
		}
	}
	unban := func(body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security", body, adminTok))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, _ := unban(`{"loginMaxFails":0}`); code != 400 {
		t.Fatalf("zero max fails status = %d", code)
	}
	if code, _ := unban(`{"loginMaxFails":21}`); code != 400 {
		t.Fatalf("too large max fails status = %d", code)
	}
	if code, _ := unban(`{"loginBanDays":0}`); code != 400 {
		t.Fatalf("zero ban days status = %d", code)
	}
	if code, _ := unban(`{"loginBanDays":3651}`); code != 400 {
		t.Fatalf("too large ban days status = %d", code)
	}
	if code, _ := unban(`{"unbanIp":"not-an-ip"}`); code != 400 {
		t.Fatalf("invalid unban ip status = %d", code)
	}
	code, out := unban(`{"loginMaxFails":3,"loginBanDays":7}`)
	if code != 200 || out["loginMaxFails"] != float64(3) || out["loginBanDays"] != float64(7) {
		t.Fatalf("update policy status=%d out=%v", code, out)
	}
	if bans, _ := out["loginBans"].([]any); len(bans) != 1 {
		t.Fatalf("existing ban should remain after policy update: %v", out["loginBans"])
	}
	for i := 0; i < 2; i++ {
		w := loginAttemptResponse(a, ipB, `{"username":"admin","password":"wrong"}`)
		wantHint := "再失败 2 次"
		if i == 1 {
			wantHint = "再失败 1 次"
		}
		if w.Code != 401 || strings.Contains(w.Body.String(), "已封禁") || !strings.Contains(w.Body.String(), wantHint) {
			t.Fatalf("ipB attempt %d under max=3: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	third := loginAttemptResponse(a, ipB, `{"username":"admin","password":"wrong"}`)
	if third.Code != 401 || !strings.Contains(third.Body.String(), "已封禁 7 天") {
		t.Fatalf("ipB third failure: %d %s", third.Code, third.Body.String())
	}
	untilB := a.db.GetSecurity().LoginBans[ipB]
	wantB := time.Now().Add(7 * 24 * time.Hour).Unix()
	if untilB < wantB-5 || untilB > wantB+5 {
		t.Fatalf("ipB ban until = %d, want about %d", untilB, wantB)
	}
	if w := loginAttemptResponse(a, ipB, `{"username":"admin","password":"wrong"}`); w.Code != 429 {
		t.Fatalf("ipB blocked status = %d", w.Code)
	}

	code, out = unban(`{"unbanIp":"203.0.113.20"}`)
	if code != 200 {
		t.Fatalf("unban ipA status=%d out=%v", code, out)
	}
	if bans, _ := out["loginBans"].([]any); len(bans) != 1 {
		t.Fatalf("unban ipA left bans = %v", out["loginBans"])
	}
	if w := loginAttemptResponse(a, ipA, `{"username":"admin","password":"test-password"}`); w.Code != 200 {
		t.Fatalf("unbanned ipA status = %d %s", w.Code, w.Body.String())
	}

	code, out = unban(`{"unbanIp":"203.0.113.21"}`)
	if code != 200 {
		t.Fatalf("unban ipB status=%d out=%v", code, out)
	}
	if bans, _ := out["loginBans"].([]any); len(bans) != 0 {
		t.Fatalf("unban ipB left bans = %v", out["loginBans"])
	}
	if w := loginAttemptResponse(a, ipB, `{"username":"admin","password":"test-password"}`); w.Code != 200 {
		t.Fatalf("unbanned ipB status = %d %s", w.Code, w.Body.String())
	}

	for i := 0; i < 3; i++ {
		loginAttemptResponse(a, ipC, `{"username":"admin","password":"wrong"}`)
	}
	if a.db.GetSecurity().LoginBans[ipC] == 0 {
		t.Fatal("ipC was not banned")
	}
	code, out = unban(`{"clearLoginBans":true}`)
	if code != 200 {
		t.Fatalf("clear bans status=%d out=%v", code, out)
	}
	if bans, _ := out["loginBans"].([]any); len(bans) != 0 || len(a.db.GetSecurity().LoginBans) != 0 {
		t.Fatalf("clear bans left %v", out["loginBans"])
	}
	if w := loginAttemptResponse(a, ipC, `{"username":"admin","password":"test-password"}`); w.Code != 200 {
		t.Fatalf("cleared ipC login status = %d %s", w.Code, w.Body.String())
	}
}
