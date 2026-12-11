package main

// 1.0.2 回归门槛（05 §1 / 08）：主路由 generateFiles golden test。
// Golden 由 1.0.1 代码（分支起点 0d3631d，核心零改动时）生成并锁死；
// 1.0.2 任何核心改动后必须逐字一致——文件集增减、任一字节变化都失败。
// 有意变更主路由输出需单独说明+用户批准，然后才许
// MOYEOS_UPDATE_GOLDEN=1 重新生成（见 docs/1.0.2/05-验收矩阵.md §1）。
//
// 2026-12-11 阶段 3 Part C 经用户批准更新一次（显式 bug 真 VM
// 实证后，不是悄悄改）：修复前镜像 discover 轮证明主路由容器
// 出网/发布端口/DNS 全被 1.0.1 nft 默认 drop 掐死、resolv.conf
// 回环独占致 Docker 换 8.8.8.8。Golden 差异只许是 nftables.conf
// 里新增的 moyeos-docker-bridge / moyeos-docker-dns 行（有防火墙
// 的四个配置；nat-only 与其余文件逐字未动），证据与逐行核对在
// docs/1.0.2/stage3-log.md Part C。同轮第二次：[IPv6SendRA] 的
// ManagedAddressConfiguration/OtherInformationConfiguration 是
// networkd 不认识的死键（journal Unknown key 实证），改正确键名
// Managed=/OtherInformation=，golden 只动 full 配置 LAN 文件两行。
// 此后重新锁死。
//
// 配置集刻意自带字面量，不复用 validConfig()/phase4Config() 等测试
// 辅助函数：辅助函数日后改动不应让 golden 假报警或假通过。

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"moyeos/internal/ipc"
)

