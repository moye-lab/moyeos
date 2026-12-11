#!/usr/bin/env python3
"""MoyeOS 1.0.2 步骤 7：单网卡旁路由三机 netns 拓扑（开发期证据，不是 VM 验收）。

拓扑（05 §3 的 netns 版）：

    [internet] 198.51.100.10  UDP 回显 + 权威 DNS
        │ veth
    [upstream 主路由] WAN 198.51.100.1 / LAN 203.0.113.1  DHCP+DNS+转发
        │ 同一二层（用户态学习型交换机，兼抓包）
    [moyeos 旁路由] 单口 enp1s0 203.0.113.2   [client] DHCP 拿 .100，网关手动改 .2

真 / 替代 / 测不了（如实分级，报告里逐项标）：

  真：内核网络命名空间、veth、ARP、路由、同口转发、sysctl、ICMP Redirect
      行为、DHCP/DNS/UDP 协议报文、帧级抓包；旁路由配置是 netd 代码
      真生成的文件（netd/export_configs_test.go 导出），脚本解析
      bypass.network / sysctl / dnsmasq.conf 原文下发，不手写冒充。
  替代：二层交换机（沙箱内核无 bridge 模块，用户态 AF_PACKET 学习型
      交换，帧是真帧）；dnsmasq（沙箱没装，Python DNS 转发器按生成
      配置的 listen/server 跑）；主路由 DHCP/DNS（Python 服务，真协议）；
      主路由 NAT（见下，用回程路由替代）；networkd/NM/systemd 不在
      netns 里跑，地址/路由由脚本按生成文件等价下发。
  测不了（沙箱硬限制，脚本会实测并记录，不假设）：nftables/iptables
      ——NETLINK_NETFILTER 被 seccomp 拦（EPERM）、legacy 表不存在，
      所以 masquerade、防火墙默认 drop、DOCKER-USER、真 Docker
      （沙箱无 docker）全部未测，留阶段 3 VM。没有 NAT 时回程必然
      由主路由直达客户端，脚本把这个现象抓下来作为"NAT 是承重件"
      的证据，绝不把直达回程报成旁路由回程通过。TCP/HTTP 同样未测：
      seccomp 拦私网 connect（EPERM）、把非回环 TCP 重写去出站代理、
      UDP sendto 全拦（连回环都 EPERM；127/8 转发又被内核丢），
      均实测。所以局域网用 TEST-NET-3 寻址替代私网，流量是真 ICMP
      （内核栈）+ 裸帧 UDP（端点裸套接字、转发是内核路由）。

沙箱适配：setns 被拦、ip netns 用不了，所以每个节点是 unshare -n 的
常驻 agent 进程（unix socket 收命令），协调进程在 user+mount+net
namespace 里建 veth 并按 pid 分发。正常 Linux 上同样能跑（需 root 或
非特权 userns）。用法：python3 tests/netns_bypass_test.py [--tmp DIR]（日志/抓包/结果 JSON 落 DIR）
"""
import json, os, select, socket, struct, subprocess, sys, threading, time

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
LAN = "203.0.113"  # TEST-NET-3：沙箱 seccomp 拦私网/TCP 重写代理/UDP sendto（实测），流量走 ICMP+裸帧 UDP
UP, BYPASS, CLIENT, INET = f"{LAN}.1", f"{LAN}.2", f"{LAN}.100", "198.51.100.10"
MACS = {"upstream": "52:54:00:31:00:01", "upstream_wan": "52:54:00:31:00:11",
        "moyeos": "52:54:00:31:00:02",
        "client": "52:54:00:31:00:64", "internet": "52:54:00:31:00:10"}
RESULTS = []  # (item, status, evidence) status: PASS/FAIL/未测/观察

def record(item, status, evidence):
    RESULTS.append((item, status, evidence))
    print(f"[{status}] {item} — {evidence}", flush=True)

# ---------------------------------------------------------------- agents
def agent_main(sock_path):
    for k in list(os.environ):
        if "proxy" in k.lower():
            del os.environ[k]
    if os.path.exists(sock_path):
        os.unlink(sock_path)
    srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    srv.bind(sock_path); srv.listen(4)
    open(sock_path + ".ready", "w").write(str(os.getpid()))
    while True:
        conn, _ = srv.accept()
        data = b""
        while not data.endswith(b"\n"):
            chunk = conn.recv(65536)
            if not chunk:
                break
            data += chunk
        req = json.loads(data or b"{}")
        if req.get("cmd") == "__exit__":
            # 收掉本 namespace 里自己拉起的服务，别留残留进程
            mine = os.readlink("/proc/self/ns/net")
            for pid in os.listdir("/proc"):
                if not pid.isdigit() or int(pid) == os.getpid():
                    continue
                try:
                    if os.readlink(f"/proc/{pid}/ns/net") == mine and \
                            b"netns_bypass_test" in open(f"/proc/{pid}/cmdline", "rb").read():
                        os.kill(int(pid), 9)
                except OSError:
                    pass
            return
        try:
            p = subprocess.run(["bash", "-c", req["cmd"]], capture_output=True,
                               text=True, timeout=req.get("timeout", 30))
            out = {"rc": p.returncode, "out": p.stdout + p.stderr}
        except subprocess.TimeoutExpired as e:
            out = {"rc": 124, "out": f"TIMEOUT {e.stdout or ''}{e.stderr or ''}"}
        conn.sendall((json.dumps(out) + "\n").encode()); conn.close()

