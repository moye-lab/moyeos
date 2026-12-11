package main

// 08 §2/§3 单测：假系统模拟 sysctl 运行时、DOCKER-USER 链、nft 表、
// 服务命令，验模式切换只清 MoyeOS 自己的、原值写回、Docker 例外。
// 真 Docker/真内核行为是阶段 3 VM 项（08 §6(a)），这里不冒充。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moyeos/internal/ipc"
)

type fakeSystem struct {
	sysctl       map[string]string
	dockerActive bool
	dockerChain  bool
	rules        []string // DOCKER-USER，-A 形态的 argv 串
	nftTable     bool
	commands     []string
}

func newFakeSystem() *fakeSystem {
	return &fakeSystem{
		sysctl: map[string]string{
			"net.ipv4.ip_forward":               "0",
			"net.ipv6.conf.all.forwarding":      "0",
			"net.ipv4.conf.all.send_redirects":  "1",
			"net.ipv4.conf.eth0.send_redirects": "1",
			"net.ipv4.conf.eth0.rp_filter":      "1",
			"net.ipv6.conf.eth0.accept_ra":      "1",
		},
		dockerActive: true,
		dockerChain:  true,
		rules: []string{
			"-A DOCKER-USER -i eth0 -o eth0 -m comment --comment user-own -j ACCEPT",
			"-A DOCKER-USER -s 172.17.0.0/16 -j RETURN",
		},
	}
}

func (f *fakeSystem) run(name string, args ...string) (string, error) {
	f.commands = append(f.commands, name+" "+strings.Join(args, " "))
	switch name {
	case "sysctl":
		if args[0] == "-n" {
			v, ok := f.sysctl[args[1]]
			if !ok {
				return "sysctl: cannot stat", fmt.Errorf("no such key")
			}
			return v, nil
		}
		k, v, _ := strings.Cut(args[1], "=")
		f.sysctl[k] = v
		return "", nil
	case "systemctl":
		if len(args) >= 2 && args[0] == "is-active" && args[1] == "docker" {
			if f.dockerActive {
				return "active", nil
			}
			return "inactive", fmt.Errorf("inactive")
		}
		if strings.Join(args, " ") == "restart moyeos-nftables" {
			f.nftTable = true
		}
		return "active", nil
	case "nft":
		if strings.Join(args, " ") == "delete table inet moyeos" {
			f.nftTable = false
		}
		return "", nil
	case "iptables":
		if !f.dockerChain {
			return "No chain", fmt.Errorf("no chain")
		}
		switch args[0] {
		case "-L":
			return "Chain DOCKER-USER", nil
		case "-S":
			return "-N DOCKER-USER\n" + strings.Join(f.rules, "\n"), nil
		case "-D":
			want := "-A " + strings.Join(args[1:], " ")
			for i, r := range f.rules {
				if r == want {
					f.rules = append(f.rules[:i], f.rules[i+1:]...)
					return "", nil
				}
			}
			return "Bad rule", fmt.Errorf("not found: %s", want)
		case "-I":
			// -I DOCKER-USER <n> <rest...>
			rule := "-A DOCKER-USER " + strings.Join(args[3:], " ")
			var n int
			_, _ = fmt.Sscan(args[2], &n)
			if n < 1 || n > len(f.rules)+1 {
				n = len(f.rules) + 1
			}
			f.rules = append(f.rules, "")
			copy(f.rules[n:], f.rules[n-1:])
			f.rules[n-1] = rule
			return "", nil
		}
	}
	return "active", nil
}

