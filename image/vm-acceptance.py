#!/usr/bin/env python3
"""MoyeOS Phase 2/3 VM acceptance: router VM (dual NIC) + LAN client VM.

Topology (QEMU TCG, no KVM needed):
  router WAN = socket netdev to an upstream VM (10.0.2.2: DHCP server,
               DNS responder, HTTP marker on 18081)
  router LAN = socket netdev, static 192.168.50.1/24 after apply
  client     = socket-connected VM, init=/bin/bash, dhcpcd
Sandbox UDP is blocked and QEMU user-net DNS (10.0.2.3) does not answer
here, so the WAN side is a real second VM instead of QEMU user net.
Usage: vm-acceptance.py <test-router.qcow2> <client-base.qcow2> [evidence.log]
The router image must be the --test-autologin variant (serial root shell).
"""
import os, re, socket, struct, subprocess, sys, threading, time
from http.server import BaseHTTPRequestHandler, HTTPServer

ANSI = re.compile(r'\x1b\[[0-9;?]*[A-Za-z]')
ROUTER_IMG = sys.argv[1]
CLIENT_IMG = sys.argv[2]
LOG = open(sys.argv[3] if len(sys.argv) > 3 else "/tmp/vmtest-evidence.log",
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
    def __init__(self, name, args, serial_path):
        self.name = name
        self.serial_path = serial_path
        if os.path.exists(serial_path):
            os.remove(serial_path)
        cmd = ["qemu-system-x86_64", "-m", "2048", "-smp", "2",
               "-serial", f"unix:{serial_path},server,nowait",
               "-display", "none", "-monitor", "none"] + args
        log("QEMU", name, " ".join(cmd))
        self.proc = subprocess.Popen(cmd, stdout=subprocess.DEVNULL,
                                     stderr=subprocess.DEVNULL)
        for _ in range(100):
            if os.path.exists(serial_path):
                break
            time.sleep(0.2)
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.connect(serial_path)
        self.sock.settimeout(1)
        self.buf = b""
        self.lock = threading.Lock()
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

overlay(ROUTER_IMG, "/tmp/router-overlay.qcow2")
overlay(CLIENT_IMG, "/tmp/client-overlay.qcow2")
overlay(CLIENT_IMG, "/tmp/upstream-overlay.qcow2")
subprocess.run(["debugfs", "-R", "dump /boot/vmlinuz-6.12.121+deb13-amd64 "
                "/tmp/vmlinuz", "disk-build/root-0.4.0.img"],
               capture_output=True)
subprocess.run(["debugfs", "-R", "dump /boot/initrd.img-6.12.121+deb13-amd64 "
                "/tmp/initrd.img", "disk-build/root-0.4.0.img"],
               capture_output=True)

upstream = VM("upstream", [
    "-m", "1024",
    "-drive", "file=/tmp/upstream-overlay.qcow2,format=qcow2,if=virtio",
    "-kernel", "/tmp/vmlinuz", "-initrd", "/tmp/initrd.img",
    "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
    "-netdev", "socket,id=wan,listen=127.0.0.1:14568",
    "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:00:04,addr=0x3",
], "/tmp/upstream-serial.sock")
upstream.read_until("root@(none)", timeout=300)
upstream.run("echo UREADY$((40+2))", "UREADY42", timeout=60)
upstream.run("mount -t proc proc /proc; mount -t sysfs sys /sys; "
             "mount -t devtmpfs dev /dev; ls /sys/class/net; "
             "echo UMNT$((40+2))", "UMNT42")
ok, out = upstream.run(
    "ip link set lo up; ip link set ens3 up; ip addr add 10.0.2.2/24 dev ens3; "
    "echo CmltcG9ydCBzb2NrZXQsIHN0cnVjdCwgdGhyZWFkaW5nCmRlZiBkbnMoKToKICAgIHNvY2s9c29ja2V0LnNvY2tldChzb2NrZXQuQUZfSU5FVCxzb2NrZXQuU09DS19ER1JBTSkKICAgIHNvY2suYmluZCgoIjEwLjAuMi4yIiw1MykpCiAgICB3aGlsZSBUcnVlOgogICAgICAgIGRhdGEsYWRkcj1zb2NrLnJlY3Zmcm9tKDIwNDgpCiAgICAgICAgaWYgbGVuKGRhdGEpPDEyOiBjb250aW51ZQogICAgICAgIHFkPXN0cnVjdC51bnBhY2soIj5IIixkYXRhWzQ6Nl0pWzBdCiAgICAgICAgb2ZmPTEyCiAgICAgICAgZm9yIF8gaW4gcmFuZ2UocWQpOgogICAgICAgICAgICB3aGlsZSBvZmY8bGVuKGRhdGEpIGFuZCBkYXRhW29mZl0hPTA6IG9mZis9ZGF0YVtvZmZdKzEKICAgICAgICAgICAgb2ZmKz01CiAgICAgICAgaGVhZGVyPWRhdGFbOjJdK3N0cnVjdC5wYWNrKCI+SEhISEgiLDB4ODE4MCxxZCwxLDAsMCkKICAgICAgICBhbnN3ZXI9YiJceGMwXHgwYyIrc3RydWN0LnBhY2soIj5ISElIIiwxLDEsNjAsNCkrc29ja2V0LmluZXRfYXRvbigiOTMuMTg0LjIxNi4zNCIpCiAgICAgICAgc29jay5zZW5kdG8oaGVhZGVyK2RhdGFbMTI6b2ZmXSthbnN3ZXIsYWRkcikKZGVmIGh0dHAoKToKICAgIHNydj1zb2NrZXQuc29ja2V0KCk7IHNydi5zZXRzb2Nrb3B0KHNvY2tldC5TT0xfU09DS0VULHNvY2tldC5TT19SRVVTRUFERFIsMSkKICAgIHNydi5iaW5kKCgiMTAuMC4yLjIiLDE4MDgxKSk7IHNydi5saXN0ZW4oNSkKICAgIHdoaWxlIFRydWU6CiAgICAgICAgYyxfPXNydi5hY2NlcHQoKQogICAgICAgIGMucmVjdig0MDk2KQogICAgICAgIGJvZHk9YiJNT1lFT1MtTkFULU9LIgogICAgICAgIGMuc2VuZGFsbChiIkhUVFAvMS4xIDIwMCBPS1xyXG5Db250ZW50LUxlbmd0aDogIitzdHIobGVuKGJvZHkpKS5lbmNvZGUoKStiIlxyXG5cclxuIitib2R5KQogICAgICAgIGMuY2xvc2UoKQp0aHJlYWRpbmcuVGhyZWFkKHRhcmdldD1kbnMsZGFlbW9uPVRydWUpLnN0YXJ0KCkKaHR0cCgpCg== | base64 -d > /tmp/up.py; "
    "nohup python3 /tmp/up.py >/tmp/up.log 2>&1 & sleep 2; "
    "dnsmasq -i ens3 --bind-interfaces --listen-address=10.0.2.2 -p 0 "
    "--dhcp-range=10.0.2.100,10.0.2.200,12h "
    "--dhcp-option=3,10.0.2.2 --dhcp-option=6,10.0.2.2 "
    "--dhcp-leasefile=/tmp/up.leases; "
    "cat /tmp/up.log; ss -lunp | grep 53; ss -ltnp | grep 18081; curl -s -m 5 http://10.0.2.2:18081/; echo; "
    "echo USET$((40+2))", "USET42", timeout=120)
check("upstream_vm_ready", "MOYEOS-NAT-OK" in out)

router = VM("router", [
    "-drive", "file=/tmp/router-overlay.qcow2,format=qcow2,if=virtio",
    "-netdev", "socket,id=wan,connect=127.0.0.1:14568",
    "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:00:01,addr=0x3",
    "-netdev", "socket,id=lan,listen=127.0.0.1:14567",
    "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:00:02,addr=0x4",
], "/tmp/router-serial.sock")

ok = router.read_until("root@moyeos", timeout=480)
ok2, _ = router.run("echo READY$((40+2))", "READY42", timeout=60)
check("router_boot_serial_shell", ok and ok2)

router.run("ip -br link; ip -br addr; systemctl is-active moyeos-netd "
           "moyeos-panel systemd-networkd NetworkManager; echo STAT$((40+2))",
           "STAT42")
router.run("curl -s http://127.0.0.1:8090/api/v1/health; echo; "
           "echo HEAL$((40+2))", "HEAL42")
ok, out = router.run(
    "curl -s -X POST -H 'Content-Type: application/json' "
    "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
    "http://127.0.0.1:8090/api/v1/setup; echo; echo SETU$((40+2))", "SETU42")
check("first_boot_setup", '"setup_done":true' in out)
ok, out = router.run(
    "curl -s -o /dev/null -w 'unauth:%{http_code}\\n' "
    "http://127.0.0.1:8090/api/v1/network/config; echo UNAU$((40+2))",
    "UNAU42")
check("unauth_network_config_401", "unauth:401" in out)
router.run("curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\"}' "
           "http://127.0.0.1:8090/api/v1/login; echo; echo LOGI$((40+2))",
           "LOGI42")

apply_json = ('{"version":1,"interfaces":['
              '{"name":"ens3","role":"wan","ipv4":{"mode":"dhcp"}},'
              '{"name":"ens4","role":"lan","ipv4":{"mode":"static",'
              '"address":"192.168.50.1/24"}}],'
              '"dhcp":{"enabled":true,"pool_start":"192.168.50.100",'
              '"pool_end":"192.168.50.200","lease_seconds":86400},'
              '"dns":{"upstreams":["10.0.2.2"]},'
              '"nat_enabled":true,"firewall_enabled":true}')
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    f"-d '{apply_json}' http://127.0.0.1:8090/api/v1/network/apply; "
    "echo; echo APPL$((40+2))", "APPL42", timeout=240)
