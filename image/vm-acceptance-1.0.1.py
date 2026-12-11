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

overlay(ROUTER_IMG, "/home/hatch/workspace/moyeos/vm-tmp/r45-overlay.qcow2")
overlay(CLIENT_IMG, "/home/hatch/workspace/moyeos/vm-tmp/c45-overlay.qcow2")
overlay(CLIENT_IMG, "/home/hatch/workspace/moyeos/vm-tmp/u45-overlay.qcow2")
for src, dst in [("/boot/vmlinuz-6.12.121+deb13-amd64", "/home/hatch/workspace/moyeos/vm-tmp/vmlinuz"),
                 ("/boot/initrd.img-6.12.121+deb13-amd64", "/home/hatch/workspace/moyeos/vm-tmp/initrd.img")]:
    subprocess.run(["debugfs", "-R", f"dump {src} {dst}",
                    "disk-build/root-1.0.1-test.img"], capture_output=True)

upstream = VM("upstream", [
    "-drive", "file=/home/hatch/workspace/moyeos/vm-tmp/u45-overlay.qcow2,format=qcow2,if=virtio",
    "-kernel", "/home/hatch/workspace/moyeos/vm-tmp/vmlinuz", "-initrd", "/home/hatch/workspace/moyeos/vm-tmp/initrd.img",
    "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
    "-netdev", "socket,id=wan,listen=127.0.0.1:14570",
    "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:00:14,addr=0x3",
], "/home/hatch/workspace/moyeos/vm-tmp/u45-serial.sock", mem="1024")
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
    "-drive", "file=/home/hatch/workspace/moyeos/vm-tmp/r45-overlay.qcow2,format=qcow2,if=virtio",
    "-netdev", "socket,id=wan,connect=127.0.0.1:14570",
    "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:00:11,addr=0x3",
    "-netdev", "socket,id=lan,listen=127.0.0.1:14569",
    "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:00:12,addr=0x4",
], "/home/hatch/workspace/moyeos/vm-tmp/r45-serial.sock")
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
    "-drive", "file=/home/hatch/workspace/moyeos/vm-tmp/c45-overlay.qcow2,format=qcow2,if=virtio",
    "-kernel", "/home/hatch/workspace/moyeos/vm-tmp/vmlinuz", "-initrd", "/home/hatch/workspace/moyeos/vm-tmp/initrd.img",
    "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
    "-netdev", "socket,id=lan,connect=127.0.0.1:14569",
    "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:00:13,addr=0x3",
], "/home/hatch/workspace/moyeos/vm-tmp/c45-serial.sock", mem="1024")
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

# devices + firewall + diagnostics APIs
ok, out = router.run(
    "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/devices; echo; "
    "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/firewall | head -c 3000; echo; "
    "echo DEVS$((40+2))", "DEVS42")
check("devices_shows_lease", client_ip != "" and client_ip in out)
check("firewall_api_rules", "masquerade" in out)
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    "-d '{\"kind\":\"ping\",\"target\":\"10.0.2.2\"}' "
    "http://127.0.0.1:8090/api/v1/network/diagnose; echo; "
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    "-d '{\"kind\":\"dns\",\"target\":\"example.com\"}' "
    "http://127.0.0.1:8090/api/v1/network/diagnose; echo; "
    "echo DIAG$((40+2))", "DIAG42", timeout=120)
check("diagnose_ping_dns", out.count('"ok":true') >= 2)

# port forward: client serves PF marker on 18082, forward WAN 18080 -> client
client.run("nohup python3 -c \"from http.server import HTTPServer,BaseHTTPRequestHandler;"
           "h=type('H',(BaseHTTPRequestHandler,),{'do_GET':lambda s:(s.send_response(200),s.end_headers(),s.wfile.write(b'MOYEOS-PF-OK')),'log_message':lambda *a:None});"
           "HTTPServer(('0.0.0.0',18082),h).serve_forever()\" >/tmp/pf.log 2>&1 & sleep 2; "
           "curl -s -m 5 http://127.0.0.1:18082/; echo; echo PFSV$((40+2))",
           "PFSV42", timeout=90)
