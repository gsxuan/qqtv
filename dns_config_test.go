package main

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNormalizeDNSConfig(t *testing.T) {
	cfg, err := normalizeDNSConfig(dnsConfig{
		Records: []dnsRecord{
			{Domain: " QqTV.QQTV.LOCAL. ", IP: "192.168.1.5"},
			{Domain: "*.LAN", IP: "192.168.1.5"},
		},
		Upstreams: []string{"127.0.0.1:53", "223.5.5.5", "223.5.5.5:53", "192.168.1.1#5353"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TTL != 60 || len(cfg.Records) != 2 || cfg.Records[0].Domain != "qqtv.qqtv.local" || cfg.Records[1].Domain != "*.lan" {
		t.Fatalf("unexpected records: %+v", cfg)
	}
	if got := strings.Join(cfg.Upstreams, ","); got != "127.0.0.1:53,223.5.5.5:53,192.168.1.1:5353" {
		t.Fatalf("unexpected upstreams: %s", got)
	}

	bad := []dnsConfig{
		{Records: []dnsRecord{{Domain: "bad domain", IP: "192.168.1.5"}}, Upstreams: []string{"223.5.5.5:53"}, TTL: 60},
		{Records: []dnsRecord{{Domain: "nas.lan", IP: "300.1.1.1"}}, Upstreams: []string{"223.5.5.5:53"}, TTL: 60},
		{Records: []dnsRecord{{Domain: "nas.lan", IP: "192.168.1.5"}, {Domain: "NAS.LAN", IP: "192.168.1.6"}}, Upstreams: []string{"223.5.5.5:53"}, TTL: 60},
		{Records: nil, Upstreams: nil, TTL: 60},
		{Records: nil, Upstreams: []string{lanDNSListenIP + ":53"}, TTL: 60},
		{Records: nil, Upstreams: []string{"127.0.0.1:15353"}, TTL: 60},
		{Records: nil, Upstreams: []string{"223.5.5.5:53"}, TTL: 5},
		{Records: nil, Upstreams: []string{"223.5.5.5:53"}, TTL: 4000},
	}
	for i, raw := range bad {
		if _, err := normalizeDNSConfig(raw); err == nil {
			t.Fatalf("invalid config %d accepted: %+v", i, raw)
		}
	}
}

func TestDNSConfigAPIAndStatus(t *testing.T) {
	a := newLifecycleTestApp(t)
	getDNS := func() map[string]any {
		w := httptest.NewRecorder()
		a.handleDNSConfig(w, httptest.NewRequest(http.MethodGet, "/api/dns/config", nil))
		if w.Code != 200 {
			t.Fatalf("GET status=%d body=%s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	postDNS := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/dns/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		a.handleDNSConfig(w, req)
		return w
	}

	view := getDNS()
	if view["listenAddress"] != lanDNSListenIP || view["running"] != false || view["listenPort"].(float64) != 53 {
		t.Fatalf("unexpected initial view: %v", view)
	}
	cfg := view["config"].(map[string]any)
	if len(cfg["records"].([]any)) != 1 || cfg["ttl"].(float64) != 60 {
		t.Fatalf("unexpected default config: %v", cfg)
	}

	w := postDNS(`{"records":[{"domain":"NAS.LAN.","ip":"192.168.1.5"},{"domain":"*.qqtv.local","ip":"192.168.1.8"}],"upstreams":["127.0.0.1:53","223.5.5.5"],"ttl":120}`)
	if w.Code != 200 {
		t.Fatalf("POST valid status=%d body=%s", w.Code, w.Body.String())
	}
	data, err := os.ReadFile(a.dnsConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	var saved dnsConfig
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Records) != 2 || saved.Records[0].Domain != "nas.lan" || saved.TTL != 120 || len(saved.Upstreams) != 2 {
		t.Fatalf("unexpected saved config: %+v", saved)
	}

	before := string(data)
	bad := postDNS(`{"records":[{"domain":"nas.lan","ip":"` + lanDNSListenIP + `"}],"upstreams":["` + lanDNSListenIP + `:53"],"ttl":60}`)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), lanDNSListenIP) {
		t.Fatalf("loop upstream not rejected: %d %s", bad.Code, bad.Body.String())
	}
	after, _ := os.ReadFile(a.dnsConfigPath())
	if string(after) != before {
		t.Fatal("invalid request modified config file")
	}

	status := dnsHelperStatus{
		OK: true, Service: "qqtv-lan-dns", ListenHost: lanDNSListenIP, ListenPort: 53, TCPPort: 15353,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Records:   saved.Records, Upstreams: saved.Upstreams, TTL: saved.TTL,
		Stats: map[string]int{"queries": 7, "localHits": 3},
	}
	statusData, _ := json.Marshal(status)
	if err := os.MkdirAll(a.dnsRuntimeDir(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.dnsStatusPath(), statusData, 0644); err != nil {
		t.Fatal(err)
	}
	view = getDNS()
	if view["running"] != true || view["applied"] != true {
		t.Fatalf("fresh matching status not applied: %v", view)
	}
	st := view["status"].(map[string]any)
	if st["stats"].(map[string]any)["queries"].(float64) != 7 {
		t.Fatalf("stats missing: %v", st)
	}

	status.Records = []dnsRecord{{Domain: "other.lan", IP: "192.168.1.9"}}
	status.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	statusData, _ = json.Marshal(status)
	_ = os.WriteFile(a.dnsStatusPath(), statusData, 0644)
	view = getDNS()
	if view["running"] != true || view["applied"] != false {
		t.Fatalf("mismatched status should be running but not applied: %v", view)
	}
	status.UpdatedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	statusData, _ = json.Marshal(status)
	_ = os.WriteFile(a.dnsStatusPath(), statusData, 0644)
	view = getDNS()
	if view["running"] != false {
		t.Fatalf("stale status should not be running: %v", view)
	}
}

func TestQueryDNSAReplies(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 512)
		n, addr, _ := pc.ReadFrom(buf)
		if n < 12 {
			return
		}
		resp := append([]byte(nil), buf[:n]...)
		binary.BigEndian.PutUint16(resp[2:4], 0x8180)
		binary.BigEndian.PutUint16(resp[6:8], 1)
		resp = append(resp,
			0xc0, 0x0c,
			0x00, 0x01, 0x00, 0x01,
			0x00, 0x00, 0x00, 0x3c,
			0x00, 0x04,
			192, 168, 1, 10,
		)
		_, _ = pc.WriteTo(resp, addr)
	}()
	answers, rcode, ms, err := queryDNSA(pc.LocalAddr().String(), "qqtv.qqtv.local")
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 0 || len(answers) != 1 || answers[0] != "A 192.168.1.10" || ms < 0 {
		t.Fatalf("answers=%v rcode=%d ms=%d", answers, rcode, ms)
	}
	if got := dnsRcodeText(3); got != "NXDOMAIN" {
		t.Fatalf("rcode text=%s", got)
	}
	// Malformed/short answers must error rather than panic.
	if _, _, err := parseDNSAnswers([]byte{1, 2, 3}); err == nil {
		t.Fatal("short DNS response accepted")
	}
	bad := make([]byte, 12)
	binary.BigEndian.PutUint16(bad[6:8], 1)
	if _, _, err := parseDNSAnswers(bad); err == nil {
		t.Fatal("truncated DNS answer accepted")
	}
}
