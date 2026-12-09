// Package ipc 定义 panel 与 moyeos-netd 之间的受控 IPC 契约。
//
// 传输：Unix socket（/run/moyeos/netd.sock，属组 moyeos，0660），
// 每行一个 JSON 请求/响应。方法为白名单，禁止任意命令执行。
package ipc

import "encoding/json"

const DefaultSocketPath = "/run/moyeos/netd.sock"

// 白名单方法（Phase 1 + Phase 2/3）。
const (
	MethodPing           = "ping"
	MethodGetStatus      = "get_status"
	MethodGetInterfaces  = "get_interfaces"
	MethodGetConfig      = "get_config"
	MethodValidateConfig = "validate_config"
	MethodApplyConfig    = "apply_config"    // 校验→备份→生成→应用→健康检查→失败自动回滚
	MethodRollbackConfig = "rollback_config" // 恢复最近备份并重新应用
	MethodCompleteSetup  = "complete_setup"  // 首次初始化：设系统密码等，仅一次
	MethodListApps       = "list_apps"
	MethodInstallApp     = "install_app"   // 参数仅 bundle_id（限 /usr/share/moyeos/bundles）
	MethodUninstallApp   = "uninstall_app" // 参数 id + purge
)

var Allowlist = map[string]bool{
	MethodPing: true, MethodGetStatus: true, MethodGetInterfaces: true,
	MethodGetConfig: true, MethodValidateConfig: true,
	MethodApplyConfig: true, MethodRollbackConfig: true,
	MethodCompleteSetup: true,
	MethodListApps:      true, MethodInstallApp: true, MethodUninstallApp: true,
}

type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ---- 配置模型 ----

type Role string

const (
	RoleWAN    Role = "wan"
	RoleLAN    Role = "lan"
	RoleLocal  Role = "local" // 仅本机连接（如 Wi-Fi 上行给桌面用）
	RoleUnused Role = "unused"
)

type IPv4Config struct {
	Mode    string   `json:"mode"` // dhcp | static | pppoe | none
	Address string   `json:"address,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

type InterfaceConfig struct {
	Name string     `json:"name"`
	Role Role       `json:"role"`
	IPv4 IPv4Config `json:"ipv4"`
}

type DHCPConfig struct {
	Enabled      bool   `json:"enabled"`
	PoolStart    string `json:"pool_start,omitempty"`
	PoolEnd      string `json:"pool_end,omitempty"`
	LeaseSeconds int    `json:"lease_seconds,omitempty"`
}

type DNSConfig struct {
	Upstreams []string `json:"upstreams,omitempty"`
}

// Config 是 netd 的统一配置模型。Phase 3 起 apply 真实下发 networkd/dnsmasq/nftables。
type Config struct {
	Version    int               `json:"version"`
	Interfaces []InterfaceConfig `json:"interfaces"`
	DHCP       DHCPConfig        `json:"dhcp"`
	DNS        DNSConfig         `json:"dns"`
	NAT        bool              `json:"nat_enabled"`
	Firewall   bool              `json:"firewall_enabled"`
}

func DefaultConfig() Config {
	return Config{
		Version:    1,
		Interfaces: []InterfaceConfig{},
		DHCP:       DHCPConfig{Enabled: false, LeaseSeconds: 86400},
		DNS:        DNSConfig{Upstreams: []string{}},
		NAT:        true,
		Firewall:   true,
	}
}

// ---- 方法参数/结果 ----

type Status struct {
	Version       string `json:"version"`
	SetupDone     bool   `json:"setup_done"`
	ConfigVersion int    `json:"config_version"`
	UptimeSeconds int64  `json:"uptime_seconds"`
}

type InterfaceState struct {
	Name string   `json:"name"`
	Up   bool     `json:"up"`
	MAC  string   `json:"mac"`
	IPs  []string `json:"ips"`
	Role Role     `json:"role"` // 来自配置，未配置为 unused
}

type ApplyResult struct {
	BackupPath       string `json:"backup_path,omitempty"`
	AppliedToNetwork bool   `json:"applied_to_network"`
	RolledBack       bool   `json:"rolled_back,omitempty"`
	Health           string `json:"health,omitempty"`
	Note             string `json:"note"`
}

type InstallAppParams struct {
	BundleID string `json:"bundle_id"`
}

type UninstallAppParams struct {
	ID    string `json:"id"`
	Purge bool   `json:"purge,omitempty"`
}

type CompleteSetupParams struct {
	Password string `json:"password"`
}

type CompleteSetupResult struct {
	SystemPasswordSet bool `json:"system_password_set"`
	AutologinRemoved  bool `json:"autologin_removed"`
}
