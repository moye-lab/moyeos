package main

import (
	"strings"
	"testing"

	"moyeos/internal/ipc"
)

func phase4Config() ipc.Config {
	cfg := validConfig()
	cfg.PortForwards = []ipc.PortForward{
		{Name: "web", Proto: "tcp", WANPort: 8080, LANIP: "192.168.50.10", LANPort: 80, Enabled: true},
	}
	cfg.FirewallRules = []ipc.FirewallRule{
		{Name: "ssh-lan", Direction: "input", Action: "accept", Proto: "tcp", SrcIP: "192.168.50.0/24", DstPort: 22, Enabled: true},
		{Name: "block-bad", Direction: "forward", Action: "drop", SrcIP: "203.0.113.9", Enabled: true},
	}
	cfg.StaticRoutes = []ipc.StaticRoute{
		{Destination: "10.10.0.0/16", Gateway: "192.168.50.254"},
	}
	cfg.IPv6 = ipc.IPv6Config{Enabled: true, LANPrefix: "fd00:50::/64", RAEnabled: true}
	cfg.VLANs = []ipc.VLANConfig{{Parent: "eth1", ID: 10, Address: "192.168.60.1/24"}}
	cfg.Bridges = []ipc.BridgeConfig{{Name: "br0", Members: []string{"eth2"}, Address: "192.168.70.1/24"}}
	return cfg
}

func TestValidatePhase4(t *testing.T) {
	if err := validateConfig(phase4Config()); err != nil {
		t.Fatalf("valid phase4 config rejected: %v", err)
	}
	bad := phase4Config()
	bad.PortForwards[0].LANIP = "999.1.1.1"
	if err := validateConfig(bad); err == nil {
		t.Error("bad lan_ip accepted")
	}
	bad = phase4Config()
	bad.PortForwards[0].Name = `x"; evil`
	if err := validateConfig(bad); err == nil {
		t.Error("injection name accepted")
	}
	bad = phase4Config()
	bad.FirewallRules[0].Action = "reject; flush ruleset"
	if err := validateConfig(bad); err == nil {
		t.Error("bad firewall action accepted")
	}
	bad = phase4Config()
	bad.VLANs[0].ID = 5000
	if err := validateConfig(bad); err == nil {
		t.Error("bad vlan id accepted")
	}
	bad = phase4Config()
	bad.IPv6.LANPrefix = "fd00:50::/48"
	if err := validateConfig(bad); err == nil {
		t.Error("non-/64 ipv6 prefix accepted")
	}
	bad = phase4Config()
	bad.Failover = ipc.FailoverConfig{Enabled: true}
	if err := validateConfig(bad); err == nil {
		t.Error("failover without wan2 accepted")
	}
	// wan2 + failover 合法
	ok := phase4Config()
	ok.Interfaces = append(ok.Interfaces, ipc.InterfaceConfig{
		Name: "eth3", Role: ipc.RoleWAN2, IPv4: ipc.IPv4Config{Mode: "dhcp"}})
	ok.Failover = ipc.FailoverConfig{Enabled: true, CheckTarget: "223.5.5.5"}
	if err := validateConfig(ok); err != nil {
		t.Errorf("wan2 failover config rejected: %v", err)
	}
}

