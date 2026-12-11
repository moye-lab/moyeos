#!/usr/bin/env python3
"""MoyeOS 1.0.2 stage3 Part C: dual-NIC router regression (the 1.0.1
49-item list, image/vm-acceptance-1.0.1.py) + router-mode container
egress/DNS adjudication + router<->desktop order regression.

Topology (two point-to-point QEMU socket segments, like 1.0.1, but
STRICTER: the "internet" 198.51.100.10/32 lives on the upstream's lo,
off the WAN subnet, and the HTTP server logs/echoes the source IP --
so NAT is proven by src=<WAN DHCP IP>, not by mere reachability.
Upstream DNS is real dnsmasq with moyeos.test -> 198.51.100.10):

  [upstream] 10.0.2.2/24 dnsmasq DHCP+DNS, ip_forward=1,
      198.51.100.10/32 on lo (HTTP :18081, source-IP echo, /big 4MiB)
  [MoyeOS]   ens3 WAN DHCP, ens4 LAN 192.168.50.1/24 (+fd00:50::1,
      VLAN ens4.10, static route, custom fw rule, port forward),
      real Docker + scratch probe container (stage3_ctrprobe)
  [client]   LAN DHCP from MoyeOS

Phases (fresh overlays each):
  discover  short: router apply + real container egress/DNS/published
            on the PRE-FIX image -- live adjudication of the stage2
            suspicion (nft forward has no Docker bridge, resolv.conf
            loopback-only) before any golden change
  full      the 49 items by their 1.0.1 names (GUI window x4 +
            service_survives_gui_close recorded as not-tested:
            desktop visual is out of stage3 scope) + container
            egress/DNS/published, docker restart + reboot
            reconciliation, wrong-config rollback (ens9, real
            health-check rollback), router->desktop NM DHCP order
            regression (Part B #4/#7), desktop->router back
  ra        bypass IPv6 RA/SLAAC: upstream sends real RAs (raw
            ICMPv6, dnsmasq on the helper has no v6 range), client
            SLAACs fd00:31::/64 and reaches v6 internet directly
            while v4 goes via the bypass

Usage: stage3_partc_vm.py <discover|full|ra> [logfile]
Image via PARTC_IMAGE (default Part B fixes5). Ports 14771/14772
(14770 hub for ra), exam VMs oom_score_adj=800, 72h untouched.
"""
import json, os, re, subprocess, sys, time

PHASE = sys.argv[1]
LOGFILE = sys.argv[2] if len(sys.argv) > 2 else None
sys.argv = [sys.argv[0]] + ([LOGFILE] if LOGFILE else [])
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import stage3_bypass_vm as A

log, check, VM = A.log, A.check, A.VM
D, BASE = A.D, A.BASE
INET = "198.51.100.10"
UP, LANIP = "10.0.2.2", "192.168.50.1"
IMAGE = os.environ.get("PARTC_IMAGE", f"{D}/MoyeOS-1.0.2-stage3-partB-amd64.qcow2")
P = "pc" + PHASE[:4]
KERN = ["-kernel", f"{BASE}/vm-tmp/vmlinuz", "-initrd", f"{BASE}/vm-tmp/initrd.img",
        "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash"]

def router_cfg(pf_ip=None, lan="ens4"):
    cfg = {"version": 1, "mode": "router", "interfaces": [
        {"name": "ens3", "role": "wan", "ipv4": {"mode": "dhcp"}},
        {"name": lan, "role": "lan", "ipv4": {"mode": "static", "address": f"{LANIP}/24"}}],
        "dhcp": {"enabled": True, "pool_start": "192.168.50.100",
                 "pool_end": "192.168.50.200", "lease_seconds": 86400},
        "dns": {"upstreams": [UP]}, "nat_enabled": True, "firewall_enabled": True,
        "ipv6": {"enabled": True, "lan_prefix": "fd00:50::/64", "ra_enabled": True},
        "static_routes": [{"destination": "10.10.0.0/16", "gateway": "192.168.50.254"}],
        "firewall_rules": [{"name": "ssh-lan", "direction": "input", "action": "accept",
                            "proto": "tcp", "src_ip": "192.168.50.0/24", "dst_port": 22,
                            "enabled": True}],
        "vlans": [{"parent": "ens4", "id": 10, "address": "192.168.60.1/24"}],
        "failover": {"enabled": False}}
    if pf_ip:
        cfg["port_forwards"] = [{"name": "web", "proto": "tcp", "wan_port": 18080,
                                 "lan_ip": pf_ip, "lan_port": 18082, "enabled": True}]
    return cfg

def desktop_cfg():
    return {"version": 1, "mode": "desktop", "interfaces": [],
            "dhcp": {"enabled": False, "lease_seconds": 86400},
            "dns": {"upstreams": []}, "nat_enabled": True, "firewall_enabled": True,
            "ipv6": {"enabled": False, "ra_enabled": False}, "failover": {"enabled": False}}

