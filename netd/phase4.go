package main

// Phase 4/5 netd 白名单方法：在线设备、防火墙查看、网络诊断、
// 应用服务控制、WireGuard 隧道管理。全部固定 argv，无任意命令接口。

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"moyeos/internal/ipc"
)

// ---- 在线设备：DHCP 租约 + ARP 表 ----

func parseLeases(data string) []ipc.Device {
	var out []ipc.Device
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		// dnsmasq 租约格式：<expiry> <mac> <ip> <hostname> <clientid>
		// IPv6 租约格式不同（duid ...），跳过无法解析行。
		if len(f) < 4 {
			continue
		}
		expiry, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || net.ParseIP(f[2]) == nil {
			continue
		}
		host := f[3]
		if host == "*" {
			host = ""
		}
		out = append(out, ipc.Device{
			IP: f[2], MAC: strings.ToLower(f[1]), Hostname: host,
			Source: "dhcp-lease", Expires: expiry,
		})
	}
	return out
}

func parseARP(data string) []ipc.Device {
	var out []ipc.Device
	lines := strings.Split(data, "\n")
	for i, line := range lines {
		if i == 0 {
			continue // 表头
		}
		f := strings.Fields(line)
		// /proc/net/arp: IP HWtype Flags HWaddress Mask Device
		if len(f) < 6 || net.ParseIP(f[0]) == nil {
			continue
		}
		if f[3] == "00:00:00:00:00:00" {
			continue
		}
		out = append(out, ipc.Device{IP: f[0], MAC: strings.ToLower(f[3]), Source: "arp"})
	}
	return out
}

func (s *server) devices() []ipc.Device {
	byIP := map[string]ipc.Device{}
	leasePath := envOr("MOYEOS_DHCP_LEASES", "/var/lib/moyeos-netd/dnsmasq.leases")
	if data, err := os.ReadFile(leasePath); err == nil {
		for _, d := range parseLeases(string(data)) {
			byIP[d.IP] = d
		}
	}
	if data, err := os.ReadFile("/proc/net/arp"); err == nil {
		for _, d := range parseARP(string(data)) {
			if _, ok := byIP[d.IP]; !ok {
				byIP[d.IP] = d
			}
		}
	}
	out := make([]ipc.Device, 0, len(byIP))
	for _, d := range byIP {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IP < out[j].IP })
	return out
}

// ---- 网络诊断 ----

var diagTargetRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.\-:]{0,252}$`)

func validDiagTarget(t string) bool {
	if t == "" || strings.HasPrefix(t, "-") {
		return false
	}
	if net.ParseIP(t) != nil {
		return true
	}
	return diagTargetRe.MatchString(t) && strings.Contains(t, ".")
}

func (s *server) diagnose(p ipc.DiagnoseParams) ipc.Response {
	if !validDiagTarget(p.Target) {
		return errResp("invalid_target", "目标必须是 IP 或主机名")
	}
	run := s.applier.run
	switch p.Kind {
	case "ping":
		out, err := run("ping", "-c", "3", "-W", "2", p.Target)
		return okResp(ipc.DiagnoseResult{Kind: p.Kind, Target: p.Target, OK: err == nil, Output: out})
	case "traceroute":
		out, err := run("traceroute", "-m", "12", "-w", "2", "-q", "1", p.Target)
		if err != nil && out == "" {
			out = err.Error()
		}
		return okResp(ipc.DiagnoseResult{Kind: p.Kind, Target: p.Target, OK: err == nil, Output: out})
	case "dns":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupHost(ctx, p.Target)
		if err != nil {
			return okResp(ipc.DiagnoseResult{Kind: p.Kind, Target: p.Target, OK: false, Output: err.Error()})
		}
		return okResp(ipc.DiagnoseResult{Kind: p.Kind, Target: p.Target, OK: true,
			Output: strings.Join(addrs, "\n")})
	default:
		return errResp("invalid_kind", "kind 必须是 ping/dns/traceroute")
	}
}

// ---- 服务控制（白名单单元） ----

var appUnitRe = regexp.MustCompile(`^moyeos-app-[a-z][a-z0-9-]{1,63}$`)

var serviceAllowlist = map[string]bool{
	"docker": true, "moyeos-dnsmasq": true, "moyeos-nftables": true,
	"ssh": true, "xrdp": true, "xrdp-sesman": true,
}

func validServiceUnit(u string) bool {
	u = strings.TrimSuffix(u, ".service")
	return appUnitRe.MatchString(u) || serviceAllowlist[u]
}

func (s *server) serviceControl(p ipc.ServiceControlParams) ipc.Response {
	unit := strings.TrimSuffix(p.Unit, ".service")
	if !validServiceUnit(unit) {
		return errResp("unit_not_allowed", fmt.Sprintf("unit %q 不在白名单", p.Unit))
	}
	run := s.applier.run
	switch p.Action {
	case "enable", "disable":
		args := []string{p.Action, "--now", unit}
		if out, err := run("systemctl", args...); err != nil {
			return errResp("service_control_failed", fmt.Sprintf("%s %s: %s", p.Action, unit, out))
		}
	case "start", "stop", "restart":
		if out, err := run("systemctl", p.Action, unit); err != nil {
			return errResp("service_control_failed", fmt.Sprintf("%s %s: %s", p.Action, unit, out))
		}
	case "status":
	default:
		return errResp("invalid_action", "action 必须是 start/stop/restart/status/enable/disable")
	}
	out, _ := run("systemctl", "is-active", unit)
	state := strings.TrimSpace(out)
	return okResp(ipc.ServiceControlResult{Unit: unit, Active: state == "active", State: state})
}

// wgPubkey 用固定 argv 调用 wg pubkey，私钥经 stdin 传入，无 shell。
func wgPubkey(priv string) (string, error) {
	cmd := exec.Command("wg", "pubkey")
	cmd.Stdin = strings.NewReader(priv + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// ---- WireGuard ----

var wgNameRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,15}$`)

