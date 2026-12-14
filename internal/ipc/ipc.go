// Package ipc 定义 panel 与 moyeos-netd 之间的受控 IPC 契约。
//
// 传输：Unix socket（/run/moyeos/netd.sock，属组 moyeos，0660），
// 每行一个 JSON 请求/响应。方法为白名单，禁止任意命令执行。
package ipc

import (
	"encoding/json"

	"moyeos/internal/store"
)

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
	// Phase 7
	MethodUpdateStatus  = "update_status"  // 缓存的 apt 可升级状态（不联网）
	MethodUpdateCheck   = "update_check"   // apt-get update + apt list --upgradable（固定 argv）
	MethodUpdateApply   = "update_apply"   // apt-get upgrade -y（固定 argv，非交互）
	MethodGetLogs       = "get_logs"       // journalctl 白名单单元尾部
	MethodExportBackup  = "export_backup"  // netd 配置 + 应用注册表（无密钥）
	MethodRestoreBackup = "restore_backup" // 校验→应用（失败回滚）→落盘备份旧配置→重装应用
	// 1.0.2 三种网络模式（docs/1.0.2/02、08）
	MethodPrepareDowngrade = "prepare_downgrade"      // 降级守卫：1.0.1 读不懂的配置先恢复旧配置（08 §4）
	MethodPreflightConfig  = "preflight_config"       // 只读预检：接口/ARP 冲突/网关（08 §5，固定 argv）
	MethodApplyGuarded     = "apply_config_guarded"   // 远程应用+180 秒确认窗口（08 §1）
	MethodConfirmApply     = "confirm_apply"          // 经新地址重连后确认保留
	MethodRollbackPending  = "rollback_pending_apply" // 立即回滚待确认应用
	// 应用商店（目录白名单 internal/store，固定 argv）
	MethodStoreCatalog   = "store_catalog"
	MethodStoreInstall   = "store_install"
	MethodStoreUninstall = "store_uninstall"
	MethodStoreUpgrade   = "store_upgrade"
)

// NetworkMutationMethods 会真重启 NM/networkd/dnsmasq/nft 并跑
// 健康检查（失败还要再整轮回滚），慢存储低成本盒子上一轮可以
// 几分钟。两端超时都必须按它放宽（阶段 3 Part B 真 VM 两次实证：
// 先 Panel 180 秒报 netd_unavailable 而 netd 随后成功下发；
// Panel 放宽后 netd 连接自己的 180 秒 deadline 又让响应写不
// 出去、客户端只见 EOF）。名单放契约层，防两端再漂移。
var NetworkMutationMethods = map[string]bool{
	MethodApplyConfig: true, MethodApplyGuarded: true,
	MethodRollbackConfig: true, MethodRollbackPending: true,
	MethodRestoreBackup: true, MethodPrepareDowngrade: true,
}

// LongRunningMethods 是执行时长可达数分钟的方法全集：网络变更
// （上）+ 商店安装/卸载/升级（apt/docker pull/二进制下载，慢网
// 络下远超 180 秒）+ 应用安装/卸载 + 系统更新。两端 deadline
// 都必须按它放宽：此前商店方法不在名单里，netd 连接 180 秒
// deadline 先到期，docker pull 成功、容器已起，响应却写不出去，
// Panel 只见 EOF、任务误报失败（VM 实测两次）。
var LongRunningMethods = func() map[string]bool {
	m := map[string]bool{
		MethodStoreInstall: true, MethodStoreUninstall: true,
		MethodStoreUpgrade: true,
		MethodInstallApp:   true, MethodUninstallApp: true,
		MethodUpdateApply: true,
	}
	for k := range NetworkMutationMethods {
		m[k] = true
	}
	return m
}()

