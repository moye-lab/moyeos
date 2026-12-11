#!/usr/bin/env python3
"""MoyeOS 1.0.2 stage3 Part A: single-NIC bypass, real 3-VM core exam.

Topology (ONE virtual L2 segment, QEMU socket hub: upstream listens,
MoyeOS + client connect; multi-peer verified live by DHCP leases):

  [upstream main-router VM] 192.168.31.1/24  real dnsmasq DHCP+DNS,
      ip_forward=1, "internet" 198.51.100.10/32 on lo (HTTP, logs
      source IP), IPv6 fd00:31::1/64 + 2001:db8::10/128 on lo
  [MoyeOS VM] SINGLE NIC, bypass 192.168.31.2/24, gateway .1
  [client VM] DHCP from .1, default gateway manually replaced with .2

Destination 198.51.100.10 is off-subnet, so the client can only reach
it via its default gateway. Evidence is raw: nft counters, upstream
HTTP server source-IP log (masquerade), client AF_PACKET capture
(ICMP Redirect), dnsmasq lease/log, sha256 of a 4MiB download, a 45s
drip long connection. Upstream/client are the 1.0.1-test image booted
init=/bin/bash (same as image/vm-acceptance-1.0.1.py); MoyeOS boots
the stage3 incremental test image normally (systemd/NM/networkd).

Not in Part A: Docker, 180s window, dual-NIC regression, desktop/UI
screenshots. Usage: stage3_bypass_vm.py [logfile]
Dir/ports distinct from stability-72h (14770, vm-tmp/stage3/).
"""
import base64, hashlib, json, os, re, socket, subprocess, sys, threading, time

BASE = "/home/hatch/workspace/moyeos"
D = f"{BASE}/vm-tmp/stage3"
os.environ["PATH"] = f"{BASE}/qemu-root/usr/bin:" + os.environ["PATH"]
os.environ["LD_LIBRARY_PATH"] = f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu:{BASE}/qemu-root/lib/x86_64-linux-gnu"
os.environ["QEMU_MODULE_DIR"] = f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu/qemu"
LOG = open(sys.argv[1] if len(sys.argv) > 1 else f"{D}/partA-evidence.log", "w", encoding="utf-8")
ANSI = re.compile(r'\x1b\[[0-9;?]*[A-Za-z]')
HUB = "127.0.0.1:14770"
NET, GW, ME, INET = "192.168.31", "192.168.31.1", "192.168.31.2", "198.51.100.10"
BIG = bytes((i * 7 + 13) % 251 for i in range(65536)) * 64
BIG_SHA = hashlib.sha256(BIG).hexdigest()

def log(*a):
    s = " ".join(str(x) for x in a)
    print(s, flush=True); LOG.write(s + "\n"); LOG.flush()

def overlay(base, out):
    if os.path.exists(out): os.remove(out)
    subprocess.run(["qemu-img", "create", "-f", "qcow2", "-b", os.path.abspath(base),
                    "-F", "qcow2", out], check=True, capture_output=True)

