#!/usr/bin/env python3
"""Stage5 delivery regression on the actual delivery qcow2 (no test
injection, no serial root): setup/login API via hostfwd, allowed-hosts
settings, SSH enable + ssh moye checks (build-info/passwd/crypt/
greeter conf), bundle install, reboot -> greeter screenshot ->
sendkey moye+Tab+password -> XFCE up + desktop screenshot (left-bar
icons), bypass preflight/apply smoke (user-net limits recorded).
Usage: stage5_delivery_vm.py <image> <overlay> <log>"""
import base64, json, os, re, socket, subprocess, sys, time, urllib.request, http.cookiejar
BASE="/home/hatch/workspace/moyeos"; D=f"{BASE}/vm-tmp/stage5"; REPO=f"{BASE}/repo"
SHOTS=f"{D}/shots"; os.makedirs(SHOTS, exist_ok=True)
IMAGE=os.path.abspath(sys.argv[1]); OVERLAY=os.path.abspath(sys.argv[2])
LOG=open(sys.argv[3],"a",encoding="utf-8")
os.environ["PATH"]=f"{BASE}/qemu-root/usr/bin:"+os.environ["PATH"]
os.environ["LD_LIBRARY_PATH"]=f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu:{BASE}/qemu-root/lib/x86_64-linux-gnu"
os.environ["QEMU_MODULE_DIR"]=f"{BASE}/qemu-root/usr/lib/x86_64-linux-gnu/qemu"
PHASE="delivery"; ANSI=re.compile(r'\x1b\[[0-9;?]*[A-Za-z]'); RESULTS=f"{D}/results.jsonl"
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
               "-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:18190-:8090,hostfwd=tcp:127.0.0.1:18192-:22",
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

CJ = http.cookiejar.CookieJar()
OPENER = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(CJ))
def api(path, obj=None, method=None, headers=None, timeout=120):
    data = json.dumps(obj).encode() if obj is not None else None
    req = urllib.request.Request("http://127.0.0.1:18190" + path, data=data,
        method=method or ("POST" if data else "GET"),
        headers={"Content-Type": "application/json", **(headers or {})})
    try:
        with OPENER.open(req, timeout=timeout) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")

def ssh(cmd, timeout=300):
    # pty ssh (no sshpass dependency; host overlay wipes it on restart)
    import pty, select
    log("SSH$", cmd[:200])
    pid, fd = pty.fork()
    if pid == 0:
        os.execvp("ssh", ["ssh", "-o", "StrictHostKeyChecking=no",
                          "-o", "UserKnownHostsFile=/dev/null",
                          "-o", "ConnectTimeout=20", "-p", "18192",
                          "moye@127.0.0.1", cmd])
    out = b""; sent = False; end = time.time() + timeout
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 5)
        if fd in r:
            try:
                chunk = os.read(fd, 65536)
            except OSError:
                break
            if not chunk:
                break
            out += chunk
            if (not sent) and b"password:" in out.lower():
                os.write(fd, b"testpass123\n"); sent = True
        done, status = os.waitpid(pid, os.WNOHANG)
        if done:
            break
    else:
        os.kill(pid, 9); status = -9
    try:
        os.waitpid(pid, 0)
    except OSError:
        pass
    text = out.decode("utf-8", "replace")
    log(text[-3000:])
    return status, text

def sendkeys(vm, text):
    for ch in text:
        vm.mon(f"sendkey {ch}"); time.sleep(0.35)

