#!/usr/bin/env python3
"""MoyeOS 1.0.2 stage3 incremental TEST image builder.

Honest scope: NOT a full image build. Copies the released 1.0.1 qcow2
(SHA256 verified before/after), injects the v1.0.2 panel (frontend
embedded) + netd binaries, serial root autologin (test only) and a
marker file. 1.0.2 vs 1.0.1 changes only panel/netd/frontend code
(git diff main...v1.0.2), so binary injection covers the delta;
desktop/units/packages are 1.0.1 as released. appVersion in code is
still "1.0.1" until the release bump.

Injection is done by the GUEST itself (direct kernel boot
init=/bin/bash, QEMU user-net, curl from a host HTTP server, SHA256
verified in-guest). The first attempt used host debugfs 1.47.0 and
was silently corrupt: bad ext4 directory checksum for the new
serial-getty dir, reversed symlink arg order, and -- decisive --
large binaries written with correct size but WRONG content
(panel/netd SEGV loop in guest, sha256 mismatch, 2026-12-11).
Do not go back to debugfs for this image.

--core-only additionally masks lightdm/docker/containerd/cups/
ModemManager/avahi/xrdp for the Part A network-core exam on a host
shared with the 72h run (NM/networkd/netd/panel/dnsmasq/nft
untouched). Part B Docker/desktop must rebuild WITHOUT it.

--helper <file> (repeatable) additionally injects a TEST-ONLY file
to /opt/moyeos-stage3-test/<basename> (Part B: the static container
probe, since the exam LAN is offline and the image ships no
container image). Recorded in the marker; never in a release.

Usage: stage3_build_test_image.py <bin-dir> <work-dir> <out.qcow2>
       <git-head> [--core-only] [--helper <file>]... [--desktop-tar <tar>]

--desktop-tar (stage4): tar containing desktop/ + apps/ from the repo;
guest extracts it, refreshes the app bundles under
/usr/share/moyeos/bundles and runs desktop/install-desktop.py / --
the SAME installer the release image build uses.
"""
import hashlib, http.server, os, shutil, socket, subprocess, sys, threading, time