class VM:
    def __init__(self, name, args, mem="384", smp="1"):
        self.name = name
        serial = f"{D}/{name}.sock"
        for p in (serial, serial + ".mon"):
            if os.path.exists(p): os.remove(p)
        cmd = ["qemu-system-x86_64", "-L", f"{BASE}/qemu-root/usr/share/qemu",
               "-L", f"{BASE}/qemu-root/usr/share/seabios",
               "-L", f"{BASE}/qemu-root/usr/lib/ipxe/qemu", "-m", mem, "-smp", smp,
               "-accel", "tcg,tb-size=64", "-serial", f"unix:{serial},server,nowait", "-display", "none",
               "-monitor", f"unix:{serial}.mon,server,nowait"] + args
        self.proc = subprocess.Popen(cmd, stdout=subprocess.DEVNULL,
                                     stderr=open(f"{D}/{name}-qemu.err", "w"))
        try:  # if host runs out, kernel kills OUR exam VM, never the 72h run
            open(f"/proc/{self.proc.pid}/oom_score_adj", "w").write("800")
        except OSError: pass
        for _ in range(150):
            if os.path.exists(serial): break
            time.sleep(0.2)
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.connect(serial); self.sock.settimeout(1)
        self.buf, self.lock = b"", threading.Lock()
        threading.Thread(target=self._r, daemon=True).start()
        log("VM started", name, "pid", self.proc.pid, "mem", mem)
    def _r(self):
        while True:
            try: data = self.sock.recv(65536)
            except socket.timeout: continue
            except OSError: return
            if not data: return
            with self.lock: self.buf += data
    def text(self):
        with self.lock: return ANSI.sub("", self.buf.decode("utf-8", "replace"))
    def wait(self, marker, timeout=600):
        end = time.time() + timeout
        while time.time() < end:
            if self.proc.poll() is not None:
                log(f"[{self.name}] QEMU DIED rc={self.proc.returncode} (host OOM?)"); return False
            if marker in self.text(): return True
            time.sleep(0.5)
        log(f"[{self.name}] MARKER {marker} TIMEOUT"); return False
    def run(self, cmd, tag, timeout=240):
        with self.lock: self.buf = b""
        log(f"[{self.name}] $ {cmd[:400]}")
        self.sock.sendall((cmd + f"; echo {tag}$((40+2))\n").encode())
        ok = self.wait(tag + "42", timeout)
        out = self.text()
        log(out); log(f"[{self.name}] {tag} {'OK' if ok else 'TIMEOUT'}")
        return ok, out
    def put(self, path, content, tag):
        b64 = base64.b64encode(content.encode()).decode()
        return self.run(f"echo {b64} | base64 -d > {path}", tag, 120)
    def kill(self):
        try: self.proc.kill()
        except OSError: pass

def start_hub():
    """L2 hub speaking the QEMU socket-netdev protocol (4-byte BE
    length + Ethernet frame). QEMU's own socket listen accepts ONE
    peer only (verified live 2026-12-11: second VM got no DHCP/ARP),
    so all three VMs connect here and frames flood to the others,
    like a dumb home switch."""
    import struct
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", 14770)); srv.listen(8)
    peers, plock, count = [], threading.Lock(), [0]
    def handle(c):
        with plock: peers.append(c)
        log("hub peer joined, peers:", len(peers))
        buf = b""
        try:
            while True:
                d = c.recv(65536)
                if not d: break
                buf += d
                while len(buf) >= 4:
                    n = struct.unpack(">I", buf[:4])[0]
                    if len(buf) < 4 + n: break
                    frame, buf = buf[:4 + n], buf[4 + n:]
                    count[0] += 1
                    with plock: others = [x for x in peers if x is not c]
                    for x in others:
                        try: x.sendall(frame)
                        except OSError: pass
        except OSError:
            pass
        with plock:
            if c in peers: peers.remove(c)
        log("hub peer left, frames so far:", count[0])
    def accept():
        while True:
            c, _ = srv.accept(); c.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            threading.Thread(target=handle, args=(c,), daemon=True).start()
    threading.Thread(target=accept, daemon=True).start()
    log("L2 hub listening 127.0.0.1:14770")

results = {}
def check(name, ok, note=""):
    results[name] = "PASS" if ok else "FAIL"
    log(f"RESULT {name}: {results[name]} {note}")

UP_SERVER = '''
import socket, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
BIG = bytes((i*7+13) % 251 for i in range(65536)) * 64
def note(s):
    with open("/tmp/http.log","a") as f: f.write(s+"\\n")
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        src = self.client_address[0]
        note(f"REQ src={src} path={self.path}")
        if self.path == "/big":
            self.send_response(200); self.send_header("Content-Length",str(len(BIG))); self.end_headers()
            self.wfile.write(BIG); return
        if self.path == "/slow":
            self.send_response(200); self.end_headers()
            for i in range(45):
                self.wfile.write(f"chunk{i} ".encode()); self.wfile.flush(); time.sleep(1)
            self.wfile.write(b"SLOW-DONE\\n"); note(f"SLOW-DONE src={src}"); return
        body = f"MOYEOS-INET-OK src={src}\\n".encode()
        self.send_response(200); self.send_header("Content-Length",str(len(body))); self.end_headers()
        self.wfile.write(body)
    def log_message(self,*a): pass
class S6(ThreadingHTTPServer): address_family = socket.AF_INET6
threading.Thread(target=lambda: S6(("2001:db8::10",18081),H).serve_forever(),daemon=True).start()
ThreadingHTTPServer(("198.51.100.10",18081),H).serve_forever()
'''

