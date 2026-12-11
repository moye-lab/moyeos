package main

// 1.0.2 步骤 6：三种网络模式的 Panel HTTP 接线（docs/1.0.2/08 §1/§5、
// 02 §7-8）。netd 提供 preflight / guarded apply / 180 秒确认窗口 /
// 降级守卫；Panel 的义务是按请求来源决定走哪条路：
//
//   - 远程（LAN/隧道，非本机桌面）且应用可能改变可达性 → 必须走
//     apply_config_guarded + 二次确认，普通 apply 直接拒绝
//     （guarded_apply_required）。本机健康检查全绿不等于远程可达，
//     唯一证据是用户经新地址重连点确认（08 §1）。
//   - 本机桌面（回环且无代理转发头，Tauri Center 即此路）可走普通
//     apply——屏幕还在，锁不死。也可以主动走 guarded。
//
// 所有新接口与旧接口同一道门：requireAuth + hostOriginCheck
// （来源 LAN/回环、Host 白名单、Origin 白名单）。

import (
	"errors"
	"net"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"moyeos/internal/ipc"
)

// ---- 请求来源判定 ----

// isRemoteRequest 判断请求是否来自本机之外。回环本身不够：
// Cloudflare Tunnel / 反代把远程请求从 127.0.0.1 送进来，但会带
// 转发头（Cf-Connecting-Ip / X-Forwarded-For 等）——带任何转发头
// 一律按远程处理（宁可多走一次确认窗口，不把隧道用户锁在门外）。
// Tauri Center 与本机浏览器是裸回环、无转发头，按本机处理。
func isRemoteRequest(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "Cf-Connecting-Ip", "X-Real-Ip", "Forwarded"} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return true
		}
	}
	return !isLoopbackRequest(r)
}

// effectiveModeOf 与 netd effectiveMode 同口径（面板只用来判定
// 可达性影响，权威判定仍在 netd）：显式 mode 优先；旧配置有
// WAN/WAN2/LAN 角色推断 router；空/只有 local 是未选择。
func effectiveModeOf(cfg ipc.Config) string {
	if cfg.Mode != "" {
		return cfg.Mode
	}
	for _, i := range cfg.Interfaces {
		if i.Role == ipc.RoleWAN || i.Role == ipc.RoleWAN2 || i.Role == ipc.RoleLAN {
			return ipc.ModeRouter
		}
	}
	return ""
}

// reachabilityView 是配置里"动了就可能让远程管理入口失联"的部分：
// 模式、旁路由口/地址/网关/DNS 模式、路由接口与地址、VLAN/网桥、
// NAT/防火墙总开关、IPv6 路由、故障切换。DHCP 地址池、DNS 上游、
// 端口转发、自定义防火墙规则不在内（静态路由在内：一条错路由就能把回程带走）——改它们不动管理
// 地址与默认路由（自定义规则若把管理口挡住，健康检查与回滚仍在，
// 且 input 基础放行在生成文件里优先；如实记为取舍，见 stage2 日志）。
func reachabilityView(cfg ipc.Config) any {
	ifaces := append([]ipc.InterfaceConfig(nil), cfg.Interfaces...)
	for i := range ifaces {
		if len(ifaces[i].IPv4.DNS) == 0 {
			ifaces[i].IPv4.DNS = nil
		}
	}
	sort.Slice(ifaces, func(i, j int) bool {
		if ifaces[i].Name != ifaces[j].Name {
			return ifaces[i].Name < ifaces[j].Name
		}
		return ifaces[i].Role < ifaces[j].Role
	})
	// 空切片与 nil、未启用功能的残留参数不算可达性变化——否则
	// 远程改个端口转发也会被误拦进确认窗口（前端整份回传配置）。
	routes := cfg.StaticRoutes
	if len(routes) == 0 {
		routes = nil
	}
	vlans, bridges := cfg.VLANs, cfg.Bridges
	if len(vlans) == 0 {
		vlans = nil
	}
	if len(bridges) == 0 {
		bridges = nil
	}
	v6, fo := cfg.IPv6, cfg.Failover
	if !v6.Enabled {
		v6 = ipc.IPv6Config{}
	}
	if !fo.Enabled {
		fo = ipc.FailoverConfig{}
	}
	return struct {
		Mode        string
		Bypass      *ipc.BypassConfig
		Ifaces      []ipc.InterfaceConfig
		DHCPEnabled bool
		NAT         bool
		Firewall    bool
		IPv6        ipc.IPv6Config
		VLANs       []ipc.VLANConfig
		Bridges     []ipc.BridgeConfig
		Failover    ipc.FailoverConfig
		Routes      []ipc.StaticRoute
	}{
		Mode: effectiveModeOf(cfg), Bypass: cfg.Bypass, Ifaces: ifaces,
		DHCPEnabled: cfg.DHCP.Enabled,
		NAT:         cfg.NAT, Firewall: cfg.Firewall, IPv6: v6,
		VLANs: vlans, Bridges: bridges, Failover: fo, Routes: routes,
	}
}

