#!/usr/bin/env python3
"""MoyeOS 1.0.2 stage4: real XFCE desktop VM acceptance.

Single VM (serialize load; host shared with 1.0.1 72h long-run,
exam VM oom_score_adj=800), stage4 incremental test image
(stage3_build_test_image.py --desktop-tar, guest self-inject,
SHA256 verified). Real framebuffer evidence: QEMU monitor
screendump -> PNG under docs/1.0.2/screenshots/. Real clicks:
in-guest XTest (libXtst) fake motion/button on the live X server
-- the same input path a physical mouse takes. Window state via
the shipped moyeos_desktop.X11 EWMH client. Serial root autologin
is test-only (in the image marker).

Phases (persistent overlay, each boot/shutdown clean, host reboot
only costs one phase):
  probe     boot, session/tools/process probe, setup+login API,
            1366x768 screenshot + window list
  desktop   left-bar/Dock real clicks, tasklist switching,
            single-instance, min/max/close, gray-manager -> app
            center, install 4 Managers, open each from left bar,
            service survives GUI close (x4 + Center/panel/netd)
  res1920   1920x1080 screenshot/layout, reboot layout restore,
            Chinese completeness probe, idle CPU/mem
Usage: stage4_desktop_vm.py <phase> [logfile]
"""
import base64, json, os, re, socket, subprocess, sys, time

BASE = "/home/hatch/workspace/moyeos"
D = f"{BASE}/vm-tmp/stage4"
REPO = f"{BASE}/repo"
SHOTS = f"{REPO}/docs/1.0.2/screenshots"
IMAGE = os.environ.get("STAGE4_IMAGE", f"{D}/MoyeOS-1.0.2-stage4-amd64.qcow2")
OVERLAY = f"{D}/desktop-overlay.qcow2"
os.environ["PATH"] = f"{BASE}/qemu-root/usr/bin:" + os.environ["PATH"]
os.environ["LD_LIBRARY_PATH"] = (f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu:"
                                 f"{BASE}/qemu-root/lib/x86_64-linux-gnu")
os.environ["QEMU_MODULE_DIR"] = f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu/qemu"
PHASE = sys.argv[1]
LOG = open(sys.argv[2] if len(sys.argv) > 2 else f"{D}/stage4-{PHASE}.log",
           "a", encoding="utf-8")
ANSI = re.compile(r'\x1b\[[0-9;?]*[A-Za-z]')
RESULTS = f"{D}/results.jsonl"

def log(*a):
    s = " ".join(str(x) for x in a)
    print(s, flush=True); LOG.write(s + "\n"); LOG.flush()

def check(name, ok, detail=""):
    log("CHECK", name, "PASS" if ok else "FAIL", detail)
    with open(RESULTS, "a", encoding="utf-8") as f:
        f.write(json.dumps({"phase": PHASE, "check": name, "pass": bool(ok),
                            "detail": str(detail)[:500],
                            "ts": time.strftime("%F %T")}, ensure_ascii=False) + "\n")
    return ok

GUEST_HELPER = r'''
import ctypes, json, sys, time
sys.path.insert(0, "/usr/local/lib/moyeos")
cmd = sys.argv[1]
if cmd == "windows":
    import moyeos_desktop as md
    x = md.X11()
    out = []
    for w in x.windows():
        out.append({"id": w, "title": x.title(w), "class": x.wm_class(w),
                    "geom": x.geometry(w), "states": x.states(w),
                    "active": w == x.active()})
    print(json.dumps(out, ensure_ascii=False))
elif cmd == "click":
    cx, cy = int(sys.argv[2]), int(sys.argv[3])
    x11 = ctypes.CDLL("libX11.so.6"); xtst = ctypes.CDLL("libXtst.so.6")
    x11.XOpenDisplay.restype = ctypes.c_void_p
    d = x11.XOpenDisplay(None)
    assert d, "no display"
    xtst.XTestFakeMotionEvent(ctypes.c_void_p(d), -1, cx, cy, 0)
    x11.XFlush(ctypes.c_void_p(d)); time.sleep(0.35)
    xtst.XTestFakeButtonEvent(ctypes.c_void_p(d), 1, True, 0)
    x11.XFlush(ctypes.c_void_p(d)); time.sleep(0.12)
    xtst.XTestFakeButtonEvent(ctypes.c_void_p(d), 1, False, 0)
    x11.XFlush(ctypes.c_void_p(d))
    print("clicked", cx, cy)
elif cmd == "gdkshot":
    import gi
    gi.require_version("Gdk", "3.0")
    from gi.repository import Gdk
    w = Gdk.get_default_root_window()
    pb = Gdk.pixbuf_get_from_window(w, 0, 0, w.get_width(), w.get_height())
    pb.savev(sys.argv[2], "png", [], [])
    print("gdkshot", w.get_width(), w.get_height())
elif cmd == "winop":
    import moyeos_desktop as md
    x = md.X11(); op, title = sys.argv[2], sys.argv[3]
    hits = x.find(title=title, contains=True)
    print("hits", hits)
    if hits:
        w = hits[0]
        {"activate": x.activate, "minimize": x.minimize, "close": x.close,
         "max": lambda v: x.set_maximized(v, True),
         "unmax": lambda v: x.set_maximized(v, False)}[op](w)
        time.sleep(0.5)
        print("geom", x.geometry(w), "states", x.states(w), "active", x.active() == w)
'''

