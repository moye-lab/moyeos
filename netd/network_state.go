package main

// 网络初始化状态判定：与账号 setup_done 严格区分。
// 定义见 ipc.NetworkState。生成文件必须存在且内容与当前配置的
// generateFiles 结果逐字一致（防“配置已保存但生成文件是旧的/缺失”
// 时误报已初始化）。

import (
	"os"
	"path/filepath"
	"strings"

	"moyeos/internal/ipc"
)

// generatedFileState 检查单个生成文件是否落盘且内容一致。
func generatedFileState(prefix, rel string, files map[string]string) bool {
	want, ok := files[rel]
	if !ok {
		return false
	}
	data, err := os.ReadFile(filepath.Join(prefix, rel))
	return err == nil && string(data) == want
}

// fillModeFields 填 1.0.2 模式字段（02 §7）。ForwardingConfigured
// 只认 MoyeOS 生成的 sysctl 文件，Docker 自己开的 ip_forward 不算。
func fillModeFields(st *ipc.NetworkState, cfg ipc.Config, files map[string]string) {
	st.Mode = effectiveMode(cfg)
	st.ManagementIP = managementIP(cfg)
	_, st.ForwardingConfigured = files["etc/sysctl.d/10-moyeos-forward.conf"]
	switch st.Mode {
	case ipc.ModeBypass:
		if cfg.Bypass != nil {
			st.Gateway = cfg.Bypass.Gateway
			st.BypassInterface = cfg.Bypass.Interface
			st.DNSMode = cfg.Bypass.DNSMode
		}
		st.NATConfigured = true
		if st.DNSMode == ipc.DNSModeMoyeOS {
			st.DNSService = "moyeos-dnsmasq"
		} else {
			st.DNSService = "upstream-gateway"
		}
	case ipc.ModeDesktop:
		st.DNSService = "networkmanager"
	case ipc.ModeRouter:
		st.NATConfigured = cfg.NAT && wanIface(cfg) != nil && lanIface(cfg) != nil
		if cfg.DHCP.Enabled && lanIface(cfg) != nil {
			st.DNSService = "moyeos-dnsmasq"
		} else {
			st.DNSService = "none"
		}
	default:
		st.DNSService = "networkmanager"
	}
}

// computeNetworkState 按已保存配置 + 磁盘生成文件判定初始化状态。
// 1.0.2 按模式分派（02 §7）：router/未选走 1.0.1 定义原样，
// bypass/desktop 独立判定；连通性不进 initialized 定义。
func computeNetworkState(cfg ipc.Config, prefix string) ipc.NetworkState {
	switch effectiveMode(cfg) {
	case ipc.ModeBypass:
		return bypassNetworkState(cfg, prefix)
	case ipc.ModeDesktop:
		return desktopNetworkState(cfg, prefix)
	}
	return routerNetworkState(cfg, prefix)
}

func baseNetworkState(cfg ipc.Config, prefix string) (ipc.NetworkState, map[string]string) {
	files := generateFiles(cfg)
	st := ipc.NetworkState{
		InterfacesConfigured: len(cfg.Interfaces) > 0,
		WANAssigned:          wanIface(cfg) != nil,
		LANAssigned:          lanIface(cfg) != nil,
		DHCPEnabled:          cfg.DHCP.Enabled,
		Reasons:              []string{},
	}
	st.NMUnmanagedGenerated = generatedFileState(prefix,
		"etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf", files)
	st.DNSMasqGenerated = generatedFileState(prefix, "etc/moyeos/dnsmasq.conf", files)
	st.NFTablesGenerated = generatedFileState(prefix, "etc/moyeos/nftables.conf", files)
	st.GeneratedFilesVerified = true
	for rel := range files {
		if !generatedFileState(prefix, rel, files) {
			st.GeneratedFilesVerified = false
			break
		}
	}
	fillModeFields(&st, cfg, files)
	return st, files
}

func bypassNetworkState(cfg ipc.Config, prefix string) ipc.NetworkState {
	st, files := baseNetworkState(cfg, prefix)
	st.InterfacesConfigured = cfg.Bypass != nil && cfg.Bypass.Interface != ""
	if !st.InterfacesConfigured {
		st.Reasons = append(st.Reasons, "bypass_interface_missing")
	}
	if cfg.DHCP.Enabled {
		st.Reasons = append(st.Reasons, "bypass_dhcp_must_be_off")
	}
	if !generatedFileState(prefix, "etc/systemd/network/10-moyeos-bypass.network", files) {
		st.Reasons = append(st.Reasons, "networkd_bypass_not_generated")
	}
	if !st.NMUnmanagedGenerated {
		st.Reasons = append(st.Reasons, "nm_unmanaged_not_generated")
	}
	if !st.NFTablesGenerated {
		st.Reasons = append(st.Reasons, "nftables_not_generated")
	}
	if cfg.Bypass != nil && cfg.Bypass.DNSMode == ipc.DNSModeMoyeOS && !st.DNSMasqGenerated {
		st.Reasons = append(st.Reasons, "dnsmasq_not_generated")
	}
	if !st.GeneratedFilesVerified {
		st.Reasons = append(st.Reasons, "generated_files_mismatch")
	}
	st.Initialized = len(st.Reasons) == 0
	return st
}