class Node:
    def __init__(self, name, tmp):
        self.name, self.sock = name, os.path.join(tmp, name + ".sock")
        self.proc = subprocess.Popen(
            ["unshare", "-n", sys.executable, os.path.abspath(__file__), "--agent", self.sock])
        for _ in range(100):
            if os.path.exists(self.sock + ".ready"):
                break
            time.sleep(0.05)
        self.pid = self.proc.pid

    def run(self, cmd, timeout=30, check=True):
        c = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); c.connect(self.sock)
        c.sendall((json.dumps({"cmd": cmd, "timeout": timeout}) + "\n").encode())
        data = b""
        while not data.endswith(b"\n"):
            chunk = c.recv(65536)
            if not chunk:
                break
            data += chunk
        c.close()
        r = json.loads(data)
        if check and r["rc"] != 0:
            raise RuntimeError(f"{self.name}: {cmd}\nrc={r['rc']} {r['out']}")
        return r["rc"], r["out"].strip()

    def spawn(self, cmd):
        return self.run(f"nohup {cmd} >/tmp/moye-{self.name}-svc.log 2>&1 & echo $!")

# ------------------------------------------------------- 用户态二层交换+抓包
class Switch:
    def __init__(self, ports):
        self.socks, self.table, self.capture, self.phase = {}, {}, [], "setup"
        self.lock = threading.Lock(); self.stop = False
        for p in ports:
            s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
            s.bind((p, 0)); s.setblocking(False)
            self.socks[p] = s

    def describe(self, port, frame):
        if len(frame) < 14:
            return None
        dst = ":".join(f"{b:02x}" for b in frame[0:6])
        src = ":".join(f"{b:02x}" for b in frame[6:12])
        et = struct.unpack("!H", frame[12:14])[0]
        d = {"phase": self.phase, "in": port, "src_mac": src, "dst_mac": dst, "eth": hex(et)}
        if et == 0x0800 and len(frame) >= 34:
            ip = frame[14:]; ihl = (ip[0] & 0xF) * 4
            d.update(src_ip=socket.inet_ntoa(ip[12:16]), dst_ip=socket.inet_ntoa(ip[16:20]),
                     proto=ip[9])
            body = ip[ihl:]
            if ip[9] == 1 and body:
                d["icmp"] = body[0]
            if ip[9] in (6, 17) and len(body) >= 4:
                d["sport"], d["dport"] = struct.unpack("!HH", body[:4])
        return d

    def loop(self):
        while not self.stop:
            r, _, _ = select.select(list(self.socks.values()), [], [], 0.2)
            for s in r:
                port = [p for p, x in self.socks.items() if x is s][0]
                try:
                    frame = s.recv(65535)
                except BlockingIOError:
                    continue
                if len(frame) < 14:
                    continue
                dst, src = frame[0:6], frame[6:12]
                with self.lock:
                    self.table[src] = port
                    desc = self.describe(port, frame)
                    if desc:
                        self.capture.append(desc)
                    target = self.table.get(dst)
                outs = [target] if target and target != port else \
                    [p for p in self.socks if p != port] if not target else []
                for o in outs:
                    try:
                        self.socks[o].send(frame)
                    except OSError:
                        pass

    def frames(self, phase, **kw):
        with self.lock:
            return [f for f in self.capture if f["phase"] == phase
                    and all(f.get(k) == v for k, v in kw.items())]

# ------------------------------------------------------------- 小服务
def dns_name(data, off=12):
    labels = []
    while data[off]:
        n = data[off]; labels.append(data[off+1:off+1+n].decode()); off += n + 1
    return ".".join(labels), off + 1

def _macb(m):
    return bytes(int(x, 16) for x in m.split(":"))

def _udp_frame(src_mac, dst_mac, src_ip, dst_ip, sport, dport, payload):
    udp = struct.pack("!HHHH", sport, dport, 8 + len(payload), 0) + payload
    ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 0x2222, 0, 64, 17, 0,
                     socket.inet_aton(src_ip), socket.inet_aton(dst_ip))
    c = sum(struct.unpack("!10H", ip)); c = (c >> 16) + (c & 0xffff)
    ip = ip[:10] + struct.pack("!H", ~((c >> 16) + c) & 0xffff) + ip[12:]
    return _macb(dst_mac) + _macb(src_mac) + b"\x08\x00" + ip + udp

