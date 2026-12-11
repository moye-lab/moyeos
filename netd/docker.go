package main

// Docker 共存（docs/1.0.2/02 §3、08 §3/§6(a)）：Docker 的 iptables
// FORWARD 默认 DROP 会丢 MoyeOS 转发包（本机 nft 表 accept 不能覆盖
// 其他表的 drop），故在 Docker 预留的 DOCKER-USER 链放行，规则带
// comment=moyeos。1.0.2 参数化为接口对：主路由 LAN↔WAN(/WAN2)，
// 旁路由同口进出；清理时按 comment 逐条只删自己的，Docker 与用户
// 规则原样保留，绝不 flush 链/表。

import (
	"strconv"
	"strings"

	"moyeos/internal/ipc"
)

type dockerUserRule struct {
	in, out     string
	established bool
}

func dockerUserRulesFor(cfg ipc.Config) []dockerUserRule {
	switch effectiveMode(cfg) {
	case ipc.ModeBypass:
		if cfg.Bypass == nil {
			return nil
		}
		x := cfg.Bypass.Interface
		// 同口进出：正向一条其实覆盖回程，established 一条保留与
		// 主路由同形（读规则的人不用猜回程谁放的），无害冗余。
		return []dockerUserRule{{x, x, false}, {x, x, true}}
	case ipc.ModeRouter:
		wan, lan := wanIface(cfg), lanIface(cfg)
		if wan == nil || lan == nil {
			return nil
		}
		rules := []dockerUserRule{{lan.Name, wan.Name, false}, {wan.Name, lan.Name, true}}
		if wan2 := wan2Iface(cfg); wan2 != nil {
			// 1.0.1 只放了主 WAN：Docker 在跑时故障切换到 WAN2 的
			// 转发会被 FORWARD DROP 吃掉，这里补齐（运行时规则，
			// 不在 golden 生成文件里）。
			rules = append(rules,
				dockerUserRule{lan.Name, wan2.Name, false},
				dockerUserRule{wan2.Name, lan.Name, true})
		}
		return rules
	}
	return nil
}

func (r dockerUserRule) argv() []string {
	args := []string{"-i", r.in, "-o", r.out}
	if r.established {
		args = append(args, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED")
	}
	return append(args, "-m", "comment", "--comment", "moyeos", "-j", "ACCEPT")
}

func (a *applier) dockerUserChainExists() bool {
	_, err := a.run("iptables", "-L", "DOCKER-USER", "-n")
	return err == nil
}

// removeMoyeOSDockerUserRules 按 comment=moyeos 逐条删自己的规则
// （含上一模式/上一接口的残留，1.0.1 按当前接口对删会漏）。
// 解析 iptables -S 输出重建 -D argv，固定命令无 shell。
func (a *applier) removeMoyeOSDockerUserRules() {
	out, err := a.run("iptables", "-S", "DOCKER-USER")
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "-A" || fields[1] != "DOCKER-USER" {
			continue
		}
		mine := false
		for i, f := range fields {
			if f == "--comment" && i+1 < len(fields) &&
				strings.Trim(fields[i+1], `"`) == "moyeos" {
				mine = true
			}
		}
		if !mine {
			continue
		}
		args := append([]string{"-D", "DOCKER-USER"}, fields[2:]...)
		for i := range args {
			args[i] = strings.Trim(args[i], `"`)
		}
		_, _ = a.run("iptables", args...)
	}
}

// ensureDockerUserRules 对账到目标模式的规则集：先清自己的旧规则
// 再按序插入。Docker 未运行/无链时静默跳过——Docker 之后启动会
// 自己建链，MoyeOS 规则要等下次 apply/bootRecover 才补，阶段 3
// 真 Docker 验收要实测这条（08 §6(a) 第 4 项，不许假设存活）。
func (a *applier) ensureDockerUserRules(cfg ipc.Config) {
	if !a.dockerUserChainExists() {
		return
	}
	a.removeMoyeOSDockerUserRules()
	for i, rule := range dockerUserRulesFor(cfg) {
		args := append([]string{"-I", "DOCKER-USER", strconv.Itoa(i + 1)}, rule.argv()...)
		_, _ = a.run("iptables", args...)
	}
}

// removeMoyeOSFirewall 是无 nft 生成文件时的运行时收尾（08 §3）：
// 停用服务、显式删自己的表（oneshot 停掉不清表）、清 DOCKER-USER
// 里自己的规则。其他表/链一律不碰。
func (a *applier) removeMoyeOSFirewall() {
	_, _ = a.run("systemctl", "disable", "--now", "moyeos-nftables")
	_, _ = a.run("nft", "delete", "table", "inet", "moyeos") // 不存在时报错，忽略
	if a.dockerUserChainExists() {
		a.removeMoyeOSDockerUserRules()
	}
}
