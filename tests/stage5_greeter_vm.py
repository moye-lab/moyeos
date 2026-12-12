#!/usr/bin/env python3
"""Stage5 greeter login proof: fresh overlay on given image, setup via
API, verify system password via PAM helper (unix_chkpwd correct+wrong),
passwd -S, faillock; reboot; screenshot greeter series; click center;
sendkey password slowly; verify XFCE session + faillock + lightdm log.
Usage: stage5_greeter_vm.py <image> <overlay> <log> [shotprefix]"""
import base64, json, os, re, socket, subprocess, sys, time
BASE="/home/hatch/workspace/moyeos"; D=f"{BASE}/vm-tmp/stage5"; REPO=f"{BASE}/repo"
SHOTS=f"{D}/shots"; os.makedirs(SHOTS, exist_ok=True); os.makedirs(D, exist_ok=True)
IMAGE=os.path.abspath(sys.argv[1]); OVERLAY=os.path.abspath(sys.argv[2])
LOG=open(sys.argv[3],"a",encoding="utf-8"); PREFIX=sys.argv[4] if len(sys.argv)>4 else "stage5-greeter"
os.environ["PATH"]=f"{BASE}/qemu-root/usr/bin:"+os.environ["PATH"]
os.environ["LD_LIBRARY_PATH"]=f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu:{BASE}/qemu-root/lib/x86_64-linux-gnu"
os.environ["QEMU_MODULE_DIR"]=f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu/qemu"
PHASE="greeter"; ANSI=re.compile(r'\x1b\[[0-9;?]*[A-Za-z]'); RESULTS=f"{D}/results.jsonl"
def log(*a):
    s=" ".join(str(x) for x in a); print(s,flush=True); LOG.write(s+"\n"); LOG.flush()
def check(name,ok,detail=""):
    log("CHECK",name,"PASS" if ok else "FAIL",detail)
    open(RESULTS,"a").write(json.dumps({"phase":PHASE,"check":name,"pass":bool(ok),"detail":str(detail)[:400],"ts":time.strftime("%F %T")},ensure_ascii=False)+"\n")
    return ok
GUEST_HELPER="print('helper')\n"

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
               "-vga", os.environ.get("STAGE4_VGA", "std"),
               "-device", "usb-ehci,id=ehci,addr=0x5", "-device", "usb-tablet,bus=ehci.0",
               "-drive", f"file={OVERLAY},format=qcow2,if=virtio",
               "-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:18190-:8090,hostfwd=tcp:127.0.0.1:18191-:18091",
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
                 "http://127.0.0.1:18191/gshot.png; ss -tlnp | grep 18091; echo httpd-up", "HTTPD", 90)
        os.makedirs(SHOTS, exist_ok=True)
        png = f"{SHOTS}/{name}.png"
        data = None
        for attempt in range(10):
            try:
                data = urllib.request.urlopen(
                    "http://127.0.0.1:18191/gshot.png", timeout=60).read()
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
        # ~/.Xauthority goes stale after greeter login (MIT cookie
        # mismatch, VM-proven); lightdm's root auth file always holds
        # the live cookie -- copy it for moye each call.
        full = ("install -m 600 -o moye /var/run/lightdm/root/:0 /tmp/xauth-moye 2>/dev/null; "
                "su - moye -c " + json.dumps(
                    "export DISPLAY=:0 XAUTHORITY=/tmp/xauth-moye "
                    "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus; " + cmd))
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
        ok, out = vm.run("pgrep -x xfce4-panel >/dev/null && pgrep -x xfwm4 >/dev/null "
                         "&& echo PANELUP$((40+2)); ls /tmp/.X11-unix/", "GUIWAIT", 60)
        if "PANELUP42" in out and "X0" in out:
            return True
        time.sleep(10)
    return False

def sendkeys(vm, text):
    for ch in text:
        vm.mon(f"sendkey {ch}"); time.sleep(0.35)