def _parse_udp(f):
    if len(f) < 42 or f[12:14] != b"\x08\x00" or f[14 + 9] != 17:
        return None
    ihl = (f[14] & 0xF) * 4
    udp = f[14 + ihl:]
    total = struct.unpack("!H", f[16:18])[0]
    return {"src_mac": ":".join(f"{b:02x}" for b in f[6:12]),
            "dst_mac": ":".join(f"{b:02x}" for b in f[0:6]),
            "src_ip": socket.inet_ntoa(f[26:30]), "dst_ip": socket.inet_ntoa(f[30:34]),
            "sport": struct.unpack("!H", udp[0:2])[0],
            "dport": struct.unpack("!H", udp[2:4])[0],
            "payload": udp[8:total - ihl]}

def _raw(iface, timeout=None):
    s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
    s.bind((iface, 0))
    if timeout:
        s.settimeout(timeout)
    return s

def udp_echo_main(iface, ip, mac):
    """上游侧回显服务（替代 HTTP：沙箱 TCP 被重写去代理，见文件头）。"""
    s = _raw(iface)
    while True:
        p = _parse_udp(s.recv(65535))
        if not p or p["dst_ip"] != ip or p["dport"] != 9999 or p["src_mac"] == mac:
            continue
        body = json.dumps({"client": p["src_ip"]}).encode() \
            if p["payload"] == b"WHOAMI" else p["payload"]
        s.send(_udp_frame(mac, p["src_mac"], ip, p["src_ip"], 9999, p["sport"], body))

def _dns_answer(data):
    name, end = dns_name(data)
    qtype = struct.unpack("!H", data[end:end + 2])[0]
    ans = b""
    if name == "test.example" and qtype == 1:
        ans = b"\xc0\x0c" + struct.pack("!HHIH", 1, 1, 60, 4) + socket.inet_aton(INET)
    return data[:2] + struct.pack("!HHHHH", 0x8180, 1, 1 if ans else 0, 0, 0) + data[12:end + 4] + ans

def dns_auth_main(iface, ip, mac):
    s = _raw(iface)
    while True:
        p = _parse_udp(s.recv(65535))
        if not p or p["dst_ip"] != ip or p["dport"] != 53 or p["src_mac"] == mac:
            continue
        s.send(_udp_frame(mac, p["src_mac"], ip, p["src_ip"], 53, p["sport"],
                          _dns_answer(p["payload"])))

def dns_forwarder_main(iface, ip, mac, upstream, out_iface, out_ip, out_mac, next_mac):
    """dnsmasq 替代：收 UDP 53 裸帧、向上游转发、回答案。"""
    s, out = _raw(iface), _raw(out_iface, timeout=4)
    while True:
        p = _parse_udp(s.recv(65535))
        if not p or p["dst_ip"] != ip or p["dport"] != 53 or p["src_mac"] == mac:
            continue
        out.send(_udp_frame(out_mac, next_mac, out_ip, upstream, 40053, 53, p["payload"]))
        resp = None
        try:
            while True:
                q = _parse_udp(out.recv(65535))
                if q and q["dst_ip"] == out_ip and q["dport"] == 40053:
                    resp = q["payload"]; break
        except (TimeoutError, OSError):
            continue
        s.send(_udp_frame(mac, p["src_mac"], ip, p["src_ip"], 53, p["sport"], resp))

def udp_test_main(iface, src_ip, src_mac, gw_mac, dst_ip, count=100):
    """客户端裸帧 UDP：WHOAMI + count 个 1200B 确定性载荷，逐包验回显。"""
    s = _raw(iface, timeout=5)
    def roundtrip(payload, sport=41000):
        s.send(_udp_frame(src_mac, gw_mac, src_ip, dst_ip, sport, 9999, payload))
        while True:
            p = _parse_udp(s.recv(65535))
            if p and p["dst_ip"] == src_ip and p["dport"] == sport and p["src_ip"] == dst_ip:
                return p["payload"]
    who = roundtrip(b"WHOAMI").decode()
    ok = 0
    for i in range(count):
        payload = struct.pack("!I", i) + bytes([i % 251]) * 1196
        if roundtrip(payload, 41001 + i) == payload:
            ok += 1
    print(json.dumps({"whoami": json.loads(who), "echo_ok": ok, "echo_total": count,
                      "bytes": count * 1200}))

def dns_query_raw_main(iface, src_ip, src_mac, dst_mac, server):
    q = struct.pack("!HHHHHH", 0x1234, 0x0100, 1, 0, 0, 0)
    for part in "test.example".split("."):
        q += bytes([len(part)]) + part.encode()
    q += b"\0" + struct.pack("!HH", 1, 1)
    s = _raw(iface, timeout=4)
    s.send(_udp_frame(src_mac, dst_mac, src_ip, server, 42000, 53, q))
    while True:
        p = _parse_udp(s.recv(65535))
        if p and p["dst_ip"] == src_ip and p["dport"] == 42000:
            d = p["payload"]
            print(socket.inet_ntoa(d[-4:]) if struct.unpack("!H", d[6:8])[0] else "NOANSWER")
            return


