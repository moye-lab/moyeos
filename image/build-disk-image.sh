#!/bin/bash
# MoyeOS 0.2.0 preinstalled disk image builder (boot-ready qcow2).
#
# Method (works without loop devices):
#   debootstrap + chroot apt install -> rootfs directory
#   mkfs.ext4 -d rootfs              -> root partition image (ownership kept)
#   mkfs.vfat + mtools               -> ESP image with removable UEFI GRUB
#   GPT raw assembly + manual GRUB BIOS embedding (boot.img/core.img
#   patched into MBR + BIOS boot partition; verified by QEMU boot test)
#   qemu-img convert -c              -> compressed qcow2
#
# NOTE: build workdir must be on a filesystem that allows chown to system
# uids (the sandbox workspace mount does not), hence /root by default.
set -euo pipefail

VERSION="${MOYEOS_VERSION:-1.0.2}"
BASE="$(cd "$(dirname "$0")/.." && pwd)"
WORK="${MOYEOS_WORK:-/root/moyeos-disk-build-phase23}"
ROOTFS="$WORK/rootfs"
RAW="$BASE/disk-build/MoyeOS-$VERSION-amd64.raw"
OUT="${MOYEOS_OUT:-$BASE/dist/MoyeOS-$VERSION-amd64.qcow2}"
PANEL="$BASE/dist/moyeos-panel"
CENTER="$BASE/center/src-tauri/target/release/moyeos-center"
NETD="$BASE/dist/moyeos-netd"
NETD_SERVICE="$BASE/deploy/moyeos-netd.service"
SERVICE="$BASE/deploy/moyeos-panel.service"
MIRROR="https://mirrors.ustc.edu.cn/debian"
SECURITY_MIRROR="https://mirrors.ustc.edu.cn/debian-security"
DISK_SECTORS=41943040          # 20 GiB
BIOS_START=2048;  BIOS_SIZE=4096
ESP_START=6144;   ESP_SIZE=1048576
ROOT_START=1054720
ROOT_SIZE=$((DISK_SECTORS - ROOT_START - 2048))

log() { echo "[moyeos] $*"; }
die() { echo "[moyeos] ERROR: $*" >&2; exit 1; }

# Pinned third-party cores (Mihomo/AdGuard Home) live outside the repo;
# image/fetch-cores.sh owns the versions + SHA256 pins. See
# image/BUILD-DEPS.md for the full build dependency list.
CORES_DIR="${MOYEOS_CORES_DIR:-$BASE/../cores}"

[ "$(id -u)" = "0" ] || die "must run as root"
# Clean build: MOYEOS_CLEAN=1 drops the cached rootfs work dir (the
# .debootstrap-done/.rootfs-done markers otherwise reuse it as-is, see
# the cache note below) so the image is built from scratch.
if [ "${MOYEOS_CLEAN:-0}" = 1 ]; then
  if [ -z "$WORK" ] || [ "$WORK" = "/" ]; then
    die "refusing MOYEOS_CLEAN with unsafe MOYEOS_WORK=$WORK"
  fi
  log "MOYEOS_CLEAN=1: removing $WORK"
  rm -rf "$WORK"
fi
for f in "$PANEL" "$SERVICE" "$NETD" "$CENTER" "$NETD_SERVICE" \
         "$BASE/deploy/moyeos-dnsmasq.service" \
         "$BASE/deploy/moyeos-nftables.service" \
         "$BASE/center/src-tauri/icons/icon.png"; do
  [ -f "$f" ] || die "build input missing: $f (see image/BUILD-DEPS.md)"
done
for a in moyeos-hello moyeos-center moyeos-mihomo-manager \
         moyeos-docker-manager moyeos-adguard-manager moyeos-wireguard-manager; do
  [ -f "$BASE/apps/$a/manifest.json" ] || die "app bundle manifest missing: apps/$a/manifest.json"
  [ -f "$BASE/apps/$a/icon.png" ] || die "app bundle icon missing: apps/$a/icon.png"
  # moyeos-center ships as the Tauri binary above, not an apps/ binary.
  [ "$a" = "moyeos-center" ] || [ -f "$BASE/apps/$a/$a" ] \
    || die "app bundle binary missing: apps/$a/$a"
done
for t in debootstrap qemu-img sfdisk mkfs.ext4 mkfs.vfat mcopy mmd \
         python3 truncate sha256sum awk install chroot mount umount; do
  command -v "$t" >/dev/null || die "missing host tool: $t (see image/BUILD-DEPS.md)"
done
# Missing or wrong cores fail the build here, before any rootfs work:
# shipping an image whose Mihomo/AdGuard managers have no core binary
# is never acceptable.
[ -x "$BASE/image/fetch-cores.sh" ] || die "image/fetch-cores.sh missing or not executable"
"$BASE/image/fetch-cores.sh" --verify "$CORES_DIR" \
  || die "pinned cores missing/mismatched in $CORES_DIR; run image/fetch-cores.sh first"
mkdir -p "$WORK" "$BASE/dist" "$BASE/disk-build"

# Cache invalidation: $WORK/.debootstrap-done and .rootfs-done make the
# rootfs stage below a no-op on re-runs, keyed on nothing. Changing the
# panel/netd/center binaries, the cores, app bundles or this script
# does NOT invalidate a cached rootfs. We fingerprint those inputs and
# warn loudly on drift (MOYEOS_STRICT_CACHE=1 turns the warning into a
# failure); MOYEOS_CLEAN=1 is the way to force a from-scratch rootfs.
inputs_fingerprint() {
  # 1.0.2 stage5: fingerprint covers every input that lands in the
  # rootfs (script, binaries, cores, desktop/, apps/, deploy/,
  # packages.txt), not just binaries (04 §6).
  { sha256sum "$0" "$PANEL" "$NETD" "$CENTER" \
      "$CORES_DIR/mihomo" "$CORES_DIR/AdGuardHome" \
      "$BASE/image/packages.txt" "$BASE/center/src-tauri/icons/icon.png"
    find "$BASE/desktop" "$BASE/apps" "$BASE/deploy" -type f \
      ! -path '*/node_modules/*' -print0 | sort -z | xargs -0 sha256sum
  } 2>/dev/null | sha256sum | awk '{print $1}'
}
if [ -f "$WORK/.rootfs-done" ]; then
  CURRENT_FINGERPRINT="$(inputs_fingerprint)"
  CACHED_FINGERPRINT="$(cat "$WORK/.inputs-fingerprint" 2>/dev/null || echo none)"
  if [ "$CURRENT_FINGERPRINT" != "$CACHED_FINGERPRINT" ]; then
    # 1.0.2 stage5 (04 §6): stale cache stops by default; only an
    # explicit MOYEOS_ALLOW_STALE=1 warns and reuses it.
    if [ "${MOYEOS_ALLOW_STALE:-0}" = 1 ]; then
      log "WARNING: cached rootfs in $WORK was built from different inputs; reusing as-is (MOYEOS_ALLOW_STALE=1)"
    else
      die "stale rootfs cache in $WORK (inputs changed since it was built); rerun with MOYEOS_CLEAN=1 for a from-scratch rootfs, or MOYEOS_ALLOW_STALE=1 to reuse it knowingly"
    fi
  fi
