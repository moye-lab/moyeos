package main

// sysctl 运行时应用：期望值来自生成文件本身（单一事实源），不再在
// apply 里写死键——旁路由的 sysctl 文件没有 IPv6 转发，写死版会
// 顺手把 v6 转发也打开。所有权保存/恢复见 08 §2（步骤 5 补齐）。

import (
	"sort"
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

// reconcileSysctls 把运行时对账到期望集。步骤 4 先写期望值；
// 所有权保存/退出恢复（08 §2）在步骤 5 进这个函数，调用方不变。
func (a *applier) reconcileSysctls(desired map[string]string) {
	a.applySysctlValues(desired)
}
