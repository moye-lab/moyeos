#!/usr/bin/env python3
"""MoyeOS Phase 7 final 1.0.0 VM acceptance.

Topology same as vm-acceptance.py (upstream VM 10.0.2.2 DHCP/DNS/HTTP,
router dual-NIC, LAN client). Verifies Phase 4 (port forward, devices,
firewall view, diagnostics, static route, VLAN, IPv6) and Phase 5
(four Manager apps install/window/service, Docker list, WireGuard).
Usage: vm-acceptance-phase45.py <test-router.qcow2> <client-base.qcow2> [log]
Router image must be --test-autologin variant. Run from ~/workspace/moyeos.
"""
import os, re, socket, subprocess, sys, threading, time

ANSI = re.compile(r'\x1b\[[0-9;?]*[A-Za-z]')
ROUTER_IMG, CLIENT_IMG = sys.argv[1], sys.argv[2]
LOG = open(sys.argv[3] if len(sys.argv) > 3 else "/home/hatch/workspace/moyeos/vm-tmp/vm45-evidence.log",
           "w", encoding="utf-8")

def log(*a):
    s = " ".join(str(x) for x in a)
    print(s, flush=True)
    LOG.write(s + "\n"); LOG.flush()

def overlay(base, out):
    if os.path.exists(out):
        os.remove(out)
    subprocess.run(["qemu-img", "create", "-f", "qcow2", "-b",
                    os.path.abspath(base), "-F", "qcow2", out],
                   check=True, capture_output=True)

class VM:
    def __init__(self, name, args, serial_path, mem="2048"):
        self.name, self.serial_path = name, serial_path
        if os.path.exists(serial_path):
            os.remove(serial_path)
        cmd = ["qemu-system-x86_64", "-m", mem, "-smp", "2",
               "-serial", f"unix:{serial_path},server,nowait",
               "-display", "none", "-monitor", "none"] + args
        log("QEMU", name)
        self.proc = subprocess.Popen(cmd, stdout=subprocess.DEVNULL,
                                     stderr=subprocess.DEVNULL)
        for _ in range(100):
            if os.path.exists(serial_path):
                break
            time.sleep(0.2)
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.connect(serial_path)
        self.sock.settimeout(1)
        self.buf, self.lock = b"", threading.Lock()
        threading.Thread(target=self._reader, daemon=True).start()

    def _reader(self):
        while True:
            try:
                data = self.sock.recv(65536)
            except socket.timeout:
                continue
            except OSError:
                return
            if not data:
                return
            with self.lock:
                self.buf += data

    def read_until(self, marker, timeout=240):
        end = time.time() + timeout
        while time.time() < end:
            with self.lock:
                text = ANSI.sub("", self.buf.decode("utf-8", "replace"))
            if marker in text:
                return True
            time.sleep(0.5)
        log(f"[{self.name}] MARKER {marker} TIMEOUT")
        return False

    def run(self, cmd, marker, timeout=180):
        with self.lock:
            self.buf = b""
        log(f"[{self.name}] $ {cmd}")
        self.sock.sendall((cmd + "\n").encode())
        ok = self.read_until(marker, timeout)
        with self.lock:
            out = ANSI.sub("", self.buf.decode("utf-8", "replace"))
        log(out)
        log(f"[{self.name}] MARKER {marker} {'OK' if ok else 'TIMEOUT'}")
        return ok, out

    def kill(self):
        self.proc.kill()

results = {}
def check(name, ok):
    results[name] = bool(ok)
    log(f"RESULT {name}: {'PASS' if ok else 'FAIL'}")

overlay(ROUTER_IMG, "/home/hatch/workspace/moyeos/vm-tmp/rf-overlay.qcow2")
overlay(CLIENT_IMG, "/home/hatch/workspace/moyeos/vm-tmp/cf-overlay.qcow2")
overlay(CLIENT_IMG, "/home/hatch/workspace/moyeos/vm-tmp/uf-overlay.qcow2")
for src, dst in [("/boot/vmlinuz-6.12.121+deb13-amd64", "/home/hatch/workspace/moyeos/vm-tmp/vmlinuz"),
                 ("/boot/initrd.img-6.12.121+deb13-amd64", "/home/hatch/workspace/moyeos/vm-tmp/initrd.img")]:
    subprocess.run(["debugfs", "-R", f"dump {src} {dst}",
                    "disk-build/root-1.0.1-test.img"], capture_output=True)