var Allowlist = map[string]bool{
	MethodPing: true, MethodGetStatus: true, MethodGetInterfaces: true,
	MethodGetConfig: true, MethodValidateConfig: true,
	MethodApplyConfig: true, MethodRollbackConfig: true,
	MethodCompleteSetup: true,
	MethodListApps:      true, MethodInstallApp: true, MethodUninstallApp: true,
	MethodGetDevices: true, MethodGetFirewall: true, MethodDiagnose: true,
	MethodServiceControl: true,
	MethodWGList:         true, MethodWGCreate: true, MethodWGControl: true, MethodWGDelete: true,
	MethodUpdateStatus: true, MethodUpdateCheck: true, MethodUpdateApply: true,
	MethodGetLogs: true, MethodExportBackup: true, MethodRestoreBackup: true,
	MethodPrepareDowngrade: true, MethodPreflightConfig: true,
	MethodApplyGuarded: true, MethodConfirmApply: true, MethodRollbackPending: true,
	MethodStoreCatalog: true, MethodStoreInstall: true,
	MethodStoreUninstall: true, MethodStoreUpgrade: true,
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

// IPv6Config 是 LAN IPv6 基础（ULA 前缀 + systemd-networkd RA/SLAAC）。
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

// 网络工作模式（1.0.2，docs/1.0.2/02 §1）。"" = 1.0.1 旧配置或
// 未选择：有 WAN/LAN 路由角色推断 router，空/只有 local 是未初始化
// （不是 desktop——桌面模式必须用户显式选）。
const (
	ModeRouter  = "router"
	ModeBypass  = "bypass"
	ModeDesktop = "desktop"
)

// 旁路由 DNS 模式：moyeos = 本机纯 DNS dnsmasq；upstream = 主路由提供。
const (
	DNSModeMoyeOS   = "moyeos"
	DNSModeUpstream = "upstream"
)

// BypassConfig 是单网卡旁路由配置（02 §1）。刻意不复用 wan/lan 角色：
// 现有生成/健康检查/Docker/状态判定到处以 wan+lan 齐全为条件，把单口
// 同时塞成 WAN+LAN 会让已验收分支以没人测过的方式组合触发。
// DNS 上游复用 Config.DNS.Upstreams；旁路由不提供 DHCP（校验拒绝）。
type BypassConfig struct {
	Interface string `json:"interface"` // 唯一有线口，归 systemd-networkd
	Address   string `json:"address"`   // 静态 IPv4 CIDR，如 192.168.31.2/24
	Gateway   string `json:"gateway"`   // 主路由 IPv4，必须在同网段
	DNSMode   string `json:"dns_mode"`  // moyeos | upstream
}

// Config 是 netd 的统一配置模型。Phase 3 起 apply 真实下发 networkd/dnsmasq/nftables。
type Config struct {
	Version int `json:"version"`
	// Mode 仍在 Version=1 内只加可选字段（02 §1）：升 Version 会让
	// 旧 netd 整份拒绝新配置、升级/回退死结；未知 mode 值校验拒绝。
	// 降级安全不靠 Version，靠 prepare_downgrade 守卫（08 §4）。
	Mode          string            `json:"mode,omitempty"`
	Bypass        *BypassConfig     `json:"bypass,omitempty"`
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

// NetworkState 是“网络初始化”状态，与账号 setup_done 严格区分：
// 账号创建完成不代表路由已初始化。Initialized 仅当 netd 配置中
// 接口非空、WAN 与 LAN 均已分配、DHCP 已启用，且 networkd
// （WAN/LAN）、NetworkManager unmanaged、dnsmasq、nftables
// 生成文件均已落盘且与当前配置生成结果一致时才为 true。
// Reasons 为未初始化原因的稳定代码（已初始化时为空数组）。
type NetworkState struct {
	Initialized            bool     `json:"initialized"`
	InterfacesConfigured   bool     `json:"interfaces_configured"`
	WANAssigned            bool     `json:"wan_assigned"`
	LANAssigned            bool     `json:"lan_assigned"`
	DHCPEnabled            bool     `json:"dhcp_enabled"`
	NetworkdWANGenerated   bool     `json:"networkd_wan_generated"`
	NetworkdLANGenerated   bool     `json:"networkd_lan_generated"`
	NMUnmanagedGenerated   bool     `json:"nm_unmanaged_generated"`
	DNSMasqGenerated       bool     `json:"dnsmasq_generated"`
	NFTablesGenerated      bool     `json:"nftables_generated"`
	GeneratedFilesVerified bool     `json:"generated_files_verified"`
	Reasons                []string `json:"reasons"`
	// 1.0.2 模式字段（02 §7）：状态只看配置+落盘文件，连通性探针
	// 不进 initialized 定义（主路由重启一下不该报未初始化）。
	Mode                 string `json:"mode"` // router|bypass|desktop|""(未选)
	ManagementIP         string `json:"management_ip,omitempty"`
	Gateway              string `json:"gateway,omitempty"`
	BypassInterface      string `json:"bypass_interface,omitempty"`
	DNSMode              string `json:"dns_mode,omitempty"` // bypass: moyeos|upstream
	DNSService           string `json:"dns_service"`        // moyeos-dnsmasq|upstream-gateway|networkmanager|none
	NATConfigured        bool   `json:"nat_configured"`
	ForwardingConfigured bool   `json:"forwarding_configured"` // MoyeOS 下发了转发 sysctl（Docker 自己开的不算）
}

type Status struct {
	Version string `json:"version"`
	// SetupDone 仅表示账号初始化（系统密码已设），不表示网络已初始化。
	SetupDone          bool         `json:"setup_done"`
	AccountSetupDone   bool         `json:"account_setup_done"`
	NetworkInitialized bool         `json:"network_initialized"`
	Network            NetworkState `json:"network"`
	ConfigVersion      int          `json:"config_version"`
	UptimeSeconds      int64        `json:"uptime_seconds"`
	// PendingApply 非空 = 有一份远程应用在 180 秒确认窗口里（08 §1），
	// UI 经新地址重连后靠它拿到确认 id 与剩余秒数。
	PendingApply *PendingApplyInfo `json:"pending_apply,omitempty"`
	// ApplyInProgress：有 apply/rollback 正在 netd 里跑（applyMu 被占）。
	// 慢机器上 Panel 等待超时后，UI 靠它轮询到"做完了"再下结论，
	// 而不是把还在跑的应用误报失败（阶段 3 Part C 观察项）。
	ApplyInProgress bool `json:"apply_in_progress"`
}

type InterfaceState struct {
	Name string   `json:"name"`
	Up   bool     `json:"up"`
	MAC  string   `json:"mac"`
	IPs  []string `json:"ips"`
	Role Role     `json:"role"` // 来自配置，未配置为 unused
	// Owner 是该接口的管理者：systemd-networkd | NetworkManager |
	// Docker | kernel（lo）。见 docs/network-ownership.md。
	Owner string `json:"owner"`
}

type ApplyResult struct {
	BackupPath string `json:"backup_path,omitempty"`
	// AppliedToNetwork 表示生成文件已下发且健康检查通过；
	// ConfigPersisted/PersistVerified 表示配置已落盘并回读校验一致；
	// NetworkInitialized 表示应用后网络初始化定义全部满足。
	// 三者任一为 false 都不得宣称“路由已初始化”。
	AppliedToNetwork   bool              `json:"applied_to_network"`
	ConfigPersisted    bool              `json:"config_persisted"`
	PersistVerified    bool              `json:"persist_verified"`
	NetworkInitialized bool              `json:"network_initialized"`
	Network            NetworkState      `json:"network"`
	RolledBack         bool              `json:"rolled_back,omitempty"`
	Health             string            `json:"health,omitempty"`
	Note               string            `json:"note"`
	Pending            *PendingApplyInfo `json:"pending_apply,omitempty"` // guarded 应用的确认窗口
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

// ---- Phase 7 方法参数/结果 ----

// UpgradablePackage 是一条 apt 可升级包记录。
type UpgradablePackage struct {
	Name      string `json:"name"`
	Candidate string `json:"candidate"`
	Current   string `json:"current,omitempty"`
	Arch      string `json:"arch,omitempty"`
}

// UpdateStatus 是系统更新状态（真实 apt 数据，带检查时间与缓存标记）。
type UpdateStatus struct {
	Version        string              `json:"version"` // MoyeOS 版本
	CheckedAt      string              `json:"checked_at,omitempty"`
	Upgradable     int                 `json:"upgradable"`
	Packages       []UpgradablePackage `json:"packages"`
	RebootRequired bool                `json:"reboot_required"`
	Note           string              `json:"note,omitempty"`
}

// UpdateApplyResult 是 apt-get upgrade 的结果（输出只回尾部）。
type UpdateApplyResult struct {
	OK             bool   `json:"ok"`
	OutputTail     string `json:"output_tail"`
	RebootRequired bool   `json:"reboot_required"`
	Upgradable     int    `json:"upgradable"` // 应用后重新统计（-1=未统计）
}

type GetLogsParams struct {
	Unit  string `json:"unit"`
	Lines int    `json:"lines,omitempty"`
}

type GetLogsResult struct {
	Unit  string `json:"unit"`
	Lines int    `json:"lines"`
	Log   string `json:"log"`
}

// BackupApp 是备份中的应用注册表条目（仅清单，无程序文件、无密钥）。
type BackupApp struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Version      string `json:"version"`
	Preinstalled bool   `json:"preinstalled,omitempty"`
}

// Backup 是导出/导入的备份包。刻意不含管理员密码哈希、系统密码、
// WireGuard 私钥等任何密钥；恢复后应用从本机 bundle 重装。
type Backup struct {
	Format        string      `json:"format"` // 固定 "moyeos-backup"
	FormatVersion int         `json:"format_version"`
	ExportedAt    string      `json:"exported_at"`
	MoyeOSVersion string      `json:"moyeos_version"`
	Config        Config      `json:"config"`
	Apps          []BackupApp `json:"apps"`
}

type RestoreBackupResult struct {
	AppliedToNetwork   bool         `json:"applied_to_network"`
	ConfigPersisted    bool         `json:"config_persisted"`
	PersistVerified    bool         `json:"persist_verified"`
	NetworkInitialized bool         `json:"network_initialized"`
	Network            NetworkState `json:"network"`
	BackupPath         string       `json:"backup_path,omitempty"` // 恢复前旧配置备份（可 rollback）
	AppsInstalled      []string     `json:"apps_installed"`
	AppsSkipped        []string     `json:"apps_skipped"`
	Note               string       `json:"note"`
}

// ---- 1.0.2 降级守卫（08 §4）----

// PrepareDowngradeParams：Confirm=false 只查不改；true 才执行
// （剥 mode 或恢复 pre-1.0.2 备份并下发）。
type PrepareDowngradeParams struct {
	Confirm bool `json:"confirm,omitempty"`
}

type PrepareDowngradeResult struct {
	// Compatible101 表示（执行后）当前保存配置 1.0.1 能正确理解。
	Compatible101      bool   `json:"compatible_1_0_1"`
	CurrentMode        string `json:"current_mode"` // router|bypass|desktop|""(未选)
	Pre102BackupPath   string `json:"pre_1_0_2_backup_path,omitempty"`
	Pre102BackupExists bool   `json:"pre_1_0_2_backup_exists"`
	RestoredBackup     bool   `json:"restored_backup,omitempty"`
	ModeStripped       bool   `json:"mode_stripped,omitempty"`
	Note               string `json:"note"`
}

// ---- 1.0.2 预检与 180 秒确认窗口（08 §1/§5）----

type PreflightParams struct {
	Config Config `json:"config"`
}

// PreflightCheck 的 Status：ok | warning | unknown | error。
// unknown 是诚实的不确定（ARP 无应答且 ping 不通 ≠ 网关不存在），
// 只有 error 拦应用；warning/unknown 给用户在预览里看着决定。
type PreflightCheck struct {
	Name   string `json:"name"` // validation|interface|address_conflict|gateway|management_ip
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type PreflightResult struct {
	Mode                string           `json:"mode"`
	Checks              []PreflightCheck `json:"checks"`
	Blocking            bool             `json:"blocking"` // 有 error 级检查
	CurrentManagementIP string           `json:"current_management_ip,omitempty"`
	NewManagementIP     string           `json:"new_management_ip,omitempty"`
	ManagementIPChanges bool             `json:"management_ip_changes"`
}

// GuardedApplyParams 是远程应用：SecondConfirmation 必须为 true
// （UI 已明示旧/新地址与 180 秒后果并经用户二次确认），窗口时长
// 固定 180 秒由 netd 定，调用者不能改。
type GuardedApplyParams struct {
	Config             Config `json:"config"`
	SecondConfirmation bool   `json:"second_confirmation"`
}

type PendingApplyInfo struct {
	ID               string `json:"id"`
	Phase            string `json:"phase"` // applying | awaiting_confirm
	DeadlineUnix     int64  `json:"deadline_unix"`
	SecondsRemaining int64  `json:"seconds_remaining"`
	OldMode          string `json:"old_mode"`
	NewMode          string `json:"new_mode"`
	OldManagementIP  string `json:"old_management_ip,omitempty"`
	NewManagementIP  string `json:"new_management_ip,omitempty"`
	LastError        string `json:"last_error,omitempty"`
}

type ConfirmApplyParams struct {
	ID string `json:"id"`
}

// StoreParams 应用商店操作参数：目录 id；Entry 仅当条目来自
// panel 已验签的远程索引时由 panel 附带（前端无权提交，panel
// 只按 id 从已验签目录解析）。netd 执行前对 Entry 做严格
// schema 校验（store.ValidateRemoteEntry），命令仍由 netd 按
// 固定 argv 生成。Entry 为空时 netd 只认内置目录 id。
type StoreParams struct {
	ID    string             `json:"id"`
	Entry *store.RemoteEntry `json:"entry,omitempty"`
}

// StoreCatalogParams 目录查询参数：panel 已验签的远程条目
// （可为空=纯内置）。netd 逐条校验后与内置目录合并，并计算
// 每条的安装状态。
type StoreCatalogParams struct {
	Entries []store.RemoteEntry `json:"entries,omitempty"`
}