func (s *server) wgDir() string {
	return envOr("MOYEOS_WG_DIR", "/etc/wireguard")
}

func parseWGConf(data string) (address string, listenPort int, publicKey string) {
	for _, line := range strings.Split(data, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "Address":
			address = v
		case "ListenPort":
			listenPort, _ = strconv.Atoi(v)
		case "# PublicKey":
			publicKey = v
		}
	}
	return
}

func (s *server) wgList() ipc.Response {
	entries, _ := filepath.Glob(filepath.Join(s.wgDir(), "*.conf"))
	out := []ipc.WGTunnel{}
	for _, path := range entries {
		name := strings.TrimSuffix(filepath.Base(path), ".conf")
		if !wgNameRe.MatchString(name) {
			continue
		}
		data, _ := os.ReadFile(path)
		addr, port, pub := parseWGConf(string(data))
		t := ipc.WGTunnel{Name: name, Address: addr, ListenPort: port, PublicKey: pub}
		if show, err := s.applier.run("wg", "show", name); err == nil {
			t.Active = true
			t.Show = show
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return okResp(map[string]any{"tunnels": out})
}

func (s *server) wgCreate(p ipc.WGCreateParams) ipc.Response {
	if !wgNameRe.MatchString(p.Name) {
		return errResp("invalid_name", "隧道名不合法")
	}
	if _, _, err := net.ParseCIDR(p.Address); err != nil {
		return errResp("invalid_address", "address 必须是 CIDR，如 10.8.0.1/24")
	}
	if p.ListenPort != 0 && !validPort(p.ListenPort) {
		return errResp("invalid_port", "listen_port 不合法")
	}
	path := filepath.Join(s.wgDir(), p.Name+".conf")
	if _, err := os.Stat(path); err == nil {
		return errResp("already_exists", "隧道已存在")
	}
	priv, err := s.applier.run("wg", "genkey")
	if err != nil || priv == "" {
		return errResp("wg_unavailable", "wg genkey 失败（wireguard-tools 未安装？）")
	}
	// wg pubkey 从 stdin 读私钥；runner 接口不支持 stdin，用临时文件管道替代：
	// 这里通过固定 argv 的 sh 不被允许，改为直接用 exec 封装（见 wgPubkey）。
	pub, err := wgPubkey(priv)
	if err != nil {
		return errResp("wg_unavailable", "wg pubkey 失败: "+err.Error())
	}
	var b strings.Builder
	b.WriteString("# Generated by moyeos-netd. 默认不改变系统默认路由（无 AllowedIPs 默认路由）。\n")
	fmt.Fprintf(&b, "# PublicKey = %s\n", pub)
	b.WriteString("[Interface]\n")
	fmt.Fprintf(&b, "PrivateKey = %s\n", priv)
	fmt.Fprintf(&b, "Address = %s\n", p.Address)
	if p.ListenPort != 0 {
		fmt.Fprintf(&b, "ListenPort = %d\n", p.ListenPort)
	}
	b.WriteString("SaveConfig = false\n")
	if err := os.MkdirAll(s.wgDir(), 0o700); err != nil {
		return errResp("internal", err.Error())
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return errResp("internal", err.Error())
	}
	return okResp(ipc.WGTunnel{Name: p.Name, Address: p.Address, ListenPort: p.ListenPort, PublicKey: pub})
}

func (s *server) wgControl(p ipc.WGControlParams) ipc.Response {
	if !wgNameRe.MatchString(p.Name) {
		return errResp("invalid_name", "隧道名不合法")
	}
	if p.Action != "up" && p.Action != "down" {
		return errResp("invalid_action", "action 必须是 up/down")
	}
	if _, err := os.Stat(filepath.Join(s.wgDir(), p.Name+".conf")); err != nil {
		return errResp("not_found", "隧道配置不存在")
	}
	out, err := s.applier.run("wg-quick", p.Action, p.Name)
	if err != nil {
		return errResp("wg_control_failed", fmt.Sprintf("wg-quick %s %s: %s", p.Action, p.Name, out))
	}
	show, _ := s.applier.run("wg", "show", p.Name)
	return okResp(ipc.WGTunnel{Name: p.Name, Active: p.Action == "up", Show: show})
}

func (s *server) wgDelete(params json.RawMessage) ipc.Response {
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(params, &p); err != nil || !wgNameRe.MatchString(p.Name) {
		return errResp("invalid_name", "隧道名不合法")
	}
	_, _ = s.applier.run("wg-quick", "down", p.Name)
	if err := os.Remove(filepath.Join(s.wgDir(), p.Name+".conf")); err != nil {
		return errResp("delete_failed", err.Error())
	}
	return okResp(map[string]any{"deleted": p.Name})
}
