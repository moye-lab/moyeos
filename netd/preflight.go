package main

// 1.0.2 应用前预检与旁路由健康检查（docs/1.0.2/02 §4、08 §5）。
// 口径：ARP/邻居是同网段真证据；ping 只作正向佐证，不通≠不存在；
// 无应答报 unknown/warning，不制造假冲突也不报"空闲"。外部命令
// 全部固定 argv（ip/ping/systemctl）；ARP 用 netd 自己的 AF_PACKET
// 原始套接字（镜像没装 arping，root 本来就有权限）。

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"

	"moyeos/internal/ipc"
)

// ---- 探针默认值（测试经 applier 字段注入）----

func (a *applier) probeARP(iface string, ip net.IP) (string, error) {
	if a.arpProbe != nil {
		return a.arpProbe(iface, ip)
	}
	return realARPProbe(iface, ip)
}

func (a *applier) addrsOf(name string) ([]string, error) {
	if a.interfaceAddrs != nil {
		return a.interfaceAddrs(name)
	}
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, ad := range addrs {
		out = append(out, ad.String())
	}
	return out, nil
}

func (a *applier) macOf(name string) string {
	if a.interfaceMAC != nil {
		return a.interfaceMAC(name)
	}
	if iface, err := net.InterfaceByName(name); err == nil {
		return iface.HardwareAddr.String()
	}
	return ""
}

