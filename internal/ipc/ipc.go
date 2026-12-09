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
	// Phase 4/5
	MethodGetDevices     = "get_devices"     // DHCP 租约 + ARP/邻居表
	MethodGetFirewall    = "get_firewall"    // nft list table inet moyeos（固定 argv）
	MethodDiagnose       = "diagnose"        // ping|dns|traceroute，目标严格校验
	MethodServiceControl = "service_control" // 仅 moyeos-app-* 与白名单系统单元
	MethodWGList         = "wg_list"
	MethodWGCreate       = "wg_create"  // 生成密钥对并写 /etc/wireguard/<name>.conf
	MethodWGControl      = "wg_control" // up|down（wg-quick 固定 argv）
	MethodWGDelete       = "wg_delete"
)

var Allowlist = map[string]bool{
	MethodPing: true, MethodGetStatus: true, MethodGetInterfaces: true,
	MethodGetConfig: true, MethodValidateConfig: true,
	MethodApplyConfig: true, MethodRollbackConfig: true,
	MethodCompleteSetup: true,
	MethodListApps:      true, MethodInstallApp: true, MethodUninstallApp: true,
	MethodGetDevices: true, MethodGetFirewall: true, MethodDiagnose: true,
	MethodServiceControl: true,
	MethodWGList:         true, MethodWGCreate: true, MethodWGControl: true, MethodWGDelete: true,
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
	RoleWAN2   Role = "wan2" // 备用 WAN（多 WAN/故障切换，Phase 4 配置模型）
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

// PortForward 是 DNAT 端口转发规则（WAN 端口 -> LAN 主机端口）。
type PortForward struct {
	Name    string `json:"name"`
	Proto   string `json:"proto"` // tcp | udp | tcpudp
	WANPort int    `json:"wan_port"`
	LANIP   string `json:"lan_ip"`
	LANPort int    `json:"lan_port"`
	Enabled bool   `json:"enabled"`
}

// FirewallRule 是基础自定义防火墙规则（nftables input/forward 链）。
type FirewallRule struct {
	Name      string `json:"name"`
	Direction string `json:"direction"`        // input | forward
	Action    string `json:"action"`           // accept | drop
	Proto     string `json:"proto,omitempty"`  // tcp | udp | icmp | ""
	SrcIP     string `json:"src_ip,omitempty"` // IP 或 CIDR
	DstPort   int    `json:"dst_port,omitempty"`
	Enabled   bool   `json:"enabled"`
}

// StaticRoute 是静态路由（经 LAN/WAN 接口下发到 networkd [Route]）。
type StaticRoute struct {
	Destination string `json:"destination"` // CIDR
	Gateway     string `json:"gateway"`
	Interface   string `json:"interface,omitempty"` // 归属接口名，空=LAN
}

// IPv6Config 是 LAN IPv6 基础（ULA 前缀 + dnsmasq RA/DHCPv6）。
type IPv6Config struct {
	Enabled   bool   `json:"enabled"`
	LANPrefix string `json:"lan_prefix,omitempty"` // 如 fd00:50::/64，路由器取 ::1
	RAEnabled bool   `json:"ra_enabled"`
}

// VLANConfig 是 802.1Q VLAN 子接口（networkd .netdev + .network）。
type VLANConfig struct {
	Parent  string `json:"parent"`
	ID      int    `json:"id"`
	Address string `json:"address,omitempty"` // CIDR，可空
}

// BridgeConfig 是网桥（networkd .netdev + 成员口 .network）。
type BridgeConfig struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Address string   `json:"address,omitempty"` // CIDR，可空
}

// FailoverConfig 是多 WAN 故障切换配置模型（备用 WAN 高 RouteMetric）。
type FailoverConfig struct {
	Enabled     bool   `json:"enabled"`
	CheckTarget string `json:"check_target,omitempty"` // 健康探测目标 IP
}

// Config 是 netd 的统一配置模型。Phase 3 起 apply 真实下发 networkd/dnsmasq/nftables。
type Config struct {
	Version       int               `json:"version"`
	Interfaces    []InterfaceConfig `json:"interfaces"`
	DHCP          DHCPConfig        `json:"dhcp"`
	DNS           DNSConfig         `json:"dns"`
	NAT           bool              `json:"nat_enabled"`
	Firewall      bool              `json:"firewall_enabled"`
	PortForwards  []PortForward     `json:"port_forwards,omitempty"`
	FirewallRules []FirewallRule    `json:"firewall_rules,omitempty"`
	StaticRoutes  []StaticRoute     `json:"static_routes,omitempty"`
	IPv6          IPv6Config        `json:"ipv6"`
	VLANs         []VLANConfig      `json:"vlans,omitempty"`
	Bridges       []BridgeConfig    `json:"bridges,omitempty"`
	Failover      FailoverConfig    `json:"failover"`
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

// ---- Phase 4/5 方法参数/结果 ----

type Device struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Hostname string `json:"hostname,omitempty"`
	Source   string `json:"source"`            // dhcp-lease | arp
	Expires  int64  `json:"expires,omitempty"` // 租约到期 unix 秒
}

type DiagnoseParams struct {
	Kind   string `json:"kind"`   // ping | dns | traceroute
	Target string `json:"target"` // IP 或主机名，严格校验
}

type DiagnoseResult struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

type ServiceControlParams struct {
	Unit   string `json:"unit"`
	Action string `json:"action"` // start | stop | restart | status
}

type ServiceControlResult struct {
	Unit   string `json:"unit"`
	Active bool   `json:"active"`
	State  string `json:"state"`
}

type WGTunnel struct {
	Name       string `json:"name"`
	Address    string `json:"address,omitempty"`
	ListenPort int    `json:"listen_port,omitempty"`
	PublicKey  string `json:"public_key,omitempty"`
	Active     bool   `json:"active"`
	Show       string `json:"show,omitempty"`
}

type WGCreateParams struct {
	Name       string `json:"name"`
	Address    string `json:"address"` // CIDR，如 10.8.0.1/24
	ListenPort int    `json:"listen_port,omitempty"`
}

type WGControlParams struct {
	Name   string `json:"name"`
	Action string `json:"action"` // up | down
}