def boot_dual():
    log(f"stage3 Part C phase={PHASE} start", time.strftime("%F %T %Z"), "image", IMAGE)
    log(subprocess.run(["free", "-h"], capture_output=True, text=True).stdout)
    log(subprocess.run("ps aux | grep qemu | grep -v grep | cut -c1-160; uptime",
                       shell=True, capture_output=True, text=True).stdout)
    A.overlay(IMAGE, f"{D}/{P}-moyeos-overlay.qcow2")
    A.overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/{P}-upstream-overlay.qcow2")
    A.overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/{P}-client-overlay.qcow2")
    up = VM(f"{P}-upstream", ["-drive", f"file={D}/{P}-upstream-overlay.qcow2,format=qcow2,if=virtio"] + KERN +
            ["-netdev", "socket,id=wan,listen=127.0.0.1:14771",
             "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:50:01,addr=0x3"], mem="256")
    up.wait("root@(none)", 300)
    up.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run", "UMN")
    up.put("/tmp/up.py", A.UP_SERVER, "UPUT")
    ok, out = up.run(
        "ip link set lo up; ip link set ens3 up; "
        f"ip addr add {UP}/24 dev ens3; ip addr add {INET}/32 dev lo; "
        "ip -6 addr add 2001:db8::10/128 dev lo; "
        "sysctl -w net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1; "
        "nohup python3 /tmp/up.py >/tmp/up.log 2>&1 & sleep 4; cat /tmp/up.log; "
        f"dnsmasq -i ens3 --bind-interfaces --listen-address={UP} --no-resolv --no-hosts "
        f"--address=/moyeos.test/{INET} "
        f"--dhcp-range=10.0.2.100,10.0.2.200,12h --dhcp-option=3,{UP} --dhcp-option=6,{UP} "
        "--dhcp-leasefile=/tmp/up.leases --log-dhcp --log-facility=/tmp/dnsmasq.log; "
        f"for i in $(seq 1 30); do curl -s -m 5 http://{INET}:18081/ && break; sleep 3; done; "
        "ip -br addr", "USET", 240)
    check("upstream_ready", "MOYEOS-INET-OK" in out)

    me = VM(f"{P}-moyeos", ["-drive", f"file={D}/{P}-moyeos-overlay.qcow2,format=qcow2,if=virtio",
                            "-netdev", "socket,id=wan,connect=127.0.0.1:14771",
                            "-device", "virtio-net-pci,netdev=wan,mac=52:54:00:00:50:02,addr=0x3",
                            "-netdev", "socket,id=lan,listen=127.0.0.1:14772",
                            "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:50:03,addr=0x4"],
            mem=os.environ.get("PARTC_MEM", "768"), smp="2")
    cl = VM(f"{P}-client", ["-drive", f"file={D}/{P}-client-overlay.qcow2,format=qcow2,if=virtio"] + KERN +
            ["-netdev", "socket,id=lan,connect=127.0.0.1:14772",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:50:13,addr=0x3"], mem="256")
    cl.wait("root@(none)", 300)
    cl.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run; ip link set lo up; ip link set ens3 up", "CMN")
    ok = me.wait("root@moyeos", 1500)
    me.run("for i in $(seq 1 120); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 120); do systemctl is-active docker | grep -q '^active' && break; sleep 5; done; "
           "systemctl is-active moyeos-panel moyeos-netd NetworkManager docker; free -m; uptime",
           "WAITBOOT", 1200)
    ok2, out = me.run("cat /etc/moyeos-stage3-test-image; ip -br addr; ip route; "
                      "curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo", "BOOT", 240)
    check("router_boot", ok and ok2 and "ens3" in out and "ens4" in out)
    check("panel_1_0_1", '"version":"1.0.1"' in out,
          "appVersion still 1.0.1 until release bump (test image, as Part A/B)")
    ok, out = me.run("curl -s -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
                     "http://127.0.0.1:8090/api/v1/setup; echo; "
                     "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo",
                     "SETUP", 240)
    check("setup", '"setup_done":true' in out)
    return up, cl, me

def apply_router(me, cfg, tag="APPLY1"):
    ok, out = A.api_post(me, "/api/v1/network/apply", cfg, tag, 900)
    return out

def wan_ip_of(out):
    m = re.search(r"ens3\s+UP\s+(10\.0\.2\.\d+)", out) or re.search(r"ens3\s+\S+\s+(10\.0\.2\.\d+)/24", out)
    return m.group(1) if m else ""

def client_dhcp(cl, tag="CDHCP"):
    ok, out = cl.run("dhcpcd -4 -w -t 60 ens3; ip -br addr; ip route; cat /etc/resolv.conf",
                     tag, 300)
    m = re.search(r"leased (192\.168\.50\.\d+)", out) or re.search(r"(192\.168\.50\.\d+)/24", out)
    return (m.group(1) if m else ""), out

def container_up(me):
    return me.run(
        "mkdir -p /tmp/ctr && cp /opt/moyeos-stage3-test/ctrprobe /tmp/ctr/probe && "
        "tar -C /tmp/ctr -cf - . | docker import - moyeos-ctrprobe:test && "
        "docker run -d --name probe --restart unless-stopped -p 18088:8080 "
        "moyeos-ctrprobe:test /probe serve; sleep 3; docker ps; docker logs probe; "
        "docker inspect -f '{{.NetworkSettings.IPAddress}} {{.State.Status}}' probe; "
        "docker exec probe /probe env; cat /etc/resolv.conf; "
        "iptables -S FORWARD; iptables -S DOCKER-USER; nft list table inet moyeos",
        "CTRUP", 900)

def container_tests(me, cl, wan, sfx, expect_note=""):
    ok, out = me.run(f"docker exec probe /probe get http://{INET}:18081/ctr-{sfx}; echo ctr_egress_rc:$?",
                     "CTRE" + sfx.upper()[:6], 300)
    check(f"container_egress_{sfx}", f"MOYEOS-INET-OK src={wan}" in out, expect_note)
    ok, out = me.run("docker exec probe /probe resolve moyeos.test; echo ctr_dns_rc:$?; "
                     f"docker exec probe /probe get http://moyeos.test:18081/ctr-dns-{sfx}; echo rc:$?",
                     "CTRD" + sfx.upper()[:6], 300)
    check(f"container_dns_{sfx}", "RESOLVED moyeos.test" in out and INET in out
          and "MOYEOS-INET-OK" in out, expect_note)
    ok, out = cl.run(f"curl -s -m 20 http://{LANIP}:18088/from-lan-{sfx}; echo pub_rc:$?",
                     "CPUB" + sfx.upper()[:6], 240)
    check(f"container_published_lan_{sfx}", "CTR-OK" in out, expect_note)

def finish(vms, t0):
    log("SUMMARY", json.dumps(A.results, ensure_ascii=False))
    log("counts PASS", list(A.results.values()).count("PASS"),
        "FAIL", list(A.results.values()).count("FAIL"),
        "other", {k: v for k, v in A.results.items() if v not in ("PASS", "FAIL")},
        "elapsed_s", int(time.time() - t0))
    open(f"{D}/partC-{PHASE}-results.json", "w").write(
        json.dumps(A.results, indent=1, ensure_ascii=False))
    for v in vms: v.kill()
    log(f"PARTC_{PHASE.upper()}_DONE VMs stopped")
    return 0 if "FAIL" not in A.results.values() else 1

# ---------------- discover: pre-fix adjudication ----------------

def phase_discover():
    t0 = time.time()
    up, cl, me = boot_dual()
    out = apply_router(me, router_cfg())
    check("apply_phase4_config", '"applied_to_network":true' in out)
    ok, out = me.run("ip -br addr; ip route; cat /etc/resolv.conf; "
                     "getent ahostsv4 moyeos.test; nft list table inet moyeos", "STATE1", 300)
    wan = wan_ip_of(out); log("router WAN ip:", wan)
    check("lan_and_wan", f"{LANIP}/24" in out and f"default via {UP}" in out and bool(wan))
    check("host_dns_router", INET in out)
    cip, out = client_dhcp(cl)
    check("client_dhcp", bool(cip), cip)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/client-nat; "
                     f"busybox nslookup moyeos.test {LANIP}", "CNAT", 240)
    check("client_nat_dns", f"MOYEOS-INET-OK src={wan}" in out and INET in out,
          "LAN client fine -- isolates the container question")
    ok, out = container_up(me)
    check("container_running_published", "probe" in out and "running" in out)
    log("PRE-FIX container adjudication (FAIL here = proven bug, golden fix authorized)")
    container_tests(me, cl, wan, "prefix", "pre-fix image: stage2 suspicion, live verdict")
    me.run("nft list table inet moyeos | grep -E 'counter|policy'; "
           "iptables -L FORWARD -v -n; journalctl -u moyeos-netd --no-pager -n 20", "MFIN", 240)
    up.run("cat /tmp/http.log", "UFIN", 120)
    return finish((me, cl, up), t0)

# ---------------- full: 49 + container + mode order ----------------

def phase_full():
    t0 = time.time()
    up, cl, me = boot_dual()
    out = apply_router(me, router_cfg())
    check("apply_phase4_config", '"applied_to_network":true' in out)
    ok, out = me.run("ip -br addr; ip route; ip -br link show ens4.10; "
                     "nft list table inet moyeos; cat /etc/resolv.conf; "
                     "iptables -S DOCKER-USER; sysctl net.ipv4.ip_forward net.ipv6.conf.all.forwarding",
                     "NETS", 300)
    wan = wan_ip_of(out); log("router WAN ip:", wan)
    check("lan_and_wan", f"{LANIP}/24" in out and f"default via {UP}" in out and bool(wan),
          "WAN DHCP lease + gateway, LAN static")
    check("ipv6_lan_addr", "fd00:50::1/64" in out)
    check("static_route", "10.10.0.0/16 via 192.168.50.254" in out)
    check("vlan_iface", "ens4.10" in out and "192.168.60.1/24" in out)
    check("custom_fw_rule", "moyeos-custom:ssh-lan" in out)
    check("docker_user_router_rules",
          re.search(r"-A DOCKER-USER -i ens4 -o ens3 .*--comment moyeos -j ACCEPT", out) is not None
          and re.search(r"-A DOCKER-USER -i ens3 -o ens4 .*RELATED,ESTABLISHED.*--comment moyeos", out) is not None)
    check("resolv_loopback_plus_lan", "nameserver 127.0.0.1" in out
          and f"nameserver {LANIP}" in out, "container DNS fix, host file")
    ok, out = me.run("getent ahostsv4 moyeos.test; curl -s -m 20 http://moyeos.test:18081/router-host",
                     "MHOST", 240)
    check("host_dns_and_net_router", INET in out and f"src={wan}" in out)

    # client JOINS after the router exists (run1 lesson: it booted
    # before apply, its RS was long gone and networkd's periodic RA
    # interval is minutes -- SLAAC "failed" on harness order, 1.0.1
    # started the client after apply). Bounce = plugging in a device.
    cl.run("sysctl -w net.ipv6.conf.ens3.accept_ra=2; ip link set ens3 down; "
           "sleep 2; ip link set ens3 up", "CJOIN", 120)
    cip, out = client_dhcp(cl)
    check("client_dhcp", bool(cip) and f"default via {LANIP}" in out, cip)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/client-nat; "
                     f"busybox nslookup moyeos.test {LANIP}; "
                     "sysctl -w net.ipv6.conf.ens3.accept_ra=2; "
                     "for i in $(seq 1 24); do ip -6 -br addr show ens3 | grep -q 'fd00:50:' && break; sleep 5; done; "
                     "ip -6 -br addr; ip -6 route", "CNAT", 420)
    check("client_nat_dns", f"MOYEOS-INET-OK src={wan}" in out and INET in out,
          "NAT src = WAN DHCP IP (stricter than 1.0.1)")
    check("client_ipv6_slaac", "fd00:50:" in out and "default via fe80:" in out,
          "SLAAC addr from router RA")
    ok, out = cl.run(f"curl -s -m 300 -o /tmp/big http://{INET}:18081/big; sha256sum /tmp/big",
                     "CBIG", 480)
    check("client_big_file_return", A.BIG_SHA in out, "4MiB through NAT, sha256")

    ok, out = me.run("curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/devices; echo; "
                     "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/firewall | head -c 3000; echo",
                     "DEVS", 240)
    check("devices_shows_lease", bool(cip) and cip in out)
    check("firewall_api_rules", "masquerade" in out)
    ok, out = me.run("curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     f"-d '{{\"kind\":\"ping\",\"target\":\"{UP}\"}}' "
                     "http://127.0.0.1:8090/api/v1/network/diagnose; echo; "
                     "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"kind\":\"dns\",\"target\":\"moyeos.test\"}' "
                     "http://127.0.0.1:8090/api/v1/network/diagnose; echo", "DIAG", 300)
    check("diagnose_ping_dns", out.count('"ok":true') >= 2)

    # port forward
    cl.run("nohup python3 -c \"from http.server import HTTPServer,BaseHTTPRequestHandler;"
           "h=type('H',(BaseHTTPRequestHandler,),{'do_GET':lambda s:(s.send_response(200),s.end_headers(),s.wfile.write(b'MOYEOS-PF-OK')),'log_message':lambda *a:None});"
           "HTTPServer(('0.0.0.0',18082),h).serve_forever()\" >/tmp/pf.log 2>&1 & "
           "for i in $(seq 1 30); do curl -s -m 5 http://127.0.0.1:18082/ | grep -q PF-OK && break; sleep 3; done; "
           "curl -s -m 5 http://127.0.0.1:18082/; echo; cat /tmp/pf.log", "PFSV", 240)
    out = apply_router(me, router_cfg(pf_ip=cip), "APPLYPF")
    ok, nout = me.run("nft list table inet moyeos | grep -E 'dnat|moyeos-pf'; ip -br addr show ens3; "
                      "iptables -S FORWARD | head -3; iptables -S DOCKER-USER",
                      "PFNFT", 180)
    wan = wan_ip_of(nout) or wan; log("WAN ip after pf apply:", wan)
    check("apply_port_forward", '"applied_to_network":true' in out and "dnat" in nout)
    ok, out = up.run(f"curl -s -m 20 http://{wan}:18080/; echo pf_rc:$?", "PFCL", 180)
    check("port_forward_reaches_client", "MOYEOS-PF-OK" in out)

    # real container in router mode (the Part C adjudication, post-fix)
    ok, out = container_up(me)
    check("docker_test_container_listed", "probe" in out and "running" in out and "18088" in out,
          "1.0.1 item, now a real serving probe not just listed")
    check("container_resolv_is_lan_ip", f"nameserver {LANIP}" in out and "8.8.8.8" not in out,
          "Docker kept LAN IP, no silent Google DNS")
    container_tests(me, cl, wan, "router")

    # managers (install/core/uninstall; GUI windows out of scope)
    for app in ["moyeos-mihomo-manager", "moyeos-docker-manager",
                "moyeos-adguard-manager", "moyeos-wireguard-manager"]:
        ok, out = me.run(
            "curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
            f"-d '{{\"bundle_id\":\"{app}\"}}' http://127.0.0.1:8090/api/v1/apps/install; echo; "
            f"ls /usr/share/applications/{app}.desktop /home/moye/Desktop/{app}.desktop; "
            f"systemctl is-active moyeos-app-{app}", "INST" + app.split("-")[1][:4].upper(), 600)
        check(f"install_{app}", f'"id":"{app}"' in out and f"{app}.desktop" in out and "active" in out)
    ok, out = me.run("for i in $(seq 1 40); do curl -s -m 5 http://127.0.0.1:9090/version | grep -qi version && break; sleep 5; done; "
                     "curl -s -m 5 http://127.0.0.1:9090/version; echo; "
                     "ss -ltnp | grep -E '7890|9090|5353|3000'; pgrep -a AdGuardHome; echo pgrep_rc:$?",
                     "CORE", 420)
    check("mihomo_core_api", "version" in out.lower() and "9090" in out)
    check("adguard_default_disabled", ":5353" not in out and "AdGuardHome -c" not in out)
    for app in ["moyeos-mihomo-manager", "moyeos-docker-manager",
                "moyeos-adguard-manager", "moyeos-wireguard-manager"]:
        A.results[f"window_{app}"] = "未测-桌面视觉不在stage3范围"
    A.results["service_survives_gui_close"] = "未测-同上(无GUI窗口)"
    log("GUI window x4 + service_survives_gui_close: 未测, desktop visual out of stage3 scope")

    wg_py = ("import socket,json\n"
             "def call(m,p=None):\n"
             " s=socket.socket(socket.AF_UNIX);s.connect('/run/moyeos/netd.sock')\n"
             " s.sendall((json.dumps({'method':m,'params':p or {}})+'\\n').encode())\n"
             " d=s.recv(65536);s.close();print(m,d.decode())\n"
             "call('wg_create',{'name':'wg0','address':'10.8.0.1/24','listen_port':51820})\n"
             "call('wg_control',{'name':'wg0','action':'up'})\n"
             "call('wg_list')\n")
    me.put("/tmp/wg.py", wg_py, "WGPUT")
    ok, out = me.run("python3 /tmp/wg.py; ip -br addr show wg0; wg show wg0", "WG", 300)
    check("wireguard_tunnel_up", "10.8.0.1/24" in out and "listening port: 51820" in out)
    me.run("wg-quick down wg0", "WGD", 120)
    ok, out = me.run("curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"id\":\"moyeos-adguard-manager\"}' "
                     "http://127.0.0.1:8090/api/v1/apps/uninstall; echo; "
                     "ls /usr/share/applications/moyeos-adguard-manager.desktop 2>&1; "
                     "systemctl is-active moyeos-app-moyeos-adguard-manager", "UNIN", 600)
    check("uninstall_adguard_clean", '"uninstalled":"moyeos-adguard-manager"' in out and "inactive" in out)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/still-works", "CFIN", 180)
    check("routing_still_works", f"MOYEOS-INET-OK src={wan}" in out)

    ok, out = me.run("curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/system/update; echo; "
                     "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/system/backup | head -c 600; echo; "
                     "curl -s -b /tmp/c.txt 'http://127.0.0.1:8090/api/v1/system/logs?unit=moyeos-panel&lines=5' | head -c 600; echo",
                     "P7API", 300)
    check("update_status_api", "current_version" in out or "upgradable" in out)
    check("backup_export_api", "netd" in out or "format" in out)
    check("logs_api", "moyeos-panel" in out or "lines" in out)

    me.run("systemctl stop moyeos-panel", "KILLP", 180)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/panel-stopped; "
                     f"busybox nslookup moyeos.test {LANIP}", "INDP", 240)
    check("forwarding_survives_panel_stop", f"MOYEOS-INET-OK src={wan}" in out and INET in out)
    me.run("systemctl start moyeos-panel; "
           "for i in $(seq 1 60); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "curl -s http://127.0.0.1:8090/api/v1/health; echo; "
           "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo", "RSTP", 600)

    ok, out = me.run("curl -s http://127.0.0.1:8090/api/v1/health; echo; "
                     "curl -s -o /dev/null -w '%{http_code} %{content_type}' http://127.0.0.1:8090/openapi.json; echo; "
                     "curl -s http://127.0.0.1:8090/openapi.json | head -c 200; echo; "
                     "curl -s -o /dev/null -w 'docs:%{http_code}' http://127.0.0.1:8090/docs; echo",
                     "OAPI", 300)
    check("network_initialized_true", '"network_initialized":true' in out)
    check("openapi_json", "openapi" in out and "200" in out)
    check("docs_404", "docs:404" in out)
    ok, out = me.run("stat -c '%a %U:%G %n' /etc/moyeos /etc/moyeos/netd.json /var/lib/moyeos /run/moyeos /run/moyeos/netd.sock /var/run/docker.sock; "
                     "echo ---WW; find /etc/moyeos /var/lib/moyeos -perm -o+w 2>/dev/null; echo ---ENDWW",
                     "PERM", 180)
    ww = out.split("---WW")[-1].split("---ENDWW")[0]
    check("perms_no_world_write", "/etc/moyeos/" not in ww and "/var/lib/moyeos/" not in ww, ww.strip()[:160])
    ok, out = me.run("nft list table inet moyeos; sysctl net.ipv4.ip_forward net.ipv6.conf.all.forwarding",
                     "NFTC", 180)
    pkts = [int(n) for n in re.findall(r"counter packets (\d+)", out)]
    check("nft_counters_ipv6_fwd", bool(pkts) and max(pkts) > 0
          and "net.ipv6.conf.all.forwarding = 1" in out, f"counter packets={pkts}")
    bridge_pkts = [int(n) for n in re.findall(r'counter packets (\d+) bytes \d+ accept comment "moyeos-docker-bridge"', out)]
    check("docker_bridge_counters_nonzero", bool(bridge_pkts) and sum(bridge_pkts) > 0,
          f"bridge packets={bridge_pkts}")

    # WAN down/up
    me.run("ip link set ens3 down; sleep 3", "WDWN", 120)
    ok, out = cl.run(f"curl -s -m 8 http://{INET}:18081/wan-down; echo rc:$?", "CDWN", 120)
    check("wan_down_client_fails", "MOYEOS-INET-OK" not in out)
    me.run("ip link set ens3 up; "
           "for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -q '10.0.2.' && ip route | grep -q default && break; sleep 5; done; "
           "ip -br addr show ens3; ip route", "WUP", 600)
    ok, out = cl.run(f"for i in 1 2 3 4 5 6; do curl -s -m 15 http://{INET}:18081/wan-up && break; sleep 5; done",
                     "CUP", 300)
    m = re.search(r"src=(10\.0\.2\.\d+)", out); wan = m.group(1) if m else wan
    check("wan_up_recovers", "MOYEOS-INET-OK src=10.0.2." in out, f"wan now {wan}")

    # wrong config: invalid CIDR rejected, then REAL rollback (ens9)
    bad = router_cfg(pf_ip=cip); bad["interfaces"][1]["ipv4"]["address"] = "999.1.1.1/24"
    out = apply_router(me, bad, "APPLYBAD")
    check("invalid_cidr_rejected", '"applied_to_network":true' not in out, out[-300:])
    out = apply_router(me, router_cfg(pf_ip=cip, lan="ens9"), "APPLYENS9")
    ok, st = me.run("ip -br addr; ip route; cat /etc/moyeos/netd.json; ls /etc/systemd/network/; "
                    "grep -rl ens9 /etc/systemd/network/ /etc/moyeos/ 2>/dev/null; echo grep9_rc:$?; "
                    "systemctl is-active moyeos-dnsmasq moyeos-netd", "RBSTATE9", 300)
    wan = wan_ip_of(st) or wan
    check("bad_config_rejected_lan_intact",
          '"applied_to_network":true' not in out and f"{LANIP}/24" in st
          and "grep9_rc:0" not in st,
          "ens9 health-check rollback (1.0.1 49-item was invalid-CIDR only; both done here)")
    log("ens9 apply response tail:", out[-500:])
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/after-rollback; "
                     f"busybox nslookup moyeos.test {LANIP}", "CRB9", 240)
    check("client_ok_after_rollback", f"MOYEOS-INET-OK src={wan}" in out and INET in out)

    # netd crash
    me.run("systemctl kill -s SIGKILL moyeos-netd; "
           "for i in $(seq 1 40); do systemctl is-active moyeos-netd | grep -q '^active' && break; sleep 5; done; "
           "systemctl is-active moyeos-netd moyeos-dnsmasq", "NETDREC", 420)
    ok, out = me.run("systemctl is-active moyeos-netd moyeos-dnsmasq; "
                     "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/status; echo", "SVC2", 240)
    check("netd_crash_recover", out.count("active") >= 2 and '"mode":"router"' in out)

    # docker restart: nft/NAT/rules/container intact
    ok, out = me.run("date +%T; time systemctl restart docker; date +%T; "
                     "for i in $(seq 1 60); do docker ps --format '{{.Names}} {{.Status}}' | grep -q '^probe Up' && break; sleep 5; done; "
                     "docker ps; systemctl is-active docker moyeos-netd; "
                     "iptables -S DOCKER-USER; nft list table inet moyeos >/dev/null && echo NFT-INTACT; "
                     "ip -br addr", "DKR", 900)
    check("docker_restart_rules_nft_intact", "NFT-INTACT" in out
          and len(re.findall(r"--comment moyeos", out)) >= 2 and "probe" in out)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/after-docker-restart", "CDKR", 180)
    check("routing_after_docker_restart", f"MOYEOS-INET-OK src={wan}" in out)
    container_tests(me, cl, wan, "dockerrestart")

    # reboot: config, reconciliation (netd before docker), container
    me.run("systemctl reboot", "REBT", 60)
    time.sleep(25)
    with me.lock: me.buf = b""
    okb = me.wait("root@moyeos", 1500)
    me.run("for i in $(seq 1 120); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 120); do systemctl is-active docker | grep -q '^active' && break; sleep 5; done; "
           "for i in $(seq 1 60); do docker ps --format '{{.Names}} {{.Status}}' | grep -q '^probe Up' && break; sleep 5; done; "
           "date +%T; systemctl is-active moyeos-netd moyeos-panel docker moyeos-dnsmasq; "
           "journalctl -b -u moyeos-netd --no-pager -o short-iso | head -25", "WAITRB", 1500)
    ok, out = me.run("date +%T; ip -br addr; ip route; iptables -S DOCKER-USER; "
                     "nft list tables; docker ps; cat /etc/resolv.conf; "
                     "curl -s http://127.0.0.1:8090/api/v1/health; echo; "
                     "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo",
                     "RBOK", 420)
    wan = wan_ip_of(out) or wan; log("WAN ip after reboot:", wan)
    rules = re.findall(r"-A DOCKER-USER .*--comment moyeos .*", out)
    check("reboot_recovery", okb and f"{LANIP}/24" in out and f"default via {UP}" in out
          and '"network_initialized":true' in out)
    check("reboot_docker_reconciliation_dual_nic", len(rules) >= 2,
          f"DOCKER-USER moyeos rules after reboot (netd boots before docker): {rules}")
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/after-reboot; "
                     f"busybox nslookup moyeos.test {LANIP}", "RCLI", 240)
    check("client_online_after_reboot", f"MOYEOS-INET-OK src={wan}" in out and INET in out)
    container_tests(me, cl, wan, "reboot")

    # router -> desktop: NM must DHCP ens3 (Part B #4/#7 order, dual NIC)
    out = apply_router(me, desktop_cfg(), "APPLYDESK")
    check("router_to_desktop_apply", '"applied_to_network":true' in out or '"mode":"desktop"' in out,
          out[-300:])
    me.run("for i in $(seq 1 72); do ip -4 -br addr show ens3 | grep -qE '10\\.0\\.2\\.(1[0-9][0-9]|200)/24' && ip route | grep -q default && break; sleep 5; done; "
           "ip -br addr; ip route", "WAITDHCP", 600)
    ok, out = me.run("ip -br addr; ip route; nmcli -t -f DEVICE,STATE,CONNECTION device; "
                     "echo ---TABLES; nft list tables; echo ---DU; iptables -S DOCKER-USER; "
                     "ls -l /etc/resolv.conf; cat /etc/resolv.conf; "
                     "ls /etc/systemd/network/ /etc/moyeos/; "
                     "systemctl is-active moyeos-dnsmasq docker NetworkManager; "
                     "getent ahostsv4 moyeos.test; curl -s -m 20 http://moyeos.test:18081/desktop-host; "
                     "docker ps; curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/status; echo",
                     "DESKAUDIT", 480)
    dip = wan_ip_of(out); log("desktop DHCP ip (ens3):", dip)
    ens3_line = next((l for l in out.splitlines() if l.startswith("ens3:")), "")
    check("desktop_nm_dhcp_after_router", bool(dip) and f"default via {UP}" in out
          and ens3_line.startswith("ens3:connected:") and "metric 100" in out,
          "Part B #4 order fix, router->desktop leg")
    check("desktop_clean_after_router", "inet moyeos" not in out.split("---TABLES")[-1].split("---DU")[0]
          and "--comment moyeos" not in out.split("---DU")[-1].split("resolv")[0]
          and "/run/NetworkManager/resolv.conf" in out and '"mode":"desktop"' in out
          and f"{LANIP}/24" not in out)
    check("desktop_host_dns_net", INET in out and "MOYEOS-INET-OK" in out)
    check("desktop_vlan_iface_gone", "ens4.10" not in out,
          "run1: ens4.10 stayed UP after desktop switch")
    ok, out = me.run(f"docker exec probe /probe get http://{INET}:18081/ctr-desktop; echo; "
                     "docker restart probe; sleep 3; "
                     "docker exec probe /probe resolve moyeos.test; echo rc:$?", "DESKCTR", 480)
    check("desktop_container_egress_dns", f"src={dip}" in out and "RESOLVED moyeos.test" in out,
          "egress without restart; DNS after container restart (snapshot, Docker-inherent)")

    # desktop -> router back
    out = apply_router(me, router_cfg(pf_ip=cip), "APPLYBACK")
    check("desktop_to_router_apply", '"applied_to_network":true' in out, out[-300:])
    ok, out = me.run("for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -q '10.0.2.' && ip route | grep -q default && break; sleep 5; done; "
                     "ip -br addr; ip route; iptables -S DOCKER-USER; cat /etc/resolv.conf; "
                     "systemctl is-active moyeos-dnsmasq docker; docker ps", "BACKSTATE", 600)
    wan = wan_ip_of(out) or wan; log("WAN ip back in router:", wan)
    check("router_back_state", f"{LANIP}/24" in out and f"default via {UP}" in out
          and len(re.findall(r"--comment moyeos", out)) >= 2
          and f"nameserver {LANIP}" in out)
    cip2, out = client_dhcp(cl, "CDHCP2")
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/router-back; "
                     f"busybox nslookup moyeos.test {LANIP}", "CBACK", 240)
    check("client_ok_router_back", bool(cip2) and f"MOYEOS-INET-OK src={wan}" in out and INET in out, cip2)
    # container DNS snapshot still points at desktop-era DNS (10.0.2.2,
    # reachable via WAN) or LAN IP; restart = user action, then strict
    me.run("docker exec probe /probe env; docker restart probe; sleep 3; docker ps", "CTRRE", 420)
    container_tests(me, cl, wan, "routerback")
    up.run("cat /tmp/http.log; echo ---; cat /tmp/up.leases", "UFIN", 120)
    me.run("journalctl -u moyeos-netd --no-pager -n 60; free -m", "MFIN", 240)
    return finish((me, cl, up), t0)