func (a *applier) ownIPs() []string {
	if a.localIPs != nil {
		return a.localIPs()
	}
	var out []string
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		for _, ad := range addrs {
			if ip, _, err := net.ParseCIDR(ad.String()); err == nil {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

func (a *applier) probeDNS(server string) error {
	if a.dnsProbe != nil {
		return a.dnsProbe(server)
	}
	return realDNSProbe(server)
}

// gatewayReachable：ARP 应答或 ping 通才算可达；都不行返回
// reachable=false + 说明——调用方按 08 §5 报 unknown，不报不存在。
func (a *applier) gatewayReachable(iface, gateway string) (bool, string) {
	if mac, err := a.probeARP(iface, net.ParseIP(gateway)); err == nil && mac != "" {
		return true, "ARP reply from " + mac
	}
	if _, err := a.run("ping", "-c", "1", "-W", "2", "-I", iface, gateway); err == nil {
		return true, "ping reply (no ARP reply captured)"
	}
	return false, "no ARP reply and ping unanswered (many routers ignore ICMP; this does not prove the gateway is absent)"
}

// ---- 预检 ----

func (s *server) preflight(cfg ipc.Config) ipc.PreflightResult {
	a := s.applier
	res := ipc.PreflightResult{Mode: effectiveMode(cfg), NewManagementIP: managementIP(cfg)}
	if cur, err := s.store.load(); err == nil {
		res.CurrentManagementIP = managementIP(cur)
	}
	res.ManagementIPChanges = res.CurrentManagementIP != res.NewManagementIP
	add := func(name, status, detail string) {
		res.Checks = append(res.Checks, ipc.PreflightCheck{Name: name, Status: status, Detail: detail})
		if status == "error" {
			res.Blocking = true
		}
	}
	if err := validateConfig(cfg); err != nil {
		add("validation", "error", err.Error())
		return res
	}
	add("validation", "ok", "config valid for mode "+res.Mode)

	// 要查存在性的接口与静态地址冲突目标，按模式取。
	type target struct{ iface, addr, gateway string }
	var targets []target
	switch res.Mode {
	case ipc.ModeBypass:
		targets = append(targets, target{cfg.Bypass.Interface, managementIP(cfg), cfg.Bypass.Gateway})
	case ipc.ModeRouter:
		for _, ic := range cfg.Interfaces {
			if ic.Role == ipc.RoleWAN || ic.Role == ipc.RoleWAN2 || ic.Role == ipc.RoleLAN {
				t := target{iface: ic.Name}
				if ic.IPv4.Mode == "static" {
					if ip, ipnet, err := net.ParseCIDR(ic.IPv4.Address); err == nil {
						t.addr = ip.String()
						// 1.0.1 校验缺口在预检补（不进 validateConfig，
						// 免得旧保存配置严格加载时变 config_load_failed）。
						if ic.IPv4.Gateway != "" && !ipnet.Contains(net.ParseIP(ic.IPv4.Gateway)) {
							add("gateway", "error", fmt.Sprintf("%s gateway %s is outside subnet %s", ic.Name, ic.IPv4.Gateway, ipnet))
						}
					}
					t.gateway = ic.IPv4.Gateway
				}
				targets = append(targets, t)
			}
		}
	}
	own := map[string]bool{}
	for _, ip := range a.ownIPs() {
		own[ip] = true
	}
	for _, t := range targets {
		if _, err := a.addrsOf(t.iface); err != nil {
			add("interface", "error", fmt.Sprintf("interface %s not found on this machine", t.iface))
			continue
		}
		add("interface", "ok", "interface "+t.iface+" exists")
		if t.addr != "" {
			switch {
			case own[t.addr]:
				// 同 IP 改网关/改模式是常事，本机持有不是冲突（08 §5）。
				add("address_conflict", "ok", t.addr+" is already held by this host")
			default:
				mac, err := a.probeARP(t.iface, net.ParseIP(t.addr))
				switch {
				case err != nil:
					add("address_conflict", "unknown", "ARP probe failed: "+err.Error())
				case mac == "":
					add("address_conflict", "warning", "no ARP reply for "+t.addr+" (no_reply: likely free, but a powered-off or filtering host would also stay silent)")
				case strings.EqualFold(mac, a.macOf(t.iface)):
					add("address_conflict", "ok", "ARP reply is this host's own MAC")
				default:
					add("address_conflict", "error", fmt.Sprintf("%s is already in use by %s", t.addr, mac))
				}
			}
		}
		if t.gateway != "" && res.Mode == ipc.ModeBypass {
			if ok, detail := a.gatewayReachable(t.iface, t.gateway); ok {
				add("gateway", "ok", "gateway "+t.gateway+" reachable: "+detail)
			} else {
				add("gateway", "unknown", "gateway "+t.gateway+": "+detail)
			}
		}
	}
	if res.ManagementIPChanges {
		add("management_ip", "warning", fmt.Sprintf("management IP changes %q -> %q; remote apply must use the 180s confirmation window",
			res.CurrentManagementIP, res.NewManagementIP))
	} else {
		add("management_ip", "ok", "management IP unchanged")
	}
	return res
}

// ---- 旁路由健康检查（02 §4）----

// bypassHealthCheck：地址在接口上、默认路由经网关、网关 ARP/ping
// 可达、DNS 服务有响应（moyeos 查管理 IP:53 且 dnsmasq active，
// upstream 查主路由）。任一失败走现有快照回滚。注意这仍只是本机
// 视角——远程可达由 180 秒确认窗口证明（08 §1）。
func (a *applier) bypassHealthCheck(cfg ipc.Config) error {
	b := cfg.Bypass
	want := managementIP(cfg)
	deadline := time.Now().Add(a.healthWait)
	var lastErr error
	for {
		lastErr = a.bypassHealthOnce(cfg, b, want)
		if lastErr == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return lastErr
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (a *applier) bypassHealthOnce(cfg ipc.Config, b *ipc.BypassConfig, want string) error {
	addrs, err := a.addrsOf(b.Interface)
	if err != nil {
		return fmt.Errorf("bypass interface %s not found", b.Interface)
	}
	found := false
	for _, ad := range addrs {
		if strings.HasPrefix(ad, want+"/") {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("bypass interface %s does not have %s yet", b.Interface, want)
	}
	out, err := a.run("ip", "-4", "route", "show", "default", "dev", b.Interface)
	if err != nil || !strings.Contains(out, "via "+b.Gateway) {
		return fmt.Errorf("default route via %s on %s not present: %s", b.Gateway, b.Interface, out)
	}
	if ok, detail := a.gatewayReachable(b.Interface, b.Gateway); !ok {
		return fmt.Errorf("gateway %s not answering: %s", b.Gateway, detail)
	}
	dnsServer := b.Gateway
	if b.DNSMode == ipc.DNSModeMoyeOS {
		if out, err := a.run("systemctl", "is-active", "moyeos-dnsmasq"); err != nil || out != "active" {
			return fmt.Errorf("moyeos-dnsmasq not active: %s", out)
		}
		dnsServer = want
	}
	if err := a.probeDNS(dnsServer); err != nil {
		return fmt.Errorf("DNS server %s not responding: %w", dnsServer, err)
	}
	return nil
}

// ---- ARP 原始探测（AF_PACKET，无 arping 依赖）----

func htons(v uint16) uint16 {
	var buf [2]byte
	binary.BigEndian.PutUint16(buf[:], v)
	return binary.LittleEndian.Uint16(buf[:])
}

// arpRequestFrame 构造以太网+ARP 请求帧（纯函数，单测锁格式）。
func arpRequestFrame(srcMAC net.HardwareAddr, srcIP, dstIP net.IP) []byte {
	frame := make([]byte, 42)
	for i := 0; i < 6; i++ {
		frame[i] = 0xff // 广播
	}
	copy(frame[6:12], srcMAC)
	binary.BigEndian.PutUint16(frame[12:14], 0x0806)
	arp := frame[14:]
	binary.BigEndian.PutUint16(arp[0:2], 1)      // Ethernet
	binary.BigEndian.PutUint16(arp[2:4], 0x0800) // IPv4
	arp[4], arp[5] = 6, 4
	binary.BigEndian.PutUint16(arp[6:8], 1) // request
	copy(arp[8:14], srcMAC)
	copy(arp[14:18], srcIP.To4())
	// arp[18:24] 目标 MAC 全零
	copy(arp[24:28], dstIP.To4())
	return frame
}

// parseARPReply 校验一帧是否为 target 的 ARP 应答，返回应答 MAC。
func parseARPReply(frame []byte, target net.IP) (string, bool) {
	if len(frame) < 42 || binary.BigEndian.Uint16(frame[12:14]) != 0x0806 {
		return "", false
	}
	arp := frame[14:]
	if binary.BigEndian.Uint16(arp[6:8]) != 2 { // reply
		return "", false
	}
	if !net.IP(arp[14:18]).Equal(target.To4()) {
		return "", false
	}
	return net.HardwareAddr(arp[8:14]).String(), true
}

// realARPProbe 在接口上发 ARP 请求等应答。无应答返回 ("", nil)——
// 不确定就是不确定，调用方按 08 §5 报 warning/unknown。
func realARPProbe(ifaceName string, target net.IP) (string, error) {
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return "", err
	}
	if len(iface.HardwareAddr) != 6 || target.To4() == nil {
		return "", fmt.Errorf("interface %s has no Ethernet MAC or target not IPv4", ifaceName)
	}
	srcIP := net.IPv4zero // 接口无 v4 地址时用 0.0.0.0 探测（RFC 5227 形态）
	if addrs, err := iface.Addrs(); err == nil {
		for _, ad := range addrs {
			if ip, _, err := net.ParseCIDR(ad.String()); err == nil && ip.To4() != nil {
				srcIP = ip
				break
			}
		}
	}
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(0x0806)))
	if err != nil {
		return "", fmt.Errorf("AF_PACKET socket: %w", err)
	}
	defer syscall.Close(fd)
	sa := &syscall.SockaddrLinklayer{Protocol: htons(0x0806), Ifindex: iface.Index, Halen: 6}
	for i := 0; i < 6; i++ {
		sa.Addr[i] = 0xff
	}
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: htons(0x0806), Ifindex: iface.Index}); err != nil {
		return "", fmt.Errorf("bind AF_PACKET: %w", err)
	}
	frame := arpRequestFrame(iface.HardwareAddr, srcIP, target)
	buf := make([]byte, 1514)
	for attempt := 0; attempt < 2; attempt++ {
		if err := syscall.Sendto(fd, frame, 0, sa); err != nil {
			return "", fmt.Errorf("send ARP: %w", err)
		}
		tv := syscall.Timeval{Sec: 0, Usec: 700_000}
		_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
		deadline := time.Now().Add(700 * time.Millisecond)
		for time.Now().Before(deadline) {
			n, _, err := syscall.Recvfrom(fd, buf, 0)
			if err != nil {
				break // 超时或错误：下一轮/放弃
			}
			if mac, ok := parseARPReply(buf[:n], target); ok {
				return mac, nil
			}
		}
	}
	return "", nil
}

// ---- DNS 响应探测 ----

// realDNSProbe 向 server:53 发一个 A 查询，要求收到 ID 匹配的
// 应答（SERVFAIL 也算"服务在"——解析质量是阶段 3 VM 真解析验收，
// 健康检查不拿外网可达性当回滚理由）。
func realDNSProbe(server string) error {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(server, "53"), 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	query := dnsQuery(0x4d59, "example.com")
	if _, err := conn.Write(query); err != nil {
		return err
	}
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil {
		return err
	}
	if n < 12 || binary.BigEndian.Uint16(buf[0:2]) != 0x4d59 || buf[2]&0x80 == 0 {
		return fmt.Errorf("malformed DNS response from %s", server)
	}
	return nil
}

func dnsQuery(id uint16, name string) []byte {
	var q []byte
	hdr := make([]byte, 12)
	binary.BigEndian.PutUint16(hdr[0:2], id)
	binary.BigEndian.PutUint16(hdr[2:4], 0x0100) // RD
	binary.BigEndian.PutUint16(hdr[4:6], 1)
	q = append(q, hdr...)
	for _, label := range strings.Split(name, ".") {
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	q = append(q, 0, 0, 1, 0, 1) // 根 + A + IN
	return q
}