def dhcp_server_main(iface="enp1s0"):
    # 裸套接字：discover 源地址 0.0.0.0，普通 UDP 栈会丢（真 dnsmasq 同理）
    s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
    s.bind((iface, 0))
    macb = bytes(int(x, 16) for x in MACS["upstream"].split(":"))
    while True:
        f = s.recv(65535)
        if len(f) < 14 + 20 + 8 + 240 or f[12:14] != b"\x08\x00" or f[6:12] == macb:
            continue
        ihl = (f[14] & 0xF) * 4; udp = f[14+ihl:]
        if f[14+9] != 17 or struct.unpack("!H", udp[2:4])[0] != 67:
            continue
        data = udp[8:]
        if data[0] != 1:
            continue
        msg, i = None, 240
        while i < len(data) and data[i] != 255:
            if data[i] == 53:
                msg = data[i+2]
            i += 2 + data[i+1] if data[i] else 1
        if msg not in (1, 3):
            continue
        pkt = bytearray(240)
        pkt[0], pkt[1], pkt[2] = 2, 1, 6
        pkt[4:8] = data[4:8]
        pkt[16:20] = socket.inet_aton(CLIENT)
        pkt[20:24] = socket.inet_aton(UP)
        pkt[28:44] = data[28:44]
        pkt[236:240] = b"\x63\x82\x53\x63"
        opts = bytes([53, 1, 2 if msg == 1 else 5, 54, 4]) + socket.inet_aton(UP) + \
            bytes([1, 4]) + socket.inet_aton("255.255.255.0") + \
            bytes([3, 4]) + socket.inet_aton(UP) + \
            bytes([6, 4]) + socket.inet_aton(UP) + \
            bytes([51, 4]) + struct.pack("!I", 3600) + b"\xff"
        payload = bytes(pkt) + opts
        udp = struct.pack("!HHHH", 67, 68, 8 + len(payload), 0) + payload
        ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 0x4321, 0, 64, 17, 0,
                         socket.inet_aton(UP), b"\xff\xff\xff\xff")
        c = sum(struct.unpack("!10H", ip)); c = (c >> 16) + (c & 0xffff); c = ~((c >> 16) + c) & 0xffff
        ip = ip[:10] + struct.pack("!H", c) + ip[12:]
        s.send(b"\xff" * 6 + macb + b"\x08\x00" + ip + udp)

def dhcp_client_main(iface, mac):
    """AF_PACKET 裸 DHCP discover→offer→request→ack，打印 JSON 租约。"""
    macb = bytes(int(x, 16) for x in mac.split(":"))
    xid = 0x4d4f5945
    s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
    s.bind((iface, 0)); s.settimeout(6)
    def bootp(msg):
        p = bytearray(240); p[0], p[1], p[2] = 1, 1, 6
        p[4:8] = struct.pack("!I", xid)
        p[10:12] = struct.pack("!H", 0x8000)       # broadcast flag
        p[28:34] = macb; p[236:240] = b"\x63\x82\x53\x63"
        opts = bytes([53, 1, msg])
        if msg == 3:
            opts += bytes([50, 4]) + socket.inet_aton(CLIENT) + bytes([54, 4]) + socket.inet_aton(UP)
        return bytes(p) + opts + b"\xff"
    def send(payload):
        udp = struct.pack("!HHHH", 68, 67, 8 + len(payload), 0) + payload
        ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 0x1234, 0, 64, 17, 0,
                         b"\0\0\0\0", b"\xff\xff\xff\xff")
        c = sum(struct.unpack("!10H", ip)); c = (c >> 16) + (c & 0xffff); c = ~((c >> 16) + c) & 0xffff
        ip = ip[:10] + struct.pack("!H", c) + ip[12:]
        s.send(b"\xff" * 6 + macb + b"\x08\x00" + ip + udp)
    def wait(want):
        while True:
            f = s.recv(65535)
            if len(f) < 14 + 20 + 8 + 240 or f[12:14] != b"\x08\x00":
                continue
            ihl = (f[14] & 0xF) * 4; udp = f[14+ihl:]
            if f[14+9] != 17 or struct.unpack("!H", udp[2:4])[0] != 68:
                continue
            p = udp[8:]
            if struct.unpack("!I", p[4:8])[0] != xid:
                continue
            opts, i = {}, 240
            while i < len(p) and p[i] != 255:
                if p[i] == 0:
                    i += 1; continue
                opts[p[i]] = p[i+2:i+2+p[i+1]]; i += 2 + p[i+1]
            if opts.get(53, b"\0")[0] == want:
                return p, opts
    send(bootp(1)); offer, o = wait(2)
    send(bootp(3)); ack, a = wait(5)
    print(json.dumps({
        "yiaddr": socket.inet_ntoa(ack[16:20]), "server": socket.inet_ntoa(a[54]),
        "router": socket.inet_ntoa(a[3]), "dns": socket.inet_ntoa(a[6]),
        "mask": socket.inet_ntoa(a[1]), "offer_server": socket.inet_ntoa(o[54])}))