check("apply_network_api", '"applied_to_network":true' in out)

ok, out = router.run(
    "ip -br addr; ip route; systemctl is-active systemd-networkd "
    "moyeos-dnsmasq moyeos-nftables; nft list table inet moyeos; "
    "nmcli -t -f DEVICE,STATE dev status; cat /etc/resolv.conf; "
    "echo NETS$((40+2))", "NETS42")
check("lan_ip_assigned", "ens4" in out and "192.168.50.1/24" in out)
check("wan_dhcp_address", "default via 10.0.2.2" in out)
check("nft_masquerade", "masquerade" in out)
router.run("sysctl net.ipv4.ip_forward; ss -lunp | grep 53; "
           "iptables -L DOCKER-USER -n 2>&1 | head; "
           "curl -s -m 10 http://10.0.2.2:18081/; echo; echo DIAG$((40+2))",
           "DIAG42")
check("nm_unmanaged_routing_ifaces",
      "ens3:unmanaged" in out and "ens4:unmanaged" in out)

ok, out = router.run("curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/apps; "
                     "echo; echo APPS$((40+2))", "APPS42")
check("apps_registry_center_preinstalled",
      '"id":"moyeos-center"' in out and '"preinstalled":true' in out)
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    "-d '{\"bundle_id\":\"moyeos-hello\"}' "
    "http://127.0.0.1:8090/api/v1/apps/install; echo; echo INST$((40+2))",
    "INST42", timeout=240)