func (f *fakeSystem) moyeosRules() []string {
	var out []string
	for _, r := range f.rules {
		if strings.Contains(r, "--comment moyeos ") || strings.HasSuffix(r, "--comment moyeos") ||
			strings.Contains(r, "--comment moyeos -j") {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeSystem) ran(substr string) bool {
	for _, c := range f.commands {
		if strings.Contains(c, substr) {
			return true
		}
	}
	return false
}

func fakeServer(t *testing.T, f *fakeSystem) *server {
	t.Helper()
	s := testNetdServer(t)
	s.applier.run = f.run
	return s
}

func TestBypassToDesktopCleanupMatrix(t *testing.T) {
	f := newFakeSystem()
	s := fakeServer(t, f)
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatalf("bypass: %+v", resp.Error)
	}
	if f.sysctl["net.ipv4.ip_forward"] != "1" || f.sysctl["net.ipv4.conf.all.send_redirects"] != "0" ||
		f.sysctl["net.ipv4.conf.eth0.rp_filter"] != "2" || f.sysctl["net.ipv6.conf.all.forwarding"] != "0" {
		t.Fatalf("旁路由 sysctl 运行时不对: %v", f.sysctl)
	}
	if len(f.moyeosRules()) != 2 || !strings.Contains(f.moyeosRules()[0], "-i eth0 -o eth0") {
		t.Fatalf("同口 DOCKER-USER 规则不对: %v", f.rules)
	}
	if !f.nftTable {
		t.Fatal("nft 表应在")
	}

	// 切桌面：08 §3 矩阵逐项。
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatalf("desktop: %+v", resp.Error)
	}
	if f.sysctl["net.ipv4.conf.all.send_redirects"] != "1" ||
		f.sysctl["net.ipv4.conf.eth0.send_redirects"] != "1" ||
		f.sysctl["net.ipv4.conf.eth0.rp_filter"] != "1" {
		t.Errorf("sysctl 原值没写回运行时: %v", f.sysctl)
	}
	if f.sysctl["net.ipv4.ip_forward"] != "1" {
		t.Error("Docker 在跑时 ip_forward 被关了（容器网络会被掐）")
	}
	if len(f.moyeosRules()) != 0 {
		t.Errorf("MoyeOS DOCKER-USER 规则残留: %v", f.rules)
	}
	if len(f.rules) != 2 {
		t.Errorf("Docker/用户规则被碰了: %v", f.rules)
	}
	if f.nftTable || !f.ran("nft delete table inet moyeos") {
		t.Error("nft 表没显式删")
	}
	if !f.ran("disable --now moyeos-dnsmasq") || !f.ran("disable --now moyeos-nftables") {
		t.Error("dnsmasq/nftables 服务没停干净")
	}
	for _, rel := range managedFiles {
		if rel == "etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf" {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.applier.prefix, rel)); err == nil {
			t.Errorf("生成文件残留 %s", rel)
		}
	}
	if _, err := os.Stat(s.applier.sysctlOwnershipFile()); !os.IsNotExist(err) {
		t.Error("所有权应全部释放")
	}
	// 绝不 flush 别人的防火墙（自己旧接口的 addr/route flush 是
	// Part C 的接口释放，不在此列，见 TestDepartedIfaceRelease）
	for _, c := range f.commands {
		if (strings.HasPrefix(c, "iptables") || strings.HasPrefix(c, "nft")) &&
			(strings.Contains(c, "flush") || strings.Contains(c, " -F")) {
			t.Errorf("出现防火墙 flush 类命令: %s", c)
		}
	}
}

func TestSysctlRestoreWithoutDockerAndModeSwitch(t *testing.T) {
	// Docker 不在：ip_forward 回到原值 0。
	f := newFakeSystem()
	f.dockerActive, f.dockerChain = false, false
	s := fakeServer(t, f)
	_ = call(t, s, ipc.MethodApplyConfig, bypassConfig())
	_ = call(t, s, ipc.MethodApplyConfig, desktopConfig())
	if f.sysctl["net.ipv4.ip_forward"] != "0" {
		t.Errorf("无 Docker 时 ip_forward 应回 0: %v", f.sysctl)
	}

	// 主路由(IPv6) -> 旁路由：v6 转发与 accept_ra 写回原值，
	// ip_forward 原值不被 MoyeOS 自己写的值覆盖。
	f = newFakeSystem()
	s = fakeServer(t, f)
	r := validConfig()
	r.IPv6 = ipc.IPv6Config{Enabled: true, LANPrefix: "fd00:50::/64", RAEnabled: true}
	if resp := call(t, s, ipc.MethodApplyConfig, r); !resp.OK {
		t.Fatal(resp.Error)
	}
	if f.sysctl["net.ipv6.conf.all.forwarding"] != "1" || f.sysctl["net.ipv6.conf.eth0.accept_ra"] != "2" {
		t.Fatalf("主路由 sysctl 不对: %v", f.sysctl)
	}
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if f.sysctl["net.ipv6.conf.all.forwarding"] != "0" || f.sysctl["net.ipv6.conf.eth0.accept_ra"] != "1" {
		t.Errorf("切旁路由后 v6 键没恢复: %v", f.sysctl)
	}
	owned, _ := s.applier.loadSysctlOwnership()
	if owned["net.ipv4.ip_forward"].Prior != "0" {
		t.Errorf("ip_forward 原值被覆盖成 %q（应永远是接管前的 0）", owned["net.ipv4.ip_forward"].Prior)
	}
	// 旧模式 DOCKER-USER 残留被 comment 清理带走，只剩同口两条。
	if len(f.moyeosRules()) != 2 {
		t.Errorf("模式切换后规则集不对: %v", f.rules)
	}
	for _, rule := range f.moyeosRules() {
		if strings.Contains(rule, "eth1") {
			t.Errorf("主路由旧规则残留: %s", rule)
		}
	}
}

