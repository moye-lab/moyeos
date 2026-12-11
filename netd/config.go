package main

// netd 配置存储：校验、备份、应用（仅持久化）、回滚。
// Phase 1 不修改任何真实网络配置。

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"moyeos/internal/ipc"
)

type configStore struct {
	mu         sync.Mutex
	configPath string
	backupDir  string
	now        func() time.Time
}

func newConfigStore(configPath, backupDir string) *configStore {
	return &configStore{configPath: configPath, backupDir: backupDir, now: time.Now}
}

func (s *configStore) load() (ipc.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *configStore) loadLocked() (ipc.Config, error) {
	data, err := os.ReadFile(s.configPath)
	if os.IsNotExist(err) {
		return ipc.DefaultConfig(), nil
	}
	if err != nil {
		return ipc.Config{}, err
	}
	// 08 §4：严格兼容判定（未知字段/版本/整份校验），失败如实报错、
	// 绝不覆盖原文件；合法旧配置留只写一次的 pre-1.0.2 退路备份
	// （读路径尽力而为，persist 覆盖前会强制补齐）。
	cfg, legacy, err := decodeConfig(data)
	if err != nil {
		return ipc.Config{}, err
	}
	if legacy {
		_ = s.ensurePre102Backup(data)
	}
	return cfg, nil
}

func validateConfig(cfg ipc.Config) error {
	if cfg.Version != 1 {
		return fmt.Errorf("unsupported config version %d", cfg.Version)
	}
	if err := validateMode(cfg); err != nil {
		return err
	}
	seen := map[string]bool{}
	wanCount, wan2Count, lanCount := 0, 0, 0
	for _, iface := range cfg.Interfaces {
		// 接口名会原样进入 networkd/NM/nftables 生成文件，必须用
		// 严格白名单字符集，防换行/引号注入生成配置（审计发现）。
		if !ifaceNameRe.MatchString(iface.Name) {
			return fmt.Errorf("invalid interface name %q", iface.Name)
		}
		if seen[iface.Name] {
			return fmt.Errorf("duplicate interface %q", iface.Name)
		}
		seen[iface.Name] = true
		// NIC 所有权（docs/network-ownership.md）：lo 归 kernel、
		// docker0/veth*/br-* 归 Docker、Wi-Fi 归 NetworkManager，
		// 均不得分配为 WAN/WAN2/LAN 路由口，防多方抢同一接口。
		if iface.Role == ipc.RoleWAN || iface.Role == ipc.RoleWAN2 || iface.Role == ipc.RoleLAN {
			if iface.Name == "lo" {
				return fmt.Errorf("interface lo belongs to kernel and cannot be %s", iface.Role)
			}
			if ipc.IsDockerOwned(iface.Name) {
				return fmt.Errorf("interface %s belongs to Docker and cannot be %s", iface.Name, iface.Role)
			}
			if ipc.IsWiFi(iface.Name) {
				return fmt.Errorf("interface %s is Wi-Fi (NetworkManager) and cannot be %s", iface.Name, iface.Role)
			}
		}
		switch iface.Role {
		case ipc.RoleWAN:
			wanCount++
		case ipc.RoleWAN2:
			wan2Count++
		case ipc.RoleLAN:
			lanCount++
		case ipc.RoleLocal, ipc.RoleUnused:
		default:
			return fmt.Errorf("interface %s: invalid role %q", iface.Name, iface.Role)
		}
		switch iface.IPv4.Mode {
		case "dhcp", "pppoe", "none", "":
		case "static":
			if _, _, err := net.ParseCIDR(iface.IPv4.Address); err != nil {
				return fmt.Errorf("interface %s: static address must be CIDR: %v", iface.Name, err)
			}
			if iface.IPv4.Gateway != "" && net.ParseIP(iface.IPv4.Gateway) == nil {
				return fmt.Errorf("interface %s: invalid gateway %q", iface.Name, iface.IPv4.Gateway)
			}
		default:
			return fmt.Errorf("interface %s: invalid ipv4 mode %q", iface.Name, iface.IPv4.Mode)
		}
		for _, d := range iface.IPv4.DNS {
			if net.ParseIP(d) == nil {
				return fmt.Errorf("interface %s: invalid DNS %q", iface.Name, d)
			}
		}
	}
	if wanCount > 1 || wan2Count > 1 {
		return fmt.Errorf("at most one WAN and one backup WAN (wan2) supported")
	}
	if lanCount > 1 {
		return fmt.Errorf("only one LAN interface supported in this phase")
	}
	if lan := lanIface(cfg); lan != nil {
		if lan.IPv4.Mode != "static" {
			return fmt.Errorf("LAN interface %s must use static IPv4", lan.Name)
		}
		if ip, _, err := net.ParseCIDR(lan.IPv4.Address); err != nil || ip.To4() == nil {
			return fmt.Errorf("LAN interface %s address must be IPv4 CIDR", lan.Name)
		}
	}
	if wan := wanIface(cfg); wan != nil && wan.IPv4.Mode != "dhcp" && wan.IPv4.Mode != "static" && wan.IPv4.Mode != "" {
		return fmt.Errorf("WAN interface %s mode must be dhcp or static", wan.Name)
	}
	if cfg.DHCP.Enabled {
		if lanCount == 0 {
			return fmt.Errorf("dhcp enabled but no LAN interface")
		}
		if len(cfg.DNS.Upstreams) == 0 {
			return fmt.Errorf("dhcp/dns enabled but no DNS upstream configured")
		}
		start := net.ParseIP(cfg.DHCP.PoolStart)
		end := net.ParseIP(cfg.DHCP.PoolEnd)
		if start == nil || end == nil || start.To4() == nil || end.To4() == nil {
			return fmt.Errorf("dhcp pool must be IPv4 addresses")
		}
		if ipToUint32(start) > ipToUint32(end) {
			return fmt.Errorf("dhcp pool_start after pool_end")
		}
		if cfg.DHCP.LeaseSeconds < 0 {
			return fmt.Errorf("dhcp lease_seconds must be >= 0")
		}
		lan := lanIface(cfg)
		lanAddr, lanNet, err := net.ParseCIDR(lan.IPv4.Address)
		if err != nil {
			return fmt.Errorf("LAN address must be CIDR: %v", err)
		}
		if !lanNet.Contains(start) || !lanNet.Contains(end) {
			return fmt.Errorf("dhcp pool must be inside LAN subnet %s", lanNet)
		}
		if start.Equal(lanAddr) || end.Equal(lanAddr) {
			return fmt.Errorf("dhcp pool must not include LAN address %s", lanAddr)
		}
	}
	for _, u := range cfg.DNS.Upstreams {
		// dnsmasq 上游语法：IP 或 IP#端口（非 53 端口的上游 DNS）。
		host := u
		if i := strings.LastIndex(u, "#"); i >= 0 {
			host = u[:i]
			port, err := strconv.Atoi(u[i+1:])
			if err != nil || port < 1 || port > 65535 {
				return fmt.Errorf("invalid dns upstream %q", u)
			}
		}
		if net.ParseIP(host) == nil {
			return fmt.Errorf("invalid dns upstream %q", u)
		}
	}
	return validatePhase4(cfg, seen)
}