# ---------------- slaac: RA adjudication with capture ----------------

CAP6 = '''
import socket, struct, time
s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
s.bind(("ens3", 0))
out = open("/tmp/cap6.log", "a", buffering=1)
out.write("CAP6-START\n")
while True:
    f = s.recv(65536)
    if len(f) < 54: continue
    if struct.unpack(">H", f[12:14])[0] != 0x86dd: continue
    if f[20] != 58: continue  # ICMPv6 (no ext headers in ND)
    src = socket.inet_ntop(socket.AF_INET6, f[22:38])
    dst = socket.inet_ntop(socket.AF_INET6, f[38:54])
    out.write(f"t={time.strftime(chr(37)+chr(84))} ICMPv6 type={f[54]} src={src} dst={dst} len={len(f)}\n")
'''

RS_SENDER = '''
import socket, struct, time
s = socket.socket(socket.AF_INET6, socket.SOCK_RAW, socket.IPPROTO_ICMPV6)
s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_MULTICAST_IF, socket.if_nametoindex("ens3"))
s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_MULTICAST_HOPS, 255)
for i in range(6):
    s.sendto(struct.pack(">BBHI", 133, 0, 0, 0),
             ("ff02::2", 0, 0, socket.if_nametoindex("ens3")))
    print("RS sent", i, flush=True); time.sleep(4)
'''