func desktopNetworkState(cfg ipc.Config, prefix string) ipc.NetworkState {
	st, files := baseNetworkState(cfg, prefix)
	if !st.NMUnmanagedGenerated {
		st.Reasons = append(st.Reasons, "nm_unmanaged_not_generated")
	}
	// 旧模式生成文件还在盘上 = 清理没做完，不许报桌面已初始化。
	for _, rel := range managedFiles {
		if _, want := files[rel]; want {
			continue
		}
		if _, err := os.Stat(filepath.Join(prefix, rel)); err == nil {
			st.Reasons = append(st.Reasons, "stale_routing_files")
			break
		}
	}
	if !st.GeneratedFilesVerified {
		st.Reasons = append(st.Reasons, "generated_files_mismatch")
	}
	st.Initialized = len(st.Reasons) == 0
	return st
}

func routerNetworkState(cfg ipc.Config, prefix string) ipc.NetworkState {
	files := generateFiles(cfg)
	st := ipc.NetworkState{
		InterfacesConfigured: len(cfg.Interfaces) > 0,
		WANAssigned:          wanIface(cfg) != nil,
		LANAssigned:          lanIface(cfg) != nil,
		DHCPEnabled:          cfg.DHCP.Enabled,
		Reasons:              []string{},
	}
	st.NetworkdWANGenerated = generatedFileState(prefix,
		"etc/systemd/network/10-moyeos-wan.network", files)
	st.NetworkdLANGenerated = generatedFileState(prefix,
		"etc/systemd/network/10-moyeos-lan.network", files)
	st.NMUnmanagedGenerated = generatedFileState(prefix,
		"etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf", files)
	st.DNSMasqGenerated = generatedFileState(prefix, "etc/moyeos/dnsmasq.conf", files)
	st.NFTablesGenerated = generatedFileState(prefix, "etc/moyeos/nftables.conf", files)
	// 全部生成文件（含动态 VLAN/网桥）落盘一致才算 verified；
	// 无生成文件（如空配置只有 NM unmanaged）时仍逐项判定。
	st.GeneratedFilesVerified = true
	for rel := range files {
		if !generatedFileState(prefix, rel, files) {
			st.GeneratedFilesVerified = false
			break
		}
	}
	if !st.InterfacesConfigured {
		st.Reasons = append(st.Reasons, "interfaces_empty")
	}
	if !st.WANAssigned {
		st.Reasons = append(st.Reasons, "wan_unassigned")
	}
	if !st.LANAssigned {
		st.Reasons = append(st.Reasons, "lan_unassigned")
	}
	if !st.DHCPEnabled {
		st.Reasons = append(st.Reasons, "dhcp_disabled")
	}
	if !st.NetworkdWANGenerated {
		st.Reasons = append(st.Reasons, "networkd_wan_not_generated")
	}
	if !st.NetworkdLANGenerated {
		st.Reasons = append(st.Reasons, "networkd_lan_not_generated")
	}
	if !st.NMUnmanagedGenerated {
		st.Reasons = append(st.Reasons, "nm_unmanaged_not_generated")
	}
	if !st.DNSMasqGenerated {
		st.Reasons = append(st.Reasons, "dnsmasq_not_generated")
	}
	if !st.NFTablesGenerated {
		st.Reasons = append(st.Reasons, "nftables_not_generated")
	}
	if !st.GeneratedFilesVerified {
		st.Reasons = append(st.Reasons, "generated_files_mismatch")
	}
	fillModeFields(&st, cfg, files)
	if st.Mode == "" {
		st.Reasons = append([]string{"mode_unselected"}, st.Reasons...)
	}
	st.Initialized = len(st.Reasons) == 0
	return st
}

// networkState 读取已保存配置并判定；配置读取失败时如实返回
// 未初始化 + 原因，绝不默认报已初始化。
func (s *server) networkState() ipc.NetworkState {
	cfg, err := s.store.load()
	if err != nil {
		return ipc.NetworkState{Reasons: []string{"config_load_failed"}}
	}
	return computeNetworkState(cfg, s.applier.prefix)
}

// applyNote 生成应用结果说明：未满足初始化定义时明说未初始化
// 及原因，不宣称 dnsmasq/nftables 已就绪。
func applyNote(st ipc.NetworkState) string {
	if st.Initialized {
		switch st.Mode {
		case ipc.ModeBypass:
			return "bypass config applied and verified on disk: systemd-networkd + nftables NAT" +
				" (DNS: " + st.DNSService + ", DHCP stays on the main router); network_initialized=true"
		case ipc.ModeDesktop:
			return "desktop network mode applied: NetworkManager owns all interfaces, " +
				"no MoyeOS routing/DHCP/NAT; network_initialized=true"
		}
		return "network config applied and verified on disk: " +
			"systemd-networkd + dnsmasq + nftables; network_initialized=true"
	}
	return "network config applied, but routing is NOT initialized " +
		"(network_initialized=false): " + strings.Join(st.Reasons, ", ")
}
