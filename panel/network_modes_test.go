package main

// 1.0.2 步骤 6 单测：来源判定（隧道转发头=远程）、可达性比对、
// 远程普通 apply 被服务端拦、guarded/pending/preflight 接线、
// 错误码透传、检测解析、docker0 不进局域网列表。假 netd 是真
// unix socket + 真 IPC JSON，只替掉 netd 进程本身。

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"moyeos/internal/ipc"
)

type fakeNetd struct {
	mu      sync.Mutex
	methods []string
	current ipc.Config
	// fail 非空时对应方法回这个错误码
	fail map[string]string
}

func (f *fakeNetd) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.methods...)
}

func startFakeNetd(t *testing.T, f *fakeNetd) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "netd.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var req ipc.Request
				_ = json.Unmarshal(line, &req)
				f.mu.Lock()
				f.methods = append(f.methods, req.Method)
				failCode := f.fail[req.Method]
				current := f.current
				f.mu.Unlock()
				var resp ipc.Response
				if failCode != "" {
					resp = ipc.Response{OK: false, Error: &ipc.Error{Code: failCode, Message: "fake " + failCode}}
				} else {
					var result any
					switch req.Method {
					case ipc.MethodGetConfig:
						result = current
					case ipc.MethodPreflightConfig:
						result = ipc.PreflightResult{
							Mode: ipc.ModeBypass,
							Checks: []ipc.PreflightCheck{
								{Name: "gateway", Status: "unknown", Detail: "ARP 无应答且 ping 不通，无法确定网关是否存在"},
							},
							CurrentManagementIP: "192.168.31.50", NewManagementIP: "192.168.31.2",
							ManagementIPChanges: true,
						}
					case ipc.MethodApplyGuarded:
						result = ipc.ApplyResult{AppliedToNetwork: true,
							Pending: &ipc.PendingApplyInfo{ID: "p1", Phase: "awaiting_confirm",
								SecondsRemaining: 180, NewManagementIP: "192.168.31.2"}}
					case ipc.MethodPrepareDowngrade:
						result = ipc.PrepareDowngradeResult{CurrentMode: effectiveModeOf(current)}
					case ipc.MethodGetStatus:
						result = ipc.Status{PendingApply: &ipc.PendingApplyInfo{ID: "p1", SecondsRemaining: 123}}
					default:
						result = ipc.ApplyResult{AppliedToNetwork: true, ConfigPersisted: true, PersistVerified: true}
					}
					raw, _ := json.Marshal(result)
					resp = ipc.Response{OK: true, Result: raw}
				}
				_ = json.NewEncoder(conn).Encode(resp)
			}(conn)
		}
	}()
	return path
}

func modeTestServer(t *testing.T, f *fakeNetd) (*server, string) {
	t.Helper()
	s, token := testServer(t)
	s.netd = &netdClient{socketPath: startFakeNetd(t, f)}
	return s, token
}

// doReqAs 指定来源（remoteAddr + 额外头）发请求。
func doReqAs(t *testing.T, s *server, method, path, body, cookie, remote string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "192.168.31.2:8090"
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	rec := httptest.NewRecorder()
	s.newMux().ServeHTTP(rec, req)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec.Code, parsed
}