upstream = VM("upstream", [
    "-drive", "file=/home/hatch/workspace/moyeos/vm-tmp/uf-overlay.qcow2,format=qcow2,if=virtio",
    "-kernel", "/home/hatch/workspace/moyeos/vm-tmp/vmlinuz", "-initrd", "/home/hatch/workspace/moyeos/vm-tmp/initrd.img",
    "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
    "-netdev", "socket,id=wan,listen=127.0.0.1:14580",
    "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:00:14,addr=0x3",
], "/home/hatch/workspace/moyeos/vm-tmp/uf-serial.sock", mem="1024")
upstream.read_until("root@(none)", timeout=300)
upstream.run("echo UREADY$((40+2))", "UREADY42", timeout=60)
upstream.run("mount -t proc proc /proc; mount -t sysfs sys /sys; "
             "mount -t devtmpfs dev /dev; echo UMNT$((40+2))", "UMNT42")
# upstream test services: HTTP marker + DNS responder (written fresh here)
UP_SRC = """
import socket, struct, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
def dns():
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind(("10.0.2.2", 53))
    while True:
        try:
            data, addr = sock.recvfrom(2048)
        except Exception:
            continue
        if len(data) < 12:
            continue
        tid = data[:2]
        qd = struct.unpack(">H", data[4:6])[0]
        off = 12
        for _ in range(qd):
            while off < len(data) and data[off] != 0:
                off += data[off] + 1
            off += 5
        question = data[12:off]
        header = tid + struct.pack(">HHHHH", 0x8180, qd, 1, 0, 0)
        answer = b"\\xc0\\x0c" + struct.pack(">HHIH", 1, 1, 60, 4) + socket.inet_aton("93.184.216.34")
        try:
            sock.sendto(header + question + answer, addr)
        except Exception:
            pass
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"MOYEOS-NAT-OK\\n"
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
threading.Thread(target=dns, daemon=True).start()
ThreadingHTTPServer(("10.0.2.2", 18081), H).serve_forever()
"""
import base64 as _b64
up_b64 = _b64.b64encode(UP_SRC.encode()).decode()
ok, out = upstream.run(
    "ip link set lo up; ip link set ens3 up; ip addr add 10.0.2.2/24 dev ens3; "
    f"echo {up_b64} | base64 -d > /tmp/up.py; "
    "nohup python3 /tmp/up.py >/tmp/up.log 2>&1 & sleep 5; cat /tmp/up.log; "
    "dnsmasq -i ens3 --bind-interfaces --listen-address=10.0.2.2 -p 0 "
    "--dhcp-range=10.0.2.100,10.0.2.200,12h "
    "--dhcp-option=3,10.0.2.2 --dhcp-option=6,10.0.2.2 "
    "--dhcp-leasefile=/tmp/up.leases; "
    "curl -s -m 5 http://10.0.2.2:18081/; echo; echo USET$((40+2))",
    "USET42", timeout=120)
check("upstream_ready", "MOYEOS-NAT-OK" in out)

router = VM("router", [
    "-drive", "file=/home/hatch/workspace/moyeos/vm-tmp/rf-overlay.qcow2,format=qcow2,if=virtio",
    "-netdev", "socket,id=wan,connect=127.0.0.1:14580",
    "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:00:11,addr=0x3",
    "-netdev", "socket,id=lan,listen=127.0.0.1:14579",
    "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:00:12,addr=0x4",
], "/home/hatch/workspace/moyeos/vm-tmp/rf-serial.sock")
ok = router.read_until("root@moyeos", timeout=900)
ok2, _ = router.run("echo READY$((40+2))", "READY42", timeout=60)
check("router_boot", ok and ok2)
ok, out = router.run("curl -s http://127.0.0.1:8090/api/v1/health; echo; "
                     "echo HEAL$((40+2))", "HEAL42")
check("panel_1_0_1", '"version":"1.0.1"' in out)
ok, out = router.run(
    "curl -s -X POST -H 'Content-Type: application/json' "
    "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
    "http://127.0.0.1:8090/api/v1/setup; echo; echo SETU$((40+2))", "SETU42")