CAPTURE = '''
import socket, struct, sys
# AF_PACKET capture on ens3: log ICMP (type) + ARP replies; raw evidence
s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
s.bind(("ens3", 0))
out = open("/tmp/cap.log","a",buffering=1)
out.write("CAPTURE-START\\n")
while True:
    f = s.recv(65536)
    if len(f) < 14: continue
    et = struct.unpack(">H", f[12:14])[0]
    if et == 0x0800 and len(f) > 34:
        ihl = (f[14] & 15) * 4
        if f[23] == 1:  # ICMP
            src = socket.inet_ntoa(f[26:30]); dst = socket.inet_ntoa(f[30:34])
            t = f[14+ihl]
            out.write(f"ICMP type={t} src={src} dst={dst}\\n")
    elif et == 0x0806 and len(f) >= 42:
        op = struct.unpack(">H", f[20:22])[0]
        if op == 2:
            out.write(f"ARP-REPLY ip={socket.inet_ntoa(f[28:32])} mac={f[22:28].hex(':')}\\n")
'''

def cfg(dns_mode="moyeos", address=f"{ME}/24", gateway=GW):
    return {"version": 1, "mode": "bypass",
            "bypass": {"interface": "ens3", "address": address,
                       "gateway": gateway, "dns_mode": dns_mode},
            "interfaces": [], "dhcp": {"enabled": False, "lease_seconds": 86400},
            "dns": {"upstreams": [GW]}, "nat_enabled": True, "firewall_enabled": True,
            "ipv6": {"enabled": False, "ra_enabled": False}, "failover": {"enabled": False}}

def api_post(vm, path, obj, tag, timeout=300):
    vm.put(f"/tmp/{tag}.json", json.dumps(obj), tag + "PUT")
    return vm.run(f"curl -s -b /tmp/c.txt -m {timeout-30} -X POST -H 'Content-Type: application/json' "
                  f"-d @/tmp/{tag}.json http://127.0.0.1:8090{path}; echo", tag, timeout)