def phase_slaac():
    """full run1/run2: client never SLAACed (booted-before-apply, then
    bounced-in). Adjudicate with wire capture: does networkd send RA
    at all, does RS elicit one, is dhcpcd killing kernel RA? Client
    joins with NO dhcpcd running, capture on from the start."""
    t0 = time.time()
    up, cl, me = boot_dual()
    out = apply_router(me, router_cfg())
    check("apply_phase4_config", '"applied_to_network":true' in out)
    ok, out = me.run("cat /etc/systemd/network/10-moyeos-lan.network; "
                     "networkctl status ens4 --no-pager; "
                     "sysctl net.ipv6.conf.all.forwarding net.ipv6.conf.ens4.forwarding "
                     "net.ipv6.conf.ens4.accept_ra net.ipv6.conf.ens3.accept_ra; "
                     "ip -6 addr show ens4; ip -d link show ens4; ip -d link show ens3; "
                     "cat /proc/sys/net/ipv6/conf/ens4/addr_gen_mode /proc/sys/net/ipv6/conf/ens3/addr_gen_mode; "
                     "journalctl -b -u systemd-networkd --no-pager | tail -30",
                     "RADIAG", 300)
    cl.put("/tmp/cap6.py", CAP6, "CAPPUT")
    cl.run("sysctl net.ipv6.conf.ens3.accept_ra net.ipv6.conf.all.forwarding; "
           "nohup python3 /tmp/cap6.py >/tmp/cap6.err 2>&1 & "
           "for i in $(seq 1 20); do test -f /tmp/cap6.log && break; sleep 3; done; "
           "cat /tmp/cap6.log /tmp/cap6.err; ps aux | grep cap6",
           "CAPON", 120)
    ok, out = cl.run("sysctl -w net.ipv6.conf.ens3.accept_ra=2; ip link set ens3 down; "
                     "sleep 2; ip link set ens3 up; "
                     "for i in $(seq 1 36); do ip -6 -br addr show ens3 | grep -q 'fd00:50:' && break; sleep 5; done; "
                     "ip -6 -br addr; ip -6 route; sysctl net.ipv6.conf.ens3.accept_ra; cat /tmp/cap6.log",
                     "CSLAAC1", 420)
    got = bool(re.search(r"ens3\s+UP\s+fd00:50:", out)) or "default via fe80:" in out
    log("SLAAC after clean join (no dhcpcd):", got)
    if not got:
        # remedy ladder, each step evidenced: (1) addrgenmode eui64
        # on the LAN (NM sets addr_gen_mode=none on managed links and
        # the kernel never regenerates LL by itself), (2) link bounce
        ok, mout = me.run("cat /proc/sys/net/ipv6/conf/ens4/addr_gen_mode; ip -6 addr show ens4; "
                          "ip link set dev ens4 addrgenmode eui64; sleep 5; "
                          "cat /proc/sys/net/ipv6/conf/ens4/addr_gen_mode; ip -6 addr show ens4",
                          "REMEDY1", 240)
        log("after addrgenmode eui64, ens4 fe80:", "fe80:" in mout.split("REMEDY1")[0].rsplit("addr_gen_mode", 1)[-1])
        ok, out = cl.run("ip link set ens3 down; sleep 2; ip link set ens3 up; "
                         "for i in $(seq 1 24); do ip -6 -br addr show ens3 | grep -q 'fd00:50:' && break; sleep 5; done; "
                         "ip -6 -br addr; ip -6 route; cat /tmp/cap6.log /tmp/cap6.err", "CSLAAC1B", 420)
        got = "default via fe80:" in out
        log("SLAAC after addrgenmode remedy:", got)
    if not got:
        ok, mout = me.run("ip link set ens4 down; sleep 2; ip link set ens4 up; sleep 8; "
                          "ip -6 addr show ens4; networkctl status ens4 --no-pager | head -20",
                          "REMEDY2", 240)
        ok, out = cl.run("ip link set ens3 down; sleep 2; ip link set ens3 up; "
                         "for i in $(seq 1 24); do ip -6 -br addr show ens3 | grep -q 'fd00:50:' && break; sleep 5; done; "
                         "ip -6 -br addr; ip -6 route; cat /tmp/cap6.log /tmp/cap6.err", "CSLAAC1C", 420)
        got = "default via fe80:" in out
        log("SLAAC after LAN link bounce:", got)
    if not got:
        cl.put("/tmp/rs.py", RS_SENDER, "RSPUT")
        ok, out = cl.run("python3 /tmp/rs.py; "
                         "for i in $(seq 1 24); do ip -6 -br addr show ens3 | grep -q 'fd00:50:' && break; sleep 5; done; "
                         "ip -6 -br addr; ip -6 route; cat /tmp/cap6.log", "CSLAAC2", 420)
        log("SLAAC after explicit RS x6:", "fd00:50:" in out)
    check("client_ipv6_slaac", "fd00:50:" in out and "default via fe80:" in out,
          "capture in log: RA type=134 presence decides product vs harness")
    check("ra_on_wire", "ICMPv6 type=134" in out, "AF_PACKET capture, client side")
    cip, dout = client_dhcp(cl)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/slaac-phase; ip -6 -br addr; "
                     "sysctl net.ipv6.conf.ens3.accept_ra; cat /tmp/cap6.log", "CFIN6", 240)
    check("client_dhcp_after_slaac", bool(cip) and "MOYEOS-INET-OK" in out, cip)
    me.run("journalctl -b -u systemd-networkd --no-pager | tail -20; "
           "networkctl status ens4 --no-pager | head -25", "MFIN6", 240)
    return finish((me, cl, up), t0)