fi

# ---------- rootfs ----------
if [ ! -f "$WORK/.rootfs-done" ]; then
  if [ ! -f "$WORK/.debootstrap-done" ]; then
    log "debootstrap trixie from $MIRROR"
    mkdir -p "$ROOTFS"
    KEYRING_ARGS=()
    [ -f /usr/share/keyrings/debian-archive-keyring.gpg ] && \
      KEYRING_ARGS=(--keyring=/usr/share/keyrings/debian-archive-keyring.gpg)
    debootstrap --arch=amd64 "${KEYRING_ARGS[@]}" trixie "$ROOTFS" "$MIRROR"
    touch "$WORK/.debootstrap-done"
  fi

  log "configuring rootfs"
  cat > "$ROOTFS/etc/apt/sources.list" <<EOF
deb $MIRROR trixie main contrib non-free non-free-firmware
deb $MIRROR trixie-updates main contrib non-free non-free-firmware
deb $SECURITY_MIRROR trixie-security main contrib non-free non-free-firmware
EOF
  # CN install path: shipped sources.list must stay on the USTC
  # mirror (store apt installs rely on it; netd falls back to
  # TUNA/Aliyun/official at runtime if USTC is unreachable).
  grep -q '^deb https://mirrors.ustc.edu.cn/debian trixie ' "$ROOTFS/etc/apt/sources.list" \
    || die "sources.list lost USTC mirror"
  grep -q '^deb https://mirrors.ustc.edu.cn/debian-security trixie-security ' "$ROOTFS/etc/apt/sources.list" \
    || die "sources.list lost USTC security mirror"
  echo "moyeos" > "$ROOTFS/etc/hostname"
  cat > "$ROOTFS/etc/hosts" <<'EOF'
127.0.0.1 localhost
127.0.1.1 moyeos
::1 localhost ip6-localhost ip6-loopback
ff02::1 ip6-allnodes
ff02::2 ip6-allrouters
EOF
  printf 'LANG=zh_CN.UTF-8\n' > "$ROOTFS/etc/default/locale"
  ln -sf /usr/share/zoneinfo/Asia/Shanghai "$ROOTFS/etc/localtime"
  echo "Asia/Shanghai" > "$ROOTFS/etc/timezone"
  # RTC 按 UTC 解读（飞牛等宿主若把本地时间塞进 RTC，靠 NTP 校正；
  # 2026-12-12 真测日志快约 6 小时即此因，时区本身已是上海）。
  printf '0.0 0 0.0\n0\nUTC\n' > "$ROOTFS/etc/adjtime"
  mkdir -p "$ROOTFS/etc/systemd/timesyncd.conf.d"
  printf '[Time]\nNTP=ntp.aliyun.com cn.pool.ntp.org\nFallbackNTP=pool.ntp.org\n' \
    > "$ROOTFS/etc/systemd/timesyncd.conf.d/moyeos.conf"
  printf '#!/bin/sh\nexit 101\n' > "$ROOTFS/usr/sbin/policy-rc.d"
  chmod 755 "$ROOTFS/usr/sbin/policy-rc.d"
  # Trim docs/man/other locales during build to save space (removed at end).
  mkdir -p "$ROOTFS/etc/dpkg/dpkg.cfg.d"
  cat > "$ROOTFS/etc/dpkg/dpkg.cfg.d/01-moyeos-trim" <<'EOF'
