#!/usr/bin/env python3
"""MoyeOS 1.0.2 stage3 Part B: real Docker five items, 180s confirm
window at real value, bypass<->desktop residue. Same 3-VM L2-hub
topology as Part A (stage3_bypass_vm.py, imported for hub/VM/upstream
services), but the MoyeOS image is the FULL test image: no
--core-only, lightdm/docker/containerd/xrdp all enabled as shipped.

Phases (fresh overlays each, so a host reboot only costs one phase):
  docker  Docker up at boot -> bypass apply -> real container
          (docker import of a static probe binary: the exam LAN is
          offline and the image ships no container image; real
          docker0/iptables/DNAT, minimal userland, labelled) ->
          same-NIC forwarding + big-file return + container
          DNS/egress/published port -> systemctl restart docker ->
          desktop switch (cleanup preserves Docker) + full residue
          audit vs pre-apply baseline -> back to bypass ->
          upstream-DNS -> desktop (08 6(b)4 second leg)
  window  remote (client, non-loopback) guarded IP change, real
          180s: timeout path with Panel+netd restarted mid-window,
          then confirm-via-new-address path held past the deadline

Usage: stage3_partb_vm.py <docker|window> [logfile]
Ports/dir distinct from stability-72h (hub 14770, vm-tmp/stage3/);
exam VMs oom_score_adj=800 (VM class), memory trimmed for the 72h
long-run sharing the host.
"""
import json, os, re, subprocess, sys, time

PHASE = sys.argv[1]
LOGFILE = sys.argv[2] if len(sys.argv) > 2 else None
sys.argv = [sys.argv[0]] + ([LOGFILE] if LOGFILE else [])
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import stage3_bypass_vm as A

log, check, cfg, VM = A.log, A.check, A.cfg, A.VM
D, BASE, HUB = A.D, A.BASE, A.HUB
NET, GW, ME, INET = A.NET, A.GW, A.ME, A.INET
ME3 = f"{NET}.3"
IMAGE = os.environ.get("PARTB_IMAGE", f"{D}/MoyeOS-1.0.2-stage3-partB-amd64.qcow2")
P = PHASE  # name prefix: socks/overlays distinct per phase

def desktop_cfg():
    return {"version": 1, "mode": "desktop", "interfaces": [],
            "dhcp": {"enabled": False, "lease_seconds": 86400},
            "dns": {"upstreams": []}, "nat_enabled": True, "firewall_enabled": True,
            "ipv6": {"enabled": False, "ra_enabled": False}, "failover": {"enabled": False}}

