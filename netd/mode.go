package main

// 1.0.2 三种网络模式：模式推断、校验分支、1.0.1 迁移与降级守卫。
// 设计 docs/1.0.2/02 §1、08 §4。主路由路径（router/旧配置）行为不变，
// 由 golden test 锁死；本文件只新增 bypass/desktop 的判定与拒绝。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"moyeos/internal/ipc"
)

// effectiveMode 返回配置的实际模式：显式 mode 优先；旧配置（mode="")
// 有 WAN/WAN2/LAN 路由角色推断 router（含部分初始化：只配了 WAN 或
// 只配了 LAN 也是 router 未完成，不发明缺失项）；空/只有 local/unused
// 返回 ""（未选择，绝不冒充 desktop——桌面必须用户显式选）。
func effectiveMode(cfg ipc.Config) string {
	if cfg.Mode != "" {
		return cfg.Mode
	}
	if wanIface(cfg) != nil || wan2Iface(cfg) != nil || lanIface(cfg) != nil {
		return ipc.ModeRouter
	}
	return ""
}

// managementIP 返回管理入口的静态 IPv4（router=LAN 地址，
// bypass=旁路由地址；desktop/未选为 ""，地址由 NM DHCP 决定、
// 配置里没有静态值）。180 秒确认窗口与预检用它报旧/新地址。
func managementIP(cfg ipc.Config) string {
	switch effectiveMode(cfg) {
	case ipc.ModeBypass:
		if cfg.Bypass != nil {
			if ip, _, err := net.ParseCIDR(cfg.Bypass.Address); err == nil {
				return ip.String()
			}
		}
	case ipc.ModeRouter:
		return lanIP(cfg)
	}
	return ""
}

// routerOnlyFeatures 列出 bypass/desktop 下不许悄悄忽略的主路由功能。
// 静默忽略比拒绝危险：用户以为端口转发还在，实际生成文件里没有。
func routerOnlyFeatures(cfg ipc.Config) []string {
	var out []string
	if len(cfg.PortForwards) > 0 {
		out = append(out, "port_forwards")
	}
	if len(cfg.FirewallRules) > 0 {
		out = append(out, "firewall_rules")
	}
	if len(cfg.StaticRoutes) > 0 {
		out = append(out, "static_routes")
	}
	if len(cfg.VLANs) > 0 {
		out = append(out, "vlans")
	}
	if len(cfg.Bridges) > 0 {
		out = append(out, "bridges")
	}
	if cfg.IPv6.Enabled {
		out = append(out, "ipv6_router")
	}
	if cfg.Failover.Enabled {
		out = append(out, "failover")
	}
	return out
}

func hasRoutingRole(cfg ipc.Config) bool {
	return wanIface(cfg) != nil || wan2Iface(cfg) != nil || lanIface(cfg) != nil
}

// validateMode 是模式校验分支（validateConfig 调用，接口/Phase4
// 通用校验照常再跑一遍）。
func validateMode(cfg ipc.Config) error {
	switch cfg.Mode {
	case "", ipc.ModeRouter:
		if cfg.Bypass != nil {
			return fmt.Errorf("bypass config present but mode is %q (ambiguous, refused)", cfg.Mode)
		}
		return nil
	case ipc.ModeDesktop:
		if cfg.Bypass != nil {
			return fmt.Errorf("desktop mode must not carry bypass config")
		}
		if cfg.DHCP.Enabled {
			return fmt.Errorf("desktop mode must not enable DHCP server")
		}
		if hasRoutingRole(cfg) {
			return fmt.Errorf("desktop mode must not assign WAN/WAN2/LAN routing interfaces")
		}
		if f := routerOnlyFeatures(cfg); len(f) > 0 {
			return fmt.Errorf("desktop mode does not support %v (refused instead of silently ignoring)", f)
		}
		// NAT/Firewall 布尔保留为用户偏好（DefaultConfig 默认 true），
		// 桌面模式不生成任何转发/NAT/防火墙文件，状态按模式报告。
		return nil
	case ipc.ModeBypass:
		return validateBypass(cfg)
	default:
		return fmt.Errorf("unknown network mode %q", cfg.Mode)
	}
}