path-exclude=/usr/share/doc/*
path-include=/usr/share/doc/*/copyright
path-exclude=/usr/share/man/*
path-exclude=/usr/share/info/*
path-exclude=/usr/share/locale/*
path-include=/usr/share/locale/zh_CN/*
path-include=/usr/share/locale/en/*
path-include=/usr/share/locale/locale.alias
EOF
  # Chroot apt cannot answer the sandbox proxy's 407 auth challenge, so
  # relay through a local unauthenticated proxy that injects credentials
  # from the environment (credentials never written to disk).
  : > "$ROOTFS/etc/apt/apt.conf.d/99build-proxy"
  RELAY_PID=""
  if [ -n "${http_proxy:-}" ]; then
    cat > "$WORK/proxy-relay.py" <<'PYEOF'
import base64, os, socket, threading
from urllib.parse import urlparse
up = urlparse(os.environ["http_proxy"])
AUTH = base64.b64encode(f"{up.username}:{up.password}".encode()).decode()
def pipe(a, b):
    try:
        while True:
            d = a.recv(65536)
            if not d: break
            b.sendall(d)
    except OSError: pass
    for s in (a, b):
        try: s.shutdown(socket.SHUT_RDWR)
        except OSError: pass
def handle(c):
    try:
        buf = b""
        while b"\r\n\r\n" not in buf:
            d = c.recv(65536)
            if not d: return
            buf += d
        head, rest = buf.split(b"\r\n\r\n", 1)
        lines = [l for l in head.split(b"\r\n")
                 if not l.lower().startswith(b"proxy-authorization:")]
        lines.append(f"Proxy-Authorization: Basic {AUTH}".encode())
        u = socket.create_connection((up.hostname, up.port or 3128), timeout=30)
        u.sendall(b"\r\n".join(lines) + b"\r\n\r\n" + rest)
        threading.Thread(target=pipe, args=(c, u), daemon=True).start()
        pipe(u, c)
    except OSError: pass
    finally:
        try: c.close()
        except OSError: pass
srv = socket.socket(); srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("127.0.0.1", 18080)); srv.listen(128)
while True:
    c, _ = srv.accept()
    threading.Thread(target=handle, args=(c,), daemon=True).start()
PYEOF
    python3 "$WORK/proxy-relay.py" &
    RELAY_PID=$!
    sleep 1
    printf 'Acquire::http::Proxy "http://127.0.0.1:18080";\nAcquire::https::Proxy "http://127.0.0.1:18080";\n' \
      > "$ROOTFS/etc/apt/apt.conf.d/99build-proxy"
    unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY
  fi
  cp /etc/resolv.conf "$ROOTFS/etc/resolv.conf" 2>/dev/null || true

  # Sandbox restrictions: sysfs mount and /dev bind are denied; bind /sys
  # and individual device files instead (verified working).
  mount -t proc proc "$ROOTFS/proc"
  mount --bind /sys "$ROOTFS/sys"
  for d in null zero full random urandom tty; do
    touch "$ROOTFS/dev/$d"
    mount --bind "/dev/$d" "$ROOTFS/dev/$d"
  done
  mount -t devpts devpts "$ROOTFS/dev/pts"
  cleanup_mounts() {
    umount "$ROOTFS/dev/pts" 2>/dev/null || true
    for d in null zero full random urandom tty; do
      umount "$ROOTFS/dev/$d" 2>/dev/null || true
    done
    umount "$ROOTFS/sys" 2>/dev/null || true
    umount "$ROOTFS/proc" 2>/dev/null || true
    [ -n "${RELAY_PID:-}" ] && kill "$RELAY_PID" 2>/dev/null || true
  }
  trap cleanup_mounts EXIT
  export DEBIAN_FRONTEND=noninteractive

  log "apt-get update (chroot)"
  chroot "$ROOTFS" apt-get update -qq

  chroot "$ROOTFS" bash -c '
    echo "locales locales/default_environment_locale select zh_CN.UTF-8" | debconf-set-selections
    echo "locales locales/locales_to_be_generated multiselect zh_CN.UTF-8 UTF-8, en_US.UTF-8 UTF-8" | debconf-set-selections
    echo "keyboard-configuration keyboard-configuration/xkb-keymap select us" | debconf-set-selections
    echo "grub-pc grub-pc/install_devices multiselect" | debconf-set-selections
    echo "grub-pc grub-pc/install_devices_empty boolean true" | debconf-set-selections
    echo "lightdm shared/default-x-display-manager select lightdm" | debconf-set-selections
    echo "tzdata tzdata/Areas select Asia" | debconf-set-selections
    echo "tzdata tzdata/Zones/Asia select Shanghai" | debconf-set-selections
  '

  apt_stage() {
    log "apt install: $1"
    shift
    # Proxy resets connections under load; apt caches debs so retries resume.
    local attempt
    for attempt in 1 2 3 4 5 6; do
      if chroot "$ROOTFS" apt-get install -y -qq $APT_EXTRA \
          -o Acquire::Retries=5 -o Acquire::http::Pipeline-Depth=0 \
          -o Acquire::https::Pipeline-Depth=0 "$@"; then
        break
      fi
      [ "$attempt" = 6 ] && die "apt stage failed after retries: $*"
      log "apt stage retry $attempt"
      sleep 5
      chroot "$ROOTFS" apt-get update -qq || true
    done
    chroot "$ROOTFS" apt-get clean
    df -h / | tail -1
    du -sh --exclude=proc --exclude=sys --exclude=dev "$ROOTFS" || true
  }
  # Preseed equivalents: tasksel standard/desktop/xfce-desktop/ssh-server
  # + pkgsel/include list. Staged to bound apt cache size.
  # Package list single source: image/packages.txt (04 §6).
  # shellcheck disable=SC2046
  APT_EXTRA=""
  apt_stage "kernel+grub+base" $(sed -n '/^# stage: kernel/,/^# stage: xfce/p' "$BASE/image/packages.txt" | grep -v '^#')
  # 桌面/应用阶段不装 Recommends：task 全家桶的办公/媒体/打印/
  # 蓝牙等无关件就是从 Recommends 进来的（1494 包实测）。
  APT_EXTRA="--no-install-recommends"
  # shellcheck disable=SC2046
  apt_stage "xfce desktop" $(sed -n '/^# stage: xfce/,/^# stage: apps/p' "$BASE/image/packages.txt" | grep -v '^#')
  # shellcheck disable=SC2046
  apt_stage "apps" $(sed -n '/^# stage: apps/,$p' "$BASE/image/packages.txt" | grep -v '^#')

  log "locale + user + services"
  chroot "$ROOTFS" bash -c '
    set -e
    sed -i "s/^# *zh_CN.UTF-8 UTF-8/zh_CN.UTF-8 UTF-8/; s/^# *en_US.UTF-8 UTF-8/en_US.UTF-8 UTF-8/" /etc/locale.gen
    locale-gen zh_CN.UTF-8 en_US.UTF-8
    update-locale LANG=zh_CN.UTF-8
    id moye >/dev/null 2>&1 || useradd -m -s /bin/bash moye
    # Phase 1: no public default password. moye password stays locked
    # until first-boot setup in MoyeOS Center (via netd complete_setup).
    getent group moyeos >/dev/null || groupadd --system moyeos
    getent group docker >/dev/null || groupadd --system docker
    # moyeos+docker 组在首次登录前授予，避免 setup 后桌面会话组不生效
    # 导致 Manager 报 socket 权限不足（用户实测）。
    usermod -aG sudo,ssl-cert,moyeos,docker moye
    passwd -l moye
    passwd -l root
    id moyeos-panel >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin -g moyeos moyeos-panel
    usermod -aG moyeos moyeos-panel
    systemctl enable NetworkManager lightdm systemd-timesyncd || true
    # Docker 只 socket 激活：空闲不跑 dockerd+containerd
    # （实测 cgroup 167MB），首次用 Docker 时自动拉起。
    systemctl disable docker.service containerd.service || true
    systemctl enable docker.socket || true
    # 路由/NAS 无关服务直接 mask（打印/mDNS/调制解调器/色彩/
    # 蓝牙/包管理守护/地理/固件更新），防 dbus 激活拉起。
    systemctl mask cups.service cups-browsed.service cups.socket \
      avahi-daemon.service avahi-daemon.socket ModemManager.service \
      colord.service rtkit-daemon.service bluetooth.service \
      packagekit.service geoclue.service fwupd.service || true
    systemctl disable ssh xrdp xrdp-sesman || true
    # ssh.service 的 Alias=sshd.service 符号链接残留会使 is-enabled 仍报
    # enabled（实测）；删别名与 wants 链接，Center 开启时 systemctl enable 重建。
    rm -f /etc/systemd/system/sshd.service \
          /etc/systemd/system/multi-user.target.wants/ssh.service \
          /etc/systemd/system/sockets.target.wants/ssh.socket
    systemctl set-default graphical.target
  '

  # CN install path: Docker registry mirrors baked in (only if the
  # package/user left no daemon.json; netd store pull re-ensures
  # this at runtime for upgraded images). Keep in sync with
  # dockerRegistryMirrors in netd/store_mirrors.go.
  if [ ! -f "$ROOTFS/etc/docker/daemon.json" ]; then
    mkdir -p "$ROOTFS/etc/docker"
    cat > "$ROOTFS/etc/docker/daemon.json" <<'EOF'
{
  "registry-mirrors": [
    "https://docker.m.daocloud.io",
    "https://dockerproxy.net",
    "https://docker.1ms.run"
  ]
}
EOF
    chmod 644 "$ROOTFS/etc/docker/daemon.json"
  fi

  log "installing MoyeOS panel + first-boot units"
  install -m 0755 "$PANEL" "$ROOTFS/usr/local/bin/moyeos-panel"
  install -m 0644 "$SERVICE" "$ROOTFS/etc/systemd/system/moyeos-panel.service"
  install -m 0755 "$NETD" "$ROOTFS/usr/local/sbin/moyeos-netd"
  install -m 0755 "$CENTER" "$ROOTFS/usr/local/bin/moyeos-center"
  install -m 0755 "$CENTER" "$ROOTFS/usr/local/bin/moyeos-store"
  install -Dm 0644 "$BASE/center/src-tauri/icons/icon.png" "$ROOTFS/usr/share/icons/hicolor/512x512/apps/moyeos-center.png"
  chroot "$ROOTFS" systemctl disable dnsmasq || true
  install -m 0644 "$NETD_SERVICE" "$ROOTFS/etc/systemd/system/moyeos-netd.service"
  install -m 0644 "$BASE/deploy/moyeos-dnsmasq.service" "$ROOTFS/etc/systemd/system/moyeos-dnsmasq.service"
  install -m 0644 "$BASE/deploy/moyeos-nftables.service" "$ROOTFS/etc/systemd/system/moyeos-nftables.service"
  # 桌面启动器预信任：autostart 在 moye 会话内写 gio metadata::trusted，
  # 增量镜像/预装入口无构建期 metadata 时靠它兜底（幂等）。
  install -m 0755 "$BASE/deploy/moyeos-trust-launchers" "$ROOTFS/usr/local/bin/moyeos-trust-launchers"
  install -Dm 0644 "$BASE/deploy/moyeos-trust-launchers.desktop" "$ROOTFS/etc/xdg/autostart/moyeos-trust-launchers.desktop"
  install -Dm 0755 "$BASE/deploy/xrdp-startwm.sh" "$ROOTFS/etc/xrdp/startwm.sh"
  # Phase 2 应用框架：bundle 目录 + Center 预装注册表
  mkdir -p "$ROOTFS/usr/share/moyeos/bundles/moyeos-hello" "$ROOTFS/usr/share/moyeos/bundles/moyeos-center" \
    "$ROOTFS/var/lib/moyeos/apps" "$ROOTFS/etc/moyeos/apps/moyeos-center" \
    "$ROOTFS/var/lib/moyeos/apps/moyeos-center" "$ROOTFS/var/log/moyeos/apps/moyeos-center"
  install -m 0644 "$BASE/apps/moyeos-hello/manifest.json" "$ROOTFS/usr/share/moyeos/bundles/moyeos-hello/"
  install -m 0755 "$BASE/apps/moyeos-hello/moyeos-hello" "$ROOTFS/usr/share/moyeos/bundles/moyeos-hello/"
  install -m 0644 "$BASE/apps/moyeos-hello/icon.png" "$ROOTFS/usr/share/moyeos/bundles/moyeos-hello/"
  install -m 0644 "$BASE/apps/moyeos-center/manifest.json" "$ROOTFS/usr/share/moyeos/bundles/moyeos-center/"
  install -m 0644 "$BASE/apps/moyeos-center/icon.png" "$ROOTFS/usr/share/moyeos/bundles/moyeos-center/"
  # Phase 5 Manager bundles + cores (cores fetched by builder into ../cores)
  for a in moyeos-mihomo-manager moyeos-docker-manager moyeos-adguard-manager moyeos-wireguard-manager; do
    mkdir -p "$ROOTFS/usr/share/moyeos/bundles/$a"
    install -m 0644 "$BASE/apps/$a/manifest.json" "$ROOTFS/usr/share/moyeos/bundles/$a/"
    install -m 0755 "$BASE/apps/$a/$a" "$ROOTFS/usr/share/moyeos/bundles/$a/"
    install -m 0644 "$BASE/apps/$a/icon.png" "$ROOTFS/usr/share/moyeos/bundles/$a/"
    install -Dm 0644 "$BASE/apps/$a/icon.png" "$ROOTFS/usr/share/icons/hicolor/512x512/apps/$a.png"
  done
  install -Dm 0644 "$BASE/apps/moyeos-hello/icon.png" "$ROOTFS/usr/share/icons/hicolor/512x512/apps/moyeos-hello.png"
  chroot "$ROOTFS" gtk-update-icon-cache -f /usr/share/icons/hicolor || true
  mkdir -p "$ROOTFS/etc/wireguard"; chmod 700 "$ROOTFS/etc/wireguard"
  # Cores were verified against the pins before the build started;
  # install unconditionally (a missing core already failed the build).
  install -m 0755 "$CORES_DIR/mihomo" "$ROOTFS/usr/local/bin/mihomo"
  install -m 0755 "$CORES_DIR/AdGuardHome" "$ROOTFS/usr/local/bin/AdGuardHome"
  cat > "$ROOTFS/var/lib/moyeos/apps/registry.json" <<'REGEOF'
{
  "apps": [
    {
      "manifest": {
        "id": "moyeos-center",
        "name": "MoyeOS Center",
        "version": "1.0.2",
        "description": "MoyeOS 本地网络管理中心（独立窗口，预装）",
        "icon": "icon.png",
        "exec": "moyeos-center",
        "permissions": ["desktop", "network-admin"],
        "dependencies": []
      },
      "program_path": "/usr/local/bin/moyeos-center",
      "installed_at": "image-build",
      "preinstalled": true
    }
  ]
}
REGEOF
  chmod 600 "$ROOTFS/var/lib/moyeos/apps/registry.json"
  mkdir -p "$ROOTFS/etc/moyeos" "$ROOTFS/var/lib/moyeos" "$ROOTFS/var/lib/moyeos-netd/backups" "$ROOTFS/etc/lightdm/lightdm.conf.d"
  cat > "$ROOTFS/etc/moyeos/netd.json" <<'JSONEOF'
{
  "version": 1,
  "interfaces": [],
  "dhcp": { "enabled": false, "lease_seconds": 86400 },
  "dns": { "upstreams": [] },
  "nat_enabled": true,
  "firewall_enabled": true
}
JSONEOF
  # First-boot only: desktop autologin so the user can reach MoyeOS Center
  # setup without any password. netd complete_setup removes this file.
  cat > "$ROOTFS/etc/lightdm/lightdm.conf.d/50-moyeos-autologin.conf" <<'LDEOF'
[Seat:*]
autologin-user=moye
autologin-user-timeout=0
LDEOF
  # Greeter must preselect moye (stage5 VM proof): without
  # AccountsService the gtk greeter user list is empty and it falls
  # back to a blank manual-login username field -- the password then
  # gets typed into the username box (stage4 greeter failure root
  # cause; faillock empty, lightdm log username='<password>').
  # accountsservice is in packages.txt; this config pins the rest.
  cat > "$ROOTFS/etc/lightdm/lightdm.conf.d/50-moyeos-greeter.conf" <<'LDEOF'
[Seat:*]
greeter-hide-users=false
greeter-show-manual-login=false
allow-guest=false
LDEOF
  # Docker 接口所有权（docs/network-ownership.md）：首次 apply 前
  # NetworkManager 也不得接管 docker0/veth*/br-*；netd apply 时
  # 重生成同名文件并加入已分配 WAN/LAN。
  install -Dm 0644 "$BASE/deploy/10-moyeos-unmanaged.conf" \
    "$ROOTFS/etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf"
  # 目录权限逐个定（docs/security-audit.md 权限表，不一刀切 0755）。
  # 构建机 umask 可能把 mkdir -p 建成 0770，必须显式 chmod 对齐
  # unit 的 ConfigurationDirectoryMode/StateDirectoryMode，
  # 否则 systemd 报 mode differs 警告。
  chroot "$ROOTFS" bash -c '
    chown root:moyeos /etc/moyeos
    chmod 750 /etc/moyeos
    chown root:moyeos /etc/moyeos/apps
    chmod 710 /etc/moyeos/apps
    chown moye:moye /etc/moyeos/apps/moyeos-center
    chmod 750 /etc/moyeos/apps/moyeos-center
    chown root:moyeos /etc/moyeos/netd.json
    chmod 600 /etc/moyeos/netd.json
    chown moyeos-panel:moyeos /var/lib/moyeos
    chmod 710 /var/lib/moyeos
    chown root:moyeos /var/lib/moyeos/apps
    chmod 710 /var/lib/moyeos/apps
    chown moye:moye /var/lib/moyeos/apps/moyeos-center
    chmod 750 /var/lib/moyeos/apps/moyeos-center
    chown root:moyeos /var/lib/moyeos/apps/registry.json
    chmod 600 /var/lib/moyeos/apps/registry.json
    chown root:moyeos /var/lib/moyeos-netd /var/lib/moyeos-netd/backups
    chmod 700 /var/lib/moyeos-netd /var/lib/moyeos-netd/backups
    chown root:moyeos /var/log/moyeos
    chmod 750 /var/log/moyeos
    chown root:moyeos /var/log/moyeos/apps
    chmod 710 /var/log/moyeos/apps
    chown moye:moye /var/log/moyeos/apps/moyeos-center
    chmod 750 /var/log/moyeos/apps/moyeos-center
  '
  mkdir -p "$ROOTFS/etc/skel/Desktop" "$ROOTFS/etc/profile.d" "$ROOTFS/home/moye/Desktop"
  cat > "$ROOTFS/etc/skel/Desktop/moyeos-panel.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=Center
