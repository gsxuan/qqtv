package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func lanDNSIPFromEnv() string {
	if ip := strings.TrimSpace(os.Getenv("QQTV_LAN_DNS_IP")); ip != "" {
		return ip
	}
	return "192.168.1.10"
}

var (
	lanDNSListenIP   = lanDNSIPFromEnv()
	lanDNSPort       = 53
	lanDNSTCPPort    = 15353
	lanDNSTestServer = net.JoinHostPort(lanDNSListenIP, "53")
)

type dnsRecord struct {
	Domain string `json:"domain"`
	IP     string `json:"ip"`
}

type dnsConfig struct {
	Records   []dnsRecord `json:"records"`
	Upstreams []string    `json:"upstreams"`
	TTL       int         `json:"ttl"`
}

type dnsHelperStatus struct {
	OK         bool           `json:"ok"`
	Service    string         `json:"service"`
	ListenHost string         `json:"listenHost"`
	ListenPort int            `json:"listenPort"`
	TCPPort    int            `json:"tcpPort"`
	StartedAt  string         `json:"startedAt"`
	UpdatedAt  string         `json:"updatedAt"`
	ReloadedAt string         `json:"reloadedAt"`
	Records    []dnsRecord    `json:"records"`
	Upstreams  []string       `json:"upstreams"`
	TTL        int            `json:"ttl"`
	Stats      map[string]int `json:"stats"`
	LastError  string         `json:"lastError"`
	PID        int            `json:"pid"`
}

