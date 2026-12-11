package main

// Docker 共存（docs/1.0.2/02 §3、08 §3/§6(a)）：Docker 的 iptables
// FORWARD 默认 DROP 会丢 MoyeOS 转发包（本机 nft 表 accept 不能覆盖
// 其他表的 drop），故在 Docker 预留的 DOCKER-USER 链放行，规则带
// comment=moyeos。1.0.2 参数化为接口对：主路由 LAN↔WAN(/WAN2)，
// 旁路由同口进出；清理时按 comment 逐条只删自己的，Docker 与用户
// 规则原样保留，绝不 flush 链/表。

import (
	"log"
	"strconv"
	"strings"
	"time"

	"moyeos/internal/ipc"
)

// nft 侧的 Docker 桥放行（旁路由/主路由共用一份，防再漂移）。
// MoyeOS 的 nft input/forward 默认 drop：不放行桥，容器出网、
// 发布端口、容器 DNS 全死（旁路由阶段 3 Part B、主路由 Part C
// 真 VM 先后实证：LAN 客户端全通，容器 egress 超时、LAN 访问
// 发布端口超时）。放行 nft 不等于放行一切——Docker 自己的
// iptables FORWARD 仍在闸口（policy DROP + DOCKER 链只放 DNAT
// 过的发布端口与 established），WAN 直打 172.17 容器地址仍被
// iptables 丢；nft accept 覆盖不了别的表的 drop。
// 通配符接口名不进集合（nft 版本间集合通配支持不一），拆独立规则。
const dockerBridgeForwardRules = "\t\tiifname \"docker0\" counter accept comment \"moyeos-docker-bridge\"\n" +
	"\t\tiifname \"br-*\" counter accept comment \"moyeos-docker-bridge\"\n" +
	"\t\toifname \"docker0\" counter accept comment \"moyeos-docker-bridge\"\n" +
	"\t\toifname \"br-*\" counter accept comment \"moyeos-docker-bridge\"\n"

// 容器经管理/LAN IP 查本机 dnsmasq（resolv.conf 第二行，见
// dnsServersForHost）：input 默认 drop 不放行 Docker 桥到 53，
// 容器 DNS 照样死。只在 dnsmasq 真在跑时生成。
const dockerDNSInputRules = "\t\tiifname \"docker0\" udp dport 53 accept comment \"moyeos-docker-dns\"\n" +
	"\t\tiifname \"docker0\" tcp dport 53 accept comment \"moyeos-docker-dns\"\n" +
	"\t\tiifname \"br-*\" udp dport 53 accept comment \"moyeos-docker-dns\"\n" +
	"\t\tiifname \"br-*\" tcp dport 53 accept comment \"moyeos-docker-dns\"\n"

type dockerUserRule struct {
	in, out     string
	established bool
	// 端口转发专用（阶段 3 Part C 真 VM 裁定）：WAN->LAN 的
	// established 一条只放回程，DNAT 后的新连接仍被 Docker 的
	// FORWARD DROP 吃掉——Docker 在跑时端口转发全死（1.0.1
	// 验收那轮 FORWARD 恰好 ACCEPT、DOCKER-USER 还空着，侥幸
	// 过的）。按 nft 的 moyeos-pf 同形逐条放，不整段放 WAN->LAN。
	proto string
	daddr string
	dport int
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
		return []dockerUserRule{{in: x, out: x}, {in: x, out: x, established: true}}
	case ipc.ModeRouter:
		wan, lan := wanIface(cfg), lanIface(cfg)
		if wan == nil || lan == nil {
			return nil
		}
		rules := []dockerUserRule{{in: lan.Name, out: wan.Name}, {in: wan.Name, out: lan.Name, established: true}}
		if wan2 := wan2Iface(cfg); wan2 != nil {
			// 1.0.1 只放了主 WAN：Docker 在跑时故障切换到 WAN2 的
			// 转发会被 FORWARD DROP 吃掉，这里补齐（运行时规则，
			// 不在 golden 生成文件里）。
			rules = append(rules,
				dockerUserRule{in: lan.Name, out: wan2.Name},
				dockerUserRule{in: wan2.Name, out: lan.Name, established: true})
		}
		for _, pf := range cfg.PortForwards {
			if !pf.Enabled {
				continue
			}
			protos := []string{pf.Proto}
			if pf.Proto == "tcpudp" {
				protos = []string{"tcp", "udp"}
			}
			for _, p := range protos {
				rules = append(rules, dockerUserRule{in: wan.Name, out: lan.Name,
					proto: p, daddr: pf.LANIP, dport: pf.LANPort})
			}
		}
		return rules
	}
	return nil
}