func validateBypass(cfg ipc.Config) error {
	b := cfg.Bypass
	if b == nil {
		return fmt.Errorf("bypass mode requires bypass config")
	}
	if cfg.DHCP.Enabled {
		// 02 §3 定案：1.0.2 旁路由不提供 DHCP（不只是默认关），
		// 更不自动修改主路由 DHCP；客户端手动指定网关。
		return fmt.Errorf("bypass mode does not provide DHCP in 1.0.2 (main router keeps DHCP, clients set gateway manually)")
	}
	if hasRoutingRole(cfg) {
		return fmt.Errorf("bypass mode must not also assign WAN/WAN2/LAN roles (single interface lives in bypass.interface)")
	}
	if f := routerOnlyFeatures(cfg); len(f) > 0 {
		return fmt.Errorf("bypass mode does not support %v in 1.0.2 (refused instead of silently ignoring)", f)
	}
	if !cfg.NAT || !cfg.Firewall {
		// 旁路由定义就是转发+NAT+防火墙：不 NAT 回程非对称必坏
		// （02 §3），不提供"关掉然后坏掉"的选项。
		return fmt.Errorf("bypass mode requires NAT and firewall (without NAT return traffic bypasses MoyeOS and clients drop it)")
	}
	if !ifaceNameRe.MatchString(b.Interface) {
		return fmt.Errorf("bypass: invalid interface name %q", b.Interface)
	}
	if b.Interface == "lo" || ipc.IsDockerOwned(b.Interface) || ipc.IsWiFi(b.Interface) {
		return fmt.Errorf("bypass: interface %s is not networkd-owned (kernel/Docker/NetworkManager Wi-Fi)", b.Interface)
	}
	ip, ipnet, err := net.ParseCIDR(b.Address)
	if err != nil || ip.To4() == nil {
		return fmt.Errorf("bypass: address must be IPv4 CIDR %q", b.Address)
	}
	ones, _ := ipnet.Mask.Size()
	if ones > 30 {
		return fmt.Errorf("bypass: address prefix /%d leaves no room for a gateway (need /30 or larger subnet)", ones)
	}
	if isNetworkOrBroadcast(ip, ipnet) {
		return fmt.Errorf("bypass: address %s is the network or broadcast address", ip)
	}
	gw := net.ParseIP(b.Gateway)
	if gw == nil || gw.To4() == nil {
		return fmt.Errorf("bypass: gateway must be IPv4 %q", b.Gateway)
	}
	if !ipnet.Contains(gw) {
		return fmt.Errorf("bypass: gateway %s is outside interface subnet %s", gw, ipnet)
	}
	if gw.Equal(ip) {
		return fmt.Errorf("bypass: gateway must not be the MoyeOS address itself")
	}
	if isNetworkOrBroadcast(gw, ipnet) {
		return fmt.Errorf("bypass: gateway %s is the network or broadcast address", gw)
	}
	switch b.DNSMode {
	case ipc.DNSModeMoyeOS:
		if len(cfg.DNS.Upstreams) == 0 {
			return fmt.Errorf("bypass: dns_mode=moyeos requires DNS upstreams")
		}
	case ipc.DNSModeUpstream:
		// 上游列表可保留（切回 moyeos 时还在），本机解析指主路由。
	default:
		return fmt.Errorf("bypass: dns_mode must be moyeos or upstream, got %q", b.DNSMode)
	}
	return nil
}

func isNetworkOrBroadcast(ip net.IP, ipnet *net.IPNet) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	network := ipnet.IP.To4()
	if ip4.Equal(network) {
		return true
	}
	broadcast := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		broadcast[i] = network[i] | ^ipnet.Mask[i]
	}
	return ip4.Equal(broadcast)
}

// ---- 迁移（08 §4：能解析的 JSON ≠ 兼容）----

// decodeConfig 严格解码一份保存的配置：未知字段拒绝（未来版本的
// 字段不许被静默吞掉后按残缺配置下发）、Version/整份校验通过才算
// 兼容。旧配置（无 mode）推断模式：router 写进内存副本，未选保持 ""。
// 返回 legacy=true 表示文件里没有显式 mode。失败绝不写任何文件——
// 调用方（load）如实报 config_load_failed，原文件原样留着。
func decodeConfig(data []byte) (cfg ipc.Config, legacy bool, err error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return ipc.Config{}, false, fmt.Errorf("parse config: %w", err)
	}
	_, hasMode := keys["mode"]
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return ipc.Config{}, false, fmt.Errorf("config incompatible (parseable JSON is not enough): %w", err)
	}
	if err := validateConfig(cfg); err != nil {
		return ipc.Config{}, false, fmt.Errorf("config incompatible: %w", err)
	}
	legacy = !hasMode || cfg.Mode == ""
	if legacy && effectiveMode(cfg) == ipc.ModeRouter {
		cfg.Mode = ipc.ModeRouter // 只改内存副本；显式 mode 下次保存才落盘
	}
	return cfg, legacy, nil
}