# ------------------------------------------------------------- 协调
def sh(cmd, check=True):
    p = subprocess.run(["bash", "-c", cmd], capture_output=True, text=True)
    if check and p.returncode:
        raise RuntimeError(f"{cmd}\n{p.stdout}{p.stderr}")
    return p.returncode, (p.stdout + p.stderr).strip()

def parse_kv_file(path):
    out = {}
    for line in open(path):
        line = line.strip()
        if line and not line.startswith(("#", "[")) and "=" in line:
            k, v = line.split("=", 1); out[k.strip()] = v.strip()
    return out

def apply_bypass(node, cfg_dir, variant):
    """按 netd 生成文件原文下发地址/网关/sysctl（networkd 等价步）。"""
    net = parse_kv_file(os.path.join(cfg_dir, variant,
                        "etc/systemd/network/10-moyeos-bypass.network"))
    sysctl = parse_kv_file(os.path.join(cfg_dir, variant,
                           "etc/sysctl.d/10-moyeos-forward.conf"))
    iface, addr, gw = net["Name"], net["Address"], net["Gateway"]
    node.run(f"ip link set {iface} up; ip addr flush dev {iface}; "
             f"ip addr add {addr} dev {iface}; ip route replace default via {gw} dev {iface}")
    for k, v in sysctl.items():
        node.run(f"sysctl -qw {k}={v}")
    return net, sysctl