class VM:
    def __init__(self, mem="1536"):
        serial = f"{D}/desktop.sock"
        for p in (serial, serial + ".mon"):
            if os.path.exists(p):
                os.remove(p)
        cmd = ["qemu-system-x86_64", "-L", f"{BASE}/qemu-root/usr/share/qemu",
               "-L", f"{BASE}/qemu-root/usr/share/seabios",
               "-L", f"{BASE}/qemu-root/usr/lib/ipxe/qemu",
               "-m", mem, "-smp", "2", "-accel", "tcg,tb-size=64",
               "-serial", f"unix:{serial},server,nowait",
               "-display", "vnc=127.0.0.1:99",
               "-monitor", f"unix:{serial}.mon,server,nowait",
               "-vga", os.environ.get("STAGE4_VGA", "virtio"),
               "-device", "usb-ehci,id=ehci,addr=0x5", "-device", "usb-tablet,bus=ehci.0",
               "-drive", f"file={OVERLAY},format=qcow2,if=virtio",
               "-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:18090-:8090,hostfwd=tcp:127.0.0.1:18091-:18091",
               "-device", "virtio-net-pci,netdev=n0,addr=0x3"]
        self.proc = subprocess.Popen(cmd, stdout=subprocess.DEVNULL,
                                     stderr=open(f"{D}/desktop-qemu.err", "w"))
        try:
            open(f"/proc/{self.proc.pid}/oom_score_adj", "w").write("800")
        except OSError:
            pass
        for _ in range(150):
            if os.path.exists(serial):
                break
            time.sleep(0.2)
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.connect(serial); self.sock.settimeout(1)
        import threading
        self.buf, self.lock = b"", threading.Lock()
        threading.Thread(target=self._r, daemon=True).start()
        log("VM started pid", self.proc.pid, "mem", mem, "phase", PHASE)
        log(subprocess.run("free -h; uptime; pgrep -a qemu | cut -c1-120",
                           shell=True, capture_output=True, text=True).stdout)

    def _r(self):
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

    def text(self):
        with self.lock:
            return ANSI.sub("", self.buf.decode("utf-8", "replace"))

    def wait(self, marker, timeout=600):
        end = time.time() + timeout
        while time.time() < end:
            if self.proc.poll() is not None:
                log("QEMU DIED rc", self.proc.returncode)
                return False
            if marker in self.text():
                return True
            time.sleep(0.5)
        log("MARKER TIMEOUT", marker)
        return False

    def run(self, cmd, tag, timeout=240):
        with self.lock:
            self.buf = b""
        log("$", cmd[:300])
        self.sock.sendall((cmd + f"; echo {tag}$((40+2))\n").encode())
        ok = self.wait(tag + "42", timeout)
        out = self.text()
        log(out[-6000:])
        log(tag, "OK" if ok else "TIMEOUT")
        return ok, out

    def put(self, path, content, tag):
        b64 = base64.b64encode(content.encode()).decode()
        return self.run(f"echo {b64} | base64 -d > {path}", tag, 120)

    def mon(self, cmd):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.connect(f"{D}/desktop.sock.mon"); s.settimeout(5)
        s.recv(65536)
        s.sendall((cmd + "\n").encode())
        out = ""
        end = time.time() + 8
        while time.time() < end:
            try:
                chunk = s.recv(65536).decode("utf-8", "replace")
            except socket.timeout:
                break
            if not chunk:
                break
            out += chunk
            if out.rstrip().endswith("(qemu)") and cmd.split()[0] in out:
                break
        s.close()
        return out

    def shot(self, name):
        os.makedirs(SHOTS, exist_ok=True)
        ppm = f"{D}/{name}.ppm"
        if os.path.exists(ppm):
            os.remove(ppm)
        self.mon(f"screendump {ppm}")
        for _ in range(50):
            if os.path.exists(ppm) and os.path.getsize(ppm) > 1000:
                break
            time.sleep(0.2)
        from PIL import Image
        im = Image.open(ppm).convert("RGB")
        png = f"{SHOTS}/{name}.png"
        im.save(png, optimize=True)
        log("SHOT", png, im.size, os.path.getsize(png))
        return png, im.size

    def wait_rendered(self, timeout=600):
        """TCG first paint is minutes late (diag: greeter black for
        ~3 min, then full render; DPMS may also blank). Poll
        screendump pixel variance + nudge mouse via monitor."""
        from PIL import Image
        end = time.time() + timeout
        while time.time() < end:
            ppm = f"{D}/poll.ppm"
            if os.path.exists(ppm):
                os.remove(ppm)
            self.mon(f"screendump {ppm}")
            time.sleep(1)
            if os.path.exists(ppm) and os.path.getsize(ppm) > 1000:
                im = Image.open(ppm).convert("L").resize((64, 40))
                px = list(im.getdata())
                var = max(px) - min(px)
                frac = sum(1 for v in px if v > 20) / len(px)
                log("render poll variance", var, "nonblack", round(frac, 3))
                if frac > 0.5:
                    return True
            self.mon("mouse_move 640 400"); self.mon("sendkey shift")
            time.sleep(10)
        return False

    def gshot(self, name, user="moye"):
        """Screenshot from inside X (Gdk root pixbuf) fetched over
        user-net hostfwd. QEMU screendump returns black on this
        qemu-root build for both std/virtio VGA (diag evidence);
        the X root pixbuf is the real rendered desktop."""
        import urllib.request
        if user == "root":
            self.run("DISPLAY=:0 XAUTHORITY=/var/run/lightdm/root/:0 "
                     "python3 /tmp/s4.py gdkshot /tmp/gshot.png; ls -la /tmp/gshot.png", "GSHOT", 120)
        else:
            self.gui("python3 /tmp/s4.py gdkshot /tmp/gshot.png; ls -la /tmp/gshot.png", "GSHOT", 120)
        self.run("pkill -f '[h]ttp.server 18091'; nohup python3 -m http.server 18091 "
                 "--bind 0.0.0.0 -d /tmp >/tmp/httpd.log 2>&1 & sleep 3; "
                 "curl -s -o /dev/null -w 'guest-http:%{http_code}:%{size_download} ' "
                 "http://127.0.0.1:18091/gshot.png; ss -tlnp | grep 18091; echo httpd-up", "HTTPD", 90)
        os.makedirs(SHOTS, exist_ok=True)
        png = f"{SHOTS}/{name}.png"
        data = None
        for attempt in range(10):
            try:
                data = urllib.request.urlopen(
                    "http://127.0.0.1:18091/gshot.png", timeout=60).read()
                break
            except OSError as e:
                log("gshot fetch retry", attempt, e); time.sleep(5)
        assert data, "gshot fetch failed"
        open(png, "wb").write(data)
        from PIL import Image
        im = Image.open(png)
        log("GSHOT", png, im.size, len(data))
        return png, im.size

    def gui(self, cmd, tag, timeout=120):
        """Run as desktop user moye on the live X session."""
        full = ("su - moye -c " + json.dumps(
            "export DISPLAY=:0 XAUTHORITY=/home/moye/.Xauthority; " + cmd))
        return self.run(full, tag, timeout)

    def windows(self, tag="WIN"):
        ok, out = self.gui("python3 /tmp/s4.py windows", tag)
        for line in out.splitlines():
            line = line.strip()
            if line.startswith("[{") or line == "[]":
                try:
                    return json.loads(line)
                except json.JSONDecodeError:
                    pass
        log("windows parse failed")
        return []

    def click(self, x, y, tag="CLK", settle=3):
        ok, out = self.gui(f"python3 /tmp/s4.py click {x} {y}", tag)
        time.sleep(settle)
        return ok and "clicked" in out

    def shutdown(self):
        self.run("sync; systemctl poweroff", "PWR", 60)
        end = time.time() + 180
        while time.time() < end and self.proc.poll() is None:
            time.sleep(2)
        if self.proc.poll() is None:
            log("poweroff timeout, kill")
            self.proc.kill()
        log("VM stopped rc", self.proc.poll())