// mayAffectReachability：新旧配置的可达性部分有任何不同即为 true。
// 管理 IP 变化只是下限——同 IP 换网关/换模式/换口同样可能失联
// （08 §1 触发口径），所以整份比对，不只比 IP。
func mayAffectReachability(old, newCfg ipc.Config) bool {
	return !reflect.DeepEqual(reachabilityView(old), reachabilityView(newCfg))
}

// guardedRequired 是 Panel 的路由决定（步骤 6 义务，单测钉死）：
// 远程 + 可能改变可达性 → 必须 guarded；其余可普通 apply。
func guardedRequired(r *http.Request, old, newCfg ipc.Config) bool {
	return isRemoteRequest(r) && mayAffectReachability(old, newCfg)
}

// ---- netd 错误透传（保留错误码，前端按码给人话）----

func writeNetdError(w http.ResponseWriter, err error) {
	var ne *netdError
	if errors.As(err, &ne) {
		status := http.StatusBadRequest
		switch ne.code {
		case "pending_confirmation", "pending_id_mismatch":
			status = http.StatusConflict
		case "still_running":
			status = http.StatusGatewayTimeout
		}
		writeError(w, status, ne.code, ne.message)
		return
	}
	writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
}

func (s *server) currentConfig() (ipc.Config, error) {
	var cfg ipc.Config
	err := s.netd.call(ipc.MethodGetConfig, nil, &cfg)
	return cfg, err
}

// ---- 新接口 ----

// networkPreflightHandler 只读预检 + Panel 的路由决定一起回：
// 前端预览页据 remote/guarded_required 决定要不要二次确认与
// 180 秒说明，不自己猜来源。checks 原样透传（unknown/warning
// 不许在任何一层被翻成"不存在/空闲"，08 §5）。
func (s *server) networkPreflightHandler(w http.ResponseWriter, r *http.Request) {
	var req ipc.PreflightParams
	if !decodeJSON(w, r, &req) {
		return
	}
	old, err := s.currentConfig()
	if err != nil {
		writeNetdError(w, err)
		return
	}
	var res ipc.PreflightResult
	if err := s.netd.call(ipc.MethodPreflightConfig, req, &res); err != nil {
		writeNetdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preflight":        res,
		"remote":           isRemoteRequest(r),
		"guarded_required": guardedRequired(r, old, req.Config),
		"current_mode":     effectiveModeOf(old),
	})
}