func TestDockerUserWAN2AndFailureRollbackSysctl(t *testing.T) {
	f := newFakeSystem()
	s := fakeServer(t, f)
	r := validConfig()
	r.Interfaces = append(r.Interfaces, ipc.InterfaceConfig{
		Name: "eth2", Role: ipc.RoleWAN2, IPv4: ipc.IPv4Config{Mode: "dhcp"}})
	r.Failover = ipc.FailoverConfig{Enabled: true, CheckTarget: "223.5.5.5"}
	if resp := call(t, s, ipc.MethodApplyConfig, r); !resp.OK {
		t.Fatal(resp.Error)
	}
	if len(f.moyeosRules()) != 4 {
		t.Errorf("WAN2 转发也应放行（1.0.1 漏）: %v", f.rules)
	}
	// 健康检查失败回滚：sysctl 运行时跟着快照回主路由值，
	// 旁路由新接管的 send_redirects 写回原值。
	s.applier.healthCheck = func(ipc.Config) error { return fmt.Errorf("gateway silent") }
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); resp.OK {
		t.Fatal("健康失败应回滚报错")
	}
	if f.sysctl["net.ipv4.conf.all.send_redirects"] != "1" ||
		f.sysctl["net.ipv4.ip_forward"] != "1" ||
		f.sysctl["net.ipv6.conf.all.forwarding"] != "1" {
		t.Errorf("回滚后 sysctl 不在快照值: %v", f.sysctl)
	}
	if len(f.moyeosRules()) != 4 {
		t.Errorf("回滚后 Docker 规则应回主路由四条: %v", f.rules)
	}
}

func TestBootRecoverByMode(t *testing.T) {
	// 旁路由：旧触发条件（有 WAN/LAN）会漏，现在全量下发。
	f := newFakeSystem()
	s := fakeServer(t, f)
	if err := s.applier.bootRecover(bypassConfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.applier.prefix,
		"etc/systemd/network/10-moyeos-bypass.network")); err != nil {
		t.Error("旁路由开机没恢复")
	}
	if f.sysctl["net.ipv4.conf.all.send_redirects"] != "0" || len(f.moyeosRules()) != 2 {
		t.Errorf("旁路由开机运行时没恢复: %v %v", f.sysctl, f.rules)
	}
	// 桌面：只对账文件集，不重启 NM。
	f2 := newFakeSystem()
	s2 := fakeServer(t, f2)
	if err := s2.applier.bootRecover(desktopConfig()); err != nil {
		t.Fatal(err)
	}
	if f2.ran("restart NetworkManager") {
		t.Error("桌面开机不该重启 NM")
	}
	if _, err := os.Stat(filepath.Join(s2.applier.prefix,
		"etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf")); err != nil {
		t.Error("桌面 unmanaged 没落盘")
	}
	// 未选：什么都不动。
	f3 := newFakeSystem()
	s3 := fakeServer(t, f3)
	if err := s3.applier.bootRecover(ipc.DefaultConfig()); err != nil || len(f3.commands) != 0 {
		t.Errorf("未选模式开机应无动作: %v %v", err, f3.commands)
	}
}

// 阶段 3 Part B 真 VM：切桌面若先重启 NM，接口上还挂着 networkd
// 静态地址，NM 认成 connected (externally) 后永不 DHCP。顺序钉死。
func TestRestartOrderByDirection(t *testing.T) {
	idx := func(cmds []string, substr string) int {
		for i, c := range cmds {
			if strings.Contains(c, substr) {
				return i
			}
		}
		return -1
	}
	f := newFakeSystem()
	s := fakeServer(t, f)
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if idx(f.commands, "restart NetworkManager") > idx(f.commands, "restart systemd-networkd") {
		t.Errorf("进旁路由应 NM 先释放: %v", f.commands)
	}
	f.commands = nil
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if idx(f.commands, "restart systemd-networkd") > idx(f.commands, "restart NetworkManager") {
		t.Errorf("切桌面应 networkd 先撤址、NM 再接管: %v", f.commands)
	}
}