func TestGeneratePhase4(t *testing.T) {
	files := generateFiles(phase4Config())
	nft := files["etc/moyeos/nftables.conf"]
	for _, want := range []string{
		`iifname "eth0" tcp dport 8080 dnat ip to 192.168.50.10:80`,
		`ip saddr 192.168.50.0/24 tcp dport 22 accept comment "moyeos-custom:ssh-lan"`,
		`ip saddr 203.0.113.9 drop comment "moyeos-custom:block-bad"`,
		"masquerade",
	} {
		if !strings.Contains(nft, want) {
			t.Errorf("nftables missing %q:\n%s", want, nft)
		}
	}
	lan := files["etc/systemd/network/10-moyeos-lan.network"]
	for _, want := range []string{"Address=fd00:50::1/64", "VLAN=eth1.10",
		"Destination=10.10.0.0/16", "Gateway=192.168.50.254"} {
		if !strings.Contains(lan, want) {
			t.Errorf("lan.network missing %q:\n%s", want, lan)
		}
	}
	// Phase 7：RA 所有者改为 systemd-networkd，dnsmasq 不再发 RA，
	// 只监听 LAN IPv6 地址供 DNS 查询。
	dns := files["etc/moyeos/dnsmasq.conf"]
	if !strings.Contains(dns, "fd00:50::1") {
		t.Errorf("dnsmasq should listen on LAN IPv6 for DNS:\n%s", dns)
	}
	for _, bad := range []string{"enable-ra", "constructor:", "ra-stateless"} {
		if strings.Contains(dns, bad) {
			t.Errorf("dnsmasq must not own RA anymore, found %q:\n%s", bad, dns)
		}
	}
	if _, ok := files["etc/systemd/network/20-moyeos-vlan-eth1-10.netdev"]; !ok {
		t.Error("vlan netdev not generated")
	}
	if _, ok := files["etc/systemd/network/20-moyeos-bridge-br0.netdev"]; !ok {
		t.Error("bridge netdev not generated")
	}
	if m := files["etc/systemd/network/20-moyeos-bridgemember-eth2.network"]; !strings.Contains(m, "Bridge=br0") {
		t.Errorf("bridge member wrong: %s", m)
	}
}

func TestParseDevices(t *testing.T) {
	leases := parseLeases("1893456000 aa:bb:cc:dd:ee:ff 192.168.50.158 client1 01:aa\n" +
		"garbage line\n")
	if len(leases) != 1 || leases[0].Hostname != "client1" || leases[0].Source != "dhcp-lease" {
		t.Fatalf("leases parse wrong: %+v", leases)
	}
	arp := parseARP("IP address HW type Flags HW address Mask Device\n" +
		"192.168.50.158 0x1 0x2 aa:bb:cc:dd:ee:ff * eth1\n" +
		"192.168.50.159 0x1 0x0 00:00:00:00:00:00 * eth1\n")
	if len(arp) != 1 || arp[0].IP != "192.168.50.158" {
		t.Fatalf("arp parse wrong: %+v", arp)
	}
}

func TestDiagnoseAndServiceValidation(t *testing.T) {
	for _, bad := range []string{"", "-c", "a b", "x;rm", "$(id)", "host_name"} {
		if validDiagTarget(bad) {
			t.Errorf("diag target %q accepted", bad)
		}
	}
	for _, good := range []string{"10.0.2.2", "example.com", "fd00:50::1"} {
		if !validDiagTarget(good) {
			t.Errorf("diag target %q rejected", good)
		}
	}
	if validServiceUnit("sshd") || validServiceUnit("moyeos-netd") ||
		validServiceUnit("../../etc") {
		t.Error("non-allowlist unit accepted")
	}
	if !validServiceUnit("moyeos-app-moyeos-docker-manager") || !validServiceUnit("docker") {
		t.Error("allowlist unit rejected")
	}
	s := testNetdServer(t)
	resp := call(t, s, ipc.MethodServiceControl,
		ipc.ServiceControlParams{Unit: "sshd", Action: "stop"})
	if resp.OK {
		t.Error("service_control sshd accepted")
	}
	resp = call(t, s, ipc.MethodDiagnose,
		ipc.DiagnoseParams{Kind: "shell", Target: "10.0.2.2"})
	if resp.OK {
		t.Error("diagnose shell kind accepted")
	}
	resp = call(t, s, ipc.MethodWGCreate,
		ipc.WGCreateParams{Name: "../evil", Address: "10.8.0.1/24"})
	if resp.OK {
		t.Error("wg_create traversal name accepted")
	}
}