// networkApplyGuardedHandler 远程应用 + 180 秒确认窗口。
// second_confirmation 在 Panel 先拦一道（netd 还会再强制），
// 免得前端漏传时错误信息绕远路。
func (s *server) networkApplyGuardedHandler(w http.ResponseWriter, r *http.Request) {
	var req ipc.GuardedApplyParams
	if !decodeJSON(w, r, &req) {
		return
	}
	if !req.SecondConfirmation {
		writeError(w, http.StatusBadRequest, "second_confirmation_required",
			"远程应用网络配置必须二次确认（已明示旧/新管理地址与 180 秒自动恢复后果）")
		return
	}
	var res ipc.ApplyResult
	if err := s.netd.call(ipc.MethodApplyGuarded, req, &res); err != nil {
		writeNetdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) networkPendingConfirmHandler(w http.ResponseWriter, r *http.Request) {
	s.pendingAction(w, r, ipc.MethodConfirmApply)
}

func (s *server) networkPendingRollbackHandler(w http.ResponseWriter, r *http.Request) {
	s.pendingAction(w, r, ipc.MethodRollbackPending)
}

func (s *server) pendingAction(w http.ResponseWriter, r *http.Request, method string) {
	var req ipc.ConfirmApplyParams
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeError(w, http.StatusBadRequest, "pending_id_required", "缺少待确认应用的 id")
		return
	}
	var res ipc.ApplyResult
	if err := s.netd.call(method, req, &res); err != nil {
		writeNetdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// networkPrepareDowngradeHandler 降级守卫（08 §4）：confirm=false
// 只查不改；true 才剥 mode 或恢复 pre-1.0.2 备份并下发。
// confirm 且当前是 bypass/desktop 时会恢复 pre-1.0.2 备份整份
// 换网络——远程执行等于绕过确认窗口，只许本机（router 剥 mode
// 不动网络，远程可做）。
func (s *server) networkPrepareDowngradeHandler(w http.ResponseWriter, r *http.Request) {
	var req ipc.PrepareDowngradeParams
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Confirm && isRemoteRequest(r) {
		old, err := s.currentConfig()
		if err != nil {
			writeNetdError(w, err)
			return
		}
		if m := effectiveModeOf(old); m == ipc.ModeBypass || m == ipc.ModeDesktop {
			writeError(w, http.StatusConflict, "guarded_apply_required",
				"当前是"+m+"模式，降级准备会恢复 1.0.1 的旧网络配置、可能改变管理地址：请在本机桌面执行")
			return
		}
	}
	var res ipc.PrepareDowngradeResult
	if err := s.netd.call(ipc.MethodPrepareDowngrade, req, &res); err != nil {
		writeNetdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"downgrade": res,
		"remote":    isRemoteRequest(r),
	})
}

// ---- 只读检测（向导预填；Panel 不执行命令，只读 /proc 与 /etc）----

type detectedInterface struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"` // wired | wifi
	Up      bool     `json:"up"`
	MAC     string   `json:"mac"`
	IPv4    []string `json:"ipv4"` // 当前 CIDR 列表（DHCP 拿到的也算，如实标注来源未知）
	Gateway string   `json:"gateway,omitempty"`
}

type detectedNetwork struct {
	Interfaces      []detectedInterface `json:"interfaces"`
	WiredCount      int                 `json:"wired_count"`
	WiFiCount       int                 `json:"wifi_count"`
	DefaultGateway  string              `json:"default_gateway,omitempty"`
	DefaultIface    string              `json:"default_interface,omitempty"`
	DNSServers      []string            `json:"dns_servers"`
	RecommendedMode string              `json:"recommended_mode"`
	Remote          bool                `json:"remote"`
	Note            string              `json:"note"`
}

// parseProcNetRoute 解析 /proc/net/route 的默认路由（Destination
// 00000000 且 Gateway 非零），返回 接口 -> 网关 IPv4。地址是
// 小端十六进制。同一接口多条默认路由取 Metric 最小。
func parseProcNetRoute(content string) map[string]string {
	type best struct {
		gw     string
		metric int64
	}
	byIface := map[string]best{}
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		// Iface Destination Gateway Flags RefCnt Use Metric Mask ...
		if len(f) < 8 || f[0] == "Iface" || f[1] != "00000000" || f[2] == "00000000" {
			continue
		}
		gw, ok := hexLEToIPv4(f[2])
		if !ok {
			continue
		}
		metric, _ := strconv.ParseInt(f[6], 10, 64)
		if cur, exists := byIface[f[0]]; !exists || metric < cur.metric {
			byIface[f[0]] = best{gw: gw, metric: metric}
		}
	}
	out := map[string]string{}
	for iface, b := range byIface {
		out[iface] = b.gw
	}
	return out
}