Comment=MoyeOS 本地网络管理中心（独立窗口）
Exec=/usr/local/bin/moyeos-center
Icon=/usr/share/icons/hicolor/512x512/apps/moyeos-center.png
Terminal=false
Categories=Network;
EOF
  chmod 0755 "$ROOTFS/etc/skel/Desktop/moyeos-panel.desktop"
  printf 'xfce4-session\n' > "$ROOTFS/etc/skel/.xsession"
  cat > "$ROOTFS/etc/profile.d/moyeos-fcitx5.sh" <<'EOF'
export GTK_IM_MODULE=fcitx
export QT_IM_MODULE=fcitx
export XMODIFIERS=@im=fcitx
EOF
  cp "$ROOTFS/etc/skel/Desktop/moyeos-panel.desktop" "$ROOTFS/home/moye/Desktop/"
  chmod 0755 "$ROOTFS/home/moye/Desktop/moyeos-panel.desktop"
  chroot "$ROOTFS" runuser -u moye -- dbus-run-session -- gio set /home/moye/Desktop/moyeos-panel.desktop metadata::trusted true || true
  sed 's/^Name=Center$/Name=MoyeOS Center/' "$ROOTFS/etc/skel/Desktop/moyeos-panel.desktop" > "$ROOTFS/usr/share/applications/moyeos-center.desktop"
  chmod 0644 "$ROOTFS/usr/share/applications/moyeos-center.desktop"
  cp "$ROOTFS/etc/skel/.xsession" "$ROOTFS/home/moye/.xsession"; chmod 0755 "$ROOTFS/etc/skel/.xsession" "$ROOTFS/home/moye/.xsession"
  # 1.0.2 深蓝桌面：原生双 xfce4-panel + 状态组件 + 自生成资产，
  # 与测试镜像 guest 注入共用同一安装脚本（desktop/install-desktop.py）。
  python3 "$BASE/desktop/install-desktop.py" "$ROOTFS" --src "$BASE/desktop"
  chroot "$ROOTFS" gtk-update-icon-cache -f /usr/share/icons/hicolor || true
  # 桌面启动器构建期预信任（全部编号入口，不只旧 moyeos-panel——
  # 它已被 install-desktop 去重删掉，旧代码只信任它等于没信任，
  # 首登双击应用商店弹「未信任的程序启动器」就是这个原因）：
  # chmod +x + 以 moye 身份在 dbus 会话里写 gio metadata::trusted，
  # metadata 落 ~/.local/share/gvfs-metadata 随镜像/ISO root.tar.gz
  # 一起交付，首登即已信任、不等 autostart。写后回读校验，
  # 任一没写上直接构建失败，不静默出坏镜像。
  chroot "$ROOTFS" chown -R moye:moye /home/moye
  # rootfs 目录本身构建期是 0770 root:root,moye 进不了 chroot 后的
  # /usr/bin,runuser 执行 dbus-run-session 直接 Permission denied
  # (旧 moyeos-panel 预信任 || true 静默吞掉,一直没生效)。
  # 镜像根目录本就该 0755。
  chmod 0755 "$ROOTFS"
  for f in "$ROOTFS"/home/moye/Desktop/moyeos*.desktop; do
    [ -f "$f" ] || continue
    chmod 0755 "$f"
    chroot "$ROOTFS" runuser -u moye -- dbus-run-session -- \
      gio set "/home/moye/Desktop/$(basename "$f")" metadata::trusted true
    chroot "$ROOTFS" runuser -u moye -- dbus-run-session -- \
      gio info -a metadata::trusted "/home/moye/Desktop/$(basename "$f")" \
      | grep -q 'metadata::trusted: true' \
      || die "desktop launcher not trusted after gio set: $f"
    log "trusted desktop launcher: $(basename "$f")"
  done
  chroot "$ROOTFS" chown -R moye:moye /home/moye

  cat > "$ROOTFS/usr/local/sbin/moyeos-grow-root" <<'EOF'