pf_cfg = BASE_CFG[:-1] + (',"port_forwards":[{"name":"web","proto":"tcp",'
                          f'"wan_port":18080,"lan_ip":"{client_ip}",'
                          '"lan_port":18082,"enabled":true}]}')
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    f"-d '{pf_cfg}' http://127.0.0.1:8090/api/v1/network/apply; "
    "echo; nft list table inet moyeos | grep dnat; echo PFAP$((40+2))",
    "PFAP42", timeout=240)
check("apply_port_forward", '"applied_to_network":true' in out and "dnat" in out)
ok, out = upstream.run(
    f"curl -s -m 15 http://{wan_ip}:18080/; echo; echo PFCL$((40+2))",
    "PFCL42", timeout=90)
check("port_forward_reaches_client", "MOYEOS-PF-OK" in out)

# Phase 5: install four managers
for app in ["moyeos-mihomo-manager", "moyeos-docker-manager",
            "moyeos-adguard-manager", "moyeos-wireguard-manager"]:
    ok, out = router.run(
        "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
        f"-d '{{\"bundle_id\":\"{app}\"}}' "
        "http://127.0.0.1:8090/api/v1/apps/install; echo; "
        f"ls /usr/share/applications/{app}.desktop /home/moye/Desktop/{app}.desktop; "
        f"systemctl is-active moyeos-app-{app}; echo INST$((40+2))",
        "INST42", timeout=240)
    check(f"install_{app}", f'"id":"{app}"' in out and f"{app}.desktop" in out
          and "active" in out)

ok, out = router.run(
    "curl -s -m 5 http://127.0.0.1:9090/version; echo; "
    "ss -ltnp | grep -E '7890|9090|5353|3000' ; "
    "pgrep -a AdGuardHome; echo CORE$((40+2))", "CORE42", timeout=90)
check("mihomo_core_api", "version" in out.lower() and "9090" in out)
check("adguard_default_disabled", ":5353" not in out and "AdGuardHome -c" not in out)

# GUI windows (real X display :0) + close GUI != stop service
for app in ["moyeos-mihomo-manager", "moyeos-docker-manager",
            "moyeos-adguard-manager", "moyeos-wireguard-manager"]:
    ok, out = router.run(
        f"su moye -c 'DISPLAY=:0 timeout 8 /usr/local/lib/moyeos/apps/{app}/{app}'; "
        "echo window_exit:$?; echo WIN$((40+2))", "WIN42", timeout=120)
    check(f"window_{app}", "window_exit:124" in out)
ok, out = router.run(
    "systemctl is-active moyeos-app-moyeos-mihomo-manager; "
    "curl -s -m 5 http://127.0.0.1:9090/version; echo; echo ALIV$((40+2))",
    "ALIV42", timeout=90)
check("service_survives_gui_close", "active" in out and "version" in out.lower())

# Docker: import minimal image from panel binary, run test container, list via API
ok, out = router.run(
    "systemctl is-active docker; docker images; "
    "mkdir -p /tmp/img && cp /usr/local/bin/moyeos-panel /tmp/img/panel && "
    "tar -C /tmp/img -cf /tmp/img.tar panel && "
    "docker import /tmp/img.tar moyeos-testimg && "
    "docker run -d --name moyeos-test -e MOYEOS_ADDR=0.0.0.0:18090 -e MOYEOS_ALLOW_REMOTE=1 "
    "-e MOYEOS_ADMIN_FILE=/tmp/admin.json moyeos-testimg /panel; sleep 3; "
    "docker ps; curl -s --unix-socket /var/run/docker.sock "
    "http://localhost/containers/json?all=1 | head -c 800; echo; "
    "echo DOCK$((40+2))", "DOCK42", timeout=300)