func bypassCfg(addr string) ipc.Config {
	c := ipc.DefaultConfig()
	c.Mode = ipc.ModeBypass
	c.Bypass = &ipc.BypassConfig{Interface: "enp1s0", Address: addr,
		Gateway: "192.168.31.1", DNSMode: ipc.DNSModeMoyeOS}
	c.DNS.Upstreams = []string{"223.5.5.5"}
	return c
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRemoteDetection(t *testing.T) {
	mk := func(remote string, h map[string]string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{"Tauri/本机裸回环", mk("127.0.0.1:5000", nil), false},
		{"IPv6 回环", mk("[::1]:5000", nil), false},
		{"LAN 浏览器", mk("192.168.31.50:5000", nil), true},
		{"隧道回环+CF 头", mk("127.0.0.1:5000", map[string]string{"Cf-Connecting-Ip": "203.0.113.9"}), true},
		{"反代回环+XFF", mk("127.0.0.1:5000", map[string]string{"X-Forwarded-For": "192.168.31.50"}), true},
		{"空转发头不算", mk("127.0.0.1:5000", map[string]string{"X-Forwarded-For": " "}), false},
	}
	for _, c := range cases {
		if got := isRemoteRequest(c.req); got != c.want {
			t.Errorf("%s: remote=%v want %v", c.name, got, c.want)
		}
	}
}

func TestReachabilityComparison(t *testing.T) {
	old := bypassCfg("192.168.31.2/24")
	if mayAffectReachability(old, bypassCfg("192.168.31.2/24")) {
		t.Error("相同配置不该判可达性变化")
	}
	if !mayAffectReachability(old, bypassCfg("192.168.31.3/24")) {
		t.Error("换管理 IP 必须判变化")
	}
	sameIPNewGW := bypassCfg("192.168.31.2/24")
	sameIPNewGW.Bypass.Gateway = "192.168.31.254"
	if !mayAffectReachability(old, sameIPNewGW) {
		t.Error("同 IP 换网关同样可能失联（08 §1 下限不是上限）")
	}
	desktop := ipc.DefaultConfig()
	desktop.Mode = ipc.ModeDesktop
	if !mayAffectReachability(old, desktop) {
		t.Error("换模式必须判变化")
	}
	// 只改 DNS 上游：不动地址/路由
	dnsOnly := bypassCfg("192.168.31.2/24")
	dnsOnly.DNS.Upstreams = []string{"114.114.114.114"}
	if mayAffectReachability(old, dnsOnly) {
		t.Error("只改 DNS 上游不该进确认窗口")
	}
	// 主路由：前端整份回传（空切片、未启用 IPv6 残留前缀）+ 加端口转发
	router := ipc.DefaultConfig()
	router.Interfaces = []ipc.InterfaceConfig{
		{Name: "enp1s0", Role: ipc.RoleWAN, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
		{Name: "enp2s0", Role: ipc.RoleLAN, IPv4: ipc.IPv4Config{Mode: "static", Address: "192.168.50.1/24"}},
	}
	router.DHCP.Enabled = true
	roundTrip := router
	roundTrip.Mode = ipc.ModeRouter // 旧配置无 mode vs 显式 router：同一模式
	roundTrip.VLANs = []ipc.VLANConfig{}
	roundTrip.Bridges = []ipc.BridgeConfig{}
	roundTrip.StaticRoutes = []ipc.StaticRoute{}
	roundTrip.IPv6 = ipc.IPv6Config{LANPrefix: "fd00:50::/64"}
	roundTrip.Failover = ipc.FailoverConfig{CheckTarget: "223.5.5.5"}
	roundTrip.PortForwards = []ipc.PortForward{{Name: "web", Proto: "tcp", WANPort: 8080, LANIP: "192.168.50.10", LANPort: 80, Enabled: true}}
	roundTrip.DHCP.PoolStart = "192.168.50.120"
	roundTrip.Interfaces = []ipc.InterfaceConfig{router.Interfaces[1], router.Interfaces[0]} // 顺序不同
	if mayAffectReachability(router, roundTrip) {
		t.Error("远程改端口转发/DHCP 池不该被误拦（空切片/顺序/残留参数）")
	}
	lanMoved := roundTrip
	lanMoved.Interfaces = []ipc.InterfaceConfig{
		{Name: "enp1s0", Role: ipc.RoleWAN, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
		{Name: "enp2s0", Role: ipc.RoleLAN, IPv4: ipc.IPv4Config{Mode: "static", Address: "192.168.60.1/24"}},
	}
	if !mayAffectReachability(router, lanMoved) {
		t.Error("换 LAN 网段必须判变化")
	}
}

func TestRemotePlainApplyRefusedLocalAllowed(t *testing.T) {
	f := &fakeNetd{current: bypassCfg("192.168.31.2/24")}
	s, token := modeTestServer(t, f)
	newCfg := jsonOf(t, bypassCfg("192.168.31.3/24"))

	code, body := doReqAs(t, s, "POST", "/api/v1/network/apply", newCfg, token, "192.168.31.50:5000", nil)
	if code != http.StatusConflict || body["error"].(map[string]any)["code"] != "guarded_apply_required" {
		t.Fatalf("远程换 IP 普通 apply 应 409 guarded_apply_required，得 %d %+v", code, body)
	}
	// 隧道（回环+CF 头）同样拦
	code, _ = doReqAs(t, s, "POST", "/api/v1/network/apply", newCfg, token, "127.0.0.1:5000",
		map[string]string{"Cf-Connecting-Ip": "203.0.113.9"})
	if code != http.StatusConflict {
		t.Fatalf("隧道换 IP 普通 apply 应 409，得 %d", code)
	}
	for _, m := range f.seen() {
		if m == ipc.MethodApplyConfig {
			t.Fatal("被拦的远程 apply 不许到达 netd")
		}
	}
	// 本机桌面：普通 apply 放行
	code, _ = doReqAs(t, s, "POST", "/api/v1/network/apply", newCfg, token, "127.0.0.1:5000", nil)
	if code != http.StatusOK {
		t.Fatalf("本机普通 apply 应 200，得 %d", code)
	}
	// 远程只改 DNS 上游：放行
	dnsOnly := bypassCfg("192.168.31.2/24")
	dnsOnly.DNS.Upstreams = []string{"114.114.114.114"}
	code, _ = doReqAs(t, s, "POST", "/api/v1/network/apply", jsonOf(t, dnsOnly), token, "192.168.31.50:5000", nil)
	if code != http.StatusOK {
		t.Fatalf("远程只改 DNS 上游应 200，得 %d", code)
	}
	// 远程普通回滚：目标未知，拦
	code, _ = doReqAs(t, s, "POST", "/api/v1/network/rollback", "", token, "192.168.31.50:5000", nil)
	if code != http.StatusConflict {
		t.Fatalf("远程回滚应 409，得 %d", code)
	}
}

func TestGuardedFlowAndPendingEndpoints(t *testing.T) {
	f := &fakeNetd{current: bypassCfg("192.168.31.2/24")}
	s, token := modeTestServer(t, f)
	lan := "192.168.31.50:5000"

	// 预检：unknown 原样透传 + 路由决定
	code, body := doReqAs(t, s, "POST", "/api/v1/network/preflight",
		jsonOf(t, ipc.PreflightParams{Config: bypassCfg("192.168.31.3/24")}), token, lan, nil)
	if code != 200 || body["guarded_required"] != true || body["remote"] != true {
		t.Fatalf("preflight 路由决定错: %d %+v", code, body)
	}
	checks := body["preflight"].(map[string]any)["checks"].([]any)
	if checks[0].(map[string]any)["status"] != "unknown" {
		t.Fatalf("unknown 必须原样透传: %+v", checks)
	}
	// 本机预检：不强制 guarded
	_, body = doReqAs(t, s, "POST", "/api/v1/network/preflight",
		jsonOf(t, ipc.PreflightParams{Config: bypassCfg("192.168.31.3/24")}), token, "127.0.0.1:5000", nil)
	if body["guarded_required"] != false {
		t.Fatalf("本机不该强制 guarded: %+v", body)
	}

	// guarded 无二次确认：Panel 先拦，不到 netd
	code, body = doReqAs(t, s, "POST", "/api/v1/network/apply-guarded",
		jsonOf(t, ipc.GuardedApplyParams{Config: bypassCfg("192.168.31.3/24")}), token, lan, nil)
	if code != 400 || body["error"].(map[string]any)["code"] != "second_confirmation_required" {
		t.Fatalf("无二次确认应 400: %d %+v", code, body)
	}
	code, body = doReqAs(t, s, "POST", "/api/v1/network/apply-guarded",
		jsonOf(t, ipc.GuardedApplyParams{Config: bypassCfg("192.168.31.3/24"), SecondConfirmation: true}), token, lan, nil)
	if code != 200 || body["pending_apply"].(map[string]any)["id"] != "p1" {
		t.Fatalf("guarded 应回 pending: %d %+v", code, body)
	}
	// 状态带 pending（重连后 UI 靠它）
	code, body = doReqAs(t, s, "GET", "/api/v1/netd/status", "", token, lan, nil)
	if code != 200 || body["pending_apply"].(map[string]any)["seconds_remaining"] != float64(123) {
		t.Fatalf("status 应带 pending_apply: %d %+v", code, body)
	}
	for _, path := range []string{"/api/v1/network/pending/confirm", "/api/v1/network/pending/rollback"} {
		if code, _ := doReqAs(t, s, "POST", path, `{"id":"p1"}`, token, lan, nil); code != 200 {
			t.Fatalf("%s 应 200，得 %d", path, code)
		}
		if code, _ := doReqAs(t, s, "POST", path, `{}`, token, lan, nil); code != 400 {
			t.Fatalf("%s 无 id 应 400，得 %d", path, code)
		}
	}
	seen := strings.Join(f.seen(), ",")
	for _, want := range []string{ipc.MethodPreflightConfig, ipc.MethodApplyGuarded, ipc.MethodConfirmApply, ipc.MethodRollbackPending} {
		if !strings.Contains(seen, want) {
			t.Errorf("netd 未收到 %s（收到 %s）", want, seen)
		}
	}
}

func TestPendingConfirmationErrorCodePreserved(t *testing.T) {
	f := &fakeNetd{current: bypassCfg("192.168.31.2/24"),
		fail: map[string]string{ipc.MethodApplyConfig: "pending_confirmation"}}
	s, token := modeTestServer(t, f)
	code, body := doReqAs(t, s, "POST", "/api/v1/network/apply",
		jsonOf(t, bypassCfg("192.168.31.2/24")), token, "127.0.0.1:5000", nil)
	if code != http.StatusConflict || body["error"].(map[string]any)["code"] != "pending_confirmation" {
		t.Fatalf("pending_confirmation 应 409 且保留码: %d %+v", code, body)
	}
}

func TestNewEndpointsRequireAuthAndHostCheck(t *testing.T) {
	f := &fakeNetd{current: bypassCfg("192.168.31.2/24")}
	s, token := modeTestServer(t, f)
	paths := []struct{ method, path, body string }{
		{"GET", "/api/v1/network/detected", ""},
		{"POST", "/api/v1/network/preflight", `{"config":{}}`},
		{"POST", "/api/v1/network/apply-guarded", `{"config":{},"second_confirmation":true}`},
		{"POST", "/api/v1/network/pending/confirm", `{"id":"p1"}`},
		{"POST", "/api/v1/network/pending/rollback", `{"id":"p1"}`},
		{"POST", "/api/v1/network/prepare-downgrade", `{}`},
	}
	for _, p := range paths {
		if code, _ := doReqAs(t, s, p.method, p.path, p.body, "", "192.168.31.50:5000", nil); code != 401 {
			t.Errorf("%s 未登录应 401，得 %d", p.path, code)
		}
		// 恶意 Host（DNS rebinding）：登录了也 403
		req := httptest.NewRequest(p.method, p.path, strings.NewReader(p.body))
		req.Host = "evil.example.com"
		req.RemoteAddr = "192.168.31.50:5000"
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		rec := httptest.NewRecorder()
		s.newMux().ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("%s 恶意 Host 应 403，得 %d", p.path, rec.Code)
		}
		// 跨源 Origin：403
		if code, _ := doReqAs(t, s, p.method, p.path, p.body, token, "192.168.31.50:5000",
			map[string]string{"Origin": "http://evil.example.com"}); code != 403 {
			t.Errorf("%s 跨源应 403，得 %d", p.path, code)
		}
	}
}

func TestDowngradeRemoteGuard(t *testing.T) {
	f := &fakeNetd{current: bypassCfg("192.168.31.2/24")}
	s, token := modeTestServer(t, f)
	// 只查不改：远程可
	if code, _ := doReqAs(t, s, "POST", "/api/v1/network/prepare-downgrade", `{}`, token, "192.168.31.50:5000", nil); code != 200 {
		t.Fatalf("远程只查降级应 200，得 %d", code)
	}
	// bypass 下远程确认执行（会恢复旧配置换网络）：拦
	if code, _ := doReqAs(t, s, "POST", "/api/v1/network/prepare-downgrade", `{"confirm":true}`, token, "192.168.31.50:5000", nil); code != 409 {
		t.Fatalf("bypass 远程降级确认应 409，得 %d", code)
	}
	if code, _ := doReqAs(t, s, "POST", "/api/v1/network/prepare-downgrade", `{"confirm":true}`, token, "127.0.0.1:5000", nil); code != 200 {
		t.Fatalf("本机降级确认应 200，得 %d", code)
	}
}

func TestDetectedParsingAndRecommendation(t *testing.T) {
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\n" +
		"enp1s0\t00000000\t011FA8C0\t0003\t0\t0\t100\t00000000\n" + // 192.168.31.1
		"enp1s0\t00001FA8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\n" +
		"wlp2s0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\n" // 192.168.1.1
	routes := parseProcNetRoute(route)
	if routes["enp1s0"] != "192.168.31.1" || routes["wlp2s0"] != "192.168.1.1" {
		t.Fatalf("默认路由解析错: %+v", routes)
	}
	dns := parseResolvConf("# comment\nnameserver 127.0.0.1\nnameserver 192.168.31.1\nnameserver 223.5.5.5\n")
	if len(dns) != 2 || dns[0] != "192.168.31.1" {
		t.Fatalf("resolv.conf 应滤回环: %v", dns)
	}
	ifaces := []InterfaceInfo{
		{Name: "lo", IPs: []string{"127.0.0.1/8"}},
		{Name: "docker0", IPs: []string{"172.17.0.1/16"}},
		{Name: "enp1s0", Up: true, MAC: "aa", IPs: []string{"192.168.31.50/24", "fe80::1/64"}},
		{Name: "wlp2s0", IPs: []string{}},
	}
	d := buildDetected(ifaces, routes, dns, true)
	if d.WiredCount != 1 || d.WiFiCount != 1 || d.RecommendedMode != ipc.ModeBypass {
		t.Fatalf("单有线口应推荐旁路由: %+v", d)
	}
	if d.Interfaces[0].Gateway != "192.168.31.1" || d.Interfaces[0].IPv4[0] != "192.168.31.50/24" {
		t.Fatalf("预填值错: %+v", d.Interfaces)
	}
	if recommendedMode(2, 1) != ipc.ModeRouter || recommendedMode(0, 1) != ipc.ModeDesktop || recommendedMode(0, 0) != ipc.ModeDesktop {
		t.Error("推荐口径：双口主路由 / Wi-Fi-only 桌面")
	}
	// docker0 172.17.0.1 不进局域网列表（1.0.1 实测 bug）
	ips := lanIPsFrom(ifaces)
	if len(ips) != 1 || ips[0] != "192.168.31.50" {
		t.Fatalf("lanIPs 应只剩真实接口: %v", ips)
	}
}