def boot(fresh=False):
    if fresh or not os.path.exists(OVERLAY):
        if os.path.exists(OVERLAY):
            os.remove(OVERLAY)
        subprocess.run(["qemu-img", "create", "-f", "qcow2", "-b",
                        os.path.abspath(IMAGE), "-F", "qcow2", OVERLAY],
                       check=True, capture_output=True)
        log("fresh overlay from", IMAGE)
    vm = VM()
    ok = vm.wait("login:", 900)
    check("serial_login_prompt", ok)
    time.sleep(5)
    vm.sock.sendall(b"root\n")
    ok = vm.wait("root@", 300)
    check("serial_root_autologin_or_login", ok)
    vm.put("/tmp/s4.py", GUEST_HELPER, "PUT")
    return vm

def wait_gui(vm, timeout=600):
    """Wait for lightdm autologin XFCE session (xfce4-panel process)."""
    end = time.time() + timeout
    while time.time() < end:
        ok, out = vm.run("pgrep -a xfce4-panel; pgrep -a xfwm4; "
                         "pgrep -a moyeos-status; ls /tmp/.X11-unix/; "
                         "cat /etc/moyeos-stage3-test-image", "GUIWAIT", 60)
        if "xfce4-panel" in out and "X0" in out:
            return True
        time.sleep(10)
    return False