def main():
    tmp = sys.argv[sys.argv.index("--tmp") + 1]
    cfg_dir = os.path.join(tmp, "configs")
    manifest = json.load(open(os.path.join(cfg_dir, "manifest.json")))
    nodes = {n: Node(n, tmp) for n in ("upstream", "moyeos", "client", "internet")}
    try:
        # veth：交换机口 <-> 各节点单口；upstream WAN <-> internet
        for name in ("upstream", "moyeos", "client"):
            sh(f"ip link add sw-{name} type veth peer name enp1s0 netns {nodes[name].pid}")
            sh(f"ip link set sw-{name} up promisc on")
        sh(f"ip link add enp2s0 netns {nodes['upstream'].pid} type veth "
           f"peer name enp1s0 netns {nodes['internet'].pid}")
        switch = Switch(["sw-upstream", "sw-moyeos", "sw-client"])
        threading.Thread(target=switch.loop, daemon=True).start()
        me = os.path.abspath(__file__)
        for n, node in nodes.items():
            node.run(f"ip link set lo up; ip link set enp1s0 address {MACS[n]}; ip link set enp1s0 up; "
                     "ethtool -K enp1s0 tx off rx off tso off gso off gro off 2>/dev/null; "
                     "ethtool -K enp2s0 tx off rx off tso off gso off gro off 2>/dev/null; "
                     "true")

        inet, up, my, cl = nodes["internet"], nodes["upstream"], nodes["moyeos"], nodes["client"]
        inet.run(f"ip addr add {INET}/24 dev enp1s0; ip route add {LAN}.0/24 via 198.51.100.1")
        inet.spawn(f"{sys.executable} {me} --udp-echo enp1s0 {INET} {MACS['internet']}")
        inet.spawn(f"{sys.executable} {me} --dns-auth enp1s0 {INET} {MACS['internet']}")
        up.run(f"ip link set enp2s0 address {MACS['upstream_wan']}; ip link set enp2s0 up; ip addr add {UP}/24 dev enp1s0; "
               f"ip addr add 198.51.100.1/24 dev enp2s0; sysctl -qw net.ipv4.ip_forward=1; "
               f"sysctl -qw net.ipv4.conf.all.send_redirects=0")
        up.spawn(f"{sys.executable} {me} --dhcp-server")
        up.spawn(f"{sys.executable} {me} --dns-fwd enp1s0 {UP} {MACS['upstream']} {INET} "
                 f"enp2s0 198.51.100.1 {MACS['upstream_wan']} {MACS['internet']}")
        time.sleep(0.5)

        # 沙箱 netfilter 硬限制：实测记录，不假设
        nft_path = os.path.join(cfg_dir, "bypass-moyeos/etc/moyeos/nftables.conf")
        rc, out = my.run(f"nft -c -f {nft_path}", check=False)
        rc2, out2 = my.run("iptables-legacy -t nat -S", check=False)
        rc3, _ = my.run("command -v docker dnsmasq", check=False)
        record("nftables 加载生成规则", "未测" if rc else "PASS",
               f"nft -c rc={rc}: {out[:120]}；iptables-legacy rc={rc2}: {out2[:100]}")
        record("真 Docker / dnsmasq 二进制", "未测" if rc3 else "观察",
               "沙箱无 docker/dnsmasq（command -v 空）" if rc3 else "存在")

        # 旁路由原始 sysctl（清理矩阵的恢复目标）
        _, orig = my.run("sysctl -n net.ipv4.ip_forward net.ipv4.conf.all.send_redirects "
                         "net.ipv4.conf.enp1s0.send_redirects net.ipv4.conf.enp1s0.rp_filter")
        orig = orig.split()
        net, sysctls = apply_bypass(my, cfg_dir, "bypass-moyeos")
        _, now = my.run("sysctl -n net.ipv4.ip_forward net.ipv4.conf.all.send_redirects "
                        "net.ipv4.conf.enp1s0.send_redirects net.ipv4.conf.enp1s0.rp_filter; "
                        "ip -br addr show enp1s0; ip route show default")
        ok = now.splitlines()[0:4] == ["1", "0", "0", "2"] and BYPASS in now and UP in now
        record("生成文件下发（bypass.network+sysctl 原文）", "PASS" if ok else "FAIL",
               f"sysctl={now.splitlines()[:4]}（原值 {orig}）; {now.splitlines()[4:]}")

        dnsconf = parse_kv_file(os.path.join(cfg_dir, "bypass-moyeos/etc/moyeos/dnsmasq.conf"))
        listen = dnsconf["listen-address"].split(",")
        assert "dhcp-range" not in dnsconf
        mgmt = [x for x in listen if x != "127.0.0.1"][0]
        _, dns_pid = my.spawn(f"{sys.executable} {me} --dns-fwd enp1s0 {mgmt} {MACS['moyeos']} "
                              f"{dnsconf['server']} enp1s0 {mgmt} {MACS['moyeos']} {MACS['upstream']}")
        record("旁路由 DNS 配置无 DHCP", "PASS",
               f"dnsmasq.conf listen={listen} server={dnsconf['server']}，无 dhcp-range（服务本体为 Python 替代）")
        time.sleep(0.4)

        # DHCP：客户端只应收到主路由的租约
        switch.phase = "dhcp"
        _, lease = cl.run(f"{sys.executable} {me} --dhcp-client enp1s0 {MACS['client']}", timeout=20)
        lease = json.loads(lease)
        offers = [f for f in switch.frames("dhcp") if f.get("sport") == 67]
        offer_macs = sorted({f["src_mac"] for f in offers})
        ok = lease["yiaddr"] == CLIENT and lease["server"] == UP and offer_macs == [MACS["upstream"]]
        record("DHCP 默认关+主路由租约不受影响", "PASS" if ok else "FAIL",
               f"租约 {lease}；抓包 DHCP 应答源 MAC 只有 {offer_macs}（旁路由没发过）")
        cl.run(f"ip addr add {CLIENT}/24 dev enp1s0; ip route replace default via {BYPASS} dev enp1s0")

        # 同口转发：真 ICMP（内核栈）+ 裸帧 UDP（端点裸、转发内核）
        switch.phase = "forward"
        rc_ping, ping_out = cl.run(f"ping -c 3 -W 2 {INET}", check=False)
        _, udp_out = cl.run(f"{sys.executable} {me} --udp-test enp1s0 {CLIENT} "
                            f"{MACS['client']} {MACS['moyeos']} {INET}", timeout=60)
        udp_res = json.loads(udp_out)
        who = json.dumps(udp_res["whoami"])
        into = [f for f in switch.frames("forward", **{"in": "sw-client"})
                if f.get("dst_mac") == MACS["moyeos"] and f.get("dst_ip") == INET]
        outof = [f for f in switch.frames("forward", **{"in": "sw-moyeos"})
                 if f.get("src_mac") == MACS["moyeos"] and f.get("dst_mac") == MACS["upstream"]
                 and f.get("dst_ip") == INET]
        back_direct = [f for f in switch.frames("forward", **{"in": "sw-upstream"})
                       if f.get("src_ip") == INET and f.get("dst_mac") == MACS["client"]]
        redirects = [f for f in switch.frames("forward") if f.get("icmp") == 5]
        record("客户端经旁路由单口访问上游侧（ICMP+UDP）",
               "PASS" if rc_ping == 0 and into and outof else "FAIL",
               f"ping rc={rc_ping}（ttl 见日志）；进旁路由口 {len(into)} 帧"
               f"（client MAC→bypass MAC, dst {INET}），同口出 {len(outof)} 帧"
               f"（bypass MAC→upstream MAC）；whoami={who}")
        print("--- ping:\n" + ping_out, flush=True)
        record("数据完整（100×1200B UDP 逐包验回显）",
               "PASS" if udp_res["echo_ok"] == udp_res["echo_total"] else "FAIL",
               f"{udp_res}；TCP 大文件/长连接未测（沙箱 TCP 重写去代理）")
        record("TCP/HTTP 经旁路由", "未测",
               "沙箱 seccomp 把非回环 TCP connect 重写去出站代理（netns 内不可达，实测），阶段 3 VM 测")
        record("无 ICMP Redirect（生成 sysctl 生效）", "PASS" if not redirects else "FAIL",
               f"forward 阶段 redirect 帧 {len(redirects)}")
        record("masquerade 源为管理 IP", "未测",
               f"netfilter 不可用（见上）；服务端看到的源是 {udp_res['whoami']['client']} 不是 {BYPASS}，"
               "生成规则 moyeos-bypass-nat 未被内核执行过")
        record("回程经 MoyeOS", "未测",
               f"无 NAT 时回程由主路由直达客户端（抓包直达帧 {len(back_direct)}，预期现象，"
               "证明 masquerade 是承重件）；VM 必须证明 NAT 后回程经旁路由")

        # 对照实验：打开 send_redirects，redirect 必须出现（证明抓包看得见、sysctl 承重）
        switch.phase = "redirect-control"
        my.run("sysctl -qw net.ipv4.conf.all.send_redirects=1; "
               "sysctl -qw net.ipv4.conf.enp1s0.send_redirects=1")
        cl.run(f"ping -c 3 -W 2 {INET}", check=False)
        time.sleep(0.3)
        red = [f for f in switch.frames("redirect-control") if f.get("icmp") == 5]
        _, routes = cl.run("ip route show")
        record("对照：send_redirects=1 时 Redirect 出现", "PASS" if red else "FAIL",
               f"redirect 帧 {len(red)}（源 {red[0]['src_ip'] if red else '-'}）；客户端路由表: {routes!r}")
        apply_bypass(my, cfg_dir, "bypass-moyeos")   # 恢复生成 sysctl
        cl.run(f"ip route flush cache 2>/dev/null; ip route del {INET} 2>/dev/null; "
               f"ip route replace default via {BYPASS} dev enp1s0", check=False)

        # DNS 两种模式 + 本机解析
        switch.phase = "dns-moyeos"
        _, a = cl.run(f"{sys.executable} {me} --dns-query enp1s0 {CLIENT} {MACS['client']} {MACS['moyeos']} {BYPASS}")
        record("DNS moyeos：客户端经管理 IP 解析",
               "PASS" if a == INET else "FAIL",
               f"client->{BYPASS} test.example={a}（转发器按 dnsmasq.conf listen/server；"
               f"manifest host_dns={manifest['bypass-moyeos']['host_dns']}，本机 127.0.0.1 解析"
               "沙箱 UDP 全拦测不了，VM 测 getent）")
        my.run(f"kill {dns_pid}", check=False)
        net2, _ = apply_bypass(my, cfg_dir, "bypass-upstream")
        host_dns = manifest["bypass-upstream"]["host_dns"]
        _, a = cl.run(f"{sys.executable} {me} --dns-query enp1s0 {CLIENT} {MACS['client']} {MACS['upstream']} {UP}")
        _, b = my.run(f"{sys.executable} {me} --dns-query enp1s0 {BYPASS} {MACS['moyeos']} {MACS['upstream']} {host_dns}")
        rc, _ = cl.run(f"{sys.executable} {me} --dns-query enp1s0 {CLIENT} {MACS['client']} {MACS['moyeos']} {BYPASS}", check=False)
        record("DNS upstream：客户端+本机都指主路由，旁路由不答 DNS",
               "PASS" if a == INET and b == INET and host_dns == UP and rc != 0 else "FAIL",
               f"host_dns(manifest)={host_dns}，client={a} host={b}，查旁路由 53 超时 rc={rc}；"
               f"upstream 生成文件 {sorted(manifest['bypass-upstream']['files'])}")

        # 重启恢复等价：拆掉运行时状态，按生成文件重下发
        switch.phase = "restart"
        my.run("ip addr flush dev enp1s0; ip link set enp1s0 down; "
               "sysctl -qw net.ipv4.ip_forward=0; ip link set enp1s0 up; "
               f"ip link set enp1s0 address {MACS['moyeos']}")
        rc, _ = cl.run(f"ping -c 1 -W 2 {INET}", check=False)
        apply_bypass(my, cfg_dir, "bypass-upstream")
        rc2, who2 = cl.run(f"ping -c 2 -W 2 {INET}", check=False)
        record("重启恢复（运行时拆光→按生成文件重下发）",
               "PASS" if rc != 0 and rc2 == 0 else "FAIL",
               f"拆后 ping rc={rc}，重下发后 ping rc={rc2}；systemd bootRecover 本体是 Go 单测+阶段3 VM")
        record("Panel/Center 缺席仍转发", "观察",
               "netns 里从来没有 Panel/Center 进程，转发纯内核——弱证据，VM 杀面板再测才算")

        # 切桌面清理（运行时部分）
        switch.phase = "desktop"
        keys = ["net.ipv4.ip_forward", "net.ipv4.conf.all.send_redirects",
                "net.ipv4.conf.enp1s0.send_redirects", "net.ipv4.conf.enp1s0.rp_filter"]
        my.run("ip addr flush dev enp1s0; ip route flush dev enp1s0 2>/dev/null; " +
               "; ".join(f"sysctl -qw {k}={v}" for k, v in zip(keys, orig)), check=False)
        _, now = my.run("sysctl -n " + " ".join(keys) + "; ip -br addr show enp1s0")
        rc, _ = cl.run(f"ping -c 1 -W 2 {INET}", check=False)
        record("切桌面：sysctl 写回原值+地址清+不再转发",
               "PASS" if now.splitlines()[:4] == orig and rc != 0 else "FAIL",
               f"sysctl {now.splitlines()[:4]}（原值 {orig}），客户端经旧网关 ping rc={rc}；"
               f"桌面生成集 {manifest['desktop']['files']}；nft 表/DOCKER-USER 清理无 netfilter 未测")
        record("Docker 专项（容器出网/重启/清理保留）", "未测",
               "沙箱无 docker 且 netfilter 被拦，连 iptables 结构都模拟不了；阶段 3 VM 五项照 08 §6(a)")
        record("IPv6 不经旁路由", "未测", "netns 拓扑未配 v6 RA；阶段 3 VM 实证记录（已知限制）")

        with open(os.path.join(tmp, "capture.json"), "w") as fh:
            json.dump(switch.capture, fh, indent=1)
        with open(os.path.join(tmp, "results.json"), "w") as fh:
            json.dump([{"item": i, "status": s, "evidence": e} for i, s, e in RESULTS],
                      fh, ensure_ascii=False, indent=1)
        fails = [r for r in RESULTS if r[1] == "FAIL"]
        print(f"\n== {len(RESULTS)} 项：PASS {sum(1 for r in RESULTS if r[1]=='PASS')} / "
              f"FAIL {len(fails)} / 未测 {sum(1 for r in RESULTS if r[1]=='未测')} / "
              f"观察 {sum(1 for r in RESULTS if r[1]=='观察')}")
        return 1 if fails else 0
    finally:
        for node in nodes.values():
            try:
                node.run("__exit__", check=False) if False else None
                c = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); c.connect(node.sock)
                c.sendall(b'{"cmd":"__exit__"}\n'); c.close()
            except Exception:
                node.proc.kill()