#!/bin/sh
set -u
rootdev=$(findmnt -no SOURCE / 2>/dev/null) || exit 0
[ -n "$rootdev" ] || exit 0
partnum=$(lsblk -no PARTN "$rootdev" 2>/dev/null | tr -d ' ')
disk=$(lsblk -no PKNAME "$rootdev" 2>/dev/null | tr -d ' ')
[ -n "$partnum" ] && [ -n "$disk" ] || exit 0
growpart "/dev/$disk" "$partnum" >/dev/null 2>&1 || true
resize2fs "$rootdev" >/dev/null 2>&1 || true
exit 0
EOF
  chmod 755 "$ROOTFS/usr/local/sbin/moyeos-grow-root"
  cat > "$ROOTFS/etc/systemd/system/moyeos-grow-root.service" <<'EOF'
[Unit]
Description=MoyeOS grow root partition to fill disk
After=local-fs.target
Before=docker.service

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/moyeos-grow-root
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
EOF
  cat > "$ROOTFS/etc/systemd/system/moyeos-ssh-hostkeys.service" <<'EOF'
[Unit]
Description=MoyeOS generate SSH host keys if missing
Before=ssh.service
ConditionPathExists=!/etc/ssh/ssh_host_ed25519_key

[Service]
Type=oneshot
ExecStart=/usr/bin/ssh-keygen -A
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
EOF
  # 日志上限 + zram（2GB 机器内存压力兜底，50% 压缩交换）
  mkdir -p "$ROOTFS/etc/systemd/journald.conf.d"
  printf '[Journal]\nSystemMaxUse=50M\nRuntimeMaxUse=30M\n' \
    > "$ROOTFS/etc/systemd/journald.conf.d/moyeos.conf"
  cat > "$ROOTFS/etc/systemd/system/moyeos-zram.service" <<'EOF'