var ruleNameRe = regexp.MustCompile(`^[A-Za-z0-9 _.\-]{1,64}$`)
var ifaceNameRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,15}$`)

func validPort(p int) bool { return p >= 1 && p <= 65535 }

// validatePhase4 校验 Phase 4 扩展字段（端口转发/防火墙/静态路由/
// IPv6/VLAN/网桥/多 WAN）。所有字符串最终进入生成文件，必须严格校验，
// 禁止注入 nftables/networkd/dnsmasq 配置语法。
func validatePhase4(cfg ipc.Config, ifaceNames map[string]bool) error {
	pfSeen := map[string]bool{}
	for _, pf := range cfg.PortForwards {
		if !ruleNameRe.MatchString(pf.Name) {
			return fmt.Errorf("port forward: invalid name %q", pf.Name)
		}
		key := fmt.Sprintf("%s/%d", pf.Proto, pf.WANPort)
		if pfSeen[key] {
			return fmt.Errorf("port forward: duplicate %s", key)
		}
		pfSeen[key] = true
		switch pf.Proto {
		case "tcp", "udp", "tcpudp":
		default:
			return fmt.Errorf("port forward %s: proto must be tcp/udp/tcpudp", pf.Name)
		}
		if !validPort(pf.WANPort) || !validPort(pf.LANPort) {
			return fmt.Errorf("port forward %s: invalid port", pf.Name)
		}
		if ip := net.ParseIP(pf.LANIP); ip == nil || ip.To4() == nil {
			return fmt.Errorf("port forward %s: lan_ip must be IPv4", pf.Name)
		}
	}
	for _, r := range cfg.FirewallRules {
		if !ruleNameRe.MatchString(r.Name) {
			return fmt.Errorf("firewall rule: invalid name %q", r.Name)
		}
		if r.Direction != "input" && r.Direction != "forward" {
			return fmt.Errorf("firewall rule %s: direction must be input/forward", r.Name)
		}
		if r.Action != "accept" && r.Action != "drop" {
			return fmt.Errorf("firewall rule %s: action must be accept/drop", r.Name)
		}
		switch r.Proto {
		case "", "tcp", "udp", "icmp":
		default:
			return fmt.Errorf("firewall rule %s: invalid proto %q", r.Name, r.Proto)
		}
		if r.SrcIP != "" {
			if _, _, err := net.ParseCIDR(r.SrcIP); err != nil && net.ParseIP(r.SrcIP) == nil {
				return fmt.Errorf("firewall rule %s: invalid src_ip %q", r.Name, r.SrcIP)
			}
		}
		if r.DstPort != 0 && !validPort(r.DstPort) {
			return fmt.Errorf("firewall rule %s: invalid dst_port", r.Name)
		}
		if r.DstPort != 0 && r.Proto != "tcp" && r.Proto != "udp" {
			return fmt.Errorf("firewall rule %s: dst_port requires tcp/udp", r.Name)
		}
	}
	for _, sr := range cfg.StaticRoutes {
		if _, _, err := net.ParseCIDR(sr.Destination); err != nil {
			return fmt.Errorf("static route: destination must be CIDR %q", sr.Destination)
		}
		if net.ParseIP(sr.Gateway) == nil {
			return fmt.Errorf("static route %s: invalid gateway %q", sr.Destination, sr.Gateway)
		}
		if sr.Interface != "" && !ifaceNameRe.MatchString(sr.Interface) {
			return fmt.Errorf("static route %s: invalid interface %q", sr.Destination, sr.Interface)
		}
	}
	if cfg.IPv6.Enabled {
		ip, ipnet, err := net.ParseCIDR(cfg.IPv6.LANPrefix)
		if err != nil || ip.To4() != nil {
			return fmt.Errorf("ipv6 lan_prefix must be IPv6 CIDR %q", cfg.IPv6.LANPrefix)
		}
		ones, _ := ipnet.Mask.Size()
		if ones != 64 {
			return fmt.Errorf("ipv6 lan_prefix must be /64")
		}
		if lanIface(cfg) == nil {
			return fmt.Errorf("ipv6 enabled but no LAN interface")
		}
	}
	vlanSeen := map[string]bool{}
	for _, v := range cfg.VLANs {
		if !ifaceNameRe.MatchString(v.Parent) {
			return fmt.Errorf("vlan: invalid parent %q", v.Parent)
		}
		if v.ID < 1 || v.ID > 4094 {
			return fmt.Errorf("vlan %s: id must be 1-4094", v.Parent)
		}
		key := fmt.Sprintf("%s.%d", v.Parent, v.ID)
		if vlanSeen[key] {
			return fmt.Errorf("vlan: duplicate %s", key)
		}
		vlanSeen[key] = true
		if v.Address != "" {
			if _, _, err := net.ParseCIDR(v.Address); err != nil {
				return fmt.Errorf("vlan %s: address must be CIDR", key)
			}
		}
	}
	bridgeSeen := map[string]bool{}
	for _, b := range cfg.Bridges {
		if !ifaceNameRe.MatchString(b.Name) || ifaceNames[b.Name] || bridgeSeen[b.Name] {
			return fmt.Errorf("bridge: invalid or duplicate name %q", b.Name)
		}
		bridgeSeen[b.Name] = true
		if len(b.Members) == 0 {
			return fmt.Errorf("bridge %s: no members", b.Name)
		}
		for _, m := range b.Members {
			if !ifaceNameRe.MatchString(m) {
				return fmt.Errorf("bridge %s: invalid member %q", b.Name, m)
			}
			if m == "lo" || ipc.IsDockerOwned(m) || ipc.IsWiFi(m) {
				return fmt.Errorf("bridge %s: member %s is not networkd-owned (kernel/Docker/NetworkManager)", b.Name, m)
			}
		}
		if b.Address != "" {
			if _, _, err := net.ParseCIDR(b.Address); err != nil {
				return fmt.Errorf("bridge %s: address must be CIDR", b.Name)
			}
		}
	}
	if cfg.Failover.Enabled {
		if wan2Iface(cfg) == nil {
			return fmt.Errorf("failover enabled but no wan2 interface")
		}
		if cfg.Failover.CheckTarget != "" && net.ParseIP(cfg.Failover.CheckTarget) == nil {
			return fmt.Errorf("failover check_target must be IP")
		}
	}
	return nil
}

func ipToUint32(ip net.IP) uint32 {
	ip = ip.To4()
	return uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
}

// persist 校验并持久化配置，写入前备份旧配置。网络下发见 apply.go。
func (s *configStore) persist(cfg ipc.Config) (string, error) {
	if err := validateConfig(cfg); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var backupPath string
	if old, err := os.ReadFile(s.configPath); err == nil {
		// 覆盖合法旧配置前，pre-1.0.2 退路必须先成立（08 §4）；
		// 旧文件已损坏/不兼容时不拦显式保存——原文进滚动备份，
		// 但自动迁移路径（load）从不覆盖它。
		if _, legacy, derr := decodeConfig(old); derr == nil && legacy {
			if err := s.ensurePre102Backup(old); err != nil {
				return "", fmt.Errorf("pre-1.0.2 backup before overwrite: %w", err)
			}
		}
		if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
			return "", err
		}
		name := "netd-" + s.now().Format("20060102-150405") + ".json.bak"
		backupPath = filepath.Join(s.backupDir, name)
		if err := os.WriteFile(backupPath, old, 0o600); err != nil {
			return "", err
		}
		// latest 指针，供 rollback 使用
		_ = os.WriteFile(filepath.Join(s.backupDir, "latest.json.bak"), old, 0o600)
	}
	// /etc/moyeos 为 0750 root:moyeos（见 docs/security-audit.md
	// 权限表）；MkdirAll 不改已存在目录，镜像/安装脚本负责显式 chmod。
	if err := os.MkdirAll(filepath.Dir(s.configPath), 0o750); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	tmp := s.configPath + ".tmp"
	// 配置含网络拓扑，0600（此前 0644，审计收紧）。
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, s.configPath); err != nil {
		return "", err
	}
	return backupPath, nil
}

// persistVerified 持久化后回读磁盘文件并与目标配置逐项比对
// （规范化 JSON 相等），返回备份路径与回读校验结果。
// 校验不一致视为保存失败，调用方必须如实报告，不得宣称已保存。
func (s *configStore) persistVerified(cfg ipc.Config) (string, bool, error) {
	backupPath, err := s.persist(cfg)
	if err != nil {
		return backupPath, false, err
	}
	data, err := os.ReadFile(s.configPath)
	if err != nil {
		return backupPath, false, fmt.Errorf("verify persisted config: %w", err)
	}
	var onDisk ipc.Config
	if err := json.Unmarshal(data, &onDisk); err != nil {
		return backupPath, false, fmt.Errorf("verify persisted config: parse: %w", err)
	}
	want, err := json.Marshal(cfg)
	if err != nil {
		return backupPath, false, err
	}
	got, err := json.Marshal(onDisk)
	if err != nil {
		return backupPath, false, err
	}
	if string(want) != string(got) {
		return backupPath, false, fmt.Errorf("verify persisted config: on-disk config differs from applied config")
	}
	return backupPath, true, nil
}

// loadLatestBackup 读取最近一次配置备份（不写文件、不改网络）。
func (s *configStore) loadLatestBackup() (ipc.Config, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	latest := filepath.Join(s.backupDir, "latest.json.bak")
	data, err := os.ReadFile(latest)
	if err != nil {
		// 退而求其次：找最新时间戳备份
		entries, _ := filepath.Glob(filepath.Join(s.backupDir, "netd-*.json.bak"))
		if len(entries) == 0 {
			return ipc.Config{}, "", fmt.Errorf("no backup available")
		}
		sort.Strings(entries)
		latest = entries[len(entries)-1]
		data, err = os.ReadFile(latest)
		if err != nil {
			return ipc.Config{}, "", err
		}
	}
	cfg, _, err := decodeConfig(data)
	if err != nil {
		return ipc.Config{}, "", fmt.Errorf("backup corrupt or incompatible: %w", err)
	}
	return cfg, latest, nil
}
