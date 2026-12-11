package main

// sysctl 运行时应用：期望值来自生成文件本身（单一事实源），不再在
// apply 里写死键——旁路由的 sysctl 文件没有 IPv6 转发，写死版会
// 顺手把 v6 转发也打开。所有权保存/恢复见 08 §2（步骤 5 补齐）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"moyeos/internal/ipc"
)

// parseSysctlContent 解析 sysctl.d 生成文件内容为键值（跳过注释/空行）。
func parseSysctlContent(content string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// desiredSysctls 是目标配置要求 MoyeOS 接管的全部 sysctl 键值：
// 生成文件里的键 + 主路由 IPv6 的 WAN accept_ra=2（all.forwarding=1
// 时 accept_ra=1 被内核忽略，=2 才在转发模式下仍接受上游 RA；它
// 按接口名变化、不进 sysctl.d 文件，但所有权同样要管）。
func desiredSysctls(cfg ipc.Config) map[string]string {
	out := parseSysctlContent(generateFiles(cfg)["etc/sysctl.d/10-moyeos-forward.conf"])
	if effectiveMode(cfg) == ipc.ModeRouter && cfg.IPv6.Enabled {
		if wan := wanIface(cfg); wan != nil {
			out["net.ipv6.conf."+wan.Name+".accept_ra"] = "2"
		}
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// applySysctlValues 用固定 argv 写运行时值（sysctl.d 只在开机读）。
func (a *applier) applySysctlValues(values map[string]string) {
	for _, k := range sortedKeys(values) {
		_, _ = a.run("sysctl", "-w", k+"="+values[k])
	}
}

// ---- 所有权（08 §2）----

type sysctlEntry struct {
	Prior   string `json:"prior"`   // MoyeOS 接管前的运行时原值
	Applied string `json:"applied"` // MoyeOS 当前下发的值
}

func (a *applier) sysctlOwnershipFile() string {
	return filepath.Join(filepath.Dir(a.backupDir), "sysctl-ownership.json")
}

func (a *applier) loadSysctlOwnership() (map[string]sysctlEntry, error) {
	data, err := os.ReadFile(a.sysctlOwnershipFile())
	if os.IsNotExist(err) {
		return map[string]sysctlEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	owned := map[string]sysctlEntry{}
	if err := json.Unmarshal(data, &owned); err != nil {
		// 所有权状态损坏不能当空集：那会把用户原值永久丢掉。
		return nil, fmt.Errorf("sysctl ownership state corrupt (not ignoring it): %w", err)
	}
	return owned, nil
}

func (a *applier) saveSysctlOwnership(owned map[string]sysctlEntry) error {
	if len(owned) == 0 {
		_ = os.Remove(a.sysctlOwnershipFile())
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a.sysctlOwnershipFile()), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(owned, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.sysctlOwnershipFile() + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, a.sysctlOwnershipFile())
}

func (a *applier) dockerActive() bool {
	out, err := a.run("systemctl", "is-active", "docker")
	return err == nil && out == "active"
}

// restoreValue 是退出接管时该写的运行时值。Docker 例外（08 §2）：
// ip_forward 原值 0 但 Docker 在跑就保持 1——容器转发依赖它，
// MoyeOS 退出不能把容器网络掐了（所有权照样释放）。
func (a *applier) restoreValue(key, prior string) string {
	if key == "net.ipv4.ip_forward" && prior == "0" && a.dockerActive() {
		return "1"
	}
	return prior
}

// reconcileSysctls 把运行时对账到期望集：新键先存原值再接管，
// 已接管的键不覆盖原值（当前值是 MoyeOS 自己写的），不再需要的
// 键写回原值（Docker 例外）。所有权先落盘再动运行时，崩溃不丢原值。
func (a *applier) reconcileSysctls(desired map[string]string) error {
	owned, err := a.loadSysctlOwnership()
	if err != nil {
		return err
	}
	restores := map[string]string{}
	for k, entry := range owned {
		if _, want := desired[k]; !want {
			restores[k] = a.restoreValue(k, entry.Prior)
			delete(owned, k)
		}
	}
	for k, v := range desired {
		if entry, ok := owned[k]; ok {
			entry.Applied = v
			owned[k] = entry
			continue
		}
		out, err := a.run("sysctl", "-n", k)
		prior := strings.TrimSpace(out)
		if err != nil {
			return fmt.Errorf("read sysctl %s before taking ownership: %s", k, out)
		}
		if _, err := strconv.Atoi(prior); err != nil {
			return fmt.Errorf("sysctl %s has non-numeric runtime value %q; refusing to take ownership blind", k, prior)
		}
		owned[k] = sysctlEntry{Prior: prior, Applied: v}
	}
	if err := a.saveSysctlOwnership(owned); err != nil {
		return err
	}
	a.applySysctlValues(restores)
	a.applySysctlValues(desired)
	return nil
}

// ownedAppliedValues 返回当前所有权的下发值集（回滚后对账用：
// accept_ra 这类不进生成文件的键也不能被文件集对账误恢复）。
func (a *applier) ownedAppliedValues() map[string]string {
	owned, err := a.loadSysctlOwnership()
	if err != nil || len(owned) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, e := range owned {
		out[k] = e.Applied
	}
	return out
}

// restoreSysctlSnapshot 把所有权与运行时一起回到快照时刻：本次
// 新接管的键写回原值，快照里有的键写回快照下发值。
func (a *applier) restoreSysctlSnapshot(snapshotOwned map[string]sysctlEntry) {
	current, _ := a.loadSysctlOwnership()
	restores := map[string]string{}
	for k, entry := range current {
		if _, ok := snapshotOwned[k]; !ok {
			restores[k] = a.restoreValue(k, entry.Prior)
		}
	}
	_ = a.saveSysctlOwnership(snapshotOwned)
	a.applySysctlValues(restores)
	applied := map[string]string{}
	for k, e := range snapshotOwned {
		applied[k] = e.Applied
	}
	a.applySysctlValues(applied)
}