[Unit]
Description=MoyeOS zram compressed swap (50% RAM)
Before=local-fs.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'modprobe zram num_devices=1 2>/dev/null; echo zstd > /sys/block/zram0/comp_algorithm 2>/dev/null; awk "/MemTotal/{printf \"%d\", $2*512}" /proc/meminfo > /sys/block/zram0/disksize && mkswap /dev/zram0 >/dev/null && swapon -p 100 /dev/zram0'
ExecStop=/bin/sh -c 'swapoff /dev/zram0 2>/dev/null; echo 1 > /sys/block/zram0/reset 2>/dev/null; true'

[Install]
WantedBy=multi-user.target
EOF
  chroot "$ROOTFS" systemctl enable moyeos-netd moyeos-panel moyeos-grow-root moyeos-ssh-hostkeys moyeos-zram systemd-networkd moyeos-dnsmasq moyeos-nftables

  sed -i "s/^PRETTY_NAME=.*/PRETTY_NAME=\"MoyeOS $VERSION (based on Debian 13)\"/" "$ROOTFS/etc/os-release"
  cat > "$ROOTFS/etc/default/grub" <<'EOF'
GRUB_DEFAULT=0
GRUB_TIMEOUT=3
GRUB_DISTRIBUTOR="MoyeOS"
GRUB_CMDLINE_LINUX_DEFAULT="quiet"
GRUB_CMDLINE_LINUX="console=tty0 console=ttyS0,115200"
GRUB_DISABLE_OS_PROBER=true
EOF
  printf 'auto lo\niface lo inet loopback\n' > "$ROOTFS/etc/network/interfaces"

  log "cleaning rootfs"
  chroot "$ROOTFS" bash -c '
    apt-get clean
    rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*.deb
    rm -f /etc/ssh/ssh_host_*_key /etc/ssh/ssh_host_*_key.pub
    : > /etc/machine-id
    rm -f /var/lib/dbus/machine-id
    ln -sf /etc/machine-id /var/lib/dbus/machine-id
    find /var/log -type f -exec truncate -s 0 {} +
    rm -rf /tmp/* /var/tmp/* /root/.bash_history /home/moye/.bash_history
    rm -f /etc/apt/apt.conf.d/99build-proxy /usr/sbin/policy-rc.d
    rm -f /etc/dpkg/dpkg.cfg.d/01-moyeos-trim
  '
  rm -f "$ROOTFS/etc/resolv.conf"
  ln -sf /run/NetworkManager/resolv.conf "$ROOTFS/etc/resolv.conf"
  cleanup_mounts
  trap - EXIT
  rm -f "$ROOTFS"/dev/null "$ROOTFS"/dev/zero "$ROOTFS"/dev/full \
        "$ROOTFS"/dev/random "$ROOTFS"/dev/urandom "$ROOTFS"/dev/tty
  # Build provenance inside the image (04 §6): version, source rev,
  # input fingerprint + per-binary hashes, clean vs cached rootfs.
  mkdir -p "$ROOTFS/usr/share/moyeos"
  MOYEOS_VERSION="$VERSION" MOYEOS_FINGERPRINT="$(inputs_fingerprint)" \
  MOYEOS_CLEAN_BUILD="${MOYEOS_CLEAN:-0}" \
  python3 - "$ROOTFS/usr/share/moyeos/build-info.json" "$PANEL" "$NETD" "$CENTER" <<'PYEOF'
import hashlib, json, os, subprocess, sys, time
def sha(p):
    return hashlib.sha256(open(p, "rb").read()).hexdigest()
try:
    rev = subprocess.run(["git", "-C", os.path.dirname(sys.argv[2]) + "/..",
                          "rev-parse", "HEAD"], capture_output=True,
                         text=True).stdout.strip()
except Exception:
    rev = ""
info = {
    "version": os.environ["MOYEOS_VERSION"],
    "built_at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
    "source_rev": rev,
    "inputs_fingerprint": os.environ["MOYEOS_FINGERPRINT"],
    "clean_rootfs": os.environ.get("MOYEOS_CLEAN_BUILD") == "1",
    "panel_sha256": sha(sys.argv[2]),
    "netd_sha256": sha(sys.argv[3]),
    "center_sha256": sha(sys.argv[4]),
}
open(sys.argv[1], "w").write(json.dumps(info, indent=2) + "\n")
PYEOF
  chmod 644 "$ROOTFS/usr/share/moyeos/build-info.json"
  inputs_fingerprint > "$WORK/.inputs-fingerprint"
  touch "$WORK/.rootfs-done"
fi

# A cached rootfs (.rootfs-done from an older build) must still contain
# the pinned cores; if it does not, fail instead of shipping an image
# without them.
"$BASE/image/fetch-cores.sh" --verify "$ROOTFS/usr/local/bin" \
  || die "rootfs at $ROOTFS lacks the pinned cores (stale cache?); rerun with MOYEOS_CLEAN=1"

# xorgxrdp 是 xrdp 的 Recommends,--no-install-recommends 瘦身时曾被
# 丢掉:RDP 登录后没有 Xorg 后端、X server 起不来、会话秒退(真测)。
# packages.txt 已显式列出;这里再断言 rootfs 真有它,漏包直接构建
# 失败,不静默出坏镜像(与上面 cores 断言同一风格,缓存 rootfs 也查)。
if [ ! -f "$ROOTFS/etc/X11/xrdp/xorg.conf" ] \
   && ! grep -q '^Package: xorgxrdp$' "$ROOTFS/var/lib/dpkg/status" 2>/dev/null; then
  die "rootfs at $ROOTFS lacks xorgxrdp (/etc/X11/xrdp/xorg.conf missing, dpkg has no xorgxrdp); RDP session would die on login -- check image/packages.txt, rerun with MOYEOS_CLEAN=1"
fi
log "xorgxrdp present in rootfs (RDP Xorg backend)"

# docker-cli 同样是 docker.io 的 Recommends,瘦身时曾被丢掉:
# dockerd 在、/usr/bin/docker 不在,商店 Docker 类安装直接失败
# (VM 实测 exec: "docker": executable file not found in $PATH)。
[ -x "$ROOTFS/usr/bin/docker" ] \
  || die "rootfs at $ROOTFS lacks /usr/bin/docker (docker-cli dropped by --no-install-recommends?); check image/packages.txt, rerun with MOYEOS_CLEAN=1"
log "docker CLI present in rootfs"

# ---------- disk image ----------
ROOT_UUID=$(cat /proc/sys/kernel/random/uuid)
ESP_UUID=$(printf '%04X-%04X' $((RANDOM)) $((RANDOM)))
echo "$ROOT_UUID" > "$WORK/root-uuid.txt"

log "writing fstab + grub.cfg (root UUID $ROOT_UUID)"
cat > "$ROOTFS/etc/fstab" <<EOF
UUID=$ROOT_UUID / ext4 defaults,noatime,errors=remount-ro 0 1
UUID=$ESP_UUID /boot/efi vfat umask=0077 0 1
EOF
mkdir -p "$ROOTFS/boot/grub/i386-pc" "$ROOTFS/boot/efi"
cp "$ROOTFS"/usr/lib/grub/i386-pc/*.mod "$ROOTFS/boot/grub/i386-pc/"
cp "$ROOTFS"/usr/lib/grub/i386-pc/*.lst "$ROOTFS/boot/grub/i386-pc/" 2>/dev/null || true
cat > "$ROOTFS/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
insmod part_gpt
insmod ext2
search --no-floppy --fs-uuid --set=root $ROOT_UUID
menuentry "MoyeOS $VERSION" {
    linux /vmlinuz root=UUID=$ROOT_UUID ro quiet console=tty0 console=ttyS0,115200
    initrd /initrd.img
}
menuentry "MoyeOS $VERSION (recovery)" {
    linux /vmlinuz root=UUID=$ROOT_UUID ro single console=tty0 console=ttyS0,115200
    initrd /initrd.img
}
EOF

# Sandbox umask makes heredoc files 640; system config must be world-readable.
chmod 644 "$ROOTFS"/etc/systemd/system/moyeos-*.service \
  "$ROOTFS"/etc/fstab "$ROOTFS"/boot/grub/grub.cfg \
  "$ROOTFS"/etc/apt/sources.list "$ROOTFS"/etc/hosts "$ROOTFS"/etc/hostname \
  "$ROOTFS"/etc/default/locale "$ROOTFS"/etc/timezone \
  "$ROOTFS"/etc/network/interfaces "$ROOTFS"/etc/profile.d/moyeos-fcitx5.sh \
  "$ROOTFS"/etc/skel/.xsession "$ROOTFS"/home/moye/.xsession 2>/dev/null || true

# ISO payload: rootfs tarball. The installer extracts this onto the
# d-i-mounted /target instead of dd'ing a partition image: d-i holds
# open files on the base system, so unmounting and overwriting the
# partition corrupts the new fs (detached superblock writeback) and
# remounting the same device then fails EBUSY.
log "creating rootfs tarball for ISO (disk-build/root.tar.gz)"
tar --numeric-owner --xattrs --acls --selinux -czf "$BASE/disk-build/root.tar.gz.tmp" \
  -C "$ROOTFS" --exclude=./proc --exclude=./sys --exclude=./dev \
  --exclude=./run --exclude='./tmp/*' --exclude='./boot/efi/*' .
mv "$BASE/disk-build/root.tar.gz.tmp" "$BASE/disk-build/root.tar.gz"

log "creating root partition image (mkfs.ext4 -d)"
ROOTIMG="$BASE/disk-build/root.img"
rm -f "$ROOTIMG"; truncate -s $((ROOT_SIZE * 512)) "$ROOTIMG"
mkfs.ext4 -q -U "$ROOT_UUID" -L moyeos-root -d "$ROOTFS" "$ROOTIMG"

log "creating ESP image (UEFI removable GRUB)"
ESPIMG="$BASE/disk-build/esp.img"
rm -f "$ESPIMG"; truncate -s $((ESP_SIZE * 512)) "$ESPIMG"
mkfs.vfat -F 32 -i "${ESP_UUID//-/}" -n EFI "$ESPIMG" >/dev/null
# Early config: locate root by UUID, then load the real grub.cfg from it.
cat > "$WORK/early.cfg" <<EOF
search --no-floppy --fs-uuid --set=root $ROOT_UUID
set prefix=(\$root)/boot/grub
configfile \$prefix/grub.cfg
EOF
# Prefer signed shim+grub when available (Secure Boot), else standalone.
SHIM=$(ls "$ROOTFS"/usr/lib/shim/shimx64.efi.signed "$ROOTFS"/usr/lib/shim/shimx64.efi 2>/dev/null | head -1 || true)
SIGNED_GRUB=$(ls "$ROOTFS"/usr/lib/grub/x86_64-efi-signed/grubx64.efi.signed 2>/dev/null | head -1 || true)
mmd -i "$ESPIMG" ::/EFI ::/EFI/BOOT ::/EFI/debian
if [ -n "$SHIM" ] && [ -n "$SIGNED_GRUB" ]; then
  log "ESP: signed shim + grub"
  mcopy -i "$ESPIMG" "$SHIM" ::/EFI/BOOT/BOOTX64.EFI
  mcopy -i "$ESPIMG" "$SIGNED_GRUB" ::/EFI/BOOT/grubx64.efi
  MM=$(ls "$ROOTFS"/usr/lib/shim/mmx64.efi 2>/dev/null | head -1 || true)
  [ -n "$MM" ] && mcopy -i "$ESPIMG" "$MM" ::/EFI/BOOT/mmx64.efi
  # Signed grub looks for grub.cfg next to itself / in EFI/debian.
  mcopy -i "$ESPIMG" "$WORK/early.cfg" ::/EFI/BOOT/grub.cfg
  mcopy -i "$ESPIMG" "$WORK/early.cfg" ::/EFI/debian/grub.cfg
else
  log "ESP: standalone grub (no Secure Boot)"
  chroot "$ROOTFS" grub-mkstandalone -O x86_64-efi \
    -o /tmp/BOOTX64.EFI --modules="part_gpt ext2 search search_fs_uuid normal configfile linux echo" \
    "boot/grub/grub.cfg=/tmp/early.cfg" 2>/dev/null || \
  grub-mkstandalone -O x86_64-efi -o "$WORK/BOOTX64.EFI" \
    --modules="part_gpt ext2 search search_fs_uuid normal configfile linux echo" \
    "boot/grub/grub.cfg=$WORK/early.cfg"
  [ -f "$WORK/BOOTX64.EFI" ] || cp "$ROOTFS/tmp/BOOTX64.EFI" "$WORK/BOOTX64.EFI"
  mcopy -i "$ESPIMG" "$WORK/BOOTX64.EFI" ::/EFI/BOOT/BOOTX64.EFI
fi

log "assembling GPT raw image + BIOS GRUB embedding"
rm -f "$RAW"; truncate -s $((DISK_SECTORS * 512)) "$RAW"
sfdisk -q "$RAW" <<EOF
label: gpt
unit: sectors
start=$BIOS_START, size=$BIOS_SIZE, type=21686148-6449-6E6F-744E-656564454649, name="BIOS boot"
start=$ESP_START, size=$ESP_SIZE, type=C12A7328-F81F-11D2-BA4B-00A0C93EC93B, name="EFI System"
start=$ROOT_START, size=$ROOT_SIZE, type=0FC63DAF-8483-4772-8E79-3D69D8477DE4, name="root"
EOF
# core.img with embedded early config (find root by UUID, not hd0 guess)
cp "$WORK/early.cfg" "$ROOTFS/tmp/early.cfg"
chroot "$ROOTFS" grub-mkimage -O i386-pc -o /tmp/core.img -c /tmp/early.cfg -p /boot/grub \
  biosdisk part_gpt ext2 search search_fs_uuid normal configfile linux echo \
  test ls cat boot serial terminal
cp "$ROOTFS/tmp/core.img" "$WORK/core.img"
cp "$ROOTFS/usr/lib/grub/i386-pc/boot.img" "$WORK/boot.img"

python3 - "$RAW" "$ESPIMG" "$ROOTIMG" "$WORK/boot.img" "$WORK/core.img" \
  "$BIOS_START" "$ESP_START" "$ROOT_START" <<'PYEOF'
import shutil, struct, sys
raw_p, esp_p, root_p, boot_p, core_p = sys.argv[1:6]
bios_start, esp_start, root_start = map(int, sys.argv[6:9])
with open(raw_p, "r+b") as raw:
    for img, start in ((esp_p, esp_start), (root_p, root_start)):
        with open(img, "rb") as f:
            raw.seek(start * 512)
            shutil.copyfileobj(f, raw, 4 * 1024 * 1024)
    core = open(core_p, "rb").read()
    core += b"\0" * ((-len(core)) % 512)
    sectors = len(core) // 512
    assert sectors <= 4096, "core.img larger than BIOS boot partition"
    core = bytearray(core)
    # diskboot blocklist: load core sectors after the first, to 0x820 segment
    struct.pack_into("<QHH", core, 500, bios_start + 1, sectors - 1, 0x0820)
    raw.seek(bios_start * 512); raw.write(core)
    raw.seek(440); ptable = raw.read(72)
    boot = bytearray(open(boot_p, "rb").read())
    struct.pack_into("<Q", boot, 92, bios_start)   # kernel_sector
    boot[440:512] = ptable                          # keep GPT protective MBR
    raw.seek(0); raw.write(boot)
print("[moyeos] raw assembly ok")
PYEOF

log "converting to compressed qcow2"
rm -f "$OUT"
qemu-img convert -c -O qcow2 "$RAW" "$OUT"
qemu-img check "$OUT"
qemu-img info "$OUT"
sha256sum "$OUT"
log "done: $OUT"
