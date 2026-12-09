package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"moyeos/internal/ipc"
)

// Phase 7 SLAAC：networkd 独占 RA，LAN 必须有 IPv6 链路本地地址，
// nftables 必须放行 RS/ND/ICMPv6 错误，dnsmasq 不再发 RA。
func TestGenerateSLAAC(t *testing.T) {
	files := generateFiles(phase4Config())
	lan := files["etc/systemd/network/10-moyeos-lan.network"]
	for _, want := range []string{
		"Address=fd00:50::1/64",
		"LinkLocalAddressing=ipv6",
		"IPv6AcceptRA=no",
		"IPv6SendRA=yes",
		"[IPv6SendRA]",
		"ManagedAddressConfiguration=no",
		"OtherInformationConfiguration=no",
		"EmitDNS=yes",
		"DNS=fd00:50::1",
		"[IPv6Prefix]",
		"Prefix=fd00:50::/64",
		"AddressAutoconfiguration=yes",
		"OnLink=yes",
	} {
		if !strings.Contains(lan, want) {
			t.Errorf("lan.network missing %q:\n%s", want, lan)
		}
	}
	if strings.Contains(lan, "LinkLocalAddressing=no") {
		t.Errorf("LAN link-local must stay on for RA source:\n%s", lan)
	}
	wan := files["etc/systemd/network/10-moyeos-wan.network"]
	if !strings.Contains(wan, "LinkLocalAddressing=ipv6") ||
		!strings.Contains(wan, "IPv6AcceptRA=yes") {
		t.Errorf("wan.network link-local/accept_ra wrong:\n%s", wan)
	}
	nft := files["etc/moyeos/nftables.conf"]
	for _, want := range []string{
		"nd-router-solicit", "nd-neighbor-solicit", "nd-neighbor-advert",
		"packet-too-big", "destination-unreachable",
	} {
		if !strings.Contains(nft, want) {
			t.Errorf("nftables missing icmpv6 %q:\n%s", want, nft)
		}
	}
	if strings.Contains(nft, "hook output") {
		t.Errorf("no output chain expected (RA egress must not be dropped):\n%s", nft)
	}
	if sysctl := files["etc/sysctl.d/10-moyeos-forward.conf"]; !strings.Contains(sysctl, "net.ipv6.conf.all.forwarding=1") {
		t.Errorf("sysctl ipv6 forwarding missing: %q", sysctl)
	}
}

func TestGenerateSLAACVariants(t *testing.T) {
	// RA 关闭：有地址、无 RA 通告。
	cfg := phase4Config()
	cfg.IPv6.RAEnabled = false
	lan := generateFiles(cfg)["etc/systemd/network/10-moyeos-lan.network"]
	if !strings.Contains(lan, "IPv6SendRA=no") || strings.Contains(lan, "[IPv6Prefix]") {
		t.Errorf("RA disabled variant wrong:\n%s", lan)
	}
	// DHCP 关闭：RA 仍发，但 RDNSS 不指向没在跑的 dnsmasq；
	// 且无 NAT/防火墙时仍生成 IPv6 转发 sysctl。
	cfg = phase4Config()
	cfg.DHCP.Enabled = false
	cfg.NAT, cfg.Firewall = false, false
	files := generateFiles(cfg)
	lan = files["etc/systemd/network/10-moyeos-lan.network"]
	if !strings.Contains(lan, "IPv6SendRA=yes") || !strings.Contains(lan, "EmitDNS=no") {
		t.Errorf("no-DHCP RA variant wrong:\n%s", lan)
	}
	if _, ok := files["etc/sysctl.d/10-moyeos-forward.conf"]; !ok {
		t.Error("ipv6 forwarding sysctl must be generated even without NAT/firewall")
	}
}

func TestValidateIfaceNameInjection(t *testing.T) {
	for _, bad := range []string{"eth0\n[Network]\nDHCP=yes", `eth0"`, "eth0;flush", "../eth0", "eth 0", ""} {
		cfg := validConfig()
		cfg.Interfaces[0].Name = bad
		if err := validateConfig(cfg); err == nil {
			t.Errorf("interface name %q accepted", bad)
		}
	}
	cfg := validConfig()
	cfg.Interfaces[1].IPv4.Address = "fd00::1/64" // LAN 必须是 IPv4
	if err := validateConfig(cfg); err == nil {
		t.Error("IPv6 LAN address accepted")
	}
}

func TestParseUpgradable(t *testing.T) {
	out := "Listing... Done\n" +
		"openssl/trixie-security 3.5.1-1 amd64 [upgradable from: 3.5.0-1]\n" +
		"curl/trixie 8.14.1-2 amd64 [upgradable from: 8.14.1-1]\n" +
		"WARNING: apt does not have a stable CLI interface.\n"
	pkgs := parseUpgradable(out)
	if len(pkgs) != 2 || pkgs[0].Name != "openssl" ||
		pkgs[0].Candidate != "3.5.1-1" || pkgs[0].Current != "3.5.0-1" {
		t.Fatalf("parse wrong: %+v", pkgs)
	}
	if got := parseUpgradable("Listing... Done\n"); len(got) != 0 {
		t.Errorf("empty list parsed as %+v", got)
	}
}

func fakeCmdRunner(calls *[][]string) cmdRunner {
	return func(ctx context.Context, env []string, name string, args ...string) (string, error) {
		*calls = append(*calls, append([]string{name}, args...))
		switch {
		case name == "apt-get" && len(args) > 0 && args[0] == "update":
			return "Hit:1 http://deb.debian.org trixie InRelease", nil
		case name == "apt":
			return "Listing... Done\ncurl/trixie 8.14.1-2 amd64 [upgradable from: 8.14.1-1]\n", nil
		case name == "apt-get":
			return "Setting up curl (8.14.1-2) ...", nil
		case name == "journalctl":
			return "2026-12-09T00:00:00+08:00 host moyeos-netd[1]: started", nil
		}
		return "", fmt.Errorf("unexpected command %s %v", name, args)
	}
}