func (r dockerUserRule) argv() []string {
	args := []string{"-i", r.in, "-o", r.out}
	if r.daddr != "" {
		args = append(args, "-d", r.daddr)
	}
	if r.proto != "" {
		args = append(args, "-p", r.proto, "-m", r.proto,
			"--dport", strconv.Itoa(r.dport))
	}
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
// 再按序插入。Docker 未运行/无链时静默跳过——阶段 3 Part B 实证
// 开机时 bootRecover 正是这样跳过的（Docker 晚一分钟建桥），
// 缺口由文件尾的周期对账补，不靠下次 apply。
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

// ---- DOCKER-USER 周期对账（阶段 3 Part B 真 VM 裁定）----
//
// Docker 重启会保留 DOCKER-USER 里的 MoyeOS 规则（实证），但开机
// 顺序是反的：netd After=local-fs、bootRecover 在 docker 建桥前
// 就跑完（实测 20:22:47 re-applied，docker0 20:23:47 才有），
// ensureDockerUserRules 看到无链静默跳过，此后 Docker 的 FORWARD
// DROP 吃掉全部 MoyeOS 转发，直到有人重新 apply——每次重启必中。
// 同理 Docker 后装/后启动、链被外部 flush 都一样。解法不是把
// netd 排到 docker 后面（转发不该等 Docker，Docker 坏了网络更不
// 该跟着坏），而是 netd 周期对账：链在、自己的规则不在/不对，
// 就按当前配置补齐；链不在或规则已对，什么都不做。只动
// comment=moyeos 的规则，与 apply 同一条 ensure 路径，applyMu
// 串行防与 apply/回滚互踩。

const dockerReconcileInterval = 15 * time.Second

// dockerUserRulesOK 判断现有 DOCKER-USER 里 MoyeOS 规则是否正是
// 目标集（接口对+established 逐条对，顺序不论；多一条旧模式残留
// 也算不对）。
func (a *applier) dockerUserRulesOK(cfg ipc.Config) bool {
	out, err := a.run("iptables", "-S", "DOCKER-USER")
	if err != nil {
		return false
	}
	var mine []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "--comment moyeos") {
			mine = append(mine, line)
		}
	}
	want := dockerUserRulesFor(cfg)
	if len(mine) != len(want) {
		return false
	}
	for _, r := range want {
		found := false
		for _, line := range mine {
			if strings.Contains(line, "-i "+r.in+" ") &&
				strings.Contains(line, "-o "+r.out+" ") &&
				strings.Contains(line, "RELATED,ESTABLISHED") == r.established &&
				(r.proto == "") == !strings.Contains(line, "--dport ") &&
				(r.proto == "" || (strings.Contains(line, "-p "+r.proto+" ") &&
					strings.Contains(line, "-d "+r.daddr) &&
					strings.Contains(line, "--dport "+strconv.Itoa(r.dport)+" "))) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// reconcileDockerUserRules 一轮对账，返回是否真补了规则。
func (s *server) reconcileDockerUserRules() bool {
	cfg, err := s.store.load()
	if err != nil || len(dockerUserRulesFor(cfg)) == 0 {
		return false // 桌面/未选/配置读不懂：没有要对账的
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	// 锁内重读：等锁期间配置可能已被 apply/回滚换掉。
	cfg, err = s.store.load()
	if err != nil || len(dockerUserRulesFor(cfg)) == 0 {
		return false
	}
	if !s.applier.dockerUserChainExists() || s.applier.dockerUserRulesOK(cfg) {
		return false
	}
	s.applier.ensureDockerUserRules(cfg)
	log.Printf("docker reconciliation: DOCKER-USER moyeos rules restored for mode %s "+
		"(Docker started after netd, or chain was flushed)", effectiveMode(cfg))
	return true
}

func (s *server) dockerReconcileLoop() {
	t := time.NewTicker(dockerReconcileInterval)
	defer t.Stop()
	for range t.C {
		s.reconcileDockerUserRules()
	}
}