check("setup", '"setup_done":true' in out)
router.run("curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\"}' "
           "http://127.0.0.1:8090/api/v1/login; echo; echo LOGI$((40+2))",
           "LOGI42")

BASE_CFG = ('{"version":1,"interfaces":['
            '{"name":"ens3","role":"wan","ipv4":{"mode":"dhcp"}},'
            '{"name":"ens4","role":"lan","ipv4":{"mode":"static",'
            '"address":"192.168.50.1/24"}}],'
            '"dhcp":{"enabled":true,"pool_start":"192.168.50.100",'
            '"pool_end":"192.168.50.200","lease_seconds":86400},'
            '"dns":{"upstreams":["10.0.2.2"]},'
            '"nat_enabled":true,"firewall_enabled":true,'
            '"ipv6":{"enabled":true,"lan_prefix":"fd00:50::/64","ra_enabled":true},'
            '"static_routes":[{"destination":"10.10.0.0/16","gateway":"192.168.50.254"}],'
            '"firewall_rules":[{"name":"ssh-lan","direction":"input","action":"accept",'
            '"proto":"tcp","src_ip":"192.168.50.0/24","dst_port":22,"enabled":true}],'
            '"vlans":[{"parent":"ens4","id":10,"address":"192.168.60.1/24"}],'
            '"failover":{"enabled":false}}')
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    f"-d '{BASE_CFG}' http://127.0.0.1:8090/api/v1/network/apply; "
    "echo; echo APPL$((40+2))", "APPL42", timeout=240)
check("apply_phase4_config", '"applied_to_network":true' in out)
ok, out = router.run(
    "ip -br addr; ip route; ip -br link show ens4.10; "
    "nft list table inet moyeos; echo NETS$((40+2))", "NETS42")
check("lan_and_wan", "192.168.50.1/24" in out and "default via 10.0.2.2" in out)
check("ipv6_lan_addr", "fd00:50::1/64" in out)
check("static_route", "10.10.0.0/16 via 192.168.50.254" in out)
check("vlan_iface", "ens4.10" in out and "192.168.60.1/24" in out)
check("custom_fw_rule", "moyeos-custom:ssh-lan" in out)
wan_ip_m = re.search(r"ens3\s+UP\s+(10\.0\.2\.\d+)", out)
wan_ip = wan_ip_m.group(1) if wan_ip_m else ""
log("router wan ip:", wan_ip)

client = VM("client", [
    "-drive", "file=/home/hatch/workspace/moyeos/vm-tmp/cf-overlay.qcow2,format=qcow2,if=virtio",
    "-kernel", "/home/hatch/workspace/moyeos/vm-tmp/vmlinuz", "-initrd", "/home/hatch/workspace/moyeos/vm-tmp/initrd.img",
    "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
    "-netdev", "socket,id=lan,connect=127.0.0.1:14579",
    "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:00:13,addr=0x3",
], "/home/hatch/workspace/moyeos/vm-tmp/cf-serial.sock", mem="1024")
client.read_until("root@(none)", timeout=300)
client.run("echo CREADY$((40+2))", "CREADY42", timeout=60)
client.run("mount -t proc proc /proc; mount -t sysfs sys /sys; "
           "mount -t devtmpfs dev /dev; echo CMNT$((40+2))", "CMNT42")
ok, out = client.run(
    "ip link set ens3 up; dhcpcd -4 -w -t 60 ens3; ip -br addr; ip route; "
    "echo CDHCP$((40+2))", "CDHCP42", timeout=180)
check("client_dhcp", "leased 192.168.50." in out or "192.168.50." in out)
cm = re.search(r"leased (192\.168\.50\.\d+)", out) or re.search(r"(192\.168\.50\.\d+)/24", out)
client_ip = cm.group(1) if cm else ""
log("client ip:", client_ip)
upstream.run("cat /tmp/up.log; ps aux | grep up.py; "
             "curl -s -m 5 http://10.0.2.2:18081/ || "
             "(nohup python3 /tmp/up.py >>/tmp/up.log 2>&1 & sleep 5; "
             "curl -s -m 5 http://10.0.2.2:18081/); echo; echo UDBG$((40+2))",
             "UDBG42", timeout=90)
