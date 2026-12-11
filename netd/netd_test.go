package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moyeos/internal/apps"
	"moyeos/internal/ipc"
)

func testNetdServer(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	prefix := filepath.Join(dir, "root")
	s := &server{
		store: newConfigStore(filepath.Join(dir, "netd.json"), filepath.Join(dir, "backups")),
		applier: &applier{
			prefix: prefix, backupDir: filepath.Join(dir, "backups"),
			run: func(name string, args ...string) (string, error) {
				if name == "sysctl" && len(args) > 0 && args[0] == "-n" {
					return "0", nil
				}
				return "active", nil
			},
			healthCheck: func(cfg ipc.Config) error { return nil },
			healthWait:  time.Second, now: time.Now,
		},
		apps:         apps.NewManager(prefix),
		setupMarker:  filepath.Join(dir, "setup-done"),
		autologinCfg: filepath.Join(dir, "autologin.conf"),
		setPassword:  func(u, p string) error { return nil },
		addToGroup:   func(u, g string) error { return nil },
		removeFile:   os.Remove,
	}
	_ = os.WriteFile(s.autologinCfg, []byte("[Seat:*]\n"), 0o644)
	return s
}

func call(t *testing.T, s *server, method string, params any) ipc.Response {
	t.Helper()
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	return s.handle(ipc.Request{Method: method, Params: raw})
}

func TestAllowlistRejectsUnknownAndExec(t *testing.T) {
	s := testNetdServer(t)
	for _, m := range []string{"exec", "run_command", "shell", "", "apply_network"} {
		resp := call(t, s, m, nil)
		if resp.OK || resp.Error == nil || resp.Error.Code != "method_not_allowed" {
			t.Errorf("method %q 应被拒绝: %+v", m, resp)
		}
	}
	if resp := call(t, s, ipc.MethodPing, nil); !resp.OK {
		t.Errorf("ping 应成功: %+v", resp)
	}
}