check("install_hello_app", '"id":"moyeos-hello"' in out)
ok, out = router.run(
    "ls /usr/share/applications/moyeos-hello.desktop "
    "/home/moye/Desktop/moyeos-hello.desktop; "
    "systemctl is-active moyeos-app-moyeos-hello; sleep 6; "
    "cat /var/log/moyeos/apps/moyeos-hello/heartbeat.log; "
    "echo HELLO$((40+2))", "HELLO42")
check("hello_desktop_and_service",
      "moyeos-hello.desktop" in out and "daemon alive" in out)
ok, out = router.run(
    "ls /tmp/.X11-unix/; su moye -c 'DISPLAY=:0 timeout 8 "
    "/usr/local/lib/moyeos/apps/moyeos-hello/moyeos-hello'; "
    "echo window_exit:$?; echo XVFB$((40+2))", "XVFB42", timeout=120)
check("hello_window_x_alive", "window_exit:124" in out)

client = VM("client", [
    "-m", "1024",
    "-drive", "file=/tmp/client-overlay.qcow2,format=qcow2,if=virtio",
    "-kernel", "/tmp/vmlinuz", "-initrd", "/tmp/initrd.img",
    "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
    "-netdev", "socket,id=lan,connect=127.0.0.1:14567",
    "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:00:03,addr=0x3",
], "/tmp/client-serial.sock")

client.read_until("root@(none)", timeout=300)
client.run("echo CREADY$((40+2))", "CREADY42", timeout=60)
client.run("mount -t proc proc /proc; mount -t sysfs sys /sys; "
           "mount -t devtmpfs dev /dev; ip -br link; echo CMNT$((40+2))",
           "CMNT42")
ok, out = client.run("ls /sys/class/net; echo CLS$((40+2))", "CLS42")
iface = "ens3"
for line in out.splitlines():
    parts = line.split()
    if parts and parts[0] != "lo" and "ens" in line:
        iface = [p for p in parts if p != "lo"][0]
        break
log("client iface:", iface)
ok, out = client.run(
    f"ip link set {iface} up; dhcpcd -w -t 30 {iface}; ip -br addr; "
    "ip route; echo CDHCP$((40+2))", "CDHCP42", timeout=180)