def phase_probe():
    vm = boot(fresh=True)
    try:
        gui = wait_gui(vm)
        check("xfce_session_up", gui)
        check("desktop_rendered_nonblack", vm.wait_rendered(600))
        vm.run("lspci | grep -i -E 'vga|display'; ls /dev/dri/ 2>/dev/null; cat /proc/fb 2>/dev/null; grep -E 'LoadModule|modesetting|bochs|virtio|fbdev|vesa' /var/log/Xorg.0.log 2>/dev/null | head -20; who; loginctl list-sessions --no-legend; "
               "ps -eo user,pid,comm --sort=user | grep -E 'moye|lightdm' | head -40; "
               "systemctl is-active lightdm moyeos-panel moyeos-netd docker; "
               "curl -s -m 5 http://127.0.0.1:8090/api/v1/health; echo; "
               "which xdotool wmctrl xwininfo xprop scrot xrandr; "
               "ldconfig -p | grep -E 'libXtst|libX11'; "
               "ls /usr/local/lib/moyeos/apps/ 2>/dev/null; echo apps-listed; "
               "ls /usr/share/moyeos/bundles/", "PROBE", 120)
        vm.gui("xset s off; xset -dpms", "XSET", 60); time.sleep(5); vm.gshot("stage4-00-boot-default-res")
        ok, out = vm.gui("xrandr | head -20; echo ---; "
                         "xfconf-query -c xfce4-panel -l 2>/dev/null | head; "
                         "ls ~/.config/xfce4/panel/; locale | head -3", "XRANDR")
        # setup + login (test password, fresh overlay)
        ok, out = vm.run(
            "curl -s -m 120 -X POST -H 'Content-Type: application/json' "
            "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
            "http://127.0.0.1:8090/api/v1/setup; echo; "
            "curl -s -m 30 http://127.0.0.1:8090/api/v1/setup/status; echo; "
            "for i in $(seq 1 10); do curl -s -m 60 -c /tmp/cj -X POST "
            "-H 'Content-Type: application/json' -d '{\"password\":\"testpass123\"}' "
            "http://127.0.0.1:8090/api/v1/login > /tmp/login.out; "
            "grep -q moyeos /tmp/cj && break; sleep 5; done; cat /tmp/login.out; echo; "
            "curl -s -m 60 -b /tmp/cj http://127.0.0.1:8090/api/v1/apps; echo", "SETUP", 900)
        check("setup_login_apps_api", "moyeos-mihomo-manager" in out and "setup_done" in out, out[-300:])
        ok, out = vm.gui("xrandr --newmode moye1366 85.50 1366 1436 1579 1792 768 771 774 798 -hsync +vsync 2>/dev/null; "
               "xrandr --addmode Virtual-1 moye1366 2>/dev/null; xrandr --output Virtual-1 --mode moye1366; sleep 2; xrandr | grep '*'", "RES1366")
        time.sleep(3)
        time.sleep(5); png, size = vm.gshot("stage4-01-desktop-1366x768")
        check("screenshot_1366x768", size == (1366, 768), str(size))
        wins = vm.windows()
        log("WINDOWS", json.dumps(wins, ensure_ascii=False))
        vm.run("free -m; uptime; top -bn1 | head -15", "IDLE", 60)
    finally:
        vm.shutdown()



