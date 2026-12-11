package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"moyeos/internal/ipc"
)

func bypassConfig() ipc.Config {
	return ipc.Config{
		Version: 1,
		Mode:    ipc.ModeBypass,
		Bypass: &ipc.BypassConfig{
			Interface: "eth0", Address: "192.168.31.2/24",
			Gateway: "192.168.31.1", DNSMode: ipc.DNSModeMoyeOS,
		},
		Interfaces: []ipc.InterfaceConfig{
			{Name: "wlan0", Role: ipc.RoleLocal, IPv4: ipc.IPv4Config{Mode: "dhcp"}},
		},
		DHCP:     ipc.DHCPConfig{Enabled: false, LeaseSeconds: 86400},
		DNS:      ipc.DNSConfig{Upstreams: []string{"223.5.5.5"}},
		NAT:      true,
		Firewall: true,
	}
}

func desktopConfig() ipc.Config {
	cfg := ipc.DefaultConfig()
	cfg.Mode = ipc.ModeDesktop
	return cfg
}

func TestEffectiveModeInference(t *testing.T) {
	if m := effectiveMode(validConfig()); m != ipc.ModeRouter {
		t.Errorf("旧双口配置应推断 router, got %q", m)
	}
	if m := effectiveMode(ipc.DefaultConfig()); m != "" {
		t.Errorf("空配置应未选择（不是 desktop）, got %q", m)
	}
	partial := ipc.DefaultConfig() // 只配了 WAN 的部分初始化
	partial.Interfaces = []ipc.InterfaceConfig{
		{Name: "eth0", Role: ipc.RoleWAN, IPv4: ipc.IPv4Config{Mode: "dhcp"}}}
	if m := effectiveMode(partial); m != ipc.ModeRouter {
		t.Errorf("部分初始化应推断 router, got %q", m)
	}
	local := ipc.DefaultConfig()
	local.Interfaces = []ipc.InterfaceConfig{
		{Name: "wlan0", Role: ipc.RoleLocal, IPv4: ipc.IPv4Config{Mode: "dhcp"}}}
	if m := effectiveMode(local); m != "" {
		t.Errorf("只有 local 应未选择, got %q", m)
	}
	if managementIP(bypassConfig()) != "192.168.31.2" ||
		managementIP(validConfig()) != "192.168.50.1" ||
		managementIP(desktopConfig()) != "" {
		t.Error("managementIP 按模式不对")
	}
}

func TestValidateModeBranches(t *testing.T) {
	if err := validateConfig(bypassConfig()); err != nil {
		t.Fatalf("合法旁路由被拒: %v", err)
	}
	if err := validateConfig(desktopConfig()); err != nil {
		t.Fatalf("合法桌面被拒: %v", err)
	}
	cases := map[string]func(*ipc.Config){
		"unknown mode":        func(c *ipc.Config) { c.Mode = "bridge-router" },
		"bypass+DHCP":         func(c *ipc.Config) { c.DHCP.Enabled = true },
		"bypass no NAT":       func(c *ipc.Config) { c.NAT = false },
		"gateway outside":     func(c *ipc.Config) { c.Bypass.Gateway = "10.0.0.1" },
		"gateway is self":     func(c *ipc.Config) { c.Bypass.Gateway = "192.168.31.2" },
		"address is network":  func(c *ipc.Config) { c.Bypass.Address = "192.168.31.0/24" },
		"address is bcast":    func(c *ipc.Config) { c.Bypass.Address = "192.168.31.255/24" },
		"prefix /32":          func(c *ipc.Config) { c.Bypass.Address = "192.168.31.2/32" },
		"wifi bypass iface":   func(c *ipc.Config) { c.Bypass.Interface = "wlan0" },
		"docker bypass iface": func(c *ipc.Config) { c.Bypass.Interface = "docker0" },
		"iface injection":     func(c *ipc.Config) { c.Bypass.Interface = "eth0\n[Network]" },
		"bad dns_mode":        func(c *ipc.Config) { c.Bypass.DNSMode = "adguard" },
		"moyeos dns no upstream": func(c *ipc.Config) {
			c.DNS.Upstreams = nil
		},
		"bypass+port forward": func(c *ipc.Config) {
			c.PortForwards = []ipc.PortForward{{Name: "web", Proto: "tcp", WANPort: 80, LANIP: "192.168.31.9", LANPort: 80, Enabled: true}}
		},
		"bypass+LAN role": func(c *ipc.Config) {
			c.Interfaces = append(c.Interfaces, ipc.InterfaceConfig{
				Name: "eth1", Role: ipc.RoleLAN, IPv4: ipc.IPv4Config{Mode: "static", Address: "192.168.50.1/24"}})
		},
		"bypass missing struct": func(c *ipc.Config) { c.Bypass = nil },
	}
	for name, mutate := range cases {
		cfg := bypassConfig()
		mutate(&cfg)
		if err := validateConfig(cfg); err == nil {
			t.Errorf("%s 应被拒绝", name)
		}
	}
	// upstream DNS 不要求上游列表
	up := bypassConfig()
	up.Bypass.DNSMode = ipc.DNSModeUpstream
	up.DNS.Upstreams = nil
	if err := validateConfig(up); err != nil {
		t.Errorf("upstream 无上游列表应合法: %v", err)
	}
	// desktop / router 歧义
	d := desktopConfig()
	d.DHCP.Enabled = true
	if err := validateConfig(d); err == nil {
		t.Error("desktop+DHCP 应拒绝")
	}
	r := validConfig()
	r.Mode = ipc.ModeRouter
	r.Bypass = bypassConfig().Bypass
	if err := validateConfig(r); err == nil {
		t.Error("router+bypass 结构应拒绝（歧义）")
	}
}

