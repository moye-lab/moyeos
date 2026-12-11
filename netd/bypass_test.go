package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moyeos/internal/ipc"
)

func TestBypassDNSDecoupled(t *testing.T) {
	files := generateFiles(bypassConfig())
	dns := files["etc/moyeos/dnsmasq.conf"]
	if dns == "" {
		t.Fatal("dns_mode=moyeos 应生成纯 DNS dnsmasq")
	}
	for _, bad := range []string{"dhcp-range", "dhcp-option", "dhcp-leasefile", "enable-ra"} {
		if strings.Contains(dns, bad) {
			t.Errorf("纯 DNS dnsmasq 不许有 %q:\n%s", bad, dns)
		}
	}
	for _, want := range []string{"listen-address=127.0.0.1,192.168.31.2", "bind-interfaces", "server=223.5.5.5", "no-resolv"} {
		if !strings.Contains(dns, want) {
			t.Errorf("dnsmasq 缺 %q:\n%s", want, dns)
		}
	}
	if files["etc/systemd/resolved.conf.d/10-moyeos.conf"] == "" {
		t.Error("dnsmasq 在跑应关 resolved stub")
	}
	un := files["etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf"]
	if !strings.Contains(un, "interface-name:eth0") || strings.Contains(un, "wlan0") {
		t.Errorf("旁路由口应 unmanaged、Wi-Fi 归 NM: %s", un)
	}

	up := bypassConfig()
	up.Bypass.DNSMode = ipc.DNSModeUpstream
	files = generateFiles(up)
	if _, ok := files["etc/moyeos/dnsmasq.conf"]; ok {
		t.Error("upstream 不许生成 dnsmasq")
	}
	if _, ok := files["etc/systemd/resolved.conf.d/10-moyeos.conf"]; ok {
		t.Error("upstream 不许关 resolved stub")
	}
	if srv, owned := dnsServerForHost(up); !owned || srv != "192.168.31.1" {
		t.Errorf("upstream 本机 DNS 应指主路由, got %q %v", srv, owned)
	}
	if srv, _ := dnsServerForHost(bypassConfig()); srv != "127.0.0.1" {
		t.Errorf("moyeos DNS 本机应指 dnsmasq, got %q", srv)
	}
	if _, owned := dnsServerForHost(desktopConfig()); owned {
		t.Error("桌面模式 MoyeOS 不管本机 DNS")
	}
}

func TestDesktopGenerationOnlyUnmanaged(t *testing.T) {
	files := generateFiles(desktopConfig())
	if len(files) != 1 {
		t.Fatalf("桌面模式只应生成 unmanaged, got %v", files)
	}
	un := files["etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf"]
	if !strings.Contains(un, "interface-name:docker0") || strings.Contains(un, "eth0") {
		t.Errorf("桌面 unmanaged 只剩 Docker 模式: %s", un)
	}
}