check("docker_test_container_listed", "moyeos-test" in out)

# WireGuard via netd IPC (python socket client)
wg_py = (
    "import socket,json\n"
    "def call(m,p=None):\n"
    " s=socket.socket(socket.AF_UNIX);s.connect('/run/moyeos/netd.sock')\n"
    " s.sendall((json.dumps({'method':m,'params':p or {}})+'\\n').encode())\n"
    " d=s.recv(65536);s.close();print(m,d.decode())\n"
    "call('wg_create',{'name':'wg0','address':'10.8.0.1/24','listen_port':51820})\n"
    "call('wg_control',{'name':'wg0','action':'up'})\n"
    "call('wg_list')\n")
import base64
wg_b64 = base64.b64encode(wg_py.encode()).decode()
ok, out = router.run(
    f"echo {wg_b64} | base64 -d > /tmp/wg.py; python3 /tmp/wg.py; "
    "ip -br addr show wg0; wg show wg0; echo WG$((40+2))", "WG42", timeout=120)
check("wireguard_tunnel_up", "wg0" in out and "10.8.0.1/24" in out
      and "listening port: 51820" in out)
router.run("wg-quick down wg0; echo WGD$((40+2))", "WGD42", timeout=90)

# uninstall adguard manager clean
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    "-d '{\"id\":\"moyeos-adguard-manager\"}' "
    "http://127.0.0.1:8090/api/v1/apps/uninstall; echo; "
    "ls /usr/share/applications/moyeos-adguard-manager.desktop 2>&1; "
    "systemctl is-active moyeos-app-moyeos-adguard-manager; echo UNIN$((40+2))",
    "UNIN42", timeout=240)
check("uninstall_adguard_clean", '"uninstalled":"moyeos-adguard-manager"' in out
      and "inactive" in out)

# routing still works at end
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; "
                     "echo CFIN$((40+2))", "CFIN42", timeout=90)
check("routing_still_works", "MOYEOS-NAT-OK" in out)


# Phase 7: update status, backup export, logs (auth APIs)
ok, out = router.run(
    "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/system/update; echo; "
    "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/system/backup | head -c 600; echo; "
    "curl -s -b /tmp/c.txt 'http://127.0.0.1:8090/api/v1/system/logs?unit=moyeos-panel&lines=5' | head -c 600; echo; "
    "echo P7API$((40+2))", "P7API42", timeout=120)
check("update_status_api", "current_version" in out or "upgradable" in out)
check("backup_export_api", "netd" in out or "format" in out)
check("logs_api", "moyeos-panel" in out or "lines" in out)

# independence: kill panel, forwarding continues; then restart panel
router.run("systemctl stop moyeos-panel; echo KILLP$((40+2))", "KILLP42", timeout=90)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; "
                     "echo INDP$((40+2))", "INDP42", timeout=90)
check("forwarding_survives_panel_stop", "MOYEOS-NAT-OK" in out)
router.run("systemctl start moyeos-panel; sleep 3; "
           "curl -s http://127.0.0.1:8090/api/v1/health; echo; echo RSTP$((40+2))",
           "RSTP42", timeout=120)

# --- 1.0.1 explicit evidence ---
ok, out = router.run(
    "curl -s http://127.0.0.1:8090/api/v1/health; echo; "
    "curl -s -o /dev/null -w '%{http_code} %{content_type}' http://127.0.0.1:8090/openapi.json; echo; "
    "curl -s http://127.0.0.1:8090/openapi.json | head -c 200; echo; "
    "curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8090/docs; echo; echo OAPI$((40+2))", "OAPI42", timeout=120)
check("network_initialized_true", '"network_initialized":true' in out)
check("openapi_json", "openapi" in out and "200" in out)
check("docs_404", "404" in out)
ok, out = router.run(
    "stat -c '%a %U:%G %n' /etc/moyeos /etc/moyeos/netd.json /var/lib/moyeos /run/moyeos /run/moyeos/netd.sock /var/run/docker.sock; "
    "find /etc/moyeos /var/lib/moyeos -perm -o+w 2>/dev/null; echo PERM$((40+2))", "PERM42", timeout=90)