const pre102BackupName = "pre-1.0.2.json.bak"

// ensurePre102Backup 只写一次地保存 1.0.2 首次遇到的合法旧配置原文，
// 这是降级的退路（08 §4）。已有备份永不覆盖——它必须永远是
// "1.0.2 动过手之前"的那一份。
func (s *configStore) ensurePre102Backup(original []byte) error {
	dst := filepath.Join(s.backupDir, pre102BackupName)
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
		return err
	}
	// O_EXCL：并发/重复调用也只写第一次。
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(original)
	return err
}

func (s *configStore) pre102BackupPath() string {
	return filepath.Join(s.backupDir, pre102BackupName)
}

// compatible101 判断配置能否被 1.0.1 正确理解：router/旧形态可以
// （mode 字段 1.0.1 忽略、语义不变）；bypass/desktop 不行——1.0.1
// 会忽略 mode/bypass 把旁路由看成空配置，直接降级等于网络失联。
// 未选模式的空配置 1.0.1 本来就懂。
func compatible101(cfg ipc.Config) bool {
	switch effectiveMode(cfg) {
	case ipc.ModeBypass, ipc.ModeDesktop:
		return false
	}
	return cfg.Bypass == nil
}

// prepareDowngrade 是降级守卫（08 §4）。Confirm=false 只报告；
// Confirm=true 时：可懂 → 剥掉 mode 落盘（网络文件不变，不重新下发）；
// 不可懂 → 必须先经正常应用管线恢复 pre-1.0.2 备份，没有可用备份
// 明确拒绝，绝不"先降级再说"。
func (s *server) prepareDowngrade(p ipc.PrepareDowngradeParams) ipc.Response {
	cfg, err := s.store.load()
	if err != nil {
		return errResp("config_load_failed", err.Error())
	}
	res := ipc.PrepareDowngradeResult{
		CurrentMode:      effectiveMode(cfg),
		Pre102BackupPath: s.store.pre102BackupPath(),
	}
	backupData, berr := os.ReadFile(s.store.pre102BackupPath())
	res.Pre102BackupExists = berr == nil
	if compatible101(cfg) {
		res.Compatible101 = true
		res.Note = "current config is understood by 1.0.1 (router/legacy shape)"
		if p.Confirm && cfg.Mode != "" {
			cfg.Mode = ""
			if _, _, err := s.store.persistVerified(cfg); err != nil {
				return errResp("downgrade_prepare_failed", err.Error())
			}
			res.ModeStripped = true
			res.Note = "mode field stripped; saved config is now plain 1.0.1 shape (network files unchanged)"
		}
		return okResp(res)
	}
	res.Note = fmt.Sprintf("current mode %q is NOT understood by 1.0.1; do not downgrade directly", res.CurrentMode)
	if !p.Confirm {
		return okResp(res)
	}
	if !res.Pre102BackupExists {
		return errResp("downgrade_blocked", res.Note+
			"; no pre-1.0.2 backup exists, first configure a router-mode or empty config that 1.0.1 understands")
	}
	old, _, err := decodeConfig(backupData)
	if err != nil {
		return errResp("downgrade_blocked", "pre-1.0.2 backup is not usable: "+err.Error())
	}
	if !compatible101(old) {
		return errResp("downgrade_blocked", "pre-1.0.2 backup is itself not 1.0.1-compatible; refused")
	}
	old.Mode = "" // 落盘为纯 1.0.1 形态
	if _, err := s.applier.applyNetwork(old); err != nil {
		return errResp("downgrade_prepare_failed", "restoring pre-1.0.2 config failed (rolled back): "+err.Error())
	}
	if _, _, err := s.store.persistVerified(old); err != nil {
		return errResp("persist_failed_after_apply", err.Error())
	}
	res.Compatible101 = true
	res.RestoredBackup = true
	res.CurrentMode = effectiveMode(old)
	res.Note = "pre-1.0.2 config restored and applied; safe to downgrade now"
	return okResp(res)
}
