#!/bin/sh
# MoyeOS late_command: replace the d-i base system on /target with the
# full MoyeOS root filesystem tarball shipped on the ISO, then install
# GRUB (BIOS + UEFI removable) and regenerate fstab/grub.cfg for the
# actual target UUIDs. Runs inside debian-installer (busybox sh).
#
# Failure policy: any failed integrity check, mount, fstab/UUID/grub.cfg
# check or GRUB install (BIOS, and UEFI when an ESP is present) aborts
# the install with a nonzero exit and an ERROR shown on the console.
# There is no "WARNING: grub failed, continue" path: an unbootable
# install must never report success.
set -ex
exec 3>&1
exec > /tmp/moyeos-install.log 2>&1
# d-i runs late_command with cwd inside /target; we delete /target
# contents below, so leave it before doing anything else.
cd /

SUCCESS=0
ERROR_SHOWN=0
log() { echo "[moyeos-install] $*"; echo "[moyeos-install] $*" >&3 2>/dev/null || true; }
show_error() {
  [ "$ERROR_SHOWN" = 1 ] && return 0
  ERROR_SHOWN=1
  echo "ERROR: MoyeOS installation FAILED: $*" >&3 2>/dev/null || true
  echo "ERROR: MoyeOS installation FAILED: $*" > /dev/console 2>/dev/null || true
  echo "ERROR: see /tmp/moyeos-install.log (installer shell: Alt+F2)" >&3 2>/dev/null || true
  echo "ERROR: see /tmp/moyeos-install.log (installer shell: Alt+F2)" > /dev/console 2>/dev/null || true
}
fail() {
  log "ERROR: $*"
  show_error "$*"
  exit 1
}
on_exit() {
  _rc=$?
  # Preserve the install log on the target whenever it is mounted
  # (base system before overwrite, MoyeOS rootfs after), so a failure
  # is diagnosable from the installed disk, not only the installer RAM.
  if awk '$2 == "/target" {found=1} END {exit !found}' /proc/mounts; then
    mkdir -p /target/var/log 2>/dev/null || true
    cp /tmp/moyeos-install.log /target/var/log/moyeos-install.log 2>/dev/null || true
  fi
  if [ "$_rc" -ne 0 ] && [ "$SUCCESS" -ne 1 ]; then
    log "ERROR: install aborted (exit $_rc)"
    show_error "install aborted (exit $_rc)"
  fi
  exit "$_rc"
}
trap on_exit EXIT

ROOTDEV=$(awk '$2 == "/target" {print $1; exit}' /proc/mounts)
ESPDEV=$(awk '$2 == "/target/boot/efi" {print $1; exit}' /proc/mounts || true)
# Fallback: resolve from the base system's fstab UUIDs
if [ -z "$ROOTDEV" ] && [ -f /target/etc/fstab ]; then
  _uuid=$(awk '$2 == "/" {print $1; exit}' /target/etc/fstab | sed 's/^UUID=//')
  [ -n "$_uuid" ] && ROOTDEV=$(blkid -U "$_uuid" || true)
  _euuid=$(awk '$2 == "/boot/efi" {print $1; exit}' /target/etc/fstab | sed 's/^UUID=//')
  [ -n "$_euuid" ] && ESPDEV=$(blkid -U "$_euuid" || true)
fi
[ -n "$ROOTDEV" ] || fail "/target root device not found"
[ -b "$ROOTDEV" ] || fail "root device is not a block device: $ROOTDEV"
log "root device: $ROOTDEV esp device: ${ESPDEV:-none}"

# Parent disk of the root partition (sda3->sda, nvme0n1p3->nvme0n1, vda3->vda)
DISK=$(echo "$ROOTDEV" | sed 's/p[0-9]*$//; s/[0-9]*$//')
if [ -z "$DISK" ] || [ ! -b "$DISK" ]; then
  fail "parent disk not found for $ROOTDEV (got: ${DISK:-empty})"
fi
log "disk: $DISK"

IMAGE=/cdrom/moyeos/root.tar.gz
MANIFEST=/cdrom/moyeos/root.tar.gz.sha256
[ -s "$IMAGE" ] || fail "root filesystem tarball missing or empty: $IMAGE"
[ -d /target ] || fail "/target not mounted by installer"

