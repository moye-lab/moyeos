package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moyeos/internal/ipc"
)

func TestBypassGeneration(t *testing.T) {
	files := generateFiles(bypassConfig())
	nw := files["etc/systemd/network/10-moyeos-bypass.network"]
	for _, want := range []string{"Name=eth0", "DHCP=no", "Address=192.168.31.2/24",
		"Gateway=192.168.31.1", "IPv6AcceptRA=yes", "ConfigureWithoutCarrier=yes"} {
		if !strings.Contains(nw, want) {
			t.Errorf("bypass.network 缺 %q:\n%s", want, nw)
		}
	}
	sys := files["etc/sysctl.d/10-moyeos-forward.conf"]
	for _, want := range []string{"net.ipv4.ip_forward=1",
		"net.ipv4.conf.all.send_redirects=0", // 内核 all OR 接口，只关接口关不掉
		"net.ipv4.conf.eth0.send_redirects=0", "net.ipv4.conf.eth0.rp_filter=2"} {
		if !strings.Contains(sys, want) {
			t.Errorf("sysctl 缺 %q:\n%s", want, sys)
		}
	}
	if strings.Contains(sys, "ipv6") {
		t.Errorf("旁路由不许开 IPv6 转发:\n%s", sys)
	}
	nft := files["etc/moyeos/nftables.conf"]
	for _, want := range []string{
		`iifname "eth0" oifname "eth0" ip saddr 192.168.31.0/24 ip daddr != 192.168.31.0/24 counter accept`,
		`counter masquerade`,
		`iifname "docker0"`, `iifname "br-*"`, `oifname "docker0"`,
		`tcp dport { 8090, 22, 3389 }`, `udp dport 53`,
		"flush table inet moyeos",
	} {
		if !strings.Contains(nft, want) {
			t.Errorf("nft 缺 %q:\n%s", want, nft)
		}
	}
	if strings.Contains(nft, "flush ruleset") || strings.Contains(nft, "table ip ") {
		t.Error("nft 不许碰别人的表")
	}
	up := bypassConfig()
	up.Bypass.DNSMode = ipc.DNSModeUpstream
	if strings.Contains(generateFiles(up)["etc/moyeos/nftables.conf"], "dport 53") {
		t.Error("upstream 模式不该开本机 53")
	}
	// managed 集含 bypass 文件，模式切换整集清理才成立。
	found := false
	for _, f := range managedFiles {
		if f == "etc/systemd/network/10-moyeos-bypass.network" {
			found = true
		}
	}
	if !found {
		t.Error("bypass.network 不在 managedFiles")
	}
}

func checkByName(res ipc.PreflightResult, name string) ipc.PreflightCheck {
	for _, c := range res.Checks {
		if c.Name == name {
			return c
		}
	}
	return ipc.PreflightCheck{}
}