if __name__ == "__main__":
    a = sys.argv
    if "--agent" in a:
        agent_main(a[a.index("--agent") + 1])
    elif "--udp-echo" in a:
        i = a.index("--udp-echo"); udp_echo_main(a[i+1], a[i+2], a[i+3])
    elif "--dns-auth" in a:
        i = a.index("--dns-auth"); dns_auth_main(a[i+1], a[i+2], a[i+3])
    elif "--dns-fwd" in a:
        i = a.index("--dns-fwd"); dns_forwarder_main(*a[i+1:i+9])
    elif "--udp-test" in a:
        i = a.index("--udp-test"); udp_test_main(*a[i+1:i+6])
    elif "--dhcp-server" in a:
        dhcp_server_main()
    elif "--dhcp-client" in a:
        i = a.index("--dhcp-client"); dhcp_client_main(a[i+1], a[i+2])
    elif "--dns-query" in a:
        i = a.index("--dns-query"); dns_query_raw_main(*a[i+1:i+6])
    elif os.environ.get("MOYE_NETNS") != "1":
        # 外层：导出真配置 → 进 user+mount+net namespace 重跑自己
        tmp = a[a.index("--tmp") + 1] if "--tmp" in a else os.path.join(REPO, "tests", ".netns-run")
        os.makedirs(tmp, exist_ok=True)
        go = os.path.expanduser("~/workspace/toolchains/go/bin/go")
        env = dict(os.environ, MOYEOS_EXPORT_CONFIGS=os.path.join(tmp, "configs"))
        p = subprocess.run([go if os.path.exists(go) else "go", "test", "./netd/",
                            "-run", "TestExportConfigsForNetns", "-count=1"],
                           cwd=REPO, env=env, capture_output=True, text=True)
        if p.returncode:
            print(p.stdout, p.stderr); sys.exit(2)
        print(f"配置已由 netd 代码导出到 {tmp}/configs")
        os.environ["MOYE_NETNS"] = "1"
        os.execvp("unshare", ["unshare", "-r", "-m", "-n", sys.executable,
                              os.path.abspath(__file__), "--tmp", tmp])
    else:
        sys.exit(main())