// 阶段 3 Part B UI：回滚恢复路径同规矩——恢复后无 .network 文件时
// networkd 先撤址；有则 NM 先释放。
func TestRestoreRestartOrder(t *testing.T) {
	idx := func(cmds []string, substr string) int {
		for i, c := range cmds {
			if strings.Contains(c, substr) {
				return i
			}
		}
		return -1
	}
	f := newFakeSystem()
	s := fakeServer(t, f)
	f.commands = nil
	if err := s.applier.restartServicesAfterRestore(s.applier.managedIfacesOnDisk()); err != nil {
		t.Fatal(err)
	}
	if idx(f.commands, "restart systemd-networkd") > idx(f.commands, "restart NetworkManager") {
		t.Errorf("恢复成无 networkd 接口应 networkd 先撤址: %v", f.commands)
	}
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	f.commands = nil
	if err := s.applier.restartServicesAfterRestore(s.applier.managedIfacesOnDisk()); err != nil {
		t.Fatal(err)
	}
	if idx(f.commands, "restart NetworkManager") > idx(f.commands, "restart systemd-networkd") {
		t.Errorf("恢复成旁路由应 NM 先释放: %v", f.commands)
	}
}

// 阶段 3 Part B：开机 Docker 晚于 netd，DOCKER-USER 无 MoyeOS 规则
// 时周期对账补齐；已对/无链/桌面时什么都不做，用户规则不碰。
func TestDockerUserReconciliation(t *testing.T) {
	f := newFakeSystem()
	s := fakeServer(t, f)
	if resp := call(t, s, ipc.MethodApplyConfig, bypassConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if s.reconcileDockerUserRules() {
		t.Error("规则已对时不许重写")
	}
	// 模拟开机后 Docker 新建的链：只有 Docker/用户自己的规则。
	f.rules = []string{"-A DOCKER-USER -i eth0 -o eth0 -m comment --comment user-own -j ACCEPT",
		"-A DOCKER-USER -j RETURN"}
	if !s.reconcileDockerUserRules() {
		t.Fatal("规则缺失时应对账补齐")
	}
	if len(f.moyeosRules()) != 2 || len(f.rules) != 4 {
		t.Fatalf("补齐后规则不对（用户规则须保留）: %v", f.rules)
	}
	if s.reconcileDockerUserRules() {
		t.Error("补齐后第二轮应无动作")
	}
	f.dockerChain = false
	f.rules = nil
	if s.reconcileDockerUserRules() {
		t.Error("Docker 未起/无链时应静默等下一轮")
	}
	f.dockerChain = true
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if s.reconcileDockerUserRules() || len(f.moyeosRules()) != 0 {
		t.Errorf("桌面模式不许把规则加回来: %v", f.rules)
	}
}

// 阶段 3 Part C 真 VM 裁定之二：Docker 在跑（FORWARD DROP）时端口
// 转发新连接被吃——DOCKER-USER 的 WAN->LAN 只有 established。
// 修复后每条启用的转发在 DOCKER-USER 有同形条目（tcpudp 拆两条），
// 周期对账认得它（已对不重写、PF 变了要重对）。
func TestPortForwardDockerUserRules(t *testing.T) {
	f := newFakeSystem()
	s := fakeServer(t, f)
	cfg := validConfig()
	cfg.PortForwards = []ipc.PortForward{
		{Name: "web", Proto: "tcp", WANPort: 18080, LANIP: "192.168.50.134", LANPort: 18082, Enabled: true},
		{Name: "game", Proto: "tcpudp", WANPort: 27015, LANIP: "192.168.50.11", LANPort: 27015, Enabled: true},
		{Name: "off", Proto: "udp", WANPort: 51820, LANIP: "192.168.50.12", LANPort: 51820, Enabled: false},
	}
	if resp := call(t, s, ipc.MethodApplyConfig, cfg); !resp.OK {
		t.Fatal(resp.Error)
	}
	joined := strings.Join(f.moyeosRules(), "\n")
	for _, want := range []string{
		"-i eth0 -o eth1 -d 192.168.50.134 -p tcp -m tcp --dport 18082",
		"-i eth0 -o eth1 -d 192.168.50.11 -p tcp -m tcp --dport 27015",
		"-i eth0 -o eth1 -d 192.168.50.11 -p udp -m udp --dport 27015",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("DOCKER-USER 缺 PF 条目 %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "51820") {
		t.Error("禁用的转发不许进 DOCKER-USER")
	}
	if s.reconcileDockerUserRules() {
		t.Error("含 PF 的规则集已对时不许重写")
	}
	// 链被 flush 成只有基础两条：对账必须把 PF 条目补回。
	f.rules = []string{
		"-A DOCKER-USER -i eth1 -o eth0 -m comment --comment moyeos -j ACCEPT",
		"-A DOCKER-USER -i eth0 -o eth1 -m conntrack --ctstate RELATED,ESTABLISHED -m comment --comment moyeos -j ACCEPT",
		"-A DOCKER-USER -j RETURN",
	}
	if !s.reconcileDockerUserRules() || len(f.moyeosRules()) != 5 {
		t.Errorf("PF 条目缺失时对账应补齐: %v", f.rules)
	}
}

// 阶段 3 Part C 真 VM 裁定之三：networkd 重启不撤 DHCP 地址/路由、
// 不删 VLAN 接口，双网卡 router->desktop 后 NM 把 WAN 认成
// "connected (externally)"、DNS 全死。离开管理的口必须显式释放，
// 且在 NM 重启之前；仍在管理的口一根汗毛不碰。
func TestDepartedIfaceRelease(t *testing.T) {
	idx := func(cmds []string, substr string) int {
		for i, c := range cmds {
			if strings.Contains(c, substr) {
				return i
			}
		}
		return -1
	}
	f := newFakeSystem()
	s := fakeServer(t, f)
	cfg := validConfig()
	cfg.VLANs = []ipc.VLANConfig{{Parent: "eth1", ID: 10, Address: "192.168.60.1/24"}}
	if resp := call(t, s, ipc.MethodApplyConfig, cfg); !resp.OK {
		t.Fatal(resp.Error)
	}
	f.commands = nil
	// 原样再 apply：没有口离开，不许 flush 任何口。
	if resp := call(t, s, ipc.MethodApplyConfig, cfg); !resp.OK {
		t.Fatal(resp.Error)
	}
	if f.ran("addr flush") || f.ran("link del") {
		t.Errorf("仍在管理的口被释放了: %v", f.commands)
	}
	f.commands = nil
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	for _, want := range []string{
		"ip addr flush dev eth0 scope global", "ip route flush dev eth0",
		"ip addr flush dev eth1 scope global", "ip link del dev eth1.10",
	} {
		if !f.ran(want) {
			t.Errorf("切桌面缺释放命令 %q: %v", want, f.commands)
		}
	}
	if !(idx(f.commands, "restart systemd-networkd") < idx(f.commands, "addr flush dev eth0") &&
		idx(f.commands, "addr flush dev eth0") < idx(f.commands, "restart NetworkManager")) {
		t.Errorf("顺序应 networkd 重启 -> 释放 -> NM 重启: %v", f.commands)
	}
	if f.ran("flush dev docker0") || f.ran("flush dev wlan0") {
		t.Errorf("没管过的口不许碰: %v", f.commands)
	}
}

// 阶段 3 Part C 真 VM 裁定之四：NM 释放的口没有链路本地地址，
// networkd 补不回来，LAN 无 fe80 则 RA 发不出、SLAAC 全死。
// networkd 接管前必须弹一次目标接口（NM 重启之后、networkd
// 重启之前）；桌面模式不弹（NM 自己生成 LL）。
func TestBounceTargetIfacesBeforeNetworkd(t *testing.T) {
	idx := func(cmds []string, substr string) int {
		for i, c := range cmds {
			if strings.Contains(c, substr) {
				return i
			}
		}
		return -1
	}
	f := newFakeSystem()
	s := fakeServer(t, f)
	cfg := validConfig()
	cfg.VLANs = []ipc.VLANConfig{{Parent: "eth1", ID: 10, Address: "192.168.60.1/24"}}
	if resp := call(t, s, ipc.MethodApplyConfig, cfg); !resp.OK {
		t.Fatal(resp.Error)
	}
	for _, want := range []string{
		"ip link set dev eth0 down", "ip link set dev eth0 up",
		"ip link set dev eth1 down", "ip link set dev eth1 up",
		"ip link set dev eth1.10 down", "ip link set dev eth1.10 up",
	} {
		if !f.ran(want) {
			t.Errorf("缺弹链路命令 %q: %v", want, f.commands)
		}
	}
	if !(idx(f.commands, "restart NetworkManager") < idx(f.commands, "set dev eth1 down") &&
		idx(f.commands, "set dev eth1 up") < idx(f.commands, "restart systemd-networkd")) {
		t.Errorf("顺序应 NM 重启 -> 弹链路 -> networkd 重启: %v", f.commands)
	}
	f.commands = nil
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if f.ran("link set dev") {
		t.Errorf("桌面模式不许弹链路: %v", f.commands)
	}
}