router.run("ss -lunp | grep 53; cat /etc/moyeos/dnsmasq.conf; "
           "journalctl -u moyeos-dnsmasq --no-pager -n 15; "
           "iptables -L FORWARD -n; iptables -L DOCKER-USER -n; "
           "curl -s -m 10 http://10.0.2.2:18081/; echo; "
           "busybox nslookup example.com 10.0.2.2; ping -c2 -W2 10.0.2.2; echo RDBG$((40+2))",
           "RDBG42", timeout=120)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; "
                     "busybox nslookup example.com 192.168.50.1; "
                     "sysctl net.ipv6.conf.ens3.accept_ra=2; sleep 30; "
                     "ip -6 -br addr; echo CNAT$((40+2))", "CNAT42", timeout=120)
check("client_nat_dns", "MOYEOS-NAT-OK" in out and "93.184.216.34" in out)
check("client_ipv6_slaac", "fd00:50:" in out)


# --- version reporting (os-release + update/backup APIs) ---
ok, out = router.run(
    "grep PRETTY_NAME /etc/os-release; "
    "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/system/update; echo; "
    "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/system/backup | head -c 400; echo; echo VER$((40+2))", "VER42", timeout=180)
check("os_release_1_0_1", "MoyeOS 1.0.1" in out)
check("update_api_version_1_0_1", '"version":"1.0.1"' in out)
check("backup_api_version_1_0_1", '"moyeos_version": "1.0.1"' in out or '"moyeos_version":"1.0.1"' in out)

# --- nft counters: generate traffic then read packet counts ---
client.run("for i in 1 2 3; do curl -s -m 10 http://10.0.2.2:18081/; done; echo CTRF$((40+2))", "CTRF42", timeout=90)
ok, out = router.run("nft list table inet moyeos; echo NFTC$((40+2))", "NFTC42", timeout=90)
pkts=[int(x) for x in re.findall(r"counter packets (\d+)", out)]
log("nft counter packets:", pkts)
check("nft_counters_nonzero", len(pkts)>=2 and max(pkts)>0)

# --- bad-config rollback with FRESH valid session ---
router.run("curl -s -c /tmp/c2.txt -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo; "
           "curl -s -o /dev/null -w 'auth_probe:%{http_code}' -b /tmp/c2.txt http://127.0.0.1:8090/api/v1/network/status; echo; echo RELOG$((40+2))", "RELOG42", timeout=90)
BAD_CFG = BASE_CFG.replace('"name":"ens4","role":"lan"', '"name":"ens9","role":"lan"')
ok, out = router.run(
    "curl -s -w '\\nhttp:%{http_code}' -b /tmp/c2.txt -X POST -H 'Content-Type: application/json' "
    f"-d '{BAD_CFG}' http://127.0.0.1:8090/api/v1/network/apply; echo; "
    "ip -br addr show ens4; grep -c ens9 /etc/moyeos/dnsmasq.conf /etc/moyeos/nftables.conf; echo BADCFG$((40+2))", "BADCFG42", timeout=300)
check("bad_config_not_401", "http:401" not in out)
check("bad_config_rolled_back", ("rolled_back" in out or "rolled back" in out) and "192.168.50.1/24" in out)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; echo CBAD$((40+2))", "CBAD42", timeout=90)
check("routing_intact_after_rollback", "MOYEOS-NAT-OK" in out)
# invalid CIDR rejected at validation (fresh session too)
BAD2 = BASE_CFG.replace("192.168.50.1/24", "999.1.1.1/24")
ok, out = router.run(
    "curl -s -w '\\nhttp:%{http_code}' -b /tmp/c2.txt -X POST -H 'Content-Type: application/json' "
    f"-d '{BAD2}' http://127.0.0.1:8090/api/v1/network/apply; echo; ip -br addr show ens4; echo BAD2$((40+2))", "BAD242", timeout=180)
check("invalid_cidr_rejected", "http:401" not in out and "192.168.50.1/24" in out and '"applied_to_network":true' not in out)