// resolv.conf 归属流转（08 §6(b) 单测部分；真解析在阶段 3 VM）：
// upstream 指网关 → 切桌面恢复 NM 链接；用户手改文件不动。
func TestResolvConfOwnership(t *testing.T) {
	s := testNetdServer(t)
	rc := filepath.Join(s.applier.prefix, "etc/resolv.conf")
	up := bypassConfig()
	up.Bypass.DNSMode = ipc.DNSModeUpstream
	if resp := call(t, s, ipc.MethodApplyConfig, up); !resp.OK {
		t.Fatalf("apply upstream bypass: %+v", resp.Error)
	}
	data, err := os.ReadFile(rc)
	if err != nil || !strings.Contains(string(data), "nameserver 192.168.31.1") ||
		!strings.HasPrefix(string(data), resolvConfMarker) {
		t.Fatalf("upstream resolv.conf 不对: %s %v", data, err)
	}
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatalf("apply desktop: %+v", resp.Error)
	}
	target, err := os.Readlink(rc)
	if err != nil || target != "/run/NetworkManager/resolv.conf" {
		t.Fatalf("切桌面应恢复 NM 符号链接, got %q %v", target, err)
	}
	// 用户手改的 resolv.conf：桌面清理不许动。
	_ = os.Remove(rc)
	if err := os.WriteFile(rc, []byte("nameserver 9.9.9.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if resp := call(t, s, ipc.MethodApplyConfig, desktopConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if data, _ := os.ReadFile(rc); string(data) != "nameserver 9.9.9.9\n" {
		t.Errorf("用户 resolv.conf 被动了: %s", data)
	}
	// 主路由 DHCP 仍指本机 dnsmasq（1.0.1 行为）。
	if resp := call(t, s, ipc.MethodApplyConfig, validConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	if data, _ := os.ReadFile(rc); !strings.Contains(string(data), "nameserver 127.0.0.1") {
		t.Errorf("主路由 resolv.conf 应指 dnsmasq: %s", data)
	}
}

// 阶段 3 Part B 真 Docker 实证：宿主机 resolv.conf 只有 127.0.0.1
// 时 Docker 给容器静默换 8.8.8.8/8.8.4.4。旁路由 moyeos DNS 必须
// 列管理 IP，且 nft input 放行 Docker 桥到 53。
func TestBypassContainerDNSPath(t *testing.T) {
	servers, owned := dnsServersForHost(bypassConfig())
	if !owned || len(servers) != 2 || servers[0] != "127.0.0.1" || servers[1] != "192.168.31.2" {
		t.Fatalf("旁路由 resolv 列表应 [127.0.0.1 管理IP], got %v %v", servers, owned)
	}
	nft := generateFiles(bypassConfig())["etc/moyeos/nftables.conf"]
	for _, want := range []string{
		`iifname "docker0" udp dport 53 accept`, `iifname "br-*" tcp dport 53 accept`,
	} {
		if !strings.Contains(nft, want) {
			t.Errorf("nft 缺容器 DNS 放行 %q:\n%s", want, nft)
		}
	}
	up := bypassConfig()
	up.Bypass.DNSMode = ipc.DNSModeUpstream
	if servers, _ := dnsServersForHost(up); len(servers) != 1 || servers[0] != "192.168.31.1" {
		t.Errorf("upstream 应只指主路由, got %v", servers)
	}
	if strings.Contains(generateFiles(up)["etc/moyeos/nftables.conf"], "moyeos-docker-dns") {
		t.Error("upstream 无 dnsmasq，不许开 53")
	}
}

// 阶段 3 Part C 真 VM 裁定（discover 轮，修复前镜像）：主路由 LAN
// 客户端全通，但真容器出网超时、LAN 访问发布端口超时、容器
// resolv.conf 被 Docker 换成 8.8.8.8/8.8.4.4——1.0.1 nft forward
// 只放 LAN->WAN、input 不放桥、resolv.conf 只有回环。修复后
// 主路由与旁路由共用桥/DNS 规则，resolv 列 LAN IP；无防火墙时
// 无 filter 链（容器本就通），DHCP 关时不开 53。
func TestRouterContainerPath(t *testing.T) {
	servers, owned := dnsServersForHost(validConfig())
	if !owned || len(servers) != 2 || servers[0] != "127.0.0.1" || servers[1] != "192.168.50.1" {
		t.Fatalf("主路由 resolv 列表应 [127.0.0.1 LAN-IP], got %v %v", servers, owned)
	}
	nft := generateFiles(validConfig())["etc/moyeos/nftables.conf"]
	for _, want := range []string{
		`iifname "docker0" counter accept comment "moyeos-docker-bridge"`,
		`oifname "br-*" counter accept comment "moyeos-docker-bridge"`,
		`iifname "docker0" udp dport 53 accept comment "moyeos-docker-dns"`,
		`iifname "br-*" tcp dport 53 accept comment "moyeos-docker-dns"`,
	} {
		if !strings.Contains(nft, want) {
			t.Errorf("主路由 nft 缺 %q:\n%s", want, nft)
		}
	}
	noDHCP := validConfig()
	noDHCP.DHCP.Enabled = false
	nft = generateFiles(noDHCP)["etc/moyeos/nftables.conf"]
	if strings.Contains(nft, "moyeos-docker-dns") {
		t.Error("DHCP 关无 dnsmasq，不许开 53")
	}
	if !strings.Contains(nft, "moyeos-docker-bridge") {
		t.Error("DHCP 关容器仍要出网，桥放行不能跟着没")
	}
	if _, owned := dnsServersForHost(noDHCP); owned {
		t.Error("DHCP 关 resolv.conf 不归 MoyeOS")
	}
	natOnly := validConfig()
	natOnly.Firewall = false
	if nft := generateFiles(natOnly)["etc/moyeos/nftables.conf"]; strings.Contains(nft, "policy drop") {
		t.Errorf("无防火墙不许有 filter 链:\n%s", nft)
	}
}
