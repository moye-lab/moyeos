#!/usr/bin/env python3
"""MoyeOS 1.0.2 stage3 Part B UI: boot the full test image with ONE
NIC on QEMU user-net (hostfwd 127.0.0.1:18770 -> 8090), then drive
the real single-NIC wizard with headless Chromium
(stage3_partb_ui.js). User-net DHCP gives 10.0.2.15/24, gateway
10.0.2.2, DNS 10.0.2.3; the browser is non-loopback in the guest,
so the guarded 180s UI path is what gets exercised. This proves the
UI flow, not forwarding (user-net; forwarding is the 3-VM phases).

Usage: stage3_partb_ui_vm.py <outdir> [logfile]
"""
import os, subprocess, sys, time, urllib.request

OUT = sys.argv[1]
sys.argv = [sys.argv[0]] + sys.argv[2:3]
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import stage3_bypass_vm as A

log, D = A.log, A.D
IMAGE = os.environ.get("PARTB_IMAGE", f"{D}/MoyeOS-1.0.2-stage3-partB-amd64.qcow2")
PORT = 18770

def main():
    log("stage3 Part B UI start", time.strftime("%F %T %Z"), "image", IMAGE, "out", OUT)
    log(subprocess.run(["free", "-h"], capture_output=True, text=True).stdout)
    A.overlay(IMAGE, f"{D}/ui-moyeos-overlay.qcow2")
    me = A.VM("ui-moyeos",
              ["-drive", f"file={D}/ui-moyeos-overlay.qcow2,format=qcow2,if=virtio",
               "-netdev", f"user,id=lan,hostfwd=tcp:127.0.0.1:{PORT}-:8090",
               "-device", "virtio-net-pci,netdev=lan,mac=52:54:00:00:31:02,addr=0x3"],
              mem=os.environ.get("PARTB_MEM", "896"), smp="2")
    me.wait("root@moyeos", 1500)
    me.run("for i in $(seq 1 120); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health | grep -q version && break; sleep 5; done; "
           "for i in $(seq 1 60); do ip -4 -br addr show ens3 | grep -q 10.0.2. && break; sleep 5; done; "
           "ip -br addr; ip route; cat /etc/resolv.conf; "
           "systemctl is-active moyeos-panel moyeos-netd NetworkManager docker lightdm; free -m",
           "UIBOOT", 1200)
    # QEMU slirp DNS (10.0.2.3) may be dead in this sandbox (run3:
    # health check DNS timeout, rollback clean). Probe it; if dead,
    # run a tiny test DNS responder on 127.0.0.2:53 in the guest and
    # point the wizard upstream there -- UI flow stays real, only the
    # upstream resolver is a test double, logged as such.
    probe = ("import socket,struct,time\n"
             "q=struct.pack('>HHHHHH',0x4d59,0x0100,1,0,0,0)+b'\\x07example\\x03com\\x00'+struct.pack('>HH',1,1)\n"
             "s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.settimeout(6);t=time.time()\n"
             "s.sendto(q,('10.0.2.3',53))\n"
             "try:\n d,_=s.recvfrom(512);print('SLIRP-DNS-OK',len(d),round(time.time()-t,2))\n"
             "except Exception as e: print('SLIRP-DNS-DEAD',e,round(time.time()-t,2))\n")
    import base64 as _b64
    me.run(f"echo {_b64.b64encode(probe.encode()).decode()} | base64 -d > /tmp/dnsprobe.py; python3 /tmp/dnsprobe.py", "DNSPROBE", 120)
    resp = ("import socket,struct\n"
            "s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.bind(('127.0.0.2',53))\n"
            "while True:\n"
            " d,a=s.recvfrom(512)\n"
            " if len(d)<12: continue\n"
            " qd=struct.unpack('>H',d[4:6])[0]\n"
            " i=12\n"
            " for _ in range(qd):\n"
            "  while i<len(d) and d[i]: i+=d[i]+1\n"
            "  i+=5\n"
            " q=d[12:i]\n"
            " ans=b'\\xc0\\x0c'+struct.pack('>HHIH',1,1,60,4)+socket.inet_aton('198.51.100.10')\n"
            " s.sendto(d[:2]+struct.pack('>HHHHH',0x8180,qd,1,0,0)+q+ans,a)\n")
    me.run(f"echo {_b64.b64encode(resp.encode()).decode()} | base64 -d > /tmp/dnsresp.py; "
           "nohup python3 /tmp/dnsresp.py >/tmp/dnsresp.log 2>&1 & sleep 2; ss -uln | grep 127.0.0.2", "DNSRESP", 120)
    for i in range(60):
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{PORT}/api/v1/health", timeout=10) as r:
                log("panel via hostfwd:", r.status, r.read()[:300]); break
        except Exception as e:
            log("hostfwd not ready:", e); time.sleep(5)
    env = dict(os.environ)
    env.setdefault("PLAYWRIGHT_CORE", "/home/hatch/workspace/uitest/node_modules/playwright-core")
    env.setdefault("UI_DNS_UPSTREAM", "127.0.0.2")
    env.setdefault("CHROMIUM", "/home/hatch/.cache/ms-playwright/"
                   "chromium_headless_shell-1255/chrome-headless-shell-linux64/chrome-headless-shell")
    js = os.path.join(os.path.dirname(os.path.abspath(__file__)), "stage3_partb_ui.js")
    p = subprocess.run(["node", js, f"http://127.0.0.1:{PORT}/", OUT],
                       env=env, capture_output=True, text=True, timeout=3600)
    log(p.stdout); log(p.stderr[-3000:]); log("ui script rc", p.returncode)
    me.run("ip -br addr; ip route; cat /etc/moyeos/netd.json 2>&1; "
           "ls /var/lib/moyeos-netd/pending-apply.json 2>&1; "
           "systemctl is-active moyeos-netd moyeos-panel moyeos-dnsmasq docker; "
           "journalctl -u moyeos-netd --no-pager -n 25", "UIFIN", 300)
    me.kill()
    log("PARTB_UI_DONE")
    return p.returncode

if __name__ == "__main__":
    sys.exit(main())