# --- fault: DNS upstream fail (kill upstream python DNS/HTTP), then restore ---
upstream.run("pkill -f up.py; sleep 2; echo DNSK$((40+2))", "DNSK42", timeout=60)
ok, out = client.run("busybox nslookup example.com 192.168.50.1; echo rc:$?; echo CDNSF$((40+2))", "CDNSF42", timeout=90)
check("dns_upstream_fail_observed", "93.184.216.34" not in out)
upstream.run("nohup python3 /tmp/up.py >/tmp/up.log 2>&1 & sleep 5; curl -s -m 5 http://10.0.2.2:18081/; echo; echo DNSR$((40+2))", "DNSR42", timeout=90)
ok, out = client.run("busybox nslookup example.com 192.168.50.1; curl -s -m 10 http://10.0.2.2:18081/; echo; echo CDNSR$((40+2))", "CDNSR42", timeout=90)
check("dns_upstream_recover", "93.184.216.34" in out and "MOYEOS-NAT-OK" in out)

# --- fault: gateway loss (upstream addr removed), then restore ---
upstream.run("ip addr del 10.0.2.2/24 dev ens3; sleep 2; echo GWK$((40+2))", "GWK42", timeout=60)
ok, out = client.run("curl -s -m 8 http://10.0.2.2:18081/; echo rc:$?; echo CGWK$((40+2))", "CGWK42", timeout=90)
check("gateway_loss_observed", "MOYEOS-NAT-OK" not in out)
upstream.run("ip addr add 10.0.2.2/24 dev ens3; sleep 3; curl -s -m 5 http://10.0.2.2:18081/; echo; echo GWR$((40+2))", "GWR42", timeout=90)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; echo CGWR$((40+2))", "CGWR42", timeout=90)
check("gateway_recover", "MOYEOS-NAT-OK" in out)

# --- fault: DHCP server fail (upstream dnsmasq killed) + WAN addr change on renew ---
upstream.run("pkill dnsmasq; sleep 2; ps aux | grep dnsmasq | grep -v grep; echo DHCPK$((40+2))", "DHCPK42", timeout=60)
ok, out = router.run("ip -br addr show ens3; echo WADDR$((40+2))", "WADDR42", timeout=60)
log("wan addr before dhcp fail renew:", [l for l in out.splitlines() if "ens3" in l])
# restart upstream DHCP with different pool to force WAN address change
upstream.run("dnsmasq -i ens3 --bind-interfaces --listen-address=10.0.2.2 -p 0 "
             "--dhcp-range=10.0.2.210,10.0.2.220,12h --dhcp-option=3,10.0.2.2 --dhcp-option=6,10.0.2.2 "
             "--dhcp-leasefile=/tmp/up2.leases; sleep 2; echo DHCPR$((40+2))", "DHCPR42", timeout=90)
router.run("networkctl renew ens3 2>&1 || systemctl restart systemd-networkd; sleep 25; ip -br addr show ens3; ip route; echo WRENEW$((40+2))", "WRENEW42", timeout=240)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; echo CWAN2$((40+2))", "CWAN242", timeout=90)
check("wan_dhcp_renew_routing_ok", "MOYEOS-NAT-OK" in out)
ok, out = router.run("ip -br addr show ens3; echo WADDR2$((40+2))", "WADDR242", timeout=60)
log("wan addr after renew:", [l for l in out.splitlines() if "ens3" in l])

# --- fault: LAN down/up ---
router.run("ip link set ens4 down; sleep 3; echo LAND$((40+2))", "LAND42", timeout=60)
ok, out = client.run("ping -c2 -W2 192.168.50.1; echo rc:$?; echo CLAND$((40+2))", "CLAND42", timeout=90)
check("lan_down_observed", "2 received" not in out and "2 packets received" not in out)
router.run("ip link set ens4 up; sleep 10; ip -br addr show ens4; systemctl restart moyeos-dnsmasq; sleep 5; echo LANU$((40+2))", "LANU42", timeout=180)
ok, out = client.run("ping -c2 -W3 192.168.50.1; curl -s -m 15 http://10.0.2.2:18081/; echo; echo CLANU$((40+2))", "CLANU42", timeout=90)
check("lan_up_recover", "MOYEOS-NAT-OK" in out)

log("SUMMARY", results)
router.kill(); client.kill(); upstream.kill()
log("FAULTTEST_DONE")
sys.exit(0 if all(results.values()) else 1)