# ---------------- ra: bypass IPv6 RA/SLAAC ----------------

RA_SENDER = '''
import socket, struct, time
# Real ICMPv6 Router Advertisement for fd00:31::/64 from the upstream
# (the helper image dnsmasq run has no v6 range; radvd not installed).
# Kernel computes the ICMPv6 checksum for IPPROTO_ICMPV6 raw sockets
# kernel always fills ICMPv6 checksum (IPV6_CHECKSUM sockopt = EINVAL, run1).
s = socket.socket(socket.AF_INET6, socket.SOCK_RAW, socket.IPPROTO_ICMPV6)
s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_MULTICAST_IF,
             socket.if_nametoindex("ens3"))
s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_MULTICAST_HOPS, 255)
prefix = socket.inet_pton(socket.AF_INET6, "fd00:31::")
# RA: type134 code0 csum0 curhop64 flags0 lifetime1800 reachable0 retrans0
ra = struct.pack(">BBHBBHII", 134, 0, 0, 64, 0, 1800, 0, 0)
# Prefix info: type3 len4 plen64 flags L|A=0xc0 valid86400 pref43200 rsvd prefix
ra += struct.pack(">BBBBIII", 3, 4, 64, 0xc0, 86400, 43200, 0) + prefix
# RDNSS: type25 len3 rsvd lifetime1800 fd00:31::1
ra += struct.pack(">BBHI", 25, 3, 0, 1800) + socket.inet_pton(socket.AF_INET6, "fd00:31::1")
while True:
    s.sendto(ra, ("ff02::1", 0, 0, socket.if_nametoindex("ens3")))
    print("RA sent", time.strftime("%T"), flush=True)
    time.sleep(10)
'''

