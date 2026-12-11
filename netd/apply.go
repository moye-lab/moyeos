package main

// Phase 3 真实应用流程：校验 → 快照备份 → 生成文件 → 后端语法校验 →
// 重启后端服务 → 健康检查 → 失败自动回滚到快照并重新应用旧配置。
// 所有外部命令均为固定 argv（无 shell、无任意命令接口）。

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"moyeos/internal/ipc"
)

// runner 执行固定 argv 命令；测试可注入 fake。
type runner func(name string, args ...string) (string, error)

func realRunner(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

type applier struct {
	prefix      string // 文件系统根前缀（生产 ""，测试临时目录）
	backupDir   string
	run         runner
	healthCheck func(cfg ipc.Config) error // 可注入
	healthWait  time.Duration
	now         func() time.Time
	// 1.0.2 预检/健康检查探针（测试注入，默认真实实现见 preflight.go）
	arpProbe       func(iface string, ip net.IP) (mac string, err error)
	interfaceAddrs func(name string) ([]string, error)
	interfaceMAC   func(name string) string
	localIPs       func() []string
	dnsProbe       func(server string) error
}

func (a *applier) path(rel string) string { return filepath.Join(a.prefix, rel) }

// generatedFileMode 按目录定权限（不一刀切，见 security-audit 权限表）：
// /etc/moyeos 下 dnsmasq/nftables 配置含网络拓扑且只由 root 服务读，
// 0640；networkd/NM/sysctl/resolved 生成文件需各自守护进程
// （systemd-network 用户、NM、systemd-sysctl）读取，0644。
func generatedFileMode(rel string) os.FileMode {
	if strings.HasPrefix(rel, "etc/moyeos/") {
		return 0o640
	}
	return 0o644
}

// verifyGeneratedOnDisk 回读全部生成文件与目标内容比对，并确认
// 不应存在的 managed 文件确已删除。任一不一致即应用失败回滚。
func (a *applier) verifyGeneratedOnDisk(cfg ipc.Config) error {
	files := generateFiles(cfg)
	for rel, want := range files {
		data, err := os.ReadFile(a.path(rel))
		if err != nil {
			return fmt.Errorf("generated file %s missing after write: %w", rel, err)
		}
		if string(data) != want {
			return fmt.Errorf("generated file %s on disk differs from generated content", rel)
		}
	}
	for _, rel := range managedFiles {
		if _, ok := files[rel]; ok {
			continue
		}
		if _, err := os.Stat(a.path(rel)); err == nil {
			return fmt.Errorf("stale generated file %s still present", rel)
		}
	}
	return nil
}

// dynamicManaged 返回现有动态生成文件（VLAN/网桥，20-moyeos-*）相对路径。
func (a *applier) dynamicManaged() []string {
	matches, _ := filepath.Glob(a.path("etc/systemd/network/20-moyeos-*"))
	var out []string
	for _, m := range matches {
		if rel, err := filepath.Rel(a.prefix, m); err == nil {
			out = append(out, rel)
		} else {
			out = append(out, strings.TrimPrefix(m, "/"))
		}
	}
	return out
}

// snapshot 保存全部 managed 文件与 resolv.conf 状态，返回快照目录。
func (a *applier) snapshot() (string, error) {
	dir := filepath.Join(a.backupDir, "snapshot-"+a.now().Format("20060102-150405.000"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for _, rel := range append(append([]string{}, managedFiles...), a.dynamicManaged()...) {
		data, err := os.ReadFile(a.path(rel))
		dst := filepath.Join(dir, rel)
		if os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return "", err
			}
			if err := os.WriteFile(dst+".absent", nil, 0o600); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return "", err
		}
	}
	// resolv.conf 可能是符号链接，记录目标或内容。
	rc := a.path("etc/resolv.conf")
	if target, err := os.Readlink(rc); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "resolv.conf.symlink"), []byte(target), 0o600)
	} else if data, err := os.ReadFile(rc); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "resolv.conf.content"), data, 0o600)
	}
	// sysctl 所有权跟着快照走（08 §2）：回滚时运行时值一起回到
	// 快照时刻，不能只恢复文件。
	if data, err := os.ReadFile(a.sysctlOwnershipFile()); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "sysctl-ownership.json"), data, 0o600)
	} else {
		_ = os.WriteFile(filepath.Join(dir, "sysctl-ownership.json.absent"), nil, 0o600)
	}
	return dir, nil
}