check("client_dhcp_lease", "leased 192.168.50." in out)
ok, out = client.run("busybox nslookup example.com 192.168.50.1; "
                     "echo CDNS$((40+2))", "CDNS42", timeout=90)
dns_ok = "93.184.216.34" in out
if not dns_ok:
    router.run("busybox nslookup example.com 127.0.0.1; "
               "journalctl -u moyeos-dnsmasq --no-pager -n 20; "
               "echo DNSD$((40+2))", "DNSD42", timeout=90)
check("client_dns_via_router", dns_ok)
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; "
                     "echo CNAT$((40+2))", "CNAT42", timeout=60)
check("client_http_through_nat", "MOYEOS-NAT-OK" in out)

router.run("systemctl stop moyeos-panel; systemctl is-active moyeos-panel "
           "moyeos-netd moyeos-dnsmasq; echo KILL$((40+2))", "KILL42")
ok, out = client.run("curl -s -m 15 http://10.0.2.2:18081/; echo; "
                     "echo CNAT2$((40+2))", "CNAT242", timeout=60)
check("forwarding_after_panel_kill", "MOYEOS-NAT-OK" in out)
router.run("systemctl start moyeos-panel; sleep 3; "
           "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\"}' "
           "http://127.0.0.1:8090/api/v1/login; echo; echo PANE$((40+2))",
           "PANE42", timeout=120)

bad_json = apply_json.replace('"ens4"', '"ens99"')
ok, out = router.run(
    "curl -s -b /tmp/c.txt -w '\\nhttp:%{http_code}\\n' -X POST "
    "-H 'Content-Type: application/json' "
    f"-d '{bad_json}' http://127.0.0.1:8090/api/v1/network/apply; "
    "echo; ip -br addr show ens4; echo BAD$((40+2))", "BAD42", timeout=300)
check("bad_config_rejected_rolled_back",
      "http:400" in out and "192.168.50.1/24" in out)
ok, out = client.run(
    "for i in 1 2 3 4 5; do curl -s -m 10 http://10.0.2.2:18081/ && break; "
    "sleep 5; done; echo; echo CNAT3$((40+2))", "CNAT342", timeout=120)
check("client_online_after_bad_apply", "MOYEOS-NAT-OK" in out)

router.run("mkdir -p /var/lib/moyeos/apps/moyeos-hello; "
           "echo keepme > /var/lib/moyeos/apps/moyeos-hello/user.txt; "
           "echo PREP$((40+2))", "PREP42")
ok, out = router.run(
    "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
    "-d '{\"id\":\"moyeos-hello\"}' "
    "http://127.0.0.1:8090/api/v1/apps/uninstall; echo; "
    "ls /usr/share/applications/moyeos-hello.desktop 2>&1; "
    "cat /var/lib/moyeos/apps/moyeos-hello/user.txt; "
    "systemctl is-active moyeos-app-moyeos-hello; echo UNIN$((40+2))",
    "UNIN42", timeout=240)
check("uninstall_hello_keeps_data",
      '"uninstalled":"moyeos-hello"' in out and "keepme" in out
      and "inactive" in out)

router.run("reboot; echo REBO$((40+2))", "REBO42", timeout=30)
time.sleep(5)
with router.lock:
    router.buf = b""
ok = router.read_until("moyeos login:", timeout=300)
ok = router.read_until("root@moyeos:~#", timeout=180) and ok
time.sleep(3)
router.run("echo READY2$((40+2))", "READY242", timeout=60)
check("router_reboot_shell", ok)
ok, out = router.run(
    "ip -br addr; systemctl is-active systemd-networkd moyeos-dnsmasq "
    "moyeos-netd; nft list table inet moyeos | grep masquerade; "
    "echo RECO$((40+2))", "RECO42")
check("config_recovered_after_reboot",
      "192.168.50.1/24" in out and "masquerade" in out)
ok, out = client.run(
    f"dhcpcd -n {iface} 2>/dev/null; curl -s -m 15 http://10.0.2.2:18081/; "
    "echo; busybox nslookup example.com 192.168.50.1 | head -8; "
    "echo CFIN$((40+2))", "CFIN42", timeout=90)
check("client_online_after_router_reboot", "MOYEOS-NAT-OK" in out)
check("client_dns_after_router_reboot", "93.184.216.34" in out)

log("SUMMARY", results)
router.kill(); client.kill(); upstream.kill()
log("VMTEST_DONE")
sys.exit(0 if all(results.values()) else 1)