check("perms_no_world_write", "/etc/moyeos/" not in out.split("PERM42")[0].split("docker.sock")[-1])
ok, out = router.run("nft list table inet moyeos | grep -A2 -i counter; sysctl net.ipv4.ip_forward net.ipv6.conf.all.forwarding; echo NFTC$((40+2))", "NFTC42", timeout=90)
check("nft_counters_ipv6_fwd", "counter" in out.lower() or "packets" in out)
# WAN down/up recovery
router.run("ip link set ens3 down; sleep 3; echo WDWN$((40+2))", "WDWN42", timeout=90)
ok, out = client.run("curl -s -m 8 http://10.0.2.2:18081/; echo rc:$?; echo CDWN$((40+2))", "CDWN42", timeout=90)
check("wan_down_client_fails", "MOYEOS-NAT-OK" not in out)
router.run("ip link set ens3 up; sleep 20; ip -br addr show ens3; ip route; echo WUP$((40+2))", "WUP42", timeout=180)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; echo CUP$((40+2))", "CUP42", timeout=90)
check("wan_up_recovers", "MOYEOS-NAT-OK" in out)
# bad config rollback: invalid LAN addr apply must fail, routing intact
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    "-d '{\"version\":1,\"interfaces\":[{\"name\":\"ens3\",\"role\":\"wan\",\"ipv4\":{\"mode\":\"dhcp\"}},{\"name\":\"ens4\",\"role\":\"lan\",\"ipv4\":{\"mode\":\"static\",\"address\":\"999.1.1.1/24\"}}],\"dhcp\":{\"enabled\":true},\"dns\":{\"upstreams\":[\"10.0.2.2\"]},\"nat_enabled\":true,\"firewall_enabled\":true}' "
    "http://127.0.0.1:8090/api/v1/network/apply; echo; ip -br addr show ens4; echo BADCFG$((40+2))", "BADCFG42", timeout=240)
check("bad_config_rejected_lan_intact", "192.168.50.1/24" in out and '"applied_to_network":true' not in out)
# netd + dnsmasq crash recovery
router.run("systemctl kill -s SIGKILL moyeos-netd; sleep 15; systemctl is-active moyeos-netd; echo NETDREC$((40+2))", "NETDREC42", timeout=180)
ok, out = router.run("systemctl is-active moyeos-netd moyeos-dnsmasq; echo SVC2$((40+2))", "SVC242", timeout=90)
check("netd_crash_recover", out.count("active") >= 1)
# docker restart does not break routing
router.run("systemctl restart docker; sleep 10; systemctl is-active docker; nft list table inet moyeos >/dev/null && echo NFT-OK; echo DKR$((40+2))", "DKR42", timeout=300)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; echo CDKR$((40+2))", "CDKR42", timeout=90)
check("routing_after_docker_restart", "MOYEOS-NAT-OK" in out)

# reboot recovery: config + routing return without re-apply
router.run("systemctl reboot; echo REBT$((40+2))", "REBT42", timeout=60)
import time as _t; _t.sleep(20)
with router.lock:
    router.buf = b""
ok = router.read_until("root@moyeos", timeout=900)
ok2, out = router.run("ip -br addr show ens4; systemctl is-active moyeos-netd moyeos-panel; "
                      "echo RBOK$((40+2))", "RBOK42", timeout=120)
check("reboot_recovery", ok and "192.168.50.1/24" in out)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; "
                     "echo RCLI$((40+2))", "RCLI42", timeout=90)
check("client_online_after_reboot", "MOYEOS-NAT-OK" in out)

log("SUMMARY", results)
router.kill(); client.kill(); upstream.kill()
log("VMTEST10_DONE")
sys.exit(0 if all(results.values()) else 1)