func (a *applier) restoreSnapshot(dir string) error {
	// 先删当前动态文件，再从快照恢复动态文件集。
	for _, rel := range a.dynamicManaged() {
		_ = os.Remove(a.path(rel))
	}
	snapDyn, _ := filepath.Glob(filepath.Join(dir, "etc/systemd/network/20-moyeos-*"))
	for _, src := range snapDyn {
		if strings.HasSuffix(src, ".absent") {
			continue
		}
		rel, err := filepath.Rel(dir, src)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(a.path(rel)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(a.path(rel), data, generatedFileMode(rel)); err != nil {
			return err
		}
	}
	for _, rel := range managedFiles {
		src := filepath.Join(dir, rel)
		if _, err := os.Stat(src + ".absent"); err == nil {
			_ = os.Remove(a.path(rel))
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(a.path(rel)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(a.path(rel), data, generatedFileMode(rel)); err != nil {
			return err
		}
	}
	rc := a.path("etc/resolv.conf")
	if target, err := os.ReadFile(filepath.Join(dir, "resolv.conf.symlink")); err == nil {
		_ = os.Remove(rc)
		_ = os.Symlink(string(target), rc)
	} else if data, err := os.ReadFile(filepath.Join(dir, "resolv.conf.content")); err == nil {
		_ = os.Remove(rc)
		_ = os.WriteFile(rc, data, 0o644)
	}
	snapshotOwned := map[string]sysctlEntry{}
	if data, err := os.ReadFile(filepath.Join(dir, "sysctl-ownership.json")); err == nil {
		_ = json.Unmarshal(data, &snapshotOwned)
	}
	a.restoreSysctlSnapshot(snapshotOwned)
	return nil
}

func (a *applier) writeFiles(cfg ipc.Config) error {
	files := generateFiles(cfg)
	// 删除不再生成的动态文件，避免残留旧 VLAN/网桥。
	for _, rel := range a.dynamicManaged() {
		if _, ok := files[rel]; !ok {
			_ = os.Remove(a.path(rel))
		}
	}
	for rel, content := range files {
		// 父目录按目录定权限：etc/moyeos 0750，其余系统目录 0755。
		// MkdirAll 不改已存在目录（镜像/安装脚本显式 chmod 对齐）。
		dirMode := os.FileMode(0o755)
		if strings.HasPrefix(rel, "etc/moyeos/") {
			dirMode = 0o750
		}
		if err := os.MkdirAll(filepath.Dir(a.path(rel)), dirMode); err != nil {
			return err
		}
		tmp := a.path(rel) + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), generatedFileMode(rel)); err != nil {
			return err
		}
		if err := os.Chmod(tmp, generatedFileMode(rel)); err != nil {
			return err
		}
		if err := os.Rename(tmp, a.path(rel)); err != nil {
			return err
		}
	}
	for _, rel := range managedFiles {
		if _, ok := files[rel]; !ok {
			_ = os.Remove(a.path(rel))
		}
	}
	return a.writeResolvConf(cfg)
}

// resolvConfMarker 标识 MoyeOS 生成的 resolv.conf：清理时只恢复
// 自己写的文件，用户手改的不动（08 §3）。
const resolvConfMarker = "# Generated by moyeos-netd."

// writeResolvConf 按 DNS 归属写本机解析（08 §6(b)，见 dnsServerForHost）：
// dnsmasq 在跑指 127.0.0.1，旁路由 upstream 指主路由网关；MoyeOS
// 不管 DNS 时，若现有文件是自己留下的标记文件，恢复镜像出厂的
// NetworkManager 符号链接（切桌面后 NM 的 DHCP 重新供 DNS），
// 用户自己的 resolv.conf 原样保留。
func (a *applier) writeResolvConf(cfg ipc.Config) error {
	rc := a.path("etc/resolv.conf")
	if servers, owned := dnsServersForHost(cfg); owned {
		if err := os.MkdirAll(filepath.Dir(rc), 0o755); err != nil {
			return err
		}
		_ = os.Remove(rc)
		var b strings.Builder
		b.WriteString(resolvConfMarker + "\n")
		for _, s := range servers {
			b.WriteString("nameserver " + s + "\n")
		}
		return os.WriteFile(rc, []byte(b.String()), 0o644)
	}
	if target, err := os.Readlink(rc); err == nil {
		_ = target // 符号链接（NM/resolved）不是 MoyeOS 标记文件，不动
		return nil
	}
	data, err := os.ReadFile(rc)
	if err != nil || !strings.HasPrefix(string(data), resolvConfMarker) {
		return nil
	}
	_ = os.Remove(rc)
	return os.Symlink("/run/NetworkManager/resolv.conf", rc)
}

// validateGenerated 用后端自身工具校验生成文件语法。
func (a *applier) validateGenerated(cfg ipc.Config) error {
	if _, err := os.Stat(a.path("etc/moyeos/dnsmasq.conf")); err == nil {
		if out, err := a.run("dnsmasq", "--test", "-C", a.path("etc/moyeos/dnsmasq.conf")); err != nil {
			return fmt.Errorf("dnsmasq config invalid: %s", out)
		}
	}
	if _, err := os.Stat(a.path("etc/moyeos/nftables.conf")); err == nil {
		if out, err := a.run("nft", "-c", "-f", a.path("etc/moyeos/nftables.conf")); err != nil {
			return fmt.Errorf("nftables config invalid: %s", out)
		}
	}
	return nil
}

// restartServices 按所有权顺序重启后端。方向决定顺序（阶段 3
// Part B 真 VM 实证）：目标有 networkd 接口（主路由/旁路由）时
// NM 先释放、networkd 接管；目标没有（桌面）时必须 networkd 先
// 释放地址、NM 再重启——反过来 NM 重启时接口上还挂着 networkd
// 的静态地址，NM 把它认成 "connected (externally)"，networkd
// 随后撤址，机器就停在无 IPv4、NM 永远不发 DHCP 的状态（文件/
// sysctl/规则全对，网是死的）。命令失败即返回错误触发回滚
// （NM 不存在/未运行时容忍）。
func (a *applier) restartServices(cfg ipc.Config, prev managedIfaces) error {
	networkdOwns := false
	for rel := range generateFiles(cfg) {
		if strings.HasPrefix(rel, "etc/systemd/network/") {
			networkdOwns = true
		}
	}
	restartNetworkd := func() error {
		if out, err := a.run("systemctl", "enable", "systemd-networkd"); err != nil {
			return fmt.Errorf("enable systemd-networkd: %s", out)
		}
		if out, err := a.run("systemctl", "restart", "systemd-networkd"); err != nil {
			return fmt.Errorf("restart systemd-networkd: %s", out)
		}
		return nil
	}
	target := ifacesFromGenerated(generateFiles(cfg))
	if networkdOwns {
		_, _ = a.run("systemctl", "restart", "NetworkManager")
		a.bounceIfaces(target)
		if err := restartNetworkd(); err != nil {
			return err
		}
		if a.releaseDepartedIfaces(prev, target) {
			// 有口刚交还 NM：它重启时那口还挂着 networkd 的
			// DHCP 地址，再重启一次让它看到干净接口。
			_, _ = a.run("systemctl", "restart", "NetworkManager")
		}
	} else {
		if err := restartNetworkd(); err != nil {
			return err
		}
		a.releaseDepartedIfaces(prev, target)
		_, _ = a.run("systemctl", "restart", "NetworkManager")
	}
	// sysctl 运行时立即生效（sysctl.d 只在开机读）：期望值来自
	// 生成文件+模式附加键（sysctl.go），旁路由不会被顺手开 v6 转发。
	if err := a.reconcileSysctls(desiredSysctls(cfg)); err != nil {
		return err
	}
	// dnsmasq 按生成文件对账（1.0.2 DNS 解耦：旁路由纯 DNS 也要起，
	// 桌面/upstream 必须停干净），不再看 DHCP 开关。
	if _, err := os.Stat(a.path("etc/moyeos/dnsmasq.conf")); err == nil {
		if out, err := a.run("systemctl", "enable", "moyeos-dnsmasq"); err != nil {
			return fmt.Errorf("enable moyeos-dnsmasq: %s", out)
		}
		if out, err := a.run("systemctl", "restart", "moyeos-dnsmasq"); err != nil {
			return fmt.Errorf("restart moyeos-dnsmasq: %s", out)
		}
	} else {
		_, _ = a.run("systemctl", "disable", "--now", "moyeos-dnsmasq")
	}
	// resolved drop-in 增删后让在跑的 resolved 重读；不在跑/没装
	// 时 try-restart 是无操作，本机解析不依赖它（08 §6(b)）。
	_, _ = a.run("systemctl", "try-restart", "systemd-resolved")
	if _, err := os.Stat(a.path("etc/moyeos/nftables.conf")); err == nil {
		a.ensureDockerUserRules(cfg)
		if out, err := a.run("systemctl", "enable", "moyeos-nftables"); err != nil {
			return fmt.Errorf("enable moyeos-nftables: %s", out)
		}
		if out, err := a.run("systemctl", "restart", "moyeos-nftables"); err != nil {
			return fmt.Errorf("apply nftables: %s", out)
		}
	} else {
		// 08 §3：桌面/无防火墙时运行时收尾——删自己的 nft 表与
		// DOCKER-USER 规则，不留上一模式的转发面。
		a.removeMoyeOSFirewall()
	}
	return nil
}

// defaultHealthCheck 按模式分派（01 §3 缺口修复：旁路由不许
// "无 LAN 所以免检"）。桌面模式无静态地址可验（DHCP 异步），
// 文件对账已在 verifyGeneratedOnDisk 做完，这里如实不设假门槛。
func (a *applier) defaultHealthCheck(cfg ipc.Config) error {
	switch effectiveMode(cfg) {
	case ipc.ModeBypass:
		return a.bypassHealthCheck(cfg)
	case ipc.ModeDesktop:
		return nil
	}
	lan := lanIface(cfg)
	if lan == nil {
		return nil
	}
	want := lanIP(cfg)
	deadline := time.Now().Add(a.healthWait)
	var lastErr error
	for time.Now().Before(deadline) {
		iface, err := net.InterfaceByName(lan.Name)
		if err != nil {
			lastErr = fmt.Errorf("LAN interface %s not found", lan.Name)
		} else if addrs, err := iface.Addrs(); err == nil {
			found := false
			want6 := ipv6LANAddr(cfg)
			found6 := want6 == ""
			for _, addr := range addrs {
				if strings.HasPrefix(addr.String(), want+"/") {
					found = true
				}
				if want6 != "" && strings.HasPrefix(addr.String(), want6+"/") {
					found6 = true
				}
			}
			if found && !found6 {
				found = false
				lastErr = fmt.Errorf("LAN interface %s does not have IPv6 %s yet", lan.Name, want6)
			}
			if found {
				if cfg.DHCP.Enabled {
					if out, err := a.run("systemctl", "is-active", "moyeos-dnsmasq"); err != nil || out != "active" {
						lastErr = fmt.Errorf("moyeos-dnsmasq not active: %s", out)
					} else {
						return nil
					}
				} else {
					return nil
				}
			} else if lastErr == nil || found6 {
				lastErr = fmt.Errorf("LAN interface %s does not have %s yet", lan.Name, want)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return lastErr
}

// applyNetwork 执行完整应用流程；失败自动回滚。
// 返回 (结果, 错误)。回滚成功时结果 RolledBack=true 且错误非空，
// 调用方应把错误报告给用户、配置不落盘为新值。
func (a *applier) applyNetwork(cfg ipc.Config) (ipc.ApplyResult, error) {
	return a.applyNetworkOpts(cfg, applyOptions{})
}

// applyOptions.force 是 180 秒窗口超时回滚专用（08 §1）：跳过健康
// 检查、失败不恢复快照——回滚旧配置时再"回滚到新配置"就是锁死。
// 文件写到哪一步算哪一步，错误如实上报、待确认状态保留重试。
type applyOptions struct{ force bool }

func (a *applier) applyNetworkOpts(cfg ipc.Config, opts applyOptions) (ipc.ApplyResult, error) {
	if err := validateConfig(cfg); err != nil {
		return ipc.ApplyResult{}, err
	}
	snap, err := a.snapshot()
	if err != nil {
		return ipc.ApplyResult{}, fmt.Errorf("snapshot: %w", err)
	}
	res := ipc.ApplyResult{BackupPath: snap}
	prev := a.managedIfacesOnDisk()
	fail := func(stage string, cause error) (ipc.ApplyResult, error) {
		// 失败必须进 journal：远程应用失败时连接往往已断，HTTP
		// 响应回不去，journal 是事后唯一的诊断依据（阶段 3
		// Part B UI 实测：回滚后无从得知哪一步失败）。
		log.Printf("apply mode=%s failed at %s: %v (force=%v)", effectiveMode(cfg), stage, cause, opts.force)
		if opts.force {
			res.Note = fmt.Sprintf("forced apply: %s failed, NOT rolling back to snapshot: %v", stage, cause)
			return res, fmt.Errorf("%s: %w", stage, cause)
		}
		failed := a.managedIfacesOnDisk() // 失败配置可能已接管新口
		if rerr := a.restoreSnapshot(snap); rerr != nil {
			res.Note = fmt.Sprintf("%s failed (%v); rollback restore also failed: %v", stage, cause, rerr)
			return res, fmt.Errorf("%s: %w (rollback restore failed: %v)", stage, cause, rerr)
		}
		// 用恢复后的文件重新拉起后端（旧配置形态未知，按文件存在性重启）。
		_ = a.restartServicesAfterRestore(failed)
		res.RolledBack = true
		res.Note = fmt.Sprintf("%s failed, rolled back to snapshot: %v", stage, cause)
		return res, fmt.Errorf("%s failed, rolled back: %w", stage, cause)
	}
	if err := a.writeFiles(cfg); err != nil {
		return fail("write generated files", err)
	}
	if err := a.verifyGeneratedOnDisk(cfg); err != nil {
		return fail("verify generated files on disk", err)
	}
	if err := a.validateGenerated(cfg); err != nil {
		return fail("validate generated files", err)
	}
	if err := a.restartServices(cfg, prev); err != nil {
		return fail("restart network services", err)
	}
	if !opts.force {
		hc := a.healthCheck
		if hc == nil {
			hc = a.defaultHealthCheck
		}
		if err := hc(cfg); err != nil {
			return fail("health check", err)
		}
	}
	res.AppliedToNetwork = true
	res.Health = "ok"
	// 按目标配置 + 磁盘生成文件判定；调用方落盘后还会以已保存
	// 配置复核并填充 ConfigPersisted/PersistVerified。
	res.Network = computeNetworkState(cfg, a.prefix)
	res.NetworkInitialized = res.Network.Initialized
	res.Note = applyNote(res.Network)
	return res, nil
}

// restartServicesAfterRestore 回滚后按恢复的文件形态重启后端。
// 顺序与 restartServices 同规矩：恢复后没有 MoyeOS 的 .network
// 文件时必须 networkd 先撤静态地址、NM 再重启，否则 NM 把还挂着
// 静态地址的接口认成 "connected (externally)"，回滚完机器无
// IPv4、永远不发 DHCP（阶段 3 Part B UI 真 VM 实证：首次向导
// 应用失败回滚后 ens3 只剩 fe80）。
func (a *applier) restartServicesAfterRestore(prev managedIfaces) error {
	networkdOwns := false
	for _, n := range []string{"wan", "lan", "wan2", "bypass"} {
		if _, err := os.Stat(a.path("etc/systemd/network/10-moyeos-" + n + ".network")); err == nil {
			networkdOwns = true
		}
	}
	if networkdOwns {
		_, _ = a.run("systemctl", "restart", "NetworkManager")
		a.bounceIfaces(a.managedIfacesOnDisk())
	}
	if _, err := a.run("systemctl", "restart", "systemd-networkd"); err != nil {
		return err
	}
	released := a.releaseDepartedIfaces(prev, a.managedIfacesOnDisk())
	if !networkdOwns || released {
		_, _ = a.run("systemctl", "restart", "NetworkManager")
	}
	if _, err := os.Stat(a.path("etc/moyeos/dnsmasq.conf")); err == nil {
		_, _ = a.run("systemctl", "restart", "moyeos-dnsmasq")
	} else {
		_, _ = a.run("systemctl", "disable", "--now", "moyeos-dnsmasq")
	}
	// sysctl 跟着快照对账（所有权状态已在 restoreSnapshot 恢复，
	// 这里按恢复后的生成文件写运行时值；无文件则期望为空集，
	// reconcile 会把仍接管的键写回原值）。
	restored := a.ownedAppliedValues()
	if restored == nil {
		restored = map[string]string{}
		if data, err := os.ReadFile(a.path("etc/sysctl.d/10-moyeos-forward.conf")); err == nil {
			restored = parseSysctlContent(string(data))
		}
	}
	_ = a.reconcileSysctls(restored)
	if _, err := os.Stat(a.path("etc/moyeos/nftables.conf")); err == nil {
		_, _ = a.run("systemctl", "restart", "moyeos-nftables")
		// 从恢复的 .network 文件解析接口名，重加 Docker 共存规则。
		// 这里没有端口转发明细，PF 的 DOCKER-USER 条目由 15 秒
		// 周期对账按已保存配置补回（失败的 apply 没落盘）。
		wan := ifaceNameFromNetworkFile(a.path("etc/systemd/network/10-moyeos-wan.network"))
		lan := ifaceNameFromNetworkFile(a.path("etc/systemd/network/10-moyeos-lan.network"))
		wan2 := ifaceNameFromNetworkFile(a.path("etc/systemd/network/10-moyeos-wan2.network"))
		bypass := ifaceNameFromNetworkFile(a.path("etc/systemd/network/10-moyeos-bypass.network"))
		switch {
		case bypass != "":
			a.ensureDockerUserRules(ipc.Config{Mode: ipc.ModeBypass,
				Bypass: &ipc.BypassConfig{Interface: bypass}})
		case wan != "" && lan != "":
			cfg := ipc.Config{Interfaces: []ipc.InterfaceConfig{
				{Name: wan, Role: ipc.RoleWAN}, {Name: lan, Role: ipc.RoleLAN},
			}}
			if wan2 != "" {
				cfg.Interfaces = append(cfg.Interfaces,
					ipc.InterfaceConfig{Name: wan2, Role: ipc.RoleWAN2})
			}
			a.ensureDockerUserRules(cfg)
		}
	} else {
		a.removeMoyeOSFirewall()
	}
	return nil
}

// ---- 离开 networkd 管理的接口释放（阶段 3 Part C 真 VM 裁定）----
// networkd 重启会撤静态地址，但不撤 DHCP 地址与路由（实测双网卡
// router->desktop：LAN 静态没了，WAN 还挂着 networkd 的 DHCP
// 地址+默认路由 proto dhcp，NM 把它认成 "connected (externally)"
// 永远不发 DHCP，resolv.conf 悬空、本机与容器 DNS 全死，IP 还能
// 通到租约过期为止——Part B #4 的顺序修复只救了静态地址那半）。
// VLAN/网桥 netdev 文件删了接口也还在（ens4.10 残留 UP）。故
// apply 前先记下旧生成文件管着哪些口，networkd 重启后把不再归
// MoyeOS 的口显式释放：虚拟口删接口，物理口清 global 地址与
// 路由（fe80 保留），NM 随后看到的是干净接口。只动自己旧文件
// 里点过名的口，用户/Docker 的接口永不碰。

type managedIfaces struct {
	physical map[string]bool
	virtual  map[string]bool // VLAN/网桥 netdev
}

func ifacesFromGenerated(files map[string]string) managedIfaces {
	m := managedIfaces{physical: map[string]bool{}, virtual: map[string]bool{}}
	name := func(content string) string {
		for _, line := range strings.Split(content, "\n") {
			if strings.HasPrefix(line, "Name=") {
				return strings.TrimSpace(strings.TrimPrefix(line, "Name="))
			}
		}
		return ""
	}
	for rel, content := range files {
		if !strings.HasPrefix(rel, "etc/systemd/network/") {
			continue
		}
		if n := name(content); n != "" && strings.HasSuffix(rel, ".netdev") {
			m.virtual[n] = true
		}
	}
	for rel, content := range files {
		if !strings.HasPrefix(rel, "etc/systemd/network/") || !strings.HasSuffix(rel, ".network") {
			continue
		}
		if n := name(content); n != "" && !m.virtual[n] {
			m.physical[n] = true
		}
	}
	return m
}

func (a *applier) managedIfacesOnDisk() managedIfaces {
	files := map[string]string{}
	matches, _ := filepath.Glob(a.path("etc/systemd/network/*-moyeos-*"))
	for _, p := range matches {
		if data, err := os.ReadFile(p); err == nil {
			files["etc/systemd/network/"+filepath.Base(p)] = string(data)
		}
	}
	return ifacesFromGenerated(files)
}

// releaseDepartedIfaces 释放 prev 管过、target 不再管的口，返回
// 是否真释放过（调用方据此决定要不要再重启一次 NM 让它重新看口）。
func (a *applier) releaseDepartedIfaces(prev, target managedIfaces) bool {
	released := false
	for n := range prev.virtual {
		if !target.virtual[n] && !target.physical[n] {
			_, _ = a.run("ip", "link", "del", "dev", n)
			released = true
		}
	}
	for n := range prev.physical {
		if !target.physical[n] && !target.virtual[n] {
			_, _ = a.run("ip", "addr", "flush", "dev", n, "scope", "global")
			_, _ = a.run("ip", "route", "flush", "dev", n)
			_, _ = a.run("ip", "-6", "route", "flush", "dev", n)
			released = true
		}
	}
	return released
}

// bounceIfaces 在 networkd 接管前弹一次目标接口（阶段 3 Part C
// 真 VM 裁定之四）：NM 管理过的口在释放时链路本地地址被删，
// addr_gen_mode 虽是 eui64，内核不会自己再生，networkd 的
// LinkLocalAddressing=ipv6 也补不回来（实测 ip link set
// addrgenmode eui64 无效）——LAN 没有 fe80，RA 无源地址可发，
// 客户端永远拿不到 SLAAC（文件/服务/IPv4 全对）。1.0.1 验收
// 客户端在 apply 后才接上、LAN 口没被 NM 摸过，侥幸过的；真机
// 先插线再 apply 正是这条路。弹链路后内核重新生成 LL（实测
// fe80 proto kernel_ll 回来、RA/SLAAC/默认路由全通）。apply
// 本就重配网络，弹一次目标口不增加用户可感知的中断；接口还
// 不存在（待建的 VLAN/网桥）时命令失败忽略，networkd 新建的
// 口自带 LL。
func (a *applier) bounceIfaces(m managedIfaces) {
	var names []string
	for n := range m.physical {
		names = append(names, n)
	}
	for n := range m.virtual {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		_, _ = a.run("ip", "link", "set", "dev", n, "down")
		_, _ = a.run("ip", "link", "set", "dev", n, "up")
	}
}

func ifaceNameFromNetworkFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Name=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Name="))
		}
	}
	return ""
}

// bootRecover 开机恢复：按已保存配置重新生成并应用（不回滚、不改配置）。
// 1.0.2 触发按模式（01 §2 缺口：旧版以"有 WAN 或 LAN"为条件，
// 旁路由重启不会恢复）：router/bypass 全量下发；desktop 只确保
// 生成文件集正确（unmanaged 在、路由文件不在），不重启 NM 抢
// 它正在拿的 DHCP；未选模式不动。
func (a *applier) bootRecover(cfg ipc.Config) error {
	prev := a.managedIfacesOnDisk()
	switch effectiveMode(cfg) {
	case ipc.ModeRouter, ipc.ModeBypass:
	case ipc.ModeDesktop:
		if err := a.writeFiles(cfg); err != nil {
			return err
		}
		return a.verifyGeneratedOnDisk(cfg)
	default:
		return nil
	}
	if err := a.writeFiles(cfg); err != nil {
		return err
	}
	if err := a.verifyGeneratedOnDisk(cfg); err != nil {
		return err
	}
	if err := a.validateGenerated(cfg); err != nil {
		return err
	}
	return a.restartServices(cfg, prev)
}