# d-i has no gzip/tar; borrow the base system's tools + loader/libs
# before deleting the base system contents.
GZIP=""
TAR=""
SHA256SUM=""
command -v gzip >/dev/null 2>&1 && GZIP=gzip
# d-i's tar is BusyBox: no --numeric-owner/--xattrs/--acls/--selinux.
# Only accept a GNU tar; otherwise borrow the base system's GNU tar.
if tar --version 2>/dev/null | grep -qi gnu; then TAR=tar; fi
command -v sha256sum >/dev/null 2>&1 && SHA256SUM=sha256sum
if [ -z "$GZIP" ] || [ -z "$TAR" ] || [ -z "$SHA256SUM" ]; then
  if [ -f /target/lib64/ld-linux-x86-64.so.2 ] && [ -f /target/lib/x86_64-linux-gnu/libc.so.6 ]; then
    cp /target/lib64/ld-linux-x86-64.so.2 /tmp/moyeos-ld.so || fail "cannot borrow dynamic loader from base system"
    cp /target/lib/x86_64-linux-gnu/libc.so.6 /tmp/ || fail "cannot borrow libc from base system"
    for _lib in libacl.so.1 libselinux.so.1 libpcre2-8.so.0; do
      cp "/target/lib/x86_64-linux-gnu/$_lib" /tmp/ 2>/dev/null || true
    done
    chmod +x /tmp/moyeos-ld.so
    if [ -z "$GZIP" ] && [ -f /target/usr/bin/gzip ]; then
      cp /target/usr/bin/gzip /tmp/moyeos-gzip || fail "cannot borrow gzip from base system"
      chmod +x /tmp/moyeos-gzip
      GZIP="/tmp/moyeos-ld.so --library-path /tmp /tmp/moyeos-gzip"
    fi
    if [ -z "$TAR" ] && [ -f /target/usr/bin/tar ]; then
      cp /target/usr/bin/tar /tmp/moyeos-tar || fail "cannot borrow tar from base system"
      chmod +x /tmp/moyeos-tar
      TAR="/tmp/moyeos-ld.so --library-path /tmp /tmp/moyeos-tar"
    fi
    if [ -z "$SHA256SUM" ] && [ -f /target/usr/bin/sha256sum ]; then
      cp /target/usr/bin/sha256sum /tmp/moyeos-sha256sum || fail "cannot borrow sha256sum from base system"
      chmod +x /tmp/moyeos-sha256sum
      SHA256SUM="/tmp/moyeos-ld.so --library-path /tmp /tmp/moyeos-sha256sum"
    fi
  fi
fi
[ -n "$GZIP" ] || fail "gzip unavailable (not in installer, not in base system); cannot unpack root filesystem"
[ -n "$TAR" ] || fail "tar unavailable (not in installer, not in base system); cannot unpack root filesystem"

# Integrity check BEFORE deleting the base system: a corrupt tarball
# must abort here. gzip -t verifies the full stream CRC; the SHA256
# manifest (written by build-iso-1.0.sh) pins the exact bytes.
log "verifying root filesystem tarball integrity"
$GZIP -t "$IMAGE" || fail "root filesystem tarball failed gzip integrity check: $IMAGE"
if [ -f "$MANIFEST" ]; then
  [ -n "$SHA256SUM" ] || fail "SHA256 manifest present but sha256sum unavailable; refusing to install unverified tarball"
  EXPECTED_SHA=$(awk 'NR == 1 {print $1; exit}' "$MANIFEST")
  case "$EXPECTED_SHA" in
    *[!0-9a-fA-F]*|"") fail "SHA256 manifest is malformed: $MANIFEST" ;;
  esac
  [ "${#EXPECTED_SHA}" -eq 64 ] || fail "SHA256 manifest is malformed (not 64 hex chars): $MANIFEST"
  ACTUAL_SHA=$($SHA256SUM "$IMAGE" | awk '{print $1}')
  [ "$ACTUAL_SHA" = "$EXPECTED_SHA" ] \
    || fail "root filesystem tarball SHA256 mismatch: got $ACTUAL_SHA, manifest $EXPECTED_SHA"
  log "root filesystem tarball SHA256 verified"
else
  log "WARNING: no SHA256 manifest on ISO ($MANIFEST); gzip integrity check only"
fi

# Extract onto the still-mounted /target. Do NOT unmount and dd a
# partition image: d-i holds open files on the base system, so the
# detached filesystem writes back dirty metadata over the new rootfs
# (superblock corruption, VM-verified) and remounting the same device
# then fails EBUSY. Deleting contents under the live mount is safe:
# open installer files become unlinked inodes on the same fs.
log "mounts under /target (cwd=$(pwd)):"
awk '$2 ~ "^/target(/|$)"' /proc/mounts || true
for _m in $(awk '$2 ~ "^/target/" {print $2}' /proc/mounts | sort -r); do
  log "unmounting submount $_m"
  umount "$_m" || fail "cannot unmount submount $_m"