def main():
    t0 = time.time()
    log("stage3 Part A start", time.strftime("%F %T %Z"), "big sha256", BIG_SHA)
    log(subprocess.run(["free", "-h"], capture_output=True, text=True).stdout)
    log(subprocess.run("ps aux | grep qemu | grep -v grep; uptime", shell=True,
                       capture_output=True, text=True).stdout)
    overlay(f"{D}/MoyeOS-1.0.2-stage3-test-amd64.qcow2", f"{D}/moyeos-overlay.qcow2")
    overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/upstream-overlay.qcow2")
    overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/client-overlay.qcow2")
    start_hub()
    kern = ["-kernel", f"{BASE}/vm-tmp/vmlinuz", "-initrd", f"{BASE}/vm-tmp/initrd.img",
            "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash"]
    up = VM("upstream", ["-drive", f"file={D}/upstream-overlay.qcow2,format=qcow2,if=virtio"] + kern +
            ["-netdev", f"socket,id=lan,connect={HUB}",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:01,addr=0x3"])
    up.wait("root@(none)", 300)
    up.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run", "UMN")
    up.put("/tmp/up.py", UP_SERVER, "UPUT")
    ok, out = up.run(
        "ip link set lo up; ip link set ens3 up; "
        f"ip addr add {GW}/24 dev ens3; ip addr add {INET}/32 dev lo; "
        "ip -6 addr add fd00:31::1/64 dev ens3; ip -6 addr add 2001:db8::10/128 dev lo; "
        "sysctl -w net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1; "
        "nohup python3 /tmp/up.py >/tmp/up.log 2>&1 & sleep 4; cat /tmp/up.log; "
        f"dnsmasq -i ens3 --bind-interfaces --listen-address={GW} --no-resolv --no-hosts "
        f"--address=/moyeos.test/{INET} --address=/moyeos.test/2001:db8::10 "
        f"--dhcp-range={NET}.100,{NET}.200,12h --dhcp-option=3,{GW} --dhcp-option=6,{GW} "
        "--dhcp-leasefile=/tmp/up.leases --log-dhcp --log-facility=/tmp/dnsmasq.log; "
        f"for i in $(seq 1 30); do curl -s -m 5 http://{INET}:18081/ && break; sleep 3; done; cat /tmp/up.log; busybox nslookup moyeos.test {GW}; "
        "ss -lunp | grep -E ':53 |:67 '; command -v tcpdump || echo NO-TCPDUMP; ip -br addr", "USET", 180)
    check("upstream_ready_real_dnsmasq", "MOYEOS-INET-OK" in out and INET in out)

    cl = VM("client", ["-drive", f"file={D}/client-overlay.qcow2,format=qcow2,if=virtio"] + kern +
            ["-netdev", f"socket,id=lan,connect={HUB}",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:13,addr=0x3"])
    cl.wait("root@(none)", 300)
    cl.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run", "CMN")
    ok, out = cl.run("ip link set lo up; ip link set ens3 up; dhcpcd -4 -w -t 60 ens3; "
                     "ip -br addr; ip route", "CDHCP", 240)
    m = re.search(rf"leased ({NET}\.\d+)", out) or re.search(rf"({NET}\.\d+)/24", out)
    cip = m.group(1) if m else ""
    log("client ip:", cip)
    check("client_initial_dhcp_from_main", bool(cip) and f"default via {GW}" in out, cip)

    me = VM("moyeos", ["-drive", f"file={D}/moyeos-overlay.qcow2,format=qcow2,if=virtio",
                       "-netdev", f"socket,id=lan,connect={HUB}",
                       "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:02,addr=0x3"],
            mem="1536", smp="2")  # modest: 72h long-run shares the host cgroup
    ok = me.wait("root@moyeos", 1200)
    # TCG: serial getty arrives minutes before panel/NM finish booting
    me.run("for i in $(seq 1 90); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -q 192.168.31. && break; sleep 5; done; "
           "systemctl is-active moyeos-panel moyeos-netd NetworkManager; curl -s -m 5 http://127.0.0.1:8090/api/v1/health; echo", "WAITBOOT", 900)
    ok2, out = me.run("cat /etc/moyeos-stage3-test-image; ip -br addr; ip route; "
                      "nmcli -t -f DEVICE,STATE,CONNECTION device; "
                      "curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo", "BOOT", 180)
    check("moyeos_boot_single_nic_nm_dhcp", ok and ok2 and f"{NET}." in out and "ens3" in out,
          "NM DHCP lease on same L2 proves socket hub multi-peer")
    ok, out = me.run("curl -s -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
                     "http://127.0.0.1:8090/api/v1/setup; echo; "
                     "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo; "
                     "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/detected; echo",
                     "SETUP", 240)
    check("setup_login_detected", '"setup_done":true' in out and "ens3" in out)

    # IP conflict preflight: address = live client IP
    ok, out = api_post(me, "/api/v1/network/preflight",
                       {"config": cfg(address=f"{cip}/24")}, "PFCONFLICT")
    check("ip_conflict_preflight_blocking",
          '"blocking":true' in out and "address_conflict" in out, f"vs client {cip}")
    ok, out = api_post(me, "/api/v1/network/preflight", {"config": cfg()}, "PFGOOD")
    check("preflight_good_not_blocking", '"blocking":false' in out)

    ok, out = api_post(me, "/api/v1/network/apply", cfg(), "APPLY1", 420)
    check("bypass_apply_api", '"applied_to_network":true' in out)
    ok, out = me.run("ip -br addr; ip route; ip -6 -br addr show ens3; "
                     "networkctl status ens3 --no-pager | head -25; "
                     "nmcli -t -f DEVICE,STATE,CONNECTION device; "
                     "systemctl is-active systemd-networkd NetworkManager moyeos-netd moyeos-dnsmasq moyeos-nftables; "
                     "cat /etc/systemd/network/10-moyeos-bypass.network; "
                     "cat /etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf; "
                     "sysctl net.ipv4.ip_forward net.ipv4.conf.all.send_redirects "
                     "net.ipv4.conf.ens3.send_redirects net.ipv4.conf.ens3.rp_filter net.ipv6.conf.all.forwarding; "
                     "ls /etc/systemd/network/ /etc/moyeos/", "STATE1", 240)
    check("static_ip_and_default", f"{ME}/24" in out and f"default via {GW}" in out)
    check("networkd_nm_ownership", "unmanaged" in out and "systemd-networkd" in out)
    check("sysctl_bypass", "ip_forward = 1" in out and out.count("send_redirects = 0") == 2
          and "rp_filter = 2" in out and "conf.all.forwarding = 0" in out)
    ok, out = me.run("nft list table inet moyeos; echo ---; ss -lunp | grep -E ':53 |:67 '; "
                     "cat /etc/moyeos/dnsmasq.conf; cat /etc/resolv.conf; ls -l /etc/resolv.conf; "
                     "systemctl is-active systemd-resolved; "
                     "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/status; echo", "NFT1", 240)
    check("nft_real_load_masquerade", "masquerade" in out and "moyeos-bypass-forward" in out
          and "policy drop" in out)
    check("dhcp_default_off_no67", not re.search(r":67\s+0\.0\.0\.0", out) and "dhcp-range" not in out)
    check("status_mode_bypass", '"mode":"bypass"' in out)

    # client: manual gateway = MoyeOS, capture on
    cl.put("/tmp/cap.py", CAPTURE, "CPUT")
    ok, out = cl.run("pkill dhcpcd; sleep 1; "
                     f"ip route replace default via {ME} dev ens3; "
                     "nohup python3 /tmp/cap.py >/tmp/cap.err 2>&1 & sleep 2; cat /tmp/cap.err; "
                     "ip route; ip route get " + INET, "CGW", 120)
    check("client_manual_gateway_moyeos", f"default via {ME}" in out)
    ok, out = cl.run(f"ping -c2 -W3 {INET}; curl -s -m 20 http://{INET}:18081/; "
                     f"busybox nslookup moyeos.test {ME}; ip neigh show ens3", "CINET", 180)
    check("client_internet_via_bypass", "MOYEOS-INET-OK" in out)
    check("masquerade_src_is_management_ip", f"src={ME}" in out,
          "upstream HTTP body echoes TCP source")
    check("dns_moyeos_client", INET in out and "moyeos.test" in out)
    ok, out = cl.run(f"time curl -s -m 300 -o /tmp/big http://{INET}:18081/big; "
                     "ls -l /tmp/big; sha256sum /tmp/big", "CBIG", 420)
    check("tcp_big_file_checksum", BIG_SHA in out, "4MiB NAT return path")
    ok, out = cl.run(f"time curl -s -m 180 http://{INET}:18081/slow | tail -c 200; echo", "CSLOW", 300)
    check("tcp_long_connection_45s", "SLOW-DONE" in out)
    ok, out = me.run("nft list table inet moyeos | grep -E 'counter|masquerade'; "
                     "conntrack -L 2>/dev/null | head -5; cat /proc/net/nf_conntrack 2>/dev/null | head -5; "
                     "getent ahostsv4 moyeos.test; curl -s -m 15 http://moyeos.test:18081/", "CNT1", 180)
    fwd = re.search(r"moyeos-bypass-forward.*?packets (\d+)", out, re.S) or \
          re.search(r"packets (\d+).*?moyeos-bypass-forward", out, re.S)
    check("nft_same_nic_forward_counter", bool(fwd) and int(fwd.group(1)) > 0,
          fwd.group(0)[:120] if fwd else "counter parse see log")
    check("dns_moyeos_host_own", INET in out and "MOYEOS-INET-OK" in out)
    ok, out = up.run("cat /tmp/http.log; echo ---; cat /tmp/up.leases", "ULOG", 120)
    check("upstream_log_src_moyeos_not_client",
          f"src={ME} path=/big" in out and f"src={cip} path=/big" not in out)

    # firewall: unsolicited port + other-subnet source (drop = timeout, not refused)
    ok, out = cl.run(f"curl -s -m 6 -o /dev/null -w 'mgmt:%{{http_code}}\\n' http://{ME}:8090/api/v1/health; "
                     f"curl -s -m 6 http://{ME}:18099/; echo unsolicited_rc:$?; "
                     "ip addr add 192.168.99.100/24 dev ens3; "
                     f"curl -s -m 6 --interface 192.168.99.100 http://{ME}:8090/api/v1/health; "
                     "echo othersubnet_rc:$?; ip addr del 192.168.99.100/24 dev ens3", "CFW", 180)
    check("firewall_mgmt_same_subnet_ok", "mgmt:200" in out)
    check("firewall_unsolicited_drop", "unsolicited_rc:28" in out, "28=timeout(drop) not 7(refused)")
    check("firewall_other_subnet_drop", "othersubnet_rc:28" in out)

    # DHCP renew: main router still the only server
    ok, out = cl.run("dhcpcd -4 -w -t 60 ens3; ip route; ip -br addr show ens3", "CRENEW", 240)
    check("dhcp_renew_gets_main_router", f"default via {GW}" in out and cip in out)
    cl.run(f"pkill dhcpcd; sleep 1; ip route replace default via {ME} dev ens3; ip route", "CGW2", 120)
    ok, out = up.run("tail -30 /tmp/dnsmasq.log; cat /tmp/up.leases", "UDHCP", 120)

    # IPv6: manual addr (RA not claimed), direct to main router, not via MoyeOS
    ok, out = cl.run("ip -6 addr add fd00:31::100/64 dev ens3; "
                     "sleep 3; ip -6 route replace default via fd00:31::1 dev ens3; "
                     "ip -6 route get 2001:db8::10; "
                     "curl -g -s -m 20 'http://[2001:db8::10]:18081/v6'", "CV6", 180)
    check("ipv6_direct_main_router", ("MOYEOS-INET-OK src=fd00:31::100" in out or "MOYEOS-INET-OK src=fe80::5054:ff:fe00:3113" in out) and "via fd00:31::1" in out,
          "manual v6 addr/route; src=client itself, no MoyeOS NAT/forward")
    me.run("sysctl net.ipv6.conf.all.forwarding; ip -6 -br addr show ens3; ip -6 route", "MV6", 120)

    # DNS upstream mode
    ok, out = api_post(me, "/api/v1/network/apply", cfg("upstream"), "APPLYUP", 420)
    check("dns_upstream_apply", '"applied_to_network":true' in out)
    ok, out = me.run("cat /etc/resolv.conf; ls -l /etc/resolv.conf /etc/moyeos/; "
                     "systemctl is-active moyeos-dnsmasq systemd-resolved; ss -lunp | grep ':53 '; "
                     "getent ahostsv4 moyeos.test; curl -s -m 15 http://moyeos.test:18081/host-upstream; "
                     "ip -br addr show ens3; ip route", "MUP", 240)
    check("dns_upstream_host_resolution", f"nameserver {GW}" in out and INET in out
          and "MOYEOS-INET-OK" in out)
    check("dns_upstream_no_dnsmasq", "dnsmasq.conf" not in out.split("ls -l")[-1] or "inactive" in out)
    ok, out = cl.run(f"busybox nslookup moyeos.test {GW}; "
                     f"timeout 8 busybox nslookup moyeos.test {ME}; echo moyeos53_rc:$?; "
                     f"curl -s -m 20 http://{INET}:18081/after-upstream", "CUP", 180)
    check("dns_upstream_client_via_main", INET in out and "MOYEOS-INET-OK" in out)
    check("dns_upstream_moyeos53_silent", "moyeos53_rc:0" not in out)

    # back to moyeos DNS for reboot exam
    ok, out = api_post(me, "/api/v1/network/apply", cfg(), "APPLY2", 420)
    check("dns_back_to_moyeos", '"applied_to_network":true' in out)

    # wrong gateway: health check must roll back, management stays
    ok, out = api_post(me, "/api/v1/network/apply", cfg(gateway=f"{NET}.254"), "APPLYBAD", 600)
    log("wrong-gateway apply response above")
    ok2, out2 = me.run("ip -br addr show ens3; ip route; cat /etc/moyeos/netd.json; "
                       "curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo; "
                       "systemctl is-active moyeos-netd moyeos-dnsmasq; "
                       "journalctl -u moyeos-netd --no-pager -n 25", "MBAD", 240)
    check("wrong_gateway_health_rollback",
          '"applied_to_network":true' not in out and f"default via {GW}" in out2
          and f"{ME}/24" in out2 and f'"gateway": "{GW}"' in out2.replace('"gateway":"', '"gateway": "'))
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/after-rollback; "
                     f"curl -s -m 10 http://{ME}:8090/api/v1/health; echo", "CBAD", 180)
    check("forwarding_and_mgmt_after_rollback", "MOYEOS-INET-OK" in out and "200" not in out[:0] and "version" in out)

    # panel stopped: forwarding continues
    me.run("systemctl stop moyeos-panel; systemctl is-active moyeos-panel moyeos-netd", "PSTOP", 180)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/panel-stopped; "
                     f"busybox nslookup moyeos.test {ME}", "CPSTOP", 180)
    check("forwarding_survives_panel_stop", "MOYEOS-INET-OK" in out and INET in out)
    me.run("systemctl start moyeos-panel; sleep 5; curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo", "PSTART", 240)

    # capture verdict: no ICMP Redirect (type 5) during all the above
    ok, out = cl.run("cat /tmp/cap.log; echo ---; grep -c 'ICMP type=5' /tmp/cap.log; "
                     f"ip route get {INET}; ip route show cache", "CCAP", 120)
    check("no_icmp_redirect_capture", "CAPTURE-START" in out and not re.search(r"^ICMP type=5 ", out, re.M),
          "AF_PACKET on client for whole session")

    # reboot recovery (no re-apply)
    me.run("systemctl reboot", "REBT", 60)
    time.sleep(25)
    with me.lock: me.buf = b""
    ok = me.wait("root@moyeos", 1200)
    me.run("for i in $(seq 1 90); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -q 192.168.31.2/24 && break; sleep 5; done; echo waited", "WAITRB", 900)
    ok2, out = me.run("ip -br addr; ip route; systemctl is-active moyeos-netd moyeos-panel "
                      "moyeos-dnsmasq systemd-networkd; nft list table inet moyeos | head -30; "
                      "sysctl net.ipv4.ip_forward net.ipv4.conf.all.send_redirects; "
                      "cat /etc/resolv.conf; getent ahostsv4 moyeos.test; "
                      "curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo", "RBOK", 300)
    check("reboot_recovery_state", ok and f"{ME}/24" in out and f"default via {GW}" in out
          and "masquerade" in out and INET in out)
    ok, out = cl.run(f"curl -s -m 25 http://{INET}:18081/after-reboot; "
                     f"busybox nslookup moyeos.test {ME}; "
                     f"curl -s -m 25 -o /tmp/big2 http://{INET}:18081/big; sha256sum /tmp/big2", "CRB", 420)
    check("client_online_after_reboot_big", "MOYEOS-INET-OK" in out and BIG_SHA in out)
    up.run("cat /tmp/http.log", "UFIN", 120)
    me.run("journalctl -u moyeos-netd --no-pager -n 40; echo ===; "
           "ls /var/lib/moyeos-netd/ 2>/dev/null; cat /var/lib/moyeos-netd/sysctl-ownership.json 2>/dev/null; "
           "ls /etc/moyeos/", "MFIN", 180)

    log("SUMMARY", json.dumps(results, ensure_ascii=False))
    log("counts PASS", list(results.values()).count("PASS"), "FAIL", list(results.values()).count("FAIL"),
        "elapsed_s", int(time.time() - t0))
    open(f"{D}/partA-results.json", "w").write(json.dumps(results, indent=1, ensure_ascii=False))
    for v in (me, cl, up): v.kill()
    log("PARTA_DONE VMs stopped")
    return 0 if "FAIL" not in results.values() else 1

if __name__ == "__main__":
    sys.exit(main())
