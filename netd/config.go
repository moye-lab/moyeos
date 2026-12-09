package main

// netd 配置存储：校验、备份、应用（仅持久化）、回滚。
// Phase 1 不修改任何真实网络配置。

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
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
	var cfg ipc.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ipc.Config{}, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

func validateConfig(cfg ipc.Config) error {
	if cfg.Version != 1 {
		return fmt.Errorf("unsupported config version %d", cfg.Version)
	}
	seen := map[string]bool{}
	wanCount, lanCount := 0, 0
	for _, iface := range cfg.Interfaces {
		if iface.Name == "" || strings.ContainsAny(iface.Name, " \t/") {
			return fmt.Errorf("invalid interface name %q", iface.Name)
		}
		if seen[iface.Name] {
			return fmt.Errorf("duplicate interface %q", iface.Name)
		}
		seen[iface.Name] = true
		switch iface.Role {
		case ipc.RoleWAN:
			wanCount++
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
	if wanCount > 1 {
		return fmt.Errorf("only one WAN interface supported in this phase")
	}
	if lanCount > 1 {
		return fmt.Errorf("only one LAN interface supported in this phase")
	}
	if lan := lanIface(cfg); lan != nil && lan.IPv4.Mode != "static" {
		return fmt.Errorf("LAN interface %s must use static IPv4", lan.Name)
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
	if err := os.MkdirAll(filepath.Dir(s.configPath), 0o755); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	tmp := s.configPath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, s.configPath); err != nil {
		return "", err
	}
	return backupPath, nil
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
	var cfg ipc.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ipc.Config{}, "", fmt.Errorf("backup corrupt: %w", err)
	}
	if err := validateConfig(cfg); err != nil {
		return ipc.Config{}, "", fmt.Errorf("backup invalid: %w", err)
	}
	return cfg, latest, nil
}