func goldenConfigs() map[string]ipc.Config {
	basic := ipc.Config{
		Version: 1,
		Interfaces: []ipc.InterfaceConfig{
			{Name: "eth0", Role: ipc.RoleWAN, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
			{Name: "eth1", Role: ipc.RoleLAN, IPv4: ipc.IPv4Config{Mode: "static", Address: "192.168.50.1/24"}},
			{Name: "wlan0", Role: ipc.RoleLocal, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
		},
		DHCP:     ipc.DHCPConfig{Enabled: true, PoolStart: "192.168.50.100", PoolEnd: "192.168.50.200", LeaseSeconds: 86400},
		DNS:      ipc.DNSConfig{Upstreams: []string{"223.5.5.5"}},
		NAT:      true,
		Firewall: true,
	}

	full := basic
	full.DNS = ipc.DNSConfig{Upstreams: []string{"223.5.5.5", "10.0.2.2#18053"}}
	full.PortForwards = []ipc.PortForward{
		{Name: "web", Proto: "tcp", WANPort: 8080, LANIP: "192.168.50.10", LANPort: 80, Enabled: true},
		{Name: "game", Proto: "tcpudp", WANPort: 27015, LANIP: "192.168.50.11", LANPort: 27015, Enabled: true},
		{Name: "off-rule", Proto: "udp", WANPort: 51820, LANIP: "192.168.50.12", LANPort: 51820, Enabled: false},
	}
	full.FirewallRules = []ipc.FirewallRule{
		{Name: "ssh-lan", Direction: "input", Action: "accept", Proto: "tcp", SrcIP: "192.168.50.0/24", DstPort: 22, Enabled: true},
		{Name: "block-bad", Direction: "forward", Action: "drop", SrcIP: "203.0.113.9", Enabled: true},
		{Name: "v6-src", Direction: "input", Action: "drop", SrcIP: "fd00:99::/64", Enabled: true},
		{Name: "ping-ok", Direction: "forward", Action: "accept", Proto: "icmp", Enabled: true},
		{Name: "disabled", Direction: "input", Action: "accept", Proto: "tcp", DstPort: 1, Enabled: false},
	}
	full.StaticRoutes = []ipc.StaticRoute{
		{Destination: "10.10.0.0/16", Gateway: "192.168.50.254"},
		{Destination: "172.16.0.0/12", Gateway: "192.168.1.254", Interface: "eth0"},
	}
	full.IPv6 = ipc.IPv6Config{Enabled: true, LANPrefix: "fd00:50::/64", RAEnabled: true}
	full.VLANs = []ipc.VLANConfig{
		{Parent: "eth1", ID: 10, Address: "192.168.60.1/24"},
		{Parent: "eth2", ID: 20}, // 非 LAN 父口 + 无地址
	}
	full.Bridges = []ipc.BridgeConfig{
		{Name: "br0", Members: []string{"eth3", "eth4"}, Address: "192.168.70.1/24"},
	}

	staticWAN := basic
	staticWAN.Interfaces = []ipc.InterfaceConfig{
		{Name: "enp1s0", Role: ipc.RoleWAN, IPv4: ipc.IPv4Config{
			Mode: "static", Address: "192.168.1.2/24", Gateway: "192.168.1.1",
			DNS: []string{"223.5.5.5", "119.29.29.29"}}},
		{Name: "enp2s0", Role: ipc.RoleWAN2, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
		{Name: "enp3s0", Role: ipc.RoleLAN, IPv4: ipc.IPv4Config{Mode: "static", Address: "10.0.0.1/24"}},
		{Name: "enp4s0", Role: ipc.RoleUnused, IPv4: ipc.IPv4Config{Mode: "none"}},
	}
	staticWAN.DHCP = ipc.DHCPConfig{Enabled: true, PoolStart: "10.0.0.100", PoolEnd: "10.0.0.200", LeaseSeconds: 43200}
	staticWAN.Failover = ipc.FailoverConfig{Enabled: true, CheckTarget: "223.5.5.5"}
	staticWAN.PortForwards = []ipc.PortForward{
		{Name: "nas", Proto: "tcp", WANPort: 5000, LANIP: "10.0.0.3", LANPort: 5000, Enabled: true},
	}

	// DHCP 关、NAT/防火墙关、IPv6 开 RA 关：sysctl 兜底分支 + 无 dnsmasq/nft。
	noServices := basic
	noServices.DHCP.Enabled = false
	noServices.NAT, noServices.Firewall = false, false
	noServices.IPv6 = ipc.IPv6Config{Enabled: true, LANPrefix: "fd00:50::/64", RAEnabled: false}

	// 只有 NAT 没有防火墙 / 只有防火墙没有 NAT：nft 链组合分支。
	natOnly := basic
	natOnly.Firewall = false
	firewallOnly := basic
	firewallOnly.NAT = false

	// 部分初始化形态（1.0.1 真实存在）：只配 LAN / 只配 WAN。
	lanOnly := ipc.Config{
		Version: 1,
		Interfaces: []ipc.InterfaceConfig{
			{Name: "eth1", Role: ipc.RoleLAN, IPv4: ipc.IPv4Config{Mode: "static", Address: "192.168.50.1/24"}},
		},
		DHCP:     ipc.DHCPConfig{Enabled: false, LeaseSeconds: 86400},
		NAT:      true,
		Firewall: true,
	}
	wanOnly := ipc.Config{
		Version: 1,
		Interfaces: []ipc.InterfaceConfig{
			{Name: "eth0", Role: ipc.RoleWAN, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
		},
		DHCP:     ipc.DHCPConfig{Enabled: false, LeaseSeconds: 86400},
		NAT:      true,
		Firewall: true,
	}

	return map[string]ipc.Config{
		"basic-dual-nic-dhcp":      basic,
		"full-ipv6-vlan-bridge":    full,
		"static-wan-wan2-failover": staticWAN,
		"no-dhcp-no-nat-ipv6":      noServices,
		"nat-only":                 natOnly,
		"firewall-only":            firewallOnly,
		"partial-lan-only":         lanOnly,
		"partial-wan-only":         wanOnly,
		"empty-default":            ipc.DefaultConfig(),
	}
}

func TestGenerateFilesGoldenRouter(t *testing.T) {
	update := os.Getenv("MOYEOS_UPDATE_GOLDEN") == "1"
	for name, cfg := range goldenConfigs() {
		t.Run(name, func(t *testing.T) {
			if err := validateConfig(cfg); err != nil {
				t.Fatalf("golden 配置本身不合法（配置集写错了）: %v", err)
			}
			files := generateFiles(cfg)
			dir := filepath.Join("testdata", "golden", name)
			if update {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
				for rel, content := range files {
					dst := filepath.Join(dir, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				return
			}
			golden := map[string]string{}
			err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				rel, err := filepath.Rel(dir, path)
				if err != nil {
					return err
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				golden[filepath.ToSlash(rel)] = string(data)
				return nil
			})
			if err != nil {
				t.Fatalf("读 golden 失败（缺失？先看 05 §1 再谈重新生成）: %v", err)
			}
			var keys []string
			for k := range files {
				keys = append(keys, k)
			}
			for k := range golden {
				if _, ok := files[k]; !ok {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				got, inGot := files[k]
				want, inWant := golden[k]
				switch {
				case inGot && !inWant:
					t.Errorf("主路由生成多出文件 %s（golden 没有）:\n%s", k, got)
				case !inGot && inWant:
					t.Errorf("主路由生成缺文件 %s（golden 有）", k)
				case got != want:
					t.Errorf("主路由生成文件 %s 与 golden 不逐字一致:\n--- golden\n%s\n--- got\n%s\n--- 首个差异字节 %d",
						k, want, got, firstDiff(want, got))
				}
			}
		})
	}
}

func firstDiff(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) != len(b) {
		return n
	}
	return -1
}

// 防 golden 被空目录/空文件糊弄过去：核心用例必须真有内容。
func TestGoldenNotEmpty(t *testing.T) {
	for _, rel := range []string{
		"full-ipv6-vlan-bridge/etc/moyeos/nftables.conf",
		"full-ipv6-vlan-bridge/etc/systemd/network/10-moyeos-lan.network",
		"basic-dual-nic-dhcp/etc/moyeos/dnsmasq.conf",
	} {
		data, err := os.ReadFile(filepath.Join("testdata", "golden", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("golden 缺 %s: %v", rel, err)
		}
		if !strings.Contains(string(data), "Generated by moyeos-netd") {
			t.Errorf("golden %s 内容可疑:\n%s", rel, data)
		}
	}
}