var (
	dnsLabelRe     = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	dnsUpstreamRe  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$`)
	dnsErrLoopback = fmt.Errorf("上游不能指向本机 DNS 监听地址 %s；本机 dnsmasq 请使用 127.0.0.1:53", lanDNSListenIP)
)

func defaultDNSConfig() dnsConfig {
	return dnsConfig{
		Records:   []dnsRecord{{Domain: "qqtv.local", IP: lanDNSListenIP}},
		Upstreams: []string{"127.0.0.1:53", "223.5.5.5:53", "223.6.6.6:53", "119.29.29.29:53"},
		TTL:       60,
	}
}

func normalizeDNSDomain(value string) (string, error) {
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	if domain == "" {
		return "", errors.New("域名不能为空")
	}
	if len(domain) > 253 {
		return "", fmt.Errorf("域名过长：%s", value)
	}
	wildcard := strings.HasPrefix(domain, "*.")
	body := domain
	if wildcard {
		body = strings.TrimPrefix(domain, "*.")
	}
	labels := strings.Split(body, ".")
	for _, label := range labels {
		if !dnsLabelRe.MatchString(label) {
			return "", fmt.Errorf("域名格式无效：%s", value)
		}
	}
	return domain, nil
}

func normalizeDNSIPv4(value string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(value))
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("IPv4 地址无效：%s", value)
	}
	return ip.To4().String(), nil
}

func normalizeDNSUpstream(value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return "", errors.New("上游 DNS 不能为空")
	}
	host, port := raw, "53"
	if strings.Contains(raw, "#") {
		idx := strings.LastIndex(raw, "#")
		host, port = strings.TrimSpace(raw[:idx]), strings.TrimSpace(raw[idx+1:])
	} else if strings.Count(raw, ":") == 1 {
		idx := strings.LastIndex(raw, ":")
		host, port = strings.TrimSpace(raw[:idx]), strings.TrimSpace(raw[idx+1:])
	}
	host = strings.ToLower(host)
	if host == "" || len(host) > 253 {
		return "", fmt.Errorf("上游地址无效：%s", value)
	}
	var portNum int
	if _, err := fmt.Sscanf(port, "%d", &portNum); err != nil || portNum < 1 || portNum > 65535 || fmt.Sprintf("%d", portNum) != port {
		return "", fmt.Errorf("上游端口无效：%s", value)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.To4() == nil {
			return "", fmt.Errorf("上游暂只支持 IPv4 或主机名：%s", value)
		}
		host = ip.To4().String()
	} else if !dnsUpstreamRe.MatchString(host) || strings.Contains(host, "..") {
		return "", fmt.Errorf("上游地址无效：%s", value)
	}
	if host == lanDNSListenIP || host == "0.0.0.0" {
		return "", dnsErrLoopback
	}
	if (host == "127.0.0.1" || host == "localhost") && portNum != lanDNSPort {
		return "", errors.New("本机上游仅支持 127.0.0.1:53（NAS dnsmasq）")
	}
	return fmt.Sprintf("%s:%d", host, portNum), nil
}

func normalizeDNSConfig(raw dnsConfig) (dnsConfig, error) {
	if len(raw.Records) > 200 {
		return dnsConfig{}, errors.New("自定义记录最多 200 条")
	}
	cfg := dnsConfig{Records: make([]dnsRecord, 0, len(raw.Records)), TTL: raw.TTL}
	seen := map[string]bool{}
	for _, rec := range raw.Records {
		domain, err := normalizeDNSDomain(rec.Domain)
		if err != nil {
			return dnsConfig{}, err
		}
		ip, err := normalizeDNSIPv4(rec.IP)
		if err != nil {
			return dnsConfig{}, err
		}
		if seen[domain] {
			return dnsConfig{}, fmt.Errorf("域名重复：%s", domain)
		}
		seen[domain] = true
		cfg.Records = append(cfg.Records, dnsRecord{Domain: domain, IP: ip})
	}
	if len(raw.Upstreams) == 0 {
		return dnsConfig{}, errors.New("至少保留一个上游 DNS")
	}
	if len(raw.Upstreams) > 8 {
		return dnsConfig{}, errors.New("上游 DNS 最多 8 个")
	}
	seenUp := map[string]bool{}
	for _, item := range raw.Upstreams {
		up, err := normalizeDNSUpstream(item)
		if err != nil {
			return dnsConfig{}, err
		}
		if seenUp[up] {
			continue
		}
		seenUp[up] = true
		cfg.Upstreams = append(cfg.Upstreams, up)
	}
	if cfg.TTL == 0 {
		cfg.TTL = 60
	}
	if cfg.TTL < 10 || cfg.TTL > 3600 {
		return dnsConfig{}, errors.New("TTL 需在 10 到 3600 秒之间")
	}
	return cfg, nil
}

func (a *App) dnsRuntimeDir() string {
	return filepath.Join(a.root, "runtime", "qqtv-lan-dns")
}

func (a *App) dnsConfigPath() string {
	return filepath.Join(a.dnsRuntimeDir(), "config.json")
}

func (a *App) dnsStatusPath() string {
	return filepath.Join(a.dnsRuntimeDir(), "status.json")
}

func (a *App) loadDNSConfigFile() (dnsConfig, string) {
	b, err := os.ReadFile(a.dnsConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return defaultDNSConfig(), ""
	}
	if err != nil {
		return defaultDNSConfig(), "读取配置文件失败：" + err.Error()
	}
	var raw dnsConfig
	if err := json.Unmarshal(b, &raw); err != nil {
		return defaultDNSConfig(), "配置文件 JSON 无效：" + err.Error()
	}
	cfg, err := normalizeDNSConfig(raw)
	if err != nil {
		return defaultDNSConfig(), "配置文件无效：" + err.Error()
	}
	return cfg, ""
}

func writeAtomicFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (a *App) readDNSStatus() (dnsHelperStatus, bool, int) {
	var st dnsHelperStatus
	b, err := os.ReadFile(a.dnsStatusPath())
	if err != nil {
		return st, false, -1
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, false, -1
	}
	updated, err := time.Parse(time.RFC3339, st.UpdatedAt)
	if err != nil {
		return st, false, -1
	}
	age := int(time.Since(updated).Seconds())
	if age < 0 {
		age = 0
	}
	fresh := st.OK && age <= 20 && st.ListenHost == lanDNSListenIP && st.ListenPort == lanDNSPort && st.TCPPort == lanDNSTCPPort
	return st, fresh, age
}

func dnsConfigMatchesStatus(cfg dnsConfig, st dnsHelperStatus) bool {
	if st.TTL != cfg.TTL || len(st.Records) != len(cfg.Records) || len(st.Upstreams) != len(cfg.Upstreams) {
		return false
	}
	for i, rec := range cfg.Records {
		if i >= len(st.Records) || st.Records[i].Domain != rec.Domain || st.Records[i].IP != rec.IP {
			return false
		}
	}
	for i, up := range cfg.Upstreams {
		if i >= len(st.Upstreams) || st.Upstreams[i] != up {
			return false
		}
	}
	return true
}

func (a *App) dnsConfigView() map[string]any {
	cfg, cfgErr := a.loadDNSConfigFile()
	st, running, age := a.readDNSStatus()
	applied := running && dnsConfigMatchesStatus(cfg, st)
	view := map[string]any{
		"ok":              true,
		"listenAddress":   lanDNSListenIP,
		"listenPort":      lanDNSPort,
		"tcpPort":         lanDNSTCPPort,
		"config":          cfg,
		"running":         running,
		"applied":         applied,
		"statusAgeSec":    age,
		"defaultUpstream": "127.0.0.1:53",
		"configPath":      "runtime/qqtv-lan-dns/config.json",
	}
	if cfgErr != "" {
		view["configError"] = cfgErr
	}
	if b, err := os.ReadFile(a.dnsStatusPath()); err == nil {
		var raw map[string]any
		if json.Unmarshal(b, &raw) == nil {
			view["status"] = raw
		}
	}
	if age >= 0 {
		view["statusAgeSec"] = age
	}
	return view
}

func (a *App) handleDNSConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, a.dnsConfigView())
	case http.MethodPost:
		var body dnsConfig
		if err := decodeJSONBody(r, &body, 1<<20); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		cfg, err := normalizeDNSConfig(body)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			writeErr(w, 500, "序列化配置失败")
			return
		}
		data = append(data, '\n')
		if err := writeAtomicFile(a.dnsConfigPath(), data); err != nil {
			writeErr(w, 500, "保存 DNS 配置失败："+err.Error())
			return
		}
		log.Printf("dns config saved: %d records, %d upstreams, ttl=%d", len(cfg.Records), len(cfg.Upstreams), cfg.TTL)
		writeJSON(w, 200, map[string]any{
			"ok":     true,
			"config": cfg,
			"saved":  true,
			"note":   "DNS 助手约 1 秒内自动重载配置",
		})
	default:
		writeErr(w, 405, "仅支持 GET / POST")
	}
}

func skipDNSName(msg []byte, off int) (int, error) {
	for {
		if off >= len(msg) {
			return 0, errors.New("DNS 名称越界")
		}
		length := int(msg[off])
		if length == 0 {
			return off + 1, nil
		}
		if length&0xC0 == 0xC0 {
			if off+1 >= len(msg) {
				return 0, errors.New("DNS 压缩指针越界")
			}
			return off + 2, nil
		}
		if length&0xC0 != 0 || off+1+length > len(msg) {
			return 0, errors.New("DNS 名称格式错误")
		}
		off += 1 + length
	}
}

func parseDNSAnswers(msg []byte) ([]string, int, error) {
	if len(msg) < 12 {
		return nil, 0, errors.New("DNS 响应过短")
	}
	rcode := int(msg[3] & 0x0F)
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	off := 12
	var err error
	for i := 0; i < qd; i++ {
		off, err = skipDNSName(msg, off)
		if err != nil {
			return nil, rcode, err
		}
		if off+4 > len(msg) {
			return nil, rcode, errors.New("DNS 问题区越界")
		}
		off += 4
	}
	answers := make([]string, 0, an)
	for i := 0; i < an; i++ {
		off, err = skipDNSName(msg, off)
		if err != nil {
			return nil, rcode, err
		}
		if off+10 > len(msg) {
			return nil, rcode, errors.New("DNS 回答区越界")
		}
		typ := binary.BigEndian.Uint16(msg[off : off+2])
		class := binary.BigEndian.Uint16(msg[off+2 : off+4])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8 : off+10]))
		off += 10
		if off+rdlen > len(msg) {
			return nil, rcode, errors.New("DNS 记录数据越界")
		}
		if class == 1 && typ == 1 && rdlen == 4 {
			answers = append(answers, "A "+net.IP(msg[off:off+4]).String())
		} else if class == 1 && typ == 28 && rdlen == 16 {
			answers = append(answers, "AAAA "+net.IP(msg[off:off+16]).String())
		} else if class == 1 && typ == 5 {
			answers = append(answers, "CNAME")
		}
		off += rdlen
	}
	return answers, rcode, nil
}

func queryDNSA(server, domain string) ([]string, int, int64, error) {
	conn, err := net.DialTimeout("udp", server, 2*time.Second)
	if err != nil {
		return nil, 0, 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	id := uint16(time.Now().UnixNano())
	msg := make([]byte, 12, 64)
	binary.BigEndian.PutUint16(msg[0:2], id)
	binary.BigEndian.PutUint16(msg[2:4], 0x0100)
	binary.BigEndian.PutUint16(msg[4:6], 1)
	for _, label := range strings.Split(strings.TrimSuffix(domain, "."), ".") {
		if len(label) == 0 || len(label) > 63 {
			return nil, 0, 0, errors.New("域名标签无效")
		}
		msg = append(msg, byte(len(label)))
		msg = append(msg, label...)
	}
	msg = append(msg, 0, 0, 1, 0, 1)
	start := time.Now()
	if _, err := conn.Write(msg); err != nil {
		return nil, 0, 0, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, 0, 0, err
	}
	elapsed := time.Since(start).Milliseconds()
	resp := buf[:n]
	if len(resp) >= 2 && binary.BigEndian.Uint16(resp[0:2]) != id {
		return nil, 0, elapsed, errors.New("DNS 响应 ID 不匹配")
	}
	answers, rcode, err := parseDNSAnswers(resp)
	if err != nil {
		return nil, rcode, elapsed, err
	}
	return answers, rcode, elapsed, nil
}

func dnsRcodeText(rcode int) string {
	switch rcode {
	case 0:
		return "NOERROR"
	case 2:
		return "SERVFAIL"
	case 3:
		return "NXDOMAIN"
	case 5:
		return "REFUSED"
	default:
		return fmt.Sprintf("RCODE %d", rcode)
	}
}

func (a *App) handleDNSTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "仅支持 POST")
		return
	}
	var body struct {
		Domain string `json:"domain"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	domain, err := normalizeDNSDomain(body.Domain)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if strings.HasPrefix(domain, "*.") {
		writeErr(w, 400, "测试解析请填写具体域名，不要使用通配符")
		return
	}
	answers, rcode, ms, err := queryDNSA(lanDNSTestServer, domain)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "domain": domain, "error": "解析请求失败：" + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":        rcode == 0,
		"domain":    domain,
		"rcode":     rcode,
		"rcodeText": dnsRcodeText(rcode),
		"answers":   answers,
		"ms":        ms,
	})
}