func TestPreflightHonesty(t *testing.T) {
	s := testNetdServer(t)
	a := s.applier
	a.interfaceAddrs = func(name string) ([]string, error) {
		if name == "eth0" {
			return []string{"192.168.31.55/24"}, nil
		}
		return nil, fmt.Errorf("no such interface")
	}
	a.interfaceMAC = func(string) string { return "aa:aa:aa:aa:aa:aa" }
	a.localIPs = func() []string { return []string{"192.168.31.55"} }
	a.run = func(name string, args ...string) (string, error) {
		return "", fmt.Errorf("ping: no reply") // 主路由不回 ICMP 是常事
	}

	// 网关 ARP 通但 ping 不通 = 可达；目标地址无应答 = warning 不是"空闲"。
	a.arpProbe = func(iface string, ip net.IP) (string, error) {
		if ip.String() == "192.168.31.1" {
			return "11:22:33:44:55:66", nil
		}
		return "", nil
	}
	res := s.preflight(bypassConfig())
	if res.Blocking {
		t.Fatalf("不应拦: %+v", res.Checks)
	}
	if c := checkByName(res, "gateway"); c.Status != "ok" {
		t.Errorf("ARP 通 ping 不通应判可达: %+v", c)
	}
	if c := checkByName(res, "address_conflict"); c.Status != "warning" || !strings.Contains(c.Detail, "no_reply") {
		t.Errorf("无应答应 warning/no_reply: %+v", c)
	}
	// 网关 ARP+ping 都没消息 = unknown，不报不存在、不拦。
	a.arpProbe = func(string, net.IP) (string, error) { return "", nil }
	res = s.preflight(bypassConfig())
	if c := checkByName(res, "gateway"); c.Status != "unknown" || res.Blocking {
		t.Errorf("网关沉默应 unknown 且不拦: %+v blocking=%v", c, res.Blocking)
	}
	// 别的 MAC 应答 = 真冲突，拦。
	a.arpProbe = func(iface string, ip net.IP) (string, error) {
		if ip.String() == "192.168.31.2" {
			return "de:ad:be:ef:00:01", nil
		}
		return "11:22:33:44:55:66", nil
	}
	res = s.preflight(bypassConfig())
	if c := checkByName(res, "address_conflict"); c.Status != "error" || !res.Blocking {
		t.Errorf("真冲突应拦: %+v", c)
	}
	// 本机已持有目标 IP（同 IP 改模式）不是冲突，连 ARP 都不该定罪。
	a.localIPs = func() []string { return []string{"192.168.31.2"} }
	res = s.preflight(bypassConfig())
	if c := checkByName(res, "address_conflict"); c.Status != "ok" {
		t.Errorf("本机持有应 ok: %+v", c)
	}
	// 接口不存在 = error（1.0.1 要到健康检查才失败回滚）。
	cfg := bypassConfig()
	cfg.Bypass.Interface = "ens99"
	if res = s.preflight(cfg); !res.Blocking {
		t.Error("接口不存在应拦")
	}
	// 主路由静态 WAN 网关出网段：预检补 1.0.1 缺口。
	r := validConfig()
	r.Interfaces[0].IPv4 = ipc.IPv4Config{Mode: "static", Address: "192.168.1.2/24", Gateway: "10.9.9.1"}
	s.applier.interfaceAddrs = func(string) ([]string, error) { return nil, nil }
	if res = s.preflight(r); !res.Blocking {
		t.Errorf("WAN 网关出网段应拦: %+v", res.Checks)
	}
}

func TestARPFrameAndDNSQuery(t *testing.T) {
	mac, _ := net.ParseMAC("aa:bb:cc:dd:ee:ff")
	frame := arpRequestFrame(mac, net.ParseIP("192.168.31.55"), net.ParseIP("192.168.31.1"))
	if len(frame) != 42 || frame[12] != 0x08 || frame[13] != 0x06 || frame[21] != 1 {
		t.Fatalf("ARP 请求帧格式不对: % x", frame)
	}
	// 造一个应答：oper=2，spa=网关。
	reply := arpRequestFrame(net.HardwareAddr{0x11, 0x22, 0x33, 0x44, 0x55, 0x66},
		net.ParseIP("192.168.31.1"), net.ParseIP("192.168.31.55"))
	reply[21] = 2
	got, ok := parseARPReply(reply, net.ParseIP("192.168.31.1"))
	if !ok || got != "11:22:33:44:55:66" {
		t.Errorf("ARP 应答解析 = %q %v", got, ok)
	}
	if _, ok := parseARPReply(reply, net.ParseIP("192.168.31.9")); ok {
		t.Error("别人的应答不该认")
	}
	if _, ok := parseARPReply(frame, net.ParseIP("192.168.31.55")); ok {
		t.Error("请求帧不该当应答")
	}
	q := dnsQuery(0x4d59, "example.com")
	if q[0] != 0x4d || q[1] != 0x59 || q[12] != 7 || q[len(q)-1] != 1 {
		t.Errorf("DNS 查询格式不对: % x", q)
	}
}

func TestBypassHealthCheckDispatch(t *testing.T) {
	s := testNetdServer(t)
	a := s.applier
	a.healthWait = 100 * time.Millisecond
	a.interfaceAddrs = func(string) ([]string, error) { return []string{"192.168.31.2/24"}, nil }
	a.arpProbe = func(string, net.IP) (string, error) { return "11:22:33:44:55:66", nil }
	a.dnsProbe = func(string) error { return nil }
	a.run = func(name string, args ...string) (string, error) {
		if name == "ip" {
			return "default via 192.168.31.1 dev eth0 proto static", nil
		}
		return "active", nil
	}
	if err := a.defaultHealthCheck(bypassConfig()); err != nil {
		t.Fatalf("健康旁路由应过: %v", err)
	}
	// 无 LAN 不再免检：地址没上接口必须失败。
	a.interfaceAddrs = func(string) ([]string, error) { return []string{"192.168.31.55/24"}, nil }
	if err := a.defaultHealthCheck(bypassConfig()); err == nil {
		t.Error("地址不在接口上应失败")
	}
	a.interfaceAddrs = func(string) ([]string, error) { return []string{"192.168.31.2/24"}, nil }
	a.run = func(name string, args ...string) (string, error) { return "", fmt.Errorf("none") }
	a.arpProbe = func(string, net.IP) (string, error) { return "", nil }
	if err := a.defaultHealthCheck(bypassConfig()); err == nil {
		t.Error("无默认路由应失败")
	}
	if err := a.defaultHealthCheck(desktopConfig()); err != nil {
		t.Errorf("桌面无静态门槛: %v", err)
	}
}