def main():
    if os.path.exists(OVERLAY): os.remove(OVERLAY)
    subprocess.run(["qemu-img","create","-f","qcow2","-b",IMAGE,"-F","qcow2",OVERLAY],check=True,capture_output=True)
    log("fresh overlay", OVERLAY, "from delivery", IMAGE)
    vm = VM()
    try:
        # panel health via hostfwd (no serial root on delivery image)
        health = ""
        for i in range(120):
            try:
                code, health = api("/api/v1/health", timeout=10)
                if code == 200: break
            except Exception as e:
                health = str(e)
            time.sleep(10)
        log("health", health[:300])
        check("delivery_panel_health_1_0_2", '"version":"1.0.2"' in health and '"setup_required":true' in health, health[:200])
        code, out = api("/api/v1/setup", {"password":"testpass123","confirm":"testpass123"})
        log("setup", code, out[:400])
        check("setup_system_password_set", '"system_password_set":true' in out, out[:200])
        check("setup_autologin_removed", '"autologin_removed":true' in out, out[:200])
        code, out = api("/api/v1/login", {"password":"testpass123"})
        check("panel_login", code == 200, out[:200])
        # allowed hosts settings
        code, out = api("/api/v1/settings/allowed-hosts", {"hosts":["moyeos.example.com"]}, method="PUT")
        check("allowed_hosts_put", code == 200 and "moyeos.example.com" in out, out[:200])
        code, out = api("/api/v1/health", headers={"Host":"moyeos.example.com"})
        check("allowed_host_header_accepted", code == 200, f"{code} {out[:120]}")
        code, out = api("/api/v1/health", headers={"Host":"evil.example.com"})
        check("unlisted_host_header_rejected", code == 403, f"{code} {out[:120]}")
        # enable ssh, verify via ssh
        code, out = api("/api/v1/system/remote/toggle", {"service":"ssh","enabled":True})
        log("ssh toggle", code, out[:200])
        time.sleep(10)
        rc, out = ssh("cat /usr/share/moyeos/build-info.json; passwd -S moye; "
                      "ls /etc/lightdm/lightdm.conf.d/; cat /etc/lightdm/lightdm.conf.d/50-moyeos-greeter.conf; "
                      "dpkg -l accountsservice | tail -1; systemctl is-active moyeos-panel moyeos-netd lightdm")
        check("build_info_present", '"version": "1.0.2"' in out, out[:300])
        check("passwd_set_unlocked", "moye P " in out, out[:200])
        verify = ("import ctypes; lc=ctypes.CDLL('libcrypt.so.1'); lc.crypt.restype=ctypes.c_char_p; "
                  "h=open('/etc/shadow').read().split('moye:')[1].split(':')[0]; "
                  "print('crypt-correct', lc.crypt(b'testpass123', h.encode()).decode()==h); "
                  "print('crypt-wrong', lc.crypt(b'wrongpass999', h.encode()).decode()==h)")
        rc, out = ssh("echo testpass123 | sudo -S python3 -c \"" + verify + "\" 2>/dev/null; faillock --user moye")
        check("shadow_matches_setup_password", "crypt-correct True" in out, out[:300])
        check("shadow_rejects_wrong_password", "crypt-wrong False" in out, out[:200])
        # bundle install (hash-verified)
        code, out = api("/api/v1/apps/install", {"bundle_id":"moyeos-docker-manager"}, timeout=300)
        log("install docker-manager", code, out[:300])
        check("bundle_install_docker_manager", code == 200, out[:200])
        rc, out = ssh("systemctl is-active moyeos-app-moyeos-docker-manager; ls /usr/local/lib/moyeos/apps/moyeos-docker-manager/")
        check("docker_manager_service_active", "\nactive" in out or out.strip().startswith("active"), out[:200])
        # bypass preflight + apply smoke (user-net: gateway 10.0.2.2)
        rc, out = ssh("ip -brief -4 addr; ip route")
        iface = "ens3"
        m = re.search(r"^(e\w+)\s+UP\s+10\.0\.2\.15", out, re.M)
        if m: iface = m.group(1)
        log("bypass iface", iface)
        cfg = {"version":1,"mode":"bypass",
               "bypass":{"interface":iface,"address":"10.0.2.15/24","gateway":"10.0.2.2","dns_mode":"moyeos"},
               "interfaces":[],"dhcp":{"enabled":False,"lease_seconds":86400},
               "dns":{"upstreams":["223.5.5.5"]},"nat_enabled":True,"firewall_enabled":True,
               "ipv6":{"enabled":False,"ra_enabled":False},"failover":{"enabled":False}}
        code, out = api("/api/v1/network/preflight", {"config":cfg}, timeout=180)
        log("preflight", code, out[:500])
        check("bypass_preflight_responds", code == 200, out[:200])
        # hostfwd source is "remote" => plain apply must be refused,
        # guarded apply + confirm is the real remote path.
        code, out = api("/api/v1/network/apply", cfg, timeout=120)
        log("bypass plain apply (remote)", code, out[:300])
        check("bypass_plain_remote_refused", code == 409 and "guarded_apply_required" in out, out[:200])
        code, out = api("/api/v1/network/apply-guarded",
                        {"config": cfg, "second_confirmation": True}, timeout=600)
        log("bypass guarded apply", code, out[:500])
        check("bypass_guarded_apply_smoke", code == 200, out[:300])
        # confirm within window via pending status
        code2, out2 = api("/api/v1/network/status", timeout=60)
        log("status after guarded", code2, out2[:500])
        m2 = re.search(r'"pending"\s*:\s*\{[^}]*"id"\s*:\s*"([^"]+)"', out2)
        if m2:
            code3, out3 = api("/api/v1/network/pending/confirm", {"id": m2.group(1)}, timeout=120)
            log("pending confirm", code3, out3[:300])
            check("bypass_pending_confirmed", code3 == 200, out3[:200])
        # reboot -> greeter
        ssh("echo testpass123 | sudo -S systemctl reboot", timeout=60)
        time.sleep(30)
        for i in range(60):
            try:
                code, health = api("/api/v1/health", timeout=10)
                if code == 200: break
            except Exception:
                pass
            time.sleep(10)
        check("panel_back_after_reboot", '"status":"ok"' in health, health[:150])
        vm.wait_rendered(900)
        vm.shot("stage5-delivery-greeter")
        vm.mon("mouse_move 640 400"); time.sleep(1)
        vm.mon("mouse_button 1"); time.sleep(0.3); vm.mon("mouse_button 0"); time.sleep(2)
        # moye preselected + password focused (accountsservice fix): password only
        sendkeys(vm, "testpass123"); time.sleep(2); vm.shot("stage5-delivery-greeter-typed")
        vm.mon("sendkey ret")
        up = False
        for i in range(40):
            try:
                rc, out = ssh("pgrep -x xfce4-panel >/dev/null && echo XFCE$((40+2)); loginctl list-sessions --no-legend", timeout=60)
                if "XFCE42" in out: up = True; break
            except Exception as e:
                log("ssh wait err", e)
            time.sleep(10)
        check("greeter_password_login_xfce_up", up)
        vm.wait_rendered(600); time.sleep(30); vm.shot("stage5-delivery-desktop")
        rc, out = ssh("faillock --user moye; curl -s -m 10 http://127.0.0.1:8090/api/v1/health; echo")
        log("final", out[:500])
    finally:
        try:
            ssh("echo testpass123 | sudo -S systemctl poweroff", timeout=60)
        except Exception:
            pass
        end = time.time() + 180
        while time.time() < end and vm.proc.poll() is None:
            time.sleep(2)
        if vm.proc.poll() is None:
            vm.proc.kill()
        log("VM stopped rc", vm.proc.poll())

if __name__ == "__main__":
    main()
