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
	if cfg.DHCP.Enabled {
		if lanCount == 0 {
			return fmt.Errorf("dhcp enabled but no LAN interface")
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
	}
	for _, u := range cfg.DNS.Upstreams {
		if net.ParseIP(u) == nil {
			return fmt.Errorf("invalid dns upstream %q", u)
		}
	}
	return nil
}

func ipToUint32(ip net.IP) uint32 {
	ip = ip.To4()
	return uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
}

// apply 校验并持久化配置，写入前备份旧配置。不触碰真实网络。
func (s *configStore) apply(cfg ipc.Config) (ipc.ApplyResult, error) {
	if err := validateConfig(cfg); err != nil {
		return ipc.ApplyResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var backupPath string
	if old, err := os.ReadFile(s.configPath); err == nil {
		if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
			return ipc.ApplyResult{}, err
		}
		name := "netd-" + s.now().Format("20060102-150405") + ".json.bak"
		backupPath = filepath.Join(s.backupDir, name)
		if err := os.WriteFile(backupPath, old, 0o600); err != nil {
			return ipc.ApplyResult{}, err
		}
		// latest 指针，供 rollback 使用
		_ = os.WriteFile(filepath.Join(s.backupDir, "latest.json.bak"), old, 0o600)
	}
	if err := os.MkdirAll(filepath.Dir(s.configPath), 0o755); err != nil {
		return ipc.ApplyResult{}, err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return ipc.ApplyResult{}, err
	}
	tmp := s.configPath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return ipc.ApplyResult{}, err
	}
	if err := os.Rename(tmp, s.configPath); err != nil {
		return ipc.ApplyResult{}, err
	}
	return ipc.ApplyResult{
		BackupPath:       backupPath,
		AppliedToNetwork: false,
		Note:             "Phase 1: config persisted and backed up only; no network changes applied",
	}, nil
}

// rollback 恢复最近一次备份到配置文件。不触碰真实网络。
func (s *configStore) rollback() (ipc.ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	latest := filepath.Join(s.backupDir, "latest.json.bak")
	data, err := os.ReadFile(latest)
	if err != nil {
		// 退而求其次：找最新时间戳备份
		entries, _ := filepath.Glob(filepath.Join(s.backupDir, "netd-*.json.bak"))
		if len(entries) == 0 {
			return ipc.ApplyResult{}, fmt.Errorf("no backup available")
		}
		sort.Strings(entries)
		latest = entries[len(entries)-1]
		data, err = os.ReadFile(latest)
		if err != nil {
			return ipc.ApplyResult{}, err
		}
	}
	var cfg ipc.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ipc.ApplyResult{}, fmt.Errorf("backup corrupt: %w", err)
	}
	if err := validateConfig(cfg); err != nil {
		return ipc.ApplyResult{}, fmt.Errorf("backup invalid: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.configPath), 0o755); err != nil {
		return ipc.ApplyResult{}, err
	}
	tmp := s.configPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return ipc.ApplyResult{}, err
	}
	if err := os.Rename(tmp, s.configPath); err != nil {
		return ipc.ApplyResult{}, err
	}
	return ipc.ApplyResult{
		BackupPath:       latest,
		AppliedToNetwork: false,
		Note:             "Phase 1: config file restored from backup; no network changes applied",
	}, nil
}