func TestUpdateAndLogsMethods(t *testing.T) {
	s := testNetdServer(t)
	var calls [][]string
	s.runCmd = fakeCmdRunner(&calls)
	s.rebootRequiredPath = "/nonexistent/reboot-required"

	resp := call(t, s, ipc.MethodUpdateCheck, nil)
	if !resp.OK {
		t.Fatalf("update_check: %+v", resp.Error)
	}
	var st ipc.UpdateStatus
	_ = json.Unmarshal(resp.Result, &st)
	if st.Upgradable != 1 || st.Packages[0].Name != "curl" || st.CheckedAt == "" || st.Version != version {
		t.Errorf("update status wrong: %+v", st)
	}
	// 缓存命中：status 不再跑 apt
	before := len(calls)
	resp = call(t, s, ipc.MethodUpdateStatus, nil)
	if !resp.OK || len(calls) != before {
		t.Errorf("cached status should not exec apt: ok=%v calls=%v", resp.OK, calls)
	}

	resp = call(t, s, ipc.MethodUpdateApply, nil)
	if !resp.OK {
		t.Fatalf("update_apply: %+v", resp.Error)
	}
	var ar ipc.UpdateApplyResult
	_ = json.Unmarshal(resp.Result, &ar)
	if !ar.OK || !strings.Contains(ar.OutputTail, "Setting up curl") {
		t.Errorf("apply result wrong: %+v", ar)
	}
	// apply argv 必须是固定 upgrade + force-confold
	found := false
	for _, c := range calls {
		joined := strings.Join(c, " ")
		if strings.HasPrefix(joined, "apt-get -y") && strings.Contains(joined, "force-confold") &&
			strings.HasSuffix(joined, "upgrade") {
			found = true
		}
	}
	if !found {
		t.Errorf("apt-get upgrade argv not fixed as expected: %v", calls)
	}

	resp = call(t, s, ipc.MethodGetLogs, ipc.GetLogsParams{Unit: "moyeos-netd", Lines: 9999})
	if !resp.OK {
		t.Fatalf("get_logs: %+v", resp.Error)
	}
	var lr ipc.GetLogsResult
	_ = json.Unmarshal(resp.Result, &lr)
	if lr.Lines != 500 || !strings.Contains(lr.Log, "started") {
		t.Errorf("logs result wrong: %+v", lr)
	}
	for _, bad := range []string{"sshd", "../../etc/passwd", "moyeos-netd; rm -rf /", ""} {
		if resp := call(t, s, ipc.MethodGetLogs, ipc.GetLogsParams{Unit: bad}); resp.OK {
			t.Errorf("log unit %q accepted", bad)
		}
	}
}

func TestBackupExportRestore(t *testing.T) {
	s := testNetdServer(t)
	cfg := validConfig()
	if resp := call(t, s, ipc.MethodApplyConfig, cfg); !resp.OK {
		t.Fatal(resp.Error)
	}
	resp := call(t, s, ipc.MethodExportBackup, nil)
	if !resp.OK {
		t.Fatalf("export: %+v", resp.Error)
	}
	var backup ipc.Backup
	_ = json.Unmarshal(resp.Result, &backup)
	if backup.Format != "moyeos-backup" || backup.FormatVersion != 1 ||
		backup.Config.DHCP.PoolEnd != "192.168.50.200" {
		t.Fatalf("backup wrong: %+v", backup)
	}
	if strings.Contains(string(resp.Result), "password") {
		t.Error("backup must not contain password material")
	}

	// 改配置后恢复备份，应回到备份值且产生恢复前备份。
	cfg2 := validConfig()
	cfg2.DHCP.PoolEnd = "192.168.50.150"
	if resp := call(t, s, ipc.MethodApplyConfig, cfg2); !resp.OK {
		t.Fatal(resp.Error)
	}
	backup.Apps = []ipc.BackupApp{{ID: "moyeos-notinstalled", Name: "Ghost", Version: "1.0.0"}}
	resp = call(t, s, ipc.MethodRestoreBackup, backup)
	if !resp.OK {
		t.Fatalf("restore: %+v", resp.Error)
	}
	var rr ipc.RestoreBackupResult
	_ = json.Unmarshal(resp.Result, &rr)
	if !rr.AppliedToNetwork || rr.BackupPath == "" || len(rr.AppsSkipped) != 1 {
		t.Errorf("restore result wrong: %+v", rr)
	}
	got, _ := s.store.load()
	if got.DHCP.PoolEnd != "192.168.50.200" {
		t.Errorf("restored pool_end = %s", got.DHCP.PoolEnd)
	}

	// 非法备份一律拒绝且不改配置。
	for _, mutate := range []func(*ipc.Backup){
		func(b *ipc.Backup) { b.Format = "evil" },
		func(b *ipc.Backup) { b.FormatVersion = 99 },
		func(b *ipc.Backup) { b.Apps = []ipc.BackupApp{{ID: "../evil"}} },
		func(b *ipc.Backup) { b.Config.Interfaces[0].Name = "eth0\ninjected" },
	} {
		bad := backup
		mutate(&bad)
		if resp := call(t, s, ipc.MethodRestoreBackup, bad); resp.OK {
			t.Errorf("invalid backup accepted: %+v", bad.Format)
		}
	}
	got, _ = s.store.load()
	if got.DHCP.PoolEnd != "192.168.50.200" {
		t.Errorf("invalid restore changed config: %s", got.DHCP.PoolEnd)
	}
}