func TestModeNetworkState(t *testing.T) {
	s := testNetdServer(t)
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatalf("apply bypass: %+v", resp.Error)
	}
	st := s.networkState()
	if !st.Initialized || st.Mode != ipc.ModeBypass || st.ManagementIP != "192.168.31.2" ||
		st.Gateway != "192.168.31.1" || st.DNSService != "moyeos-dnsmasq" || !st.NATConfigured ||
		!st.ForwardingConfigured || st.DHCPEnabled {
		t.Fatalf("旁路由状态不对: %+v", st)
	}
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	st = s.networkState()
	if !st.Initialized || st.Mode != ipc.ModeDesktop || st.ForwardingConfigured || st.NATConfigured {
		t.Fatalf("桌面状态不对: %+v", st)
	}
	// 残留路由文件 = 清理没做完，不报初始化。
	stale := filepath.Join(s.applier.prefix, "etc/moyeos/nftables.conf")
	_ = os.MkdirAll(filepath.Dir(stale), 0o755)
	_ = os.WriteFile(stale, []byte("old"), 0o640)
	if st = s.networkState(); st.Initialized {
		t.Errorf("有残留文件不该初始化: %+v", st)
	}
	_ = os.Remove(stale)
	// 未选模式
	s2 := testNetdServer(t)
	if st = s2.networkState(); st.Mode != "" || len(st.Reasons) == 0 || st.Reasons[0] != "mode_unselected" {
		t.Errorf("未选状态不对: %+v", st)
	}
}

// ---- 180 秒窗口（短窗口注入跑时序，真值 180s 阶段 3 VM 实测）----

func guardedSetup(t *testing.T, window time.Duration) *server {
	t.Helper()
	s := testNetdServer(t)
	s.confirmWindow = window
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatalf("初始旁路由: %+v", resp.Error)
	}
	return s
}

func movedBypass() ipc.Config {
	cfg := bypassConfig()
	cfg.Bypass.Address = "192.168.31.3/24" // 远程改 IP .2 -> .3
	return cfg
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second) // 长跑占核+race 慢速，余量给足
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等不到: %s", what)
}

func TestConfirmWindowExpiryRestores(t *testing.T) {
	s := guardedSetup(t, 150*time.Millisecond)
	// 无二次确认拒绝
	resp := call(t, s, ipc.MethodApplyGuarded, ipc.GuardedApplyParams{Config: movedBypass()})
	if resp.OK || resp.Error.Code != "second_confirmation_required" {
		t.Fatalf("无二次确认应拒: %+v", resp)
	}
	resp = call(t, s, ipc.MethodApplyGuarded,
		ipc.GuardedApplyParams{Config: movedBypass(), SecondConfirmation: true})
	if !resp.OK {
		t.Fatalf("guarded apply: %+v", resp.Error)
	}
	var res ipc.ApplyResult
	_ = json.Unmarshal(resp.Result, &res)
	if res.Pending == nil || res.Pending.NewManagementIP != "192.168.31.3" ||
		res.Pending.OldManagementIP != "192.168.31.2" {
		t.Fatalf("pending 信息不对: %+v", res.Pending)
	}
	// 窗口内其他变更被拦；状态能拿到确认 id（重连后 UI 靠它）
	if r := call(t, s, ipc.MethodApplyConfig, desktopConfig()); r.OK ||
		r.Error.Code != "pending_confirmation" {
		t.Errorf("窗口内 apply 应拦: %+v", r)
	}
	resp = call(t, s, ipc.MethodGetStatus, nil)
	var st ipc.Status
	_ = json.Unmarshal(resp.Result, &st)
	if st.PendingApply == nil || st.PendingApply.ID != res.Pending.ID {
		t.Errorf("状态应带 pending: %+v", st.PendingApply)
	}
	// 没人确认（Panel/浏览器根本不在链路里）→ 超时自动恢复 .2
	waitFor(t, "超时回滚到 .2", func() bool {
		cfg, err := s.store.load()
		return err == nil && managementIP(cfg) == "192.168.31.2"
	})
	nw, _ := os.ReadFile(filepath.Join(s.applier.prefix, "etc/systemd/network/10-moyeos-bypass.network"))
	if !strings.Contains(string(nw), "Address=192.168.31.2/24") {
		t.Errorf("回滚后生成文件应是旧 IP:\n%s", nw)
	}
	if p, _ := s.loadPending(); p != nil {
		t.Error("回滚后 pending 应清掉")
	}
}