def phase_ra():
    t0 = time.time()
    log("stage3 Part C phase=ra start", time.strftime("%F %T %Z"), "image", IMAGE)
    A.overlay(IMAGE, f"{D}/{P}-moyeos-overlay.qcow2")
    A.overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/{P}-upstream-overlay.qcow2")
    A.overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/{P}-client-overlay.qcow2")
    A.start_hub()
    up = VM(f"{P}-upstream", ["-drive", f"file={D}/{P}-upstream-overlay.qcow2,format=qcow2,if=virtio"] + KERN +
            ["-netdev", f"socket,id=lan,connect={A.HUB}",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:01,addr=0x3"], mem="256")
    up.wait("root@(none)", 300)
    up.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run", "UMN")
    up.put("/tmp/up.py", A.UP_SERVER, "UPUT"); up.put("/tmp/ra.py", RA_SENDER, "RAPUT")
    ok, out = up.run(
        "ip link set lo up; ip link set ens3 up; "
        f"ip addr add {A.GW}/24 dev ens3; ip addr add {INET}/32 dev lo; "
        "ip -6 addr add fd00:31::1/64 dev ens3; ip -6 addr add 2001:db8::10/128 dev lo; "
        "sysctl -w net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1; "
        "nohup python3 /tmp/up.py >/tmp/up.log 2>&1 & "
        "nohup python3 /tmp/ra.py >/tmp/ra.log 2>&1 & sleep 4; cat /tmp/up.log /tmp/ra.log; "
        f"dnsmasq -i ens3 --bind-interfaces --listen-address={A.GW} --no-resolv --no-hosts "
        f"--address=/moyeos.test/{INET} --address=/moyeos.test/2001:db8::10 "
        f"--dhcp-range={A.NET}.100,{A.NET}.200,12h --dhcp-option=3,{A.GW} --dhcp-option=6,{A.GW} "
        "--dhcp-leasefile=/tmp/up.leases --log-facility=/tmp/dnsmasq.log; "
        f"for i in $(seq 1 30); do curl -s -m 5 http://{INET}:18081/ && break; sleep 3; done; "
        "ip -br addr", "USET", 240)
    check("upstream_ready_with_ra", "MOYEOS-INET-OK" in out and "RA sent" in out)
    cl = VM(f"{P}-client", ["-drive", f"file={D}/{P}-client-overlay.qcow2,format=qcow2,if=virtio"] + KERN +
            ["-netdev", f"socket,id=lan,connect={A.HUB}",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:13,addr=0x3"], mem="256")
    cl.wait("root@(none)", 300)
    cl.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run; ip link set lo up; ip link set ens3 up; "
           "sysctl -w net.ipv6.conf.ens3.accept_ra=2", "CMN")
    me = VM(f"{P}-moyeos", ["-drive", f"file={D}/{P}-moyeos-overlay.qcow2,format=qcow2,if=virtio",
                            "-netdev", f"socket,id=lan,connect={A.HUB}",
                            "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:02,addr=0x3"],
            mem=os.environ.get("PARTC_MEM", "768"), smp="2")
    ok, out = cl.run("dhcpcd -4 -w -t 60 ens3; ip -br addr; ip route", "CDHCP", 300)
    m = re.search(rf"leased ({A.NET}\.\d+)", out)
    cip = m.group(1) if m else ""
    check("client_dhcp_main", bool(cip), cip)
    ok = me.wait("root@moyeos", 1500)
    me.run("for i in $(seq 1 120); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "curl -s -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/setup; echo; "
           "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
           "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo", "SETUP", 1200)
    out = apply_router(me, A.cfg(), "APPLYBYPASS")
    check("bypass_apply", '"applied_to_network":true' in out)
    ok, out = me.run("ip -br addr; ip -6 route; sysctl net.ipv6.conf.all.forwarding", "MSTATE", 240)
    check("bypass_v6_forwarding_off", "net.ipv6.conf.all.forwarding = 0" in out)
    cl.run(f"pkill dhcpcd; sleep 1; ip route replace default via {A.ME} dev ens3; ip route", "CGW", 120)
    ok, out = cl.run(
        "for i in $(seq 1 30); do ip -6 -br addr show ens3 | grep -q 'fd00:31:' && break; sleep 5; done; "
        "ip -6 -br addr; ip -6 route; ip route", "CSLAAC", 420)
    m6 = re.search(r"(fd00:31:[0-9a-f:]+)/64", out)
    check("client_slaac_from_upstream_ra", bool(m6) and "default via fe80:" in out,
          f"slaac={m6.group(1) if m6 else '?'} (RA every 10s from upstream, bypass not involved)")
    ok, out = cl.run("curl -s -m 20 -6 'http://[2001:db8::10]:18081/v6-direct'; echo v6_rc:$?; "
                     f"curl -s -m 20 http://{INET}:18081/v4-via-bypass", "CV6", 240)
    check("v6_direct_to_main_router", bool(m6) and f"src={m6.group(1)}" in out,
          "server sees client SLAAC address itself, no NAT/bypass")
    check("v4_still_via_bypass", f"MOYEOS-INET-OK src={A.ME}" in out)
    up.run("cat /tmp/http.log; tail -3 /tmp/ra.log", "UFIN", 120)
    return finish((me, cl, up), t0)

if __name__ == "__main__":
    sys.exit({"discover": phase_discover, "full": phase_full, "ra": phase_ra, "slaac": phase_slaac}[PHASE]())