BASE = "/home/hatch/workspace/moyeos"
SRC = f"{BASE}/dist/MoyeOS-1.0.1-amd64.qcow2"
EXPECT = "6cb7d1959141be630487934e38e5985db86115a6b042c3309a0a591518ed3785"
PORT = 18765
os.environ["PATH"] = f"{BASE}/qemu-root/usr/bin:" + os.environ["PATH"]
os.environ.setdefault("LD_LIBRARY_PATH",
                      f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu:{BASE}/qemu-root/lib/x86_64-linux-gnu")
os.environ.setdefault("QEMU_MODULE_DIR", f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu/qemu")

def sha(p):
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for c in iter(lambda: f.read(1 << 20), b""):
            h.update(c)
    return h.hexdigest()

def main():
    bin_dir, work, out, head = sys.argv[1:5]
    core_only = "--core-only" in sys.argv
    helpers = [sys.argv[i + 1] for i, a in enumerate(sys.argv) if a == "--helper"]
    desktop_tar = (sys.argv[sys.argv.index("--desktop-tar") + 1]
                   if "--desktop-tar" in sys.argv else None)
    os.makedirs(work, exist_ok=True)
    assert sha(SRC) == EXPECT, "base 1.0.1 qcow2 SHA256 mismatch BEFORE"
    print("base sha256 OK before:", EXPECT, flush=True)
    panel_sha, netd_sha = sha(f"{bin_dir}/moyeos-panel"), sha(f"{bin_dir}/moyeos-netd")
    if os.path.exists(out):
        os.remove(out)
    shutil.copyfile(SRC, out)

    serve = f"{work}/serve"; os.makedirs(serve, exist_ok=True)
    for n in ("moyeos-panel", "moyeos-netd"):
        shutil.copyfile(f"{bin_dir}/{n}", f"{serve}/{n}")
    if desktop_tar:
        shutil.copyfile(desktop_tar, f"{serve}/desktop.tar")
    helper_shas = {}
    for h in helpers:
        n = os.path.basename(h)
        shutil.copyfile(h, f"{serve}/{n}")
        helper_shas[n] = sha(h)
    open(f"{serve}/marker", "w").write(
        f"MoyeOS 1.0.2 stage3 TEST image (incremental, not a release)\n"
        f"base=MoyeOS-1.0.1-amd64.qcow2 sha256={EXPECT}\nbranch=v1.0.2 head={head}\n"
        f"panel sha256={panel_sha}\nnetd sha256={netd_sha}\n"
        f"serial root autologin: TEST ONLY\ncore_only={core_only}\n"
        + "".join(f"test helper /opt/moyeos-stage3-test/{n} sha256={s}\n"
                  for n, s in helper_shas.items()))
    open(f"{serve}/autologin.conf", "w").write(
        "[Service]\nExecStart=\nExecStart=-/sbin/agetty --autologin root "
        "--keep-baud 115200,57600,38400,9600 %I $TERM\n")
    httpd = http.server.ThreadingHTTPServer(
        ("127.0.0.1", PORT),
        lambda *a, **k: http.server.SimpleHTTPRequestHandler(*a, directory=serve, **k))
    threading.Thread(target=httpd.serve_forever, daemon=True).start()

    ser = f"{work}/inject.sock"
    if os.path.exists(ser):
        os.remove(ser)
    cmd = ["qemu-system-x86_64", "-L", f"{BASE}/qemu-root/usr/share/qemu",
           "-L", f"{BASE}/qemu-root/usr/share/seabios",
           "-L", f"{BASE}/qemu-root/usr/lib/ipxe/qemu", "-m", "768", "-smp", "2",
           "-serial", f"unix:{ser},server,nowait", "-display", "none", "-monitor", "none",
           "-drive", f"file={out},format=qcow2,if=virtio",
           "-kernel", f"{BASE}/vm-tmp/vmlinuz", "-initrd", f"{BASE}/vm-tmp/initrd.img",
           "-append", "root=/dev/vda3 rw console=ttyS0 init=/bin/bash",
           "-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0,addr=0x3"]
    p = subprocess.Popen(cmd, stdout=subprocess.DEVNULL,
                         stderr=open(f"{work}/inject-qemu.err", "w"))
    try:  # host OOM must kill us, never the 72h long-run
        open(f"/proc/{p.pid}/oom_score_adj", "w").write("800")
    except OSError:
        pass
    for _ in range(150):
        if os.path.exists(ser): break
        time.sleep(0.2)
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.connect(ser); s.settimeout(1)
    buf = [b""]; lock = threading.Lock()
    def rd():
        while True:
            try: d = s.recv(65536)
            except socket.timeout: continue
            except OSError: return
            if not d: return
            with lock: buf[0] += d
    threading.Thread(target=rd, daemon=True).start()
    def wait(m, t=600):
        end = time.time() + t
        while time.time() < end:
            with lock: x = buf[0].decode("utf-8", "replace")
            if m in x: return x
            time.sleep(0.5)
        raise SystemExit(f"timeout waiting {m}")
    wait("root@(none)", 600)
    mask = ("for u in lightdm docker containerd cups cups-browsed ModemManager "
            "avahi-daemon xrdp xrdp-sesman; do ln -sf /dev/null /etc/systemd/system/$u.service; done; "
            "echo 'stage3 Part A core-only: lightdm docker containerd cups ModemManager avahi xrdp "
            "masked; NM/networkd/netd/panel/dnsmasq/nft untouched. Part B must unmask.' "
            "> /etc/moyeos-stage3-masked; " if core_only else "")
    guest = (
        "mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev; "
        "ip link set lo up; ip link set ens3 up; ip addr add 10.0.2.15/24 dev ens3; "
        "ip route add default via 10.0.2.2; "
        f"curl -sf -m 120 http://10.0.2.2:{PORT}/moyeos-panel -o /usr/local/bin/moyeos-panel.new && "
        f"curl -sf -m 120 http://10.0.2.2:{PORT}/moyeos-netd -o /usr/local/sbin/moyeos-netd.new && "
        f"curl -sf -m 30 http://10.0.2.2:{PORT}/marker -o /etc/moyeos-stage3-test-image && "
        "mkdir -p /etc/systemd/system/serial-getty@ttyS0.service.d && "
        f"curl -sf -m 30 http://10.0.2.2:{PORT}/autologin.conf "
        "-o /etc/systemd/system/serial-getty@ttyS0.service.d/autologin.conf && "
        "ln -sf /lib/systemd/system/serial-getty@.service "
        "/etc/systemd/system/getty.target.wants/serial-getty@ttyS0.service && "
        "chmod 755 /usr/local/bin/moyeos-panel.new /usr/local/sbin/moyeos-netd.new && "
        "mv /usr/local/bin/moyeos-panel.new /usr/local/bin/moyeos-panel && "
        "mv /usr/local/sbin/moyeos-netd.new /usr/local/sbin/moyeos-netd; "
        + ("mkdir -p /opt/moyeos-stage3-test; " + "".join(
            f"curl -sf -m 120 http://10.0.2.2:{PORT}/{n} -o /opt/moyeos-stage3-test/{n} && "
            f"chmod 755 /opt/moyeos-stage3-test/{n}; " for n in helper_shas)
           if helper_shas else "")
        + (f"curl -sf -m 180 http://10.0.2.2:{PORT}/desktop.tar -o /tmp/desktop.tar && "
           "mkdir -p /tmp/moyeos-stage4 && tar -xf /tmp/desktop.tar -C /tmp/moyeos-stage4 && "
           "for a in moyeos-mihomo-manager moyeos-docker-manager moyeos-adguard-manager "
           "moyeos-wireguard-manager moyeos-center; do "
           "cp /tmp/moyeos-stage4/apps/$a/icon.png /usr/share/moyeos/bundles/$a/icon.png; "
           "[ -f /tmp/moyeos-stage4/apps/$a/$a ] && install -m 0755 /tmp/moyeos-stage4/apps/$a/$a "
           "/usr/share/moyeos/bundles/$a/$a; done; "
           "python3 /tmp/moyeos-stage4/desktop/install-desktop.py / "
           "--src /tmp/moyeos-stage4/desktop && "
           "gtk-update-icon-cache -f /usr/share/icons/hicolor; "
           "ls /usr/local/bin/moyeos-launch /usr/share/backgrounds/moyeos/; "
           "echo DESKTOP-INSTALLED; " if desktop_tar else "")
        + mask +
        "sha256sum /usr/local/bin/moyeos-panel /usr/local/sbin/moyeos-netd"
        + "".join(f" /opt/moyeos-stage3-test/{n}" for n in helper_shas) + "; "
        "cat /etc/moyeos-stage3-test-image; sync; echo INJ$((40+2))\n")
    s.sendall(guest.encode())
    out_text = wait("INJ42", 600)
    print(out_text[-2000:])
    assert panel_sha in out_text and netd_sha in out_text, "in-guest SHA256 mismatch"
    for n, hsha in helper_shas.items():  # not `s`: that is the serial socket
        assert hsha in out_text, f"in-guest helper {n} SHA256 mismatch"
    s.sendall(b"sync; echo o > /proc/sysrq-trigger\n")
    time.sleep(4); p.kill(); httpd.shutdown()
    assert sha(SRC) == EXPECT, "base 1.0.1 qcow2 SHA256 mismatch AFTER"
    print("base sha256 OK after:", EXPECT)
    print("test image:", out, "sha256:", sha(out), "size:", os.path.getsize(out),
          "core_only:", core_only)

if __name__ == "__main__":
    main()