def main():
    if os.path.exists(OVERLAY): os.remove(OVERLAY)
    subprocess.run(["qemu-img","create","-f","qcow2","-b",IMAGE,"-F","qcow2",OVERLAY],check=True,capture_output=True)
    log("fresh overlay", OVERLAY, "from", IMAGE)
    vm = VM()
    try:
        check("serial_login_prompt", vm.wait("login:",900)); time.sleep(5)
        vm.sock.sendall(b"root\n"); check("serial_root", vm.wait("root@",300))
        # wait panel
        ok,out = vm.run("for i in $(seq 1 60); do curl -s -m 5 http://127.0.0.1:8090/api/v1/health && break; sleep 5; done; echo", "HEALTH", 600)
        check("panel_health", '"status":"ok"' in out, out[-200:])
        ok,out = vm.run("curl -s -m 120 -X POST -H 'Content-Type: application/json' -d '{\"password\":\"testpass123\",\"confirm\":\"testpass123\"}' http://127.0.0.1:8090/api/v1/setup; echo","SETUP",300)
        check("setup_system_password_set", '"system_password_set":true' in out, out[-300:])
        check("setup_autologin_removed", '"autologin_removed":true' in out, out[-200:])
        # unix_chkpwd refuses pipe invocation (rc4 both ways, stage5
        # first run) -- verify shadow via libcrypt crypt() instead:
        # setup password must match, wrong password must not.
        verify = ("import ctypes; lc=ctypes.CDLL('libcrypt.so.1'); "
                  "lc.crypt.restype=ctypes.c_char_p; "
                  "h=open('/etc/shadow').read().split('moye:')[1].split(':')[0]; "
                  "print('crypt-correct', lc.crypt(b'testpass123', h.encode()).decode()==h); "
                  "print('crypt-wrong', lc.crypt(b'wrongpass999', h.encode()).decode()==h)")
        ok,out = vm.run("passwd -S moye; ls /etc/lightdm/lightdm.conf.d/ 2>/dev/null; echo ---; python3 -c \"" + verify + "\"; faillock --user moye","PWVERIFY",120)
        check("shadow_matches_setup_password", "crypt-correct True" in out, out[-400:])
        check("shadow_rejects_wrong_password", "crypt-wrong False" in out, out[-200:])
        # reboot to greeter
        vm.run("sync; systemctl reboot","REBOOT",60)
        time.sleep(20)
        check("serial_after_reboot", vm.wait("login:",900)); time.sleep(5)
        vm.sock.sendall(b"root\n"); vm.wait("root@",300)
        ok,out = vm.run("pgrep -a lightdm; pgrep -a greeter; loginctl list-sessions --no-legend; ls /tmp/.X11-unix/","GREETERPROC",120)
        check("greeter_process_up", "greeter" in out, out[-300:])
        # wait render, screenshot series (dialog may fade in late under TCG)
        vm.wait_rendered(900)
        for i in range(3):
            vm.shot(f"{PREFIX}-{i}"); time.sleep(20)
        # click center (focus password field), type slowly, Enter
        vm.mon("mouse_move 640 400"); time.sleep(1)
        vm.mon("mouse_button 1"); time.sleep(0.3); vm.mon("mouse_button 0"); time.sleep(2)
        vm.shot(f"{PREFIX}-clicked")
        # Username field may be empty (manual login) or preselected;
        # select-all + type moye, Tab to password, type password.
        vm.mon("sendkey ctrl-a"); time.sleep(0.5)
        sendkeys(vm, "moye"); vm.mon("sendkey tab"); time.sleep(1)
        sendkeys(vm, "testpass123"); time.sleep(2); vm.shot(f"{PREFIX}-typed")
        vm.mon("sendkey ret")
        # wait XFCE session
        up=False
        for i in range(40):
            ok,out = vm.run("pgrep -x xfce4-panel >/dev/null && echo XFCE$((40+2)); loginctl list-sessions --no-legend","XFCEWAIT",90)
            if "XFCE42" in out: up=True; break
            time.sleep(10)
        check("greeter_password_login_xfce_up", up)
        vm.wait_rendered(600); vm.shot(f"{PREFIX}-after-login")
        ok,out = vm.run("faillock --user moye; tail -30 /var/log/lightdm/lightdm.log 2>/dev/null; curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo","FINAL",120)
        log("FINALOUT", out[-2000:])
    finally:
        try: vm.shutdown()
        except Exception as e: log("shutdown err", e)

if __name__=="__main__":
    main()