func hexLEToIPv4(s string) (string, bool) {
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return "", false
	}
	ip := net.IPv4(byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	return ip.String(), true
}

// parseResolvConf 读 nameserver 行（IPv4/IPv6 都收，前端预填只用
// IPv4 并如实显示检测值）。127.0.0.1 是本机 dnsmasq/stub，不当
// 上游预填——但保留在列表外单独说明由前端处理太绕，这里直接滤掉
// 回环并在 Note 里说清。
func parseResolvConf(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "nameserver" {
			if ip := net.ParseIP(f[1]); ip != nil && !ip.IsLoopback() {
				out = append(out, f[1])
			}
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// recommendedMode 向导第一屏推荐（02 §8）：双有线口→主路由，
// 单有线口→旁路由（不再甩红框死路），只有 Wi-Fi/无有线→桌面。
func recommendedMode(wired, wifi int) string {
	switch {
	case wired >= 2:
		return ipc.ModeRouter
	case wired == 1:
		return ipc.ModeBypass
	default:
		return ipc.ModeDesktop
	}
}

func buildDetected(ifaces []InterfaceInfo, routes map[string]string, dns []string, remote bool) detectedNetwork {
	out := detectedNetwork{
		Interfaces: []detectedInterface{},
		DNSServers: dns,
		Remote:     remote,
		Note: "检测值来自当前接口地址、默认路由与 /etc/resolv.conf（回环 DNS 已滤掉）；" +
			"当前 IP 可能来自主路由 DHCP，旁路由会把它固定成静态地址，建议改成主路由 DHCP 地址池之外的地址，应用前预检会做 ARP 冲突探测。",
	}
	for _, i := range ifaces {
		if i.Name == "lo" || ipc.IsDockerOwned(i.Name) {
			continue
		}
		kind := "wired"
		if ipc.IsWiFi(i.Name) {
			kind = "wifi"
			out.WiFiCount++
		} else {
			out.WiredCount++
		}
		d := detectedInterface{Name: i.Name, Kind: kind, Up: i.Up, MAC: i.MAC, IPv4: []string{}}
		for _, a := range i.IPs {
			if ip, _, err := net.ParseCIDR(a); err == nil && ip.To4() != nil {
				d.IPv4 = append(d.IPv4, a)
			}
		}
		if gw, ok := routes[i.Name]; ok {
			d.Gateway = gw
			if out.DefaultGateway == "" {
				out.DefaultGateway = gw
				out.DefaultIface = i.Name
			}
		}
		out.Interfaces = append(out.Interfaces, d)
	}
	out.RecommendedMode = recommendedMode(out.WiredCount, out.WiFiCount)
	return out
}

func (s *server) networkDetectedHandler(w http.ResponseWriter, r *http.Request) {
	ifaces, err := collectInterfaces()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "interfaces_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, buildDetected(
		ifaces,
		parseProcNetRoute(readFileTrim("/proc/net/route")),
		parseResolvConf(readFileTrim("/etc/resolv.conf")),
		isRemoteRequest(r),
	))
}

// lanIPsFrom 是 lanIPs 的可测主体：只收真实接口（有线/Wi-Fi）的
// 私有 IPv4，排除 lo 与 Docker（docker0 172.17.0.1 混进局域网
// 地址列表是 1.0.1 实测 bug，02 §8 顺带修）与链路本地。
func lanIPsFrom(ifaces []InterfaceInfo) []string {
	var out []string
	for _, i := range ifaces {
		if i.Name == "lo" || ipc.IsDockerOwned(i.Name) {
			continue
		}
		for _, a := range i.IPs {
			if ip, _, err := net.ParseCIDR(a); err == nil && ip.To4() != nil && ip.IsPrivate() {
				out = append(out, ip.String())
			}
		}
	}
	return out
}