func validConfig() ipc.Config {
	return ipc.Config{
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
}

func TestValidateConfig(t *testing.T) {
	if err := validateConfig(validConfig()); err != nil {
		t.Fatalf("合法配置被拒: %v", err)
	}
	bad := validConfig()
	bad.Interfaces[0].Role = "bridge"
	if err := validateConfig(bad); err == nil {
		t.Error("非法角色应被拒")
	}
	bad = validConfig()
	bad.Interfaces = append(bad.Interfaces, bad.Interfaces[0])
	if err := validateConfig(bad); err == nil {
		t.Error("重复接口应被拒")
	}
	bad = validConfig()
	bad.DHCP.PoolStart, bad.DHCP.PoolEnd = bad.DHCP.PoolEnd, bad.DHCP.PoolStart
	if err := validateConfig(bad); err == nil {
		t.Error("地址池逆序应被拒")
	}
	bad = validConfig()
	bad.Interfaces[1].IPv4.Address = "192.168.50.1" // 非 CIDR
	if err := validateConfig(bad); err == nil {
		t.Error("静态地址非 CIDR 应被拒")
	}
}

func TestApplyBackupRollback(t *testing.T) {
	s := testNetdServer(t)
	cfg1 := validConfig()
	resp := call(t, s, ipc.MethodApplyConfig, cfg1)
	if !resp.OK {
		t.Fatalf("apply cfg1: %+v", resp.Error)
	}
	var r1 ipc.ApplyResult
	_ = json.Unmarshal(resp.Result, &r1)
	if !r1.AppliedToNetwork {
		t.Error("Phase 3 applied_to_network 必须为 true")
	}

	cfg2 := validConfig()
	cfg2.DHCP.PoolEnd = "192.168.50.150"
	resp = call(t, s, ipc.MethodApplyConfig, cfg2)
	if !resp.OK {
		t.Fatalf("apply cfg2: %+v", resp.Error)
	}
	var r2 ipc.ApplyResult
	_ = json.Unmarshal(resp.Result, &r2)
	if r2.BackupPath == "" {
		t.Error("第二次 apply 应产生备份")
	}
	if _, err := os.Stat(r2.BackupPath); err != nil {
		t.Errorf("备份文件不存在: %v", err)
	}

	// 当前配置应为 cfg2
	got, err := s.store.load()
	if err != nil || got.DHCP.PoolEnd != "192.168.50.150" {
		t.Fatalf("load after apply = %+v, %v", got.DHCP, err)
	}
	// 回滚到 cfg1
	resp = call(t, s, ipc.MethodRollbackConfig, nil)
	if !resp.OK {
		t.Fatalf("rollback: %+v", resp.Error)
	}
	got, err = s.store.load()
	if err != nil || got.DHCP.PoolEnd != "192.168.50.200" {
		t.Errorf("rollback 后应恢复 cfg1: %+v, %v", got.DHCP, err)
	}
}

func TestRollbackWithoutBackup(t *testing.T) {
	s := testNetdServer(t)
	if resp := call(t, s, ipc.MethodRollbackConfig, nil); resp.OK {
		t.Error("无备份时 rollback 应失败")
	}
}

func TestCompleteSetupOnce(t *testing.T) {
	s := testNetdServer(t)
	var gotUser, gotPass string
	s.setPassword = func(u, p string) error { gotUser, gotPass = u, p; return nil }

	resp := call(t, s, ipc.MethodCompleteSetup, ipc.CompleteSetupParams{Password: "correct-horse-9"})
	if !resp.OK {
		t.Fatalf("complete_setup: %+v", resp.Error)
	}
	if gotUser != "moye" || gotPass != "correct-horse-9" {
		t.Errorf("setPassword 参数 = %q/%q", gotUser, gotPass)
	}
	if _, err := os.Stat(s.autologinCfg); !os.IsNotExist(err) {
		t.Error("自动登录配置应被删除")
	}
	// 第二次拒绝
	resp = call(t, s, ipc.MethodCompleteSetup, ipc.CompleteSetupParams{Password: "another-pass-9"})
	if resp.OK || resp.Error.Code != "already_setup" {
		t.Errorf("重复 complete_setup 应拒绝: %+v", resp)
	}
	// 状态反映 setup_done
	resp = call(t, s, ipc.MethodGetStatus, nil)
	var st ipc.Status
	_ = json.Unmarshal(resp.Result, &st)
	if !st.SetupDone {
		t.Error("status.setup_done 应为 true")
	}
}

func TestGetInterfacesAndConfig(t *testing.T) {
	s := testNetdServer(t)
	if resp := call(t, s, ipc.MethodApplyConfig, validConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	resp := call(t, s, ipc.MethodGetConfig, nil)
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	resp = call(t, s, ipc.MethodGetInterfaces, nil)
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	var out struct {
		Interfaces []ipc.InterfaceState `json:"interfaces"`
	}
	_ = json.Unmarshal(resp.Result, &out)
	if len(out.Interfaces) == 0 {
		t.Error("接口列表不应为空（至少 lo）")
	}
}

func TestGenerateFiles(t *testing.T) {
	files := generateFiles(validConfig())
	for rel, want := range map[string]string{
		"etc/systemd/network/10-moyeos-wan.network":          "DHCP=yes",
		"etc/systemd/network/10-moyeos-lan.network":          "Address=192.168.50.1/24",
		"etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf": "interface-name:eth0;interface-name:eth1",
		"etc/moyeos/dnsmasq.conf":                            "dhcp-range=192.168.50.100,192.168.50.200,86400s",
		"etc/moyeos/nftables.conf":                           "masquerade",
		"etc/sysctl.d/10-moyeos-forward.conf":                "net.ipv4.ip_forward=1",
	} {
		if !strings.Contains(files[rel], want) {
			t.Errorf("%s missing %q:\n%s", rel, want, files[rel])
		}
	}
	if !strings.Contains(files["etc/moyeos/dnsmasq.conf"], "server=223.5.5.5") {
		t.Error("dnsmasq upstream missing")
	}
	if !strings.Contains(files["etc/moyeos/nftables.conf"], `iifname "eth1" oifname "eth0" counter accept`) {
		t.Error("nft forward rule missing")
	}
}

func TestApplyHealthFailureRollsBack(t *testing.T) {
	s := testNetdServer(t)
	if resp := call(t, s, ipc.MethodApplyConfig, validConfig()); !resp.OK {
		t.Fatal(resp.Error)
	}
	lanFile := filepath.Join(s.applier.prefix, "etc/systemd/network/10-moyeos-lan.network")
	before, _ := os.ReadFile(lanFile)
	s.applier.healthCheck = func(cfg ipc.Config) error { return fmt.Errorf("LAN interface ens99 not found") }
	bad := validConfig()
	bad.Interfaces[1].Name = "ens99"
	resp := call(t, s, ipc.MethodApplyConfig, bad)
	if resp.OK {
		t.Fatal("health failure apply should fail")
	}
	after, _ := os.ReadFile(lanFile)
	if string(before) != string(after) {
		t.Errorf("rollback should restore LAN file:\nbefore=%s\nafter=%s", before, after)
	}
	got, _ := s.store.load()
	if got.Interfaces[1].Name != "eth1" {
		t.Errorf("failed config must not persist: %+v", got.Interfaces)
	}
}

func TestValidatePoolOutsideSubnet(t *testing.T) {
	cfg := validConfig()
	cfg.DHCP.PoolStart, cfg.DHCP.PoolEnd = "10.0.0.100", "10.0.0.200"
	if err := validateConfig(cfg); err == nil {
		t.Error("pool outside LAN subnet should fail")
	}
	cfg = validConfig()
	cfg.DNS.Upstreams = nil
	if err := validateConfig(cfg); err == nil {
		t.Error("missing DNS upstream should fail")
	}
	cfg = validConfig()
	cfg.DNS.Upstreams = []string{"10.0.2.2#18053"}
	if err := validateConfig(cfg); err != nil {
		t.Errorf("upstream with port should pass: %v", err)
	}
	cfg.DNS.Upstreams = []string{"10.0.2.2#99999"}
	if err := validateConfig(cfg); err == nil {
		t.Error("upstream with bad port should fail")
	}
}