func TestConfirmWindowConfirmKeeps(t *testing.T) {
	s := guardedSetup(t, 2*time.Second)
	resp := call(t, s, ipc.MethodApplyGuarded,
		ipc.GuardedApplyParams{Config: movedBypass(), SecondConfirmation: true})
	var res ipc.ApplyResult
	_ = json.Unmarshal(resp.Result, &res)
	if r := call(t, s, ipc.MethodConfirmApply, ipc.ConfirmApplyParams{ID: "wrong"}); r.OK {
		t.Error("错 id 不该确认")
	}
	if r := call(t, s, ipc.MethodConfirmApply, ipc.ConfirmApplyParams{ID: res.Pending.ID}); !r.OK {
		t.Fatalf("确认应成功: %+v", r.Error)
	}
	time.Sleep(2300 * time.Millisecond) // 过了原截止也不回滚
	if cfg, _ := s.store.load(); managementIP(cfg) != "192.168.31.3" {
		t.Error("确认后被回滚了")
	}
}

// netd 重启：新 server 同一批路径（进程内存全丢，只剩磁盘状态）。
func restartServer(s *server, window time.Duration) *server {
	return &server{
		store: s.store, applier: s.applier, apps: s.apps,
		setupMarker: s.setupMarker, autologinCfg: s.autologinCfg,
		confirmWindow: window, startedAt: time.Now(),
		setPassword: s.setPassword, addToGroup: s.addToGroup, removeFile: s.removeFile,
	}
}

func TestConfirmWindowNetdRestart(t *testing.T) {
	// 未到期重启：按剩余时间续跑，到期照样回滚（不重新给满、不取消）。
	s := guardedSetup(t, 2500*time.Millisecond)
	resp := call(t, s, ipc.MethodApplyGuarded,
		ipc.GuardedApplyParams{Config: movedBypass(), SecondConfirmation: true})
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	if s.pendingTimer != nil {
		s.pendingTimer.Stop() // 模拟进程死掉：定时器没了，只有磁盘状态
	}
	s2 := restartServer(s, 2500*time.Millisecond)
	if s2.recoverPending() {
		t.Fatal("未到期不应在启动时回滚")
	}
	waitFor(t, "重启续跑到期回滚", func() bool {
		cfg, err := s2.store.load()
		return err == nil && managementIP(cfg) == "192.168.31.2"
	})

	// 已到期才重启：启动裁定立即回滚，且不许 bootRecover 新配置。
	s = guardedSetup(t, 100*time.Millisecond)
	resp = call(t, s, ipc.MethodApplyGuarded,
		ipc.GuardedApplyParams{Config: movedBypass(), SecondConfirmation: true})
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	s.pendingTimer.Stop()
	time.Sleep(180 * time.Millisecond)
	s2 = restartServer(s, 100*time.Millisecond)
	if !s2.recoverPending() {
		t.Fatal("已到期启动应回滚并拦 bootRecover")
	}
	if cfg, _ := s2.store.load(); managementIP(cfg) != "192.168.31.2" {
		t.Error("到期重启没恢复旧 IP")
	}

	// 应用中途死掉（phase=applying）：启动按未确认回滚。
	s = guardedSetup(t, time.Hour)
	p := &pendingApply{ID: "x", Phase: "applying", OldConfig: bypassConfig(),
		NewConfig: movedBypass(), DeadlineMs: time.Now().Add(time.Hour).UnixMilli()}
	if _, err := s.store.persist(movedBypass()); err != nil {
		t.Fatal(err)
	}
	if err := s.savePending(p); err != nil {
		t.Fatal(err)
	}
	s2 = restartServer(s, time.Hour)
	if !s2.recoverPending() {
		t.Fatal("applying 残留应回滚")
	}
	if cfg, _ := s2.store.load(); managementIP(cfg) != "192.168.31.2" {
		t.Error("applying 残留没恢复")
	}
}