def boot_topology(wait_docker=False):
    log(f"stage3 Part B phase={PHASE} start", time.strftime("%F %T %Z"), "image", IMAGE)
    log(subprocess.run(["free", "-h"], capture_output=True, text=True).stdout)
    log(subprocess.run("ps aux | grep qemu | grep -v grep | cut -c1-160; uptime",
                       shell=True, capture_output=True, text=True).stdout)
    A.overlay(IMAGE, f"{D}/{P}-moyeos-overlay.qcow2")
    A.overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/{P}-upstream-overlay.qcow2")
    A.overlay(f"{BASE}/dist/MoyeOS-1.0.1-test-amd64.qcow2", f"{D}/{P}-client-overlay.qcow2")
    A.start_hub()
    kern = ["-kernel", f"{BASE}/vm-tmp/vmlinuz", "-initrd", f"{BASE}/vm-tmp/initrd.img",
            "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash"]
    up = VM(f"{P}-upstream", ["-drive", f"file={D}/{P}-upstream-overlay.qcow2,format=qcow2,if=virtio"] + kern +
            ["-netdev", f"socket,id=lan,connect={HUB}",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:01,addr=0x3"], mem="256")
    up.wait("root@(none)", 300)
    up.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run", "UMN")
    up.put("/tmp/up.py", A.UP_SERVER, "UPUT")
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
        f"for i in $(seq 1 30); do curl -s -m 5 http://{INET}:18081/ && break; sleep 3; done; "
        "ip -br addr", "USET", 240)
    check("upstream_ready", "MOYEOS-INET-OK" in out)

    cl = VM(f"{P}-client", ["-drive", f"file={D}/{P}-client-overlay.qcow2,format=qcow2,if=virtio"] + kern +
            ["-netdev", f"socket,id=lan,connect={HUB}",
             "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:13,addr=0x3"], mem="256")
    cl.wait("root@(none)", 300)
    cl.run("mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
           "mount -t tmpfs tmpfs /run", "CMN")
    ok, out = cl.run("ip link set lo up; ip link set ens3 up; dhcpcd -4 -w -t 60 ens3; "
                     "ip -br addr; ip route", "CDHCP", 240)
    m = re.search(rf"leased ({NET}\.\d+)", out) or re.search(rf"({NET}\.\d+)/24", out)
    cip = m.group(1) if m else ""
    log("client ip:", cip)
    check("client_dhcp_from_main", bool(cip) and f"default via {GW}" in out, cip)

    me = VM(f"{P}-moyeos", ["-drive", f"file={D}/{P}-moyeos-overlay.qcow2,format=qcow2,if=virtio",
                            "-netdev", f"socket,id=lan,connect={HUB}",
                            "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:02,addr=0x3"],
            mem=os.environ.get("PARTB_MEM", "768"), smp="2")
    ok = me.wait("root@moyeos", 1500)
    wait_extra = ("for i in $(seq 1 120); do systemctl is-active docker | grep -q '^active' && break; sleep 5; done; "
                  if wait_docker else "")
    me.run("for i in $(seq 1 120); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -q 192.168.31. && break; sleep 5; done; "
           + wait_extra +
           "systemctl is-active moyeos-panel moyeos-netd NetworkManager docker lightdm; "
           "free -m; uptime", "WAITBOOT", 1200)
    ok2, out = me.run("cat /etc/moyeos-stage3-test-image; ip -br addr; ip route; "
                      "systemctl is-enabled docker lightdm; ls /etc/moyeos-stage3-masked 2>&1; "
                      "curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo", "BOOT", 240)
    check("moyeos_boot_full_image", ok and ok2 and "core_only=False" in out and f"{NET}." in out)
    ok, out = me.run("curl -s -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
                     "http://127.0.0.1:8090/api/v1/setup; echo; "
                     "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo",
                     "SETUP", 240)
    check("setup_login", '"setup_done":true' in out)
    return up, cl, me, cip

SYSCTL_KEYS = ("net.ipv4.ip_forward net.ipv4.conf.all.send_redirects "
               "net.ipv4.conf.ens3.send_redirects net.ipv4.conf.ens3.rp_filter "
               "net.ipv4.conf.all.rp_filter net.ipv6.conf.all.forwarding")

def sysctl_vals(out):
    return dict(re.findall(r"(net\.[\w.]+) = (\d+)", out))

def finish(vms, t0):
    log("SUMMARY", json.dumps(A.results, ensure_ascii=False))
    log("counts PASS", list(A.results.values()).count("PASS"),
        "FAIL", list(A.results.values()).count("FAIL"), "elapsed_s", int(time.time() - t0))
    open(f"{D}/partB-{PHASE}-results.json", "w").write(
        json.dumps(A.results, indent=1, ensure_ascii=False))
    for v in vms: v.kill()
    log(f"PARTB_{PHASE.upper()}_DONE VMs stopped")
    return 0 if "FAIL" not in A.results.values() else 1

# ---------------- docker phase ----------------

def phase_docker():
    t0 = time.time()
    up, cl, me, cip = boot_topology(wait_docker=True)

    ok, base_out = me.run(
        f"sysctl {SYSCTL_KEYS}; docker version --format '{{{{.Server.Version}}}}'; "
        "docker ps -a; docker images; ip -br addr show docker0; "
        "iptables -S FORWARD; iptables -S DOCKER-USER; iptables -t nat -S POSTROUTING; "
        "iptables --version; ls -l /etc/resolv.conf; cat /etc/resolv.conf; "
        "systemctl is-active systemd-resolved docker containerd; "
        "ls /etc/systemd/network/ /etc/moyeos/ 2>&1; cat /etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf 2>&1",
        "BASELINE", 300)
    base = sysctl_vals(base_out)
    log("baseline sysctl (Docker already up, before any MoyeOS apply):", base)
    check("docker_running_at_boot", "docker0" in base_out and "DOCKER-USER" in base_out
          and len(base) == 6, str(base))

    ok, out = A.api_post(me, "/api/v1/network/apply", cfg(), "APPLY1", 900)
    check("bypass_apply_with_docker_up", '"applied_to_network":true' in out)
    ok, out = me.run("ip -br addr; ip route; iptables -S DOCKER-USER; iptables -S FORWARD; "
                     "nft list table inet moyeos; "
                     f"sysctl {SYSCTL_KEYS}; cat /var/lib/moyeos-netd/sysctl-ownership.json; "
                     "cat /etc/resolv.conf", "STATE1", 300)
    check("docker_user_moyeos_rules_present", out.count("moyeos") >= 2
          and re.search(r"-A DOCKER-USER -i ens3 -o ens3 .*--comment moyeos -j ACCEPT", out) is not None)
    v = sysctl_vals(out)
    check("sysctl_bypass_with_docker", v.get("net.ipv4.ip_forward") == "1"
          and v.get("net.ipv4.conf.all.send_redirects") == "0"
          and v.get("net.ipv4.conf.ens3.send_redirects") == "0"
          and v.get("net.ipv4.conf.ens3.rp_filter") == "2", str(v))

    # real container from the injected static probe (offline LAN)
    ok, out = me.run(
        "mkdir -p /tmp/ctr && cp /opt/moyeos-stage3-test/ctrprobe /tmp/ctr/probe && "
        "tar -C /tmp/ctr -cf - . | docker import - moyeos-ctrprobe:test && "
        "docker run -d --name probe --restart unless-stopped -p 18088:8080 "
        "moyeos-ctrprobe:test /probe serve; sleep 3; docker ps; docker logs probe; "
        "docker inspect -f '{{.NetworkSettings.IPAddress}} {{.State.Status}}' probe; "
        "iptables -t nat -S DOCKER; iptables -S DOCKER", "CTRUP", 900)
    check("container_running_published", "probe" in out and "running" in out and "18088" in out)
    ok, out = me.run("docker exec probe /probe env; "
                     f"docker exec probe /probe get http://{INET}:18081/ctr-egress; echo ctr_egress_rc:$?",
                     "CTREGRESS", 300)
    check("container_egress_upstream", f"MOYEOS-INET-OK src={ME}" in out,
          "docker MASQUERADE to management IP, through moyeos nft forward")
    ok, out = me.run("docker exec probe /probe resolve moyeos.test; echo ctr_dns_rc:$?; "
                     "docker exec probe /probe get http://moyeos.test:18081/ctr-dns; echo ctr_dnsget_rc:$?",
                     "CTRDNS", 300)
    check("container_dns_resolution", f"RESOLVED moyeos.test" in out and INET in out
          and "MOYEOS-INET-OK" in out, "08 6(a)3 as-shipped resolv.conf path")

    # client via bypass, capture on
    cl.put("/tmp/cap.py", A.CAPTURE, "CPUT")
    cl.run("pkill dhcpcd; sleep 1; "
           f"ip route replace default via {ME} dev ens3; "
           "nohup python3 /tmp/cap.py >/tmp/cap.err 2>&1 & sleep 2; ip route", "CGW", 120)
    ok, out = cl.run(f"curl -s -m 20 http://{INET}:18081/docker-up; "
                     f"curl -s -m 20 http://{ME}:18088/from-client; echo pub_rc:$?; "
                     f"busybox nslookup moyeos.test {ME}", "CINET", 240)
    check("same_nic_forwarding_docker_up", f"MOYEOS-INET-OK src={ME}" in out)
    check("published_port_from_client", "CTR-OK" in out and "path=/from-client" in out)
    ok, out = cl.run(f"time curl -s -m 300 -o /tmp/big http://{INET}:18081/big; "
                     "ls -l /tmp/big; sha256sum /tmp/big", "CBIG", 480)
    check("client_return_big_file_docker_up", A.BIG_SHA in out, "4MiB NAT return with Docker FORWARD DROP present")
    me.run("nft list table inet moyeos | grep -E 'counter'; iptables -L DOCKER-USER -v -n", "CNT1", 180)

    # Docker restart: do MoyeOS rules + forwarding + container survive?
    ok, out = me.run("date +%T; time systemctl restart docker; date +%T; "
                     "for i in $(seq 1 60); do docker ps --format '{{.Names}} {{.Status}}' | grep -q '^probe Up' && break; sleep 5; done; "
                     "docker ps; systemctl is-active docker moyeos-netd; "
                     "iptables -S DOCKER-USER; iptables -S FORWARD; iptables -t nat -S POSTROUTING; "
                     "nft list tables; ip -br addr", "DRESTART", 900)
    rules_after = re.findall(r"-A DOCKER-USER .*--comment moyeos .*", out)
    check("docker_restart_container_back", "probe" in out and "Up" in out)
    check("docker_restart_moyeos_rules_survive", len(rules_after) >= 2,
          f"DOCKER-USER moyeos rules after restart: {rules_after}")
    ok, out = cl.run(f"curl -s -m 25 http://{INET}:18081/after-docker-restart; echo fwd_rc:$?; "
                     f"curl -s -m 25 http://{ME}:18088/after-restart; echo pub_rc:$?", "CDR", 240)
    check("forwarding_after_docker_restart", f"MOYEOS-INET-OK src={ME}" in out)
    check("published_after_docker_restart", "CTR-OK" in out)
    ok, out = me.run(f"docker exec probe /probe get http://{INET}:18081/ctr-after-restart; echo; "
                     "docker exec probe /probe resolve moyeos.test; echo ctr_dns2_rc:$?", "CTRDR", 300)
    check("container_egress_after_docker_restart", f"MOYEOS-INET-OK src={ME}" in out)
    check("container_dns_after_docker_restart", "RESOLVED moyeos.test" in out and INET in out)

    # ---- switch to desktop: cleanup matrix + Docker preserved ----
    cl.run(f"ip route replace default via {GW} dev ens3; ip route", "CGWBACK", 120)
    ok, out = A.api_post(me, "/api/v1/network/apply", desktop_cfg(), "APPLYDESK", 900)
    check("desktop_apply", '"applied_to_network":true' in out or '"mode":"desktop"' in out, out[-400:])
    me.run("for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -qE '192\\.168\\.31\\.(1[0-9][0-9]|200)/24' && break; sleep 5; done; "
           "ip -br addr; ip route", "WAITDHCP", 480)
    ok, out = me.run(
        "ip -br addr; ip route; "
        f"sysctl {SYSCTL_KEYS}; "
        "echo ---TABLES; nft list tables; echo ---DU; iptables -S DOCKER-USER; "
        "echo ---FWD; iptables -S FORWARD; echo ---NAT; iptables -t nat -S POSTROUTING; iptables -t nat -S DOCKER; "
        "echo ---FILES; ls /etc/systemd/network/; ls /etc/moyeos/; ls /etc/sysctl.d/ | grep moyeos; "
        "ls /etc/systemd/resolved.conf.d/ 2>&1; "
        "cat /etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf; "
        "echo ---SVC; systemctl is-active moyeos-dnsmasq moyeos-nftables systemd-networkd NetworkManager docker systemd-resolved; "
        "systemctl is-enabled moyeos-dnsmasq moyeos-nftables; "
        "nmcli -t -f DEVICE,STATE,CONNECTION device; networkctl status ens3 --no-pager 2>&1 | head -12; "
        "echo ---RESOLV; ls -l /etc/resolv.conf; cat /etc/resolv.conf; "
        "cat /var/lib/moyeos-netd/sysctl-ownership.json 2>&1; ss -lunp | grep -E ':53 |:67 '; "
        "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/status; echo", "DESKAUDIT", 420)
    v = sysctl_vals(out)
    dip = re.search(rf"ens3\s+\S+\s+({NET}\.\d+)/24", out)
    dip = dip.group(1) if dip else ""
    log("desktop DHCP ip:", dip, "sysctl:", v, "baseline:", base)
    check("desktop_sysctl_restored", all(
        v.get(k) == base.get(k) for k in
        ("net.ipv4.conf.all.send_redirects", "net.ipv4.conf.ens3.send_redirects",
         "net.ipv4.conf.ens3.rp_filter", "net.ipv6.conf.all.forwarding")),
        f"now={v} baseline={base}")
    check("desktop_ip_forward_docker_exception", v.get("net.ipv4.ip_forward") == "1",
          f"baseline was {base.get('net.ipv4.ip_forward')} (Docker up at boot), Docker still running")
    tables = out.split("---TABLES")[-1].split("---DU")[0]
    check("desktop_nft_moyeos_table_gone", "inet moyeos" not in tables, tables.strip()[:200])
    du = out.split("---DU")[-1].split("---FWD")[0]
    check("desktop_docker_user_moyeos_gone_chain_kept",
          "moyeos" not in du and "DOCKER-USER" in du, du.strip()[:200])
    check("desktop_docker_rules_preserved", "DOCKER" in out.split("---FWD")[-1].split("---FILES")[0]
          and "MASQUERADE" in out)
    files = out.split("---FILES")[-1].split("---SVC")[0]
    check("desktop_no_moyeos_network_files",
          "10-moyeos-bypass" not in files and "dnsmasq.conf" not in files
          and "nftables.conf" not in files and "10-moyeos-forward" not in files
          and "10-moyeos.conf" not in files, files.strip()[:300])
    check("desktop_nm_unmanaged_docker_only",
          "interface-name:ens3" not in out and "docker0" in files)
    check("desktop_nm_owns_ens3_dhcp", bool(dip) and dip not in (ME, GW)
          and f"default via {GW}" in out and "unmanaged" not in
          "\n".join(l for l in out.splitlines() if l.startswith("ens3:")), dip)
    check("desktop_resolv_nm_symlink", "/run/NetworkManager/resolv.conf" in out)
    check("desktop_status_mode", '"mode":"desktop"' in out
          and '"forwarding_configured":false' in out)
    ok, out = me.run("getent ahostsv4 moyeos.test; curl -s -m 20 http://moyeos.test:18081/desktop-host; "
                     "docker ps; "
                     f"docker exec probe /probe get http://{INET}:18081/ctr-desktop; echo; "
                     "echo ---stale-dns-snapshot; docker exec probe /probe resolve moyeos.test; "
                     "echo ctr_desk_dns_stale_rc:$?", "DESKNET", 360)
    check("desktop_host_dns_and_net", INET in out and "MOYEOS-INET-OK" in out)
    check("desktop_container_still_works", "probe" in out and f"src={dip}" in out,
          "container egress masqueraded to DHCP IP after MoyeOS cleanup, no restart")
    # Container resolv.conf is a start-time snapshot (Docker inherent):
    # the pre-switch container still points at the old management IP.
    # Recorded above; a container restart (user action) must pick up
    # NM's DNS and resolve again. netd must not restart user containers.
    ok, out = me.run("docker restart probe; sleep 3; docker ps; "
                     "docker exec probe /probe resolve moyeos.test; echo ctr_desk_dns_rc:$?; "
                     f"docker exec probe /probe get http://{INET}:18081/ctr-desktop2", "DESKCTR", 420)
    check("desktop_container_dns_after_container_restart",
          "RESOLVED moyeos.test" in out and f"src={dip}" in out)
    if dip:
        ok, out = cl.run(f"curl -s -m 25 http://{dip}:18088/desktop-published; echo pub_rc:$?; "
                         f"curl -s -m 15 http://{dip}:8090/api/v1/health; echo", "CDESK", 240)
        check("desktop_published_port_from_client", "CTR-OK" in out)
        check("desktop_panel_reachable_dhcp_ip", "version" in out)

    # ---- back to bypass: round trip ----
    ok, out = A.api_post(me, "/api/v1/network/apply", cfg(), "APPLY2", 900)
    check("bypass_again_apply", '"applied_to_network":true' in out)
    ok, out = me.run("ip -br addr; ip route; iptables -S DOCKER-USER; "
                     f"sysctl {SYSCTL_KEYS}; cat /etc/resolv.conf; "
                     "systemctl is-active moyeos-dnsmasq docker; docker ps; "
                     "nft list table inet moyeos | head -8; "
                     "curl -s -b /tmp/c.txt http://127.0.0.1:8090/api/v1/network/status; echo", "STATE2", 360)
    v = sysctl_vals(out)
    check("bypass_again_state", f"{ME}/24" in out and f"default via {GW}" in out
          and len(re.findall(r"--comment moyeos", out)) >= 2
          and v.get("net.ipv4.conf.all.send_redirects") == "0"
          and '"mode":"bypass"' in out, str(v))
    cl.run(f"ip route replace default via {ME} dev ens3; ip route", "CGW2", 120)
    ok, out = cl.run(f"curl -s -m 25 http://{INET}:18081/roundtrip; "
                     f"curl -s -m 300 -o /tmp/big2 http://{INET}:18081/big; sha256sum /tmp/big2; "
                     f"curl -s -m 25 http://{ME}:18088/roundtrip; "
                     f"busybox nslookup moyeos.test {ME}", "CRT", 900)
    check("roundtrip_forwarding_big_container",
          f"MOYEOS-INET-OK src={ME}" in out and A.BIG_SHA in out and "CTR-OK" in out and INET in out)
    ok, out = me.run(f"docker exec probe /probe get http://{INET}:18081/ctr-roundtrip; echo; "
                     "docker exec probe /probe resolve moyeos.test; echo rc:$?", "CTRRT", 300)
    check("roundtrip_container_egress_dns", f"src={ME}" in out and "RESOLVED moyeos.test" in out)

    # ---- reboot with Docker enabled: boot order is the real test.
    # netd is After=local-fs, docker much later; if bootRecover runs
    # before DOCKER-USER exists and nothing reconciles, Docker's
    # FORWARD DROP eats bypass forwarding after every reboot. ----
    me.run("systemctl reboot", "REBT", 60)
    time.sleep(25)
    with me.lock: me.buf = b""
    ok = me.wait("root@moyeos", 1500)
    me.run("for i in $(seq 1 120); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 120); do systemctl is-active docker | grep -q '^active' && break; sleep 5; done; "
           "date +%T; systemctl is-active moyeos-netd moyeos-panel docker moyeos-dnsmasq; "
           "journalctl -b -u moyeos-netd -u docker --no-pager -o short-iso | head -30", "WAITRB", 1200)
    ok, out = me.run("date +%T; ip -br addr; ip route; iptables -S DOCKER-USER; iptables -S FORWARD; "
                     "nft list tables; docker ps; cat /etc/resolv.conf", "RBSTATE", 300)
    rules_rb = re.findall(r"-A DOCKER-USER .*--comment moyeos .*", out)
    check("reboot_docker_user_rules", len(rules_rb) >= 2,
          f"DOCKER-USER moyeos rules after reboot+docker up: {rules_rb}")
    if len(rules_rb) < 2:
        # give any reconciliation a bounded chance, record honestly
        ok, out = me.run("for i in $(seq 1 24); do iptables -S DOCKER-USER | grep -q moyeos && break; sleep 5; done; "
                         "date +%T; iptables -S DOCKER-USER", "RBWAIT", 300)
        log("rules after extra 120s wait:", re.findall(r"--comment moyeos", out))
    ok, out = cl.run(f"curl -s -m 25 http://{INET}:18081/after-reboot-docker; echo fwd_rc:$?; "
                     f"curl -s -m 25 http://{ME}:18088/after-reboot; echo pub_rc:$?; "
                     f"busybox nslookup moyeos.test {ME}", "CRB", 300)
    check("reboot_forwarding_with_docker", f"MOYEOS-INET-OK src={ME}" in out and INET in out)
    check("reboot_container_published", "CTR-OK" in out)
    ok, out = me.run("docker ps; "
                     f"docker exec probe /probe get http://{INET}:18081/ctr-reboot; echo; "
                     "docker exec probe /probe resolve moyeos.test; echo rc:$?; "
                     "curl -s -c /tmp/c.txt -X POST -H 'Content-Type: application/json' "
                     "-d '{\"password\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/login; echo", "CTRRB", 420)
    check("reboot_container_egress_dns", f"src={ME}" in out and "RESOLVED moyeos.test" in out)

    # ---- 08 6(b)4 second leg: bypass(upstream) -> desktop ----
    ok, out = A.api_post(me, "/api/v1/network/apply", cfg("upstream"), "APPLYUP", 900)
    check("upstream_dns_apply", '"applied_to_network":true' in out)
    ok, out = me.run("cat /etc/resolv.conf; getent ahostsv4 moyeos.test; "
                     "systemctl is-active moyeos-dnsmasq systemd-resolved", "MUP", 240)
    check("upstream_host_resolution", f"nameserver {GW}" in out and INET in out)
    cl.run(f"ip route replace default via {GW} dev ens3", "CGW3", 60)
    ok, out = A.api_post(me, "/api/v1/network/apply", desktop_cfg(), "APPLYDESK2", 900)
    me.run("for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -qE '192\\.168\\.31\\.(1[0-9][0-9]|200)/24' && break; sleep 5; done; "
           "ip -br addr show ens3", "WAITDHCP2", 480)
    ok, out = me.run("ip -br addr; ip route; ls -l /etc/resolv.conf; cat /etc/resolv.conf; "
                     f"sysctl {SYSCTL_KEYS}; nft list tables; iptables -S DOCKER-USER; "
                     "getent ahostsv4 moyeos.test; curl -s -m 20 http://moyeos.test:18081/desktop2; "
                     "docker ps; systemctl is-active systemd-resolved moyeos-dnsmasq", "DESK2", 360)
    v = sysctl_vals(out)
    check("upstream_to_desktop_clean", "/run/NetworkManager/resolv.conf" in out
          and INET in out and "MOYEOS-INET-OK" in out and "inet moyeos" not in out
          and "--comment moyeos" not in out
          and v.get("net.ipv4.conf.all.send_redirects") == base.get("net.ipv4.conf.all.send_redirects"),
          str(v))

    ok, out = cl.run("cat /tmp/cap.log; echo ---; grep -c 'ICMP type=5' /tmp/cap.log", "CCAP", 180)
    check("no_icmp_redirect_whole_phase", "CAPTURE-START" in out
          and not re.search(r"^ICMP type=5 ", out, re.M))
    up.run("cat /tmp/http.log; echo ---; cat /tmp/up.leases", "UFIN", 120)
    me.run("journalctl -u moyeos-netd --no-pager -n 50; free -m", "MFIN", 240)
    return finish((me, cl, up), t0)

# ---------------- window phase ----------------

def client_login(cl, ip, tag):
    return cl.run(f"date +%s; curl -s -m 150 -c /tmp/cc-{ip}.txt -X POST -H 'Content-Type: application/json' "
                  f"-d '{{\"password\":\"testpass123\"}}' http://{ip}:8090/api/v1/login; echo login_rc:$?; date +%s",
                  tag, 300)

def remote_guarded(cl, ip, new_cfg, tag):
    """POST apply-guarded FROM THE CLIENT (non-loopback). The IP
    changes mid-request, so the response is expected to be lost;
    curl is capped so it cannot eat the 180s window."""
    cl.put(f"/tmp/{tag}.json", json.dumps(
        {"config": new_cfg, "second_confirmation": True}), tag + "PUT")
    return cl.run(f"date +%s; time curl -s -m 60 -b /tmp/cc-{ip}.txt -X POST "
                  f"-H 'Content-Type: application/json' -d @/tmp/{tag}.json "
                  f"http://{ip}:8090/api/v1/network/apply-guarded; echo; echo guarded_curl_rc:$?; date +%s",
                  tag, 180)

def pending_state(me, tag):
    ok, out = me.run("date +%s; ip -4 -br addr show ens3; "
                     "python3 -c \"import json;p=json.load(open('/var/lib/moyeos-netd/pending-apply.json'));print('PENDING',p['id'],p['phase'],'deadline_unix_ms:',p['deadline_unix_ms'])\" 2>&1", tag, 240)
    dl = re.search(r'deadline_unix_ms:\s*(\d+)', out)
    pid = re.search(r'PENDING ([0-9a-f]+) ', out)
    return out, (int(dl.group(1)) // 1000 if dl else None), (pid.group(1) if pid else None)

def wait_pending(me, ip, tag):
    """Poll until phase=awaiting_confirm. The pending file exists
    during applying too, with a provisional deadline -- TCG apply
    takes minutes, so only the awaiting state counts (deadline is
    re-set to apply-end + 180s there)."""
    out = dl = pid = None
    for i in range(60):
        out, dl, pid = pending_state(me, f"{tag}_{i}")
        if dl and f"{ip}/24" in out and "awaiting_confirm" in out:
            break
        time.sleep(5)
    return out, dl, pid

WATCHER = '''
import json, os, sys, time
out = open(sys.argv[1], "a", buffering=1)
seen = set()
end = time.time() + 2400
while time.time() < end:
    try:
        p = json.load(open("/var/lib/moyeos-netd/pending-apply.json"))
        key = (p["id"], p["phase"], p["deadline_unix_ms"])
        if key not in seen:
            seen.add(key)
            out.write(f"t={time.time():.1f} phase={p['phase']} id={p['id']} "
                      f"deadline_ms={p['deadline_unix_ms']} "
                      f"window_s={(p['deadline_unix_ms']/1000 - time.time()):.1f}\\n")
    except FileNotFoundError:
        if seen and "gone" not in seen:
            seen.add("gone"); out.write(f"t={time.time():.1f} pending_file_gone\\n")
    except Exception as e:
        pass
    time.sleep(1)
'''

def start_watcher(me, name):
    me.put("/tmp/watch.py", WATCHER, name + "PUT")
    me.run(f"rm -f /tmp/{name}.log; nohup python3 /tmp/watch.py /tmp/{name}.log "
           f">/tmp/{name}.err 2>&1 & echo watcher-started", name + "START", 120)

def phase_window():
    t0 = time.time()
    up, cl, me, cip = boot_topology(wait_docker=False)
    ok, out = A.api_post(me, "/api/v1/network/apply", cfg(), "APPLY1", 900)
    check("bypass_apply_initial", '"applied_to_network":true' in out)
    cl.run(f"pkill dhcpcd; sleep 1; ip route replace default via {ME} dev ens3; ip route; "
           f"curl -s -m 20 http://{INET}:18081/window-baseline", "CGW", 180)
    ok, out = client_login(cl, ME, "CLOGIN")
    check("client_remote_login", "login_rc:0" in out and ("ok" in out or "setup" in out or "{" in out))

    # remote plain apply that changes the IP must be refused server-side
    cl.put("/tmp/plain.json", json.dumps(cfg(address=f"{ME3}/24")), "PLAINPUT")
    ok, out = cl.run(f"curl -s -m 90 -w '\\nhttp:%{{http_code}}\\n' -b /tmp/cc-{ME}.txt -X POST "
                     f"-H 'Content-Type: application/json' -d @/tmp/plain.json "
                     f"http://{ME}:8090/api/v1/network/apply", "CPLAIN", 180)
    check("remote_plain_apply_refused", "guarded_apply_required" in out and "http:409" in out)

    # ===== timeout path, real 180s =====
    start_watcher(me, "watch1")
    t_req = time.time()
    ok, out = remote_guarded(cl, ME, cfg(address=f"{ME3}/24"), "GUARD1")
    log("guarded request done (response expected lost), host elapsed", round(time.time() - t_req, 1))
    out, dl, pid = wait_pending(me, ME3, "PEND1")
    now = int(time.time())
    log(f"pending1 id={pid} deadline={dl} host_now={now} remaining={dl - now if dl else '?'}")
    check("guarded_applied_new_ip_pending", bool(dl and pid) and f"{ME3}/24" in (out or "")
          and "awaiting_confirm" in (out or ""))

    # restart Panel AND netd FIRST inside the window (TCG is slow,
    # the window is real): protection must persist, deadline must
    # NOT be re-granted
    ok, out = me.run("date +%s; systemctl restart moyeos-panel moyeos-netd; date +%s; "
                     "systemctl is-active moyeos-panel moyeos-netd; "
                     "for i in $(seq 1 40); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 3; done; "
                     "curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo; date +%s", "RESTARTPN", 420)
    out2, dl2, pid2 = pending_state(me, "PEND1B")
    log(f"after panel+netd restart: id={pid2} deadline={dl2} (was {dl}) host_now={int(time.time())}")
    check("pending_survives_panel_netd_restart", pid2 == pid and dl2 == dl,
          "same id, same deadline (not re-granted 180s)")
    # new address really live, old gone (client view) -- but no confirm
    if dl and time.time() < dl - 20:
        ok, out = cl.run(f"curl -s -m 10 http://{ME3}:8090/api/v1/health; echo new_rc:$?; "
                         f"curl -s -m 6 http://{ME}:8090/api/v1/health; echo old_rc:$?; date +%s", "CNEW", 180)
        check("new_ip_live_old_gone", "version" in out and "old_rc:0" not in out)
    else:
        log("CNEW skipped: TCG restart ate the window margin; new-IP liveness "
            "is in the pending/serial evidence and the confirm path below")

    # wait out the real window; rollback must land by itself
    # (rollback apply itself takes minutes under TCG)
    wait_s = max(0, (dl or now) - int(time.time()))
    log(f"waiting {wait_s}s to deadline, then polling for auto-restore")
    restored_at = None
    end = time.time() + wait_s + 1200
    while time.time() < end:
        if dl and time.time() < dl - 15:
            time.sleep(min(20, dl - 15 - time.time())); continue
        ok, out = me.run("date +%s; ip -4 -br addr show ens3; "
                         "echo PENDING-FILE-$(test -f /var/lib/moyeos-netd/pending-apply.json && echo PRESENT || echo GONE)", "POLLRB", 180)
        if f"{ME}/24" in out and "PENDING-FILE-GONE" in out:
            restored_at = int(time.time()); break
        time.sleep(8)
    log(f"auto-restore observed at {restored_at}, deadline {dl}, "
        f"delta={restored_at - dl if restored_at and dl else '?'}s")
    check("timeout_auto_restore_old_ip", bool(restored_at),
          f"restored {restored_at - dl if restored_at and dl else '?'}s after deadline "
          "(rollback apply duration under TCG)")
    ok, wout = me.run("cat /tmp/watch1.log; date +%s", "WATCH1", 120)
    mw = re.search(r"phase=awaiting_confirm .*window_s=([\d.]+)", wout)
    check("window_is_real_180s", bool(mw) and 170 <= float(mw.group(1)) <= 181,
          f"guest 1s watcher: awaiting_confirm with window_s={mw.group(1) if mw else '?'}")
    ok, out = me.run("ip -br addr; ip route; cat /etc/moyeos/netd.json; "
                     "systemctl is-active moyeos-netd moyeos-panel moyeos-dnsmasq; "
                     "nft list table inet moyeos | head -6; cat /etc/resolv.conf; "
                     "journalctl -u moyeos-netd --no-pager -n 30", "MRB", 300)
    check("restored_config_and_services", f"{ME}/24" in out and f"default via {GW}" in out
          and f'"{ME}/24"' in out and "confirm window expired" in out)
    ok, out = client_login(cl, ME, "CLOGIN2")
    ok, out = cl.run(f"curl -s -m 15 http://{ME}:8090/api/v1/health; echo; "
                     f"curl -s -m 20 -b /tmp/cc-{ME}.txt http://{ME}:8090/api/v1/network/status; echo; "
                     f"curl -s -m 20 http://{INET}:18081/after-timeout-restore; "
                     f"busybox nslookup moyeos.test {ME}", "CRB", 240)
    check("management_and_forwarding_at_old_ip", "version" in out and '"mode":"bypass"' in out
          and f"MOYEOS-INET-OK src={ME}" in out and INET in out
          and '"pending_apply":{' not in out)

    # ===== confirm path: reconnect via NEW address, confirm, hold =====
    start_watcher(me, "watch2")
    t_req = time.time()
    ok, out = remote_guarded(cl, ME, cfg(address=f"{ME3}/24"), "GUARD2")
    out, dl, pid = wait_pending(me, ME3, "PEND2")
    log(f"pending2 id={pid} deadline={dl} host_now={int(time.time())} "
        f"remaining={dl - int(time.time()) if dl else '?'}")
    check("guarded2_applied_pending", bool(dl and pid) and f"{ME3}/24" in (out or ""))
    # client, ONE serial round-trip (the 180s is real, TCG is slow):
    # login AT THE NEW ADDRESS, id from status (as the UI banner
    # does), confirm from there
    ok, out = cl.run(
        f"date +%s; curl -s -m 140 -c /tmp/cc-{ME3}.txt -X POST -H 'Content-Type: application/json' "
        f"-d '{{\"password\":\"testpass123\"}}' http://{ME3}:8090/api/v1/login; echo; date +%s; "
        f"curl -s -m 30 -b /tmp/cc-{ME3}.txt http://{ME3}:8090/api/v1/network/status "
        "> /tmp/st.json; cat /tmp/st.json; echo; "
        "python3 -c \"import json;d=json.load(open('/tmp/st.json'));p=d.get('pending_apply') or (d.get('network') or {}).get('pending_apply') or {};print('PENDING_ID='+str(p.get('id')));print('REMAINING='+str(p.get('seconds_remaining')));open('/tmp/pid.txt','w').write(str(p.get('id') or ''))\"; "
        f"date +%s; curl -s -m 90 -w '\\nhttp:%{{http_code}}\\n' -b /tmp/cc-{ME3}.txt -X POST "
        f"-H 'Content-Type: application/json' -d \"{{\\\"id\\\":\\\"$(cat /tmp/pid.txt)\\\"}}\" "
        f"http://{ME3}:8090/api/v1/network/pending/confirm; date +%s", "CCONFIRM", 300)
    m = re.search(r"PENDING_ID=([0-9a-f]+)", out)
    cpid = m.group(1) if m else ""
    check("pending_visible_via_new_address", cpid == pid, f"client saw {cpid}, netd has {pid}")
    check("confirm_via_new_address", "http:200" in out, out[-300:])
    out2, dl2, pid2 = pending_state(me, "PEND2B")
    check("pending_cleared_after_confirm", dl2 is None and f"{ME3}/24" in out2)

    # hold past the original deadline: confirmed config must stay
    if dl:
        hold = dl + 25 - int(time.time())
        log(f"holding {max(0, hold)}s past deadline {dl} to prove no rollback")
        while time.time() < dl + 25:
            time.sleep(min(30, dl + 25 - time.time()))
    ok, out = me.run("date +%s; ip -br addr; ip route; cat /etc/moyeos/netd.json; "
                     "echo PENDING-FILE-$(test -f /var/lib/moyeos-netd/pending-apply.json && echo PRESENT || echo GONE); "
                     "journalctl -u moyeos-netd --no-pager -n 20", "MHOLD", 300)
    check("confirmed_config_held_past_deadline", f"{ME3}/24" in out
          and f'"{ME3}/24"' in out and "PENDING-FILE-GONE" in out)
    ok, out = cl.run(f"ip route replace default via {ME3} dev ens3; "
                     f"curl -s -m 15 http://{ME3}:8090/api/v1/health; echo; "
                     f"curl -s -m 20 http://{INET}:18081/after-confirm; "
                     f"busybox nslookup moyeos.test {ME3}", "CHOLD", 240)
    check("forwarding_and_mgmt_at_new_ip", "version" in out
          and f"MOYEOS-INET-OK src={ME3}" in out and INET in out)
    up.run("cat /tmp/http.log", "UFIN", 120)
    return finish((me, cl, up), t0)

if __name__ == "__main__":
    sys.exit({"docker": phase_docker, "window": phase_window}[PHASE]())