done
log "deleting base system contents on /target"
for _d in /target/* /target/.[!.]*; do
  [ -e "$_d" ] || [ -L "$_d" ] || continue
  rm -rf "$_d" || fail "cannot delete base system path $_d"
done
log "extracting MoyeOS root filesystem (this takes a few minutes)"
$GZIP -dc "$IMAGE" | $TAR --numeric-owner --xattrs --acls --selinux -xpf - -C /target \
  || fail "extracting root filesystem tarball to /target failed"
# Empty mountpoint dirs excluded from the tarball
mkdir -p /target/proc /target/sys /target/dev /target/run /target/tmp /target/mnt
chmod 1777 /target/tmp
if [ -n "$ESPDEV" ]; then
  mkdir -p /target/boot/efi
  mount "$ESPDEV" /target/boot/efi || fail "cannot mount ESP $ESPDEV; UEFI boot would be missing"
else
  log "WARNING: no ESP detected; installing BIOS boot only"
fi

# Post-extract rootfs sanity: this must actually be a MoyeOS system with
# its key binaries, not a truncated or wrong image.
[ -f /target/etc/os-release ] || fail "installed rootfs has no /etc/os-release; image is corrupt or wrong"
grep -q "MoyeOS" /target/etc/os-release \
  || fail "installed rootfs /etc/os-release does not identify as MoyeOS; image is corrupt or wrong"
MISSING=""
for f in vmlinuz initrd.img \
         usr/local/bin/moyeos-panel usr/local/bin/moyeos-center \
         usr/local/bin/mihomo usr/local/bin/AdGuardHome \
         usr/local/sbin/moyeos-netd usr/sbin/grub-install bin/sh; do
  [ -e "/target/$f" ] || MISSING="$MISSING /$f"
done
for f in usr/local/bin/moyeos-panel usr/local/bin/moyeos-center \
         usr/local/bin/mihomo usr/local/bin/AdGuardHome \
         usr/local/sbin/moyeos-netd usr/sbin/grub-install; do
  [ -x "/target/$f" ] || MISSING="$MISSING /$f(not-executable)"
done
[ -z "$MISSING" ] || fail "installed rootfs is missing key files:$MISSING"
log "installed rootfs checks passed (os-release + key binaries)"

ROOT_UUID=$(blkid -s UUID -o value "$ROOTDEV" || true)
[ -n "$ROOT_UUID" ] || fail "cannot read root filesystem UUID from $ROOTDEV"
ESP_UUID=""
if [ -n "$ESPDEV" ]; then
  ESP_UUID=$(blkid -s UUID -o value "$ESPDEV" || true)
  [ -n "$ESP_UUID" ] || fail "cannot read ESP UUID from $ESPDEV"
fi
log "root UUID $ROOT_UUID esp UUID ${ESP_UUID:-none}"

{
  echo "UUID=$ROOT_UUID / ext4 defaults,noatime,errors=remount-ro 0 1"
  if [ -n "$ESP_UUID" ]; then
    echo "UUID=$ESP_UUID /boot/efi vfat umask=0077 0 1"
  fi
} > /target/etc/fstab
[ -s /target/etc/fstab ] || fail "fstab was not written"
grep -q "^UUID=$ROOT_UUID / " /target/etc/fstab \
  || fail "fstab does not contain the root UUID $ROOT_UUID"
if [ -n "$ESP_UUID" ]; then
  grep -q "^UUID=$ESP_UUID /boot/efi " /target/etc/fstab \
    || fail "fstab does not contain the ESP UUID $ESP_UUID"
fi

mkdir -p /target/boot/grub
cat > /target/boot/grub/grub.cfg <<EOF
set timeout=3
set default=0
insmod part_gpt
insmod ext2
search --no-floppy --fs-uuid --set=root $ROOT_UUID
menuentry "MoyeOS 1.0.1" {
    linux /vmlinuz root=UUID=$ROOT_UUID ro quiet console=tty0 console=ttyS0,115200
    initrd /initrd.img
}
menuentry "MoyeOS 1.0.1 (recovery)" {
    linux /vmlinuz root=UUID=$ROOT_UUID ro single console=tty0 console=ttyS0,115200
    initrd /initrd.img
}
EOF
[ -s /target/boot/grub/grub.cfg ] || fail "grub.cfg was not written"
grep -q "search --no-floppy --fs-uuid --set=root $ROOT_UUID" /target/boot/grub/grub.cfg \
  || fail "grub.cfg does not search for root UUID $ROOT_UUID"
grep -q "linux /vmlinuz root=UUID=$ROOT_UUID " /target/boot/grub/grub.cfg \
  || fail "grub.cfg kernel line does not use root UUID $ROOT_UUID"
grep -q "initrd /initrd.img" /target/boot/grub/grub.cfg \
  || fail "grub.cfg has no initrd line"
log "fstab + grub.cfg written and verified for root UUID $ROOT_UUID"

# Bind-mount kernel filesystems for chroot tools (resize2fs, grub-install)
mount -t proc proc /target/proc || fail "cannot mount proc in target for grub-install"
mount --bind /sys /target/sys || fail "cannot bind-mount sys in target for grub-install"
mount --bind /dev /target/dev || fail "cannot bind-mount dev in target for grub-install"

log "growing root filesystem to partition size"
chroot /target resize2fs "$ROOTDEV" || log "WARNING: resize2fs failed (grow-root service will retry on boot)"

log "installing GRUB BIOS to $DISK"
chroot /target grub-install --target=i386-pc --recheck "$DISK" \
  || fail "BIOS grub-install failed for $DISK; system would not boot"
[ -f /target/boot/grub/i386-pc/core.img ] \
  || fail "BIOS grub-install reported success but /boot/grub/i386-pc/core.img is missing"

if [ -n "$ESPDEV" ]; then
  log "installing GRUB UEFI (removable) to ESP"
  chroot /target grub-install --target=x86_64-efi --efi-directory=/boot/efi \
    --removable --no-nvram --recheck \
    || fail "UEFI grub-install failed; system would not boot via UEFI"
  [ -s /target/boot/efi/EFI/BOOT/BOOTX64.EFI ] \
    || fail "UEFI grub-install reported success but EFI/BOOT/BOOTX64.EFI is missing on the ESP"
  # Signed shim chain when available (Secure Boot): prefer shim as BOOTX64
  SHIM=/target/usr/lib/shim/shimx64.efi.signed
  SGRUB=/target/usr/lib/grub/x86_64-efi-signed/grubx64.efi.signed
  if [ -f "$SHIM" ] && [ -f "$SGRUB" ]; then
    mkdir -p /target/boot/efi/EFI/BOOT /target/boot/efi/EFI/debian
    cp "$SHIM" /target/boot/efi/EFI/BOOT/BOOTX64.EFI \
      || fail "cannot install signed shim as EFI/BOOT/BOOTX64.EFI"
    cp "$SGRUB" /target/boot/efi/EFI/BOOT/grubx64.efi \
      || fail "cannot install signed grub as EFI/BOOT/grubx64.efi"
    if [ -f /target/usr/lib/shim/mmx64.efi ]; then
      cp /target/usr/lib/shim/mmx64.efi /target/boot/efi/EFI/BOOT/mmx64.efi \
        || fail "cannot install shim mmx64.efi"
    fi
    for d in BOOT debian; do
      cat > "/target/boot/efi/EFI/$d/grub.cfg" <<EOF
search --no-floppy --fs-uuid --set=root $ROOT_UUID
set prefix=(\$root)/boot/grub
configfile \$prefix/grub.cfg
EOF
      grep -q "search --no-floppy --fs-uuid --set=root $ROOT_UUID" \
        "/target/boot/efi/EFI/$d/grub.cfg" \
        || fail "ESP grub.cfg (EFI/$d) does not search for root UUID $ROOT_UUID"
    done
    if [ ! -s /target/boot/efi/EFI/BOOT/BOOTX64.EFI ] \
       || [ ! -s /target/boot/efi/EFI/BOOT/grubx64.efi ]; then
      fail "signed shim/grub missing on ESP after install"
    fi
  else
    log "signed shim/grub not present in rootfs; using unsigned removable GRUB (Secure Boot off)"
  fi
fi

# Fresh identity on first boot
: > /target/etc/machine-id
rm -f /target/etc/ssh/ssh_host_*_key /target/etc/ssh/ssh_host_*_key.pub
cp /tmp/moyeos-install.log /target/var/log/moyeos-install.log 2>/dev/null || true
sync
SUCCESS=1
log "MoyeOS root filesystem installed"