def phase_layout():
    vm = boot(fresh=True)
    try:
        check("xfce_session_up", wait_gui(vm))
        vm.gui("xset s off; xset -dpms; xset dpms force on; xset q | grep -A2 DPMS", "XSET", 90)
        ok = vm.wait_rendered(1200)
        check("desktop_rendered_majority", ok)
        vm.shot("stage4-00-boot-default-res")
        vm.run("ps -eo user,pid,etime,%cpu,comm --sort=-%cpu | head -25; "
               "tail -40 /home/moye/.xsession-errors; "
               "ls -la /home/moye/.config/autostart/ 2>/dev/null; "
               "pgrep -a moyeos; pgrep -a xfdesktop; pgrep -a xfce4-panel", "LAYOUT1", 120)
        wins = vm.windows()
        log("WINDOWS", json.dumps(wins, ensure_ascii=False))
        vm.gui("xset s off; xset -dpms; xrandr --newmode moye1366 85.50 1366 1436 1579 1792 "
               "768 771 774 798 -hsync +vsync 2>/dev/null; xrandr --addmode Virtual-1 moye1366 "
               "2>/dev/null; xrandr --output Virtual-1 --mode moye1366; sleep 3; xrandr | grep '*'", "RES1366", 120)
        vm.wait_rendered(600)
        png, size = vm.shot("stage4-01-desktop-1366x768")
        check("screenshot_1366x768", size == (1366, 768), str(size))
        vm.run("curl -s -m 120 -X POST -H 'Content-Type: application/json' "
               "-d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' "
               "http://127.0.0.1:8090/api/v1/setup; echo; "
               "curl -s -m 30 http://127.0.0.1:8090/api/v1/setup/status; echo", "SETUP", 300)
    finally:
        vm.shutdown()

def phase_diag():
    vm = boot(fresh=False)
    try:
        wait_gui(vm, 60)
        vm.run("lspci | grep -i -E 'vga|display'; ls /dev/dri/ 2>/dev/null; cat /proc/fb 2>/dev/null; grep -E 'LoadModule|modesetting|bochs|virtio|fbdev|vesa' /var/log/Xorg.0.log 2>/dev/null | head -20; who; loginctl list-sessions --no-legend; "
               "ps -eo user,pid,etime,comm | grep -E 'xfce|xfwm|lightdm|Xorg|status-widget|desktop-apply|screensaver' ; "
               "cat /var/log/lightdm/lightdm.log 2>/dev/null | tail -20; "
               "ls -la /home/moye/.xsession-errors 2>/dev/null; tail -30 /home/moye/.xsession-errors 2>/dev/null", "DIAG1", 120)
        vm.gui("xset q | head -30; xrandr | head -5; xwininfo -root -tree | head -40", "DIAG2", 120)
        vm.shot("stage4-diag-00"); vm.gshot("stage4-diag-greeter-gdk", user="root")
        vm.gui("xset s off; xset -dpms; xset dpms force on; sleep 1; xset q | grep -A2 DPMS", "DIAG3", 60)
        vm.click(640, 400, "DIAGCLK", settle=2)
        vm.shot("stage4-diag-01-after-wake")
        log("MON info qtree:", vm.mon("info qtree")[:2000])
        log("MON info status:", vm.mon("info status"))
        vm.gui("which xwd import scrot; ls /usr/bin | grep -E '^(xwd|scrot)' ; "
               "python3 -c \"import gi; gi.require_version('Gdk','3.0'); from gi.repository import Gdk; "
               "w=Gdk.get_default_root_window(); pb=Gdk.pixbuf_get_from_window(w,0,0,w.get_width(),w.get_height()); "
               "pb.savev('/tmp/gdkshot.png','png',[],[]); print('gdkshot', w.get_width(), w.get_height())\" ; "
               "ls -la /tmp/gdkshot.png; base64 -w0 /tmp/gdkshot.png | head -c 200; echo", "DIAG4", 180)
    finally:
        vm.shutdown()

if __name__ == "__main__":
    {"probe": phase_probe, "diag": phase_diag, "layout": phase_layout}[PHASE]()
    log("phase done", PHASE)