func writeRawConfig(t *testing.T, s *server, raw string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.store.configPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.store.configPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationLegacyPartialAndFailure(t *testing.T) {
	s := testNetdServer(t)
	// 1.0.1 旧配置原文（无 mode）：推断 router，原文不被改写，
	// pre-1.0.2 备份成立且只写一次。
	raw, _ := json.Marshal(validConfig())
	writeRawConfig(t, s, string(raw))
	cfg, err := s.store.load()
	if err != nil || cfg.Mode != ipc.ModeRouter {
		t.Fatalf("旧配置迁移 = %+v, %v", cfg.Mode, err)
	}
	if data, _ := os.ReadFile(s.store.configPath); string(data) != string(raw) {
		t.Error("自动迁移改写了原文件（禁止）")
	}
	bak, err := os.ReadFile(s.store.pre102BackupPath())
	if err != nil || string(bak) != string(raw) {
		t.Fatalf("pre-1.0.2 备份不对: %v", err)
	}
	// 部分初始化：只配 LAN、DHCP 没开 → router 未完成，不发明项。
	partial := `{"version":1,"interfaces":[{"name":"eth1","role":"lan","ipv4":{"mode":"static","address":"192.168.50.1/24"}}],"dhcp":{"enabled":false},"dns":{},"nat_enabled":true,"firewall_enabled":true,"ipv6":{"enabled":false,"ra_enabled":false},"failover":{"enabled":false}}`
	writeRawConfig(t, s, partial)
	cfg, err = s.store.load()
	if err != nil || cfg.Mode != ipc.ModeRouter || wanIface(cfg) != nil {
		t.Fatalf("部分初始化迁移 = mode %q err %v", cfg.Mode, err)
	}
	if bak2, _ := os.ReadFile(s.store.pre102BackupPath()); string(bak2) != string(raw) {
		t.Error("pre-1.0.2 备份被覆盖（必须只写一次）")
	}
	// 能解析但不兼容：未知字段 / 未知 mode / 校验不过 / 乱码。
	// 全部如实失败且原文件原样。
	for name, bad := range map[string]string{
		"unknown field": `{"version":1,"interfaces":[],"dhcp":{"enabled":false},"dns":{},"nat_enabled":true,"firewall_enabled":true,"ipv6":{"enabled":false,"ra_enabled":false},"failover":{"enabled":false},"future_thing":{"x":1}}`,
		"unknown mode":  `{"version":1,"mode":"mesh","interfaces":[],"dhcp":{"enabled":false},"dns":{},"nat_enabled":true,"firewall_enabled":true,"ipv6":{"enabled":false,"ra_enabled":false},"failover":{"enabled":false}}`,
		"invalid combo": `{"version":1,"mode":"bypass","interfaces":[],"dhcp":{"enabled":true},"dns":{},"nat_enabled":true,"firewall_enabled":true,"ipv6":{"enabled":false,"ra_enabled":false},"failover":{"enabled":false}}`,
		"truncated":     `{"version":1,"interfaces":[`,
		"version 2":     `{"version":2,"interfaces":[],"dhcp":{"enabled":false},"dns":{},"nat_enabled":true,"firewall_enabled":true,"ipv6":{"enabled":false,"ra_enabled":false},"failover":{"enabled":false}}`,
	} {
		writeRawConfig(t, s, bad)
		if _, err := s.store.load(); err == nil {
			t.Errorf("%s 应加载失败", name)
		}
		if data, _ := os.ReadFile(s.store.configPath); string(data) != bad {
			t.Errorf("%s: 迁移失败覆盖了原文件（禁止）", name)
		}
		resp := call(t, s, ipc.MethodGetStatus, nil)
		if resp.OK || resp.Error.Code != "config_load_failed" {
			t.Errorf("%s: 状态应如实报 config_load_failed: %+v", name, resp)
		}
	}
}

func TestPrepareDowngradeGuard(t *testing.T) {
	// 无备份 + bypass：明确拒绝，配置不动。
	s := testNetdServer(t)
	if _, err := s.store.persist(bypassConfig()); err != nil {
		t.Fatal(err)
	}
	resp := call(t, s, ipc.MethodPrepareDowngrade, ipc.PrepareDowngradeParams{})
	var res ipc.PrepareDowngradeResult
	_ = json.Unmarshal(resp.Result, &res)
	if !resp.OK || res.Compatible101 || res.CurrentMode != ipc.ModeBypass {
		t.Fatalf("只查应报不兼容: %+v %+v", resp.Error, res)
	}
	resp = call(t, s, ipc.MethodPrepareDowngrade, ipc.PrepareDowngradeParams{Confirm: true})
	if resp.OK || resp.Error.Code != "downgrade_blocked" {
		t.Fatalf("无备份降级应被拦: %+v", resp)
	}
	if cfg, _ := s.store.load(); cfg.Mode != ipc.ModeBypass {
		t.Error("被拦后配置被动了")
	}

	// 有 pre-1.0.2 备份：先恢复旧配置下发，才放行。
	s2 := testNetdServer(t)
	raw, _ := json.Marshal(validConfig())
	writeRawConfig(t, s2, string(raw))
	if _, err := s2.store.load(); err != nil { // 成立 pre 备份
		t.Fatal(err)
	}
	if _, err := s2.store.persist(bypassConfig()); err != nil {
		t.Fatal(err)
	}
	resp = call(t, s2, ipc.MethodPrepareDowngrade, ipc.PrepareDowngradeParams{Confirm: true})
	_ = json.Unmarshal(resp.Result, &res)
	if !resp.OK || !res.Compatible101 || !res.RestoredBackup {
		t.Fatalf("有备份应恢复后放行: %+v %+v", resp.Error, res)
	}
	data, _ := os.ReadFile(s2.store.configPath)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(data, &top)
	if _, ok := top["mode"]; ok {
		t.Errorf("恢复后顶层不应有 mode:\n%s", data)
	}
	if _, ok := top["bypass"]; ok {
		t.Errorf("恢复后顶层不应有 bypass:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(s2.applier.prefix, "etc/systemd/network/10-moyeos-lan.network")); err != nil {
		t.Error("旧配置没有真下发（LAN 文件缺失）")
	}

	// router 显式 mode：剥字段即可，不重新下发。
	s3 := testNetdServer(t)
	cfg := validConfig()
	cfg.Mode = ipc.ModeRouter
	if _, err := s3.store.persist(cfg); err != nil {
		t.Fatal(err)
	}
	resp = call(t, s3, ipc.MethodPrepareDowngrade, ipc.PrepareDowngradeParams{Confirm: true})
	_ = json.Unmarshal(resp.Result, &res)
	if !resp.OK || !res.Compatible101 || !res.ModeStripped {
		t.Fatalf("router 应剥 mode 放行: %+v %+v", resp.Error, res)
	}
}
