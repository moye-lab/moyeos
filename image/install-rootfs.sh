#!/bin/sh
# MoyeOS 1.0.0 late_command: replace the d-i base system on /target with
# the full MoyeOS root filesystem image shipped on the ISO, then install
# GRUB (BIOS + UEFI removable) and regenerate fstab/grub.cfg for the
# actual target UUIDs. Runs inside debian-installer (busybox sh).
set -ex
exec > /tmp/moyeos-install.log 2>&1
log() { echo "[moyeos-install] $*"; }

ROOTDEV=$(awk '$2 == "/target" {print $1; exit}' /proc/mounts)
ESPDEV=$(awk '$2 == "/target/boot/efi" {print $1; exit}' /proc/mounts || true)
# Fallback: resolve from the base system's fstab UUIDs
if [ -z "$ROOTDEV" ] && [ -f /target/etc/fstab ]; then
  _uuid=$(awk '$2 == "/" {print $1; exit}' /target/etc/fstab | sed 's/^UUID=//')
  [ -n "$_uuid" ] && ROOTDEV=$(blkid -U "$_uuid" || true)
  _euuid=$(awk '$2 == "/boot/efi" {print $1; exit}' /target/etc/fstab | sed 's/^UUID=//')
  [ -n "$_euuid" ] && ESPDEV=$(blkid -U "$_euuid" || true)
fi
[ -n "$ROOTDEV" ] || { log "ERROR: /target root device not found"; exit 1; }
log "root device: $ROOTDEV esp device: ${ESPDEV:-none}"

# Parent disk of the root partition (sda3->sda, nvme0n1p3->nvme0n1, vda3->vda)
DISK=$(echo "$ROOTDEV" | sed 's/p[0-9]*$//; s/[0-9]*$//')
log "disk: $DISK"

# d-i has no gzip; borrow the base system's gzip + loader/libs before unmount
GZIP=gzip
if ! command -v gzip >/dev/null 2>&1; then
  cp /target/usr/bin/gzip /tmp/moyeos-gzip
  cp /target/lib64/ld-linux-x86-64.so.2 /tmp/moyeos-ld.so
  cp /target/lib/x86_64-linux-gnu/libc.so.6 /tmp/
  chmod +x /tmp/moyeos-gzip /tmp/moyeos-ld.so
  GZIP="/tmp/moyeos-ld.so --library-path /tmp /tmp/moyeos-gzip"
fi

umount /target/boot/efi 2>/dev/null || true
umount /target 2>/dev/null || true

log "writing MoyeOS root filesystem (this takes a few minutes)"
$GZIP -dc /cdrom/moyeos/root.img.gz | dd of="$ROOTDEV" bs=4M
sync

mkdir -p /target
mount "$ROOTDEV" /target
if [ -n "$ESPDEV" ]; then
  mkdir -p /target/boot/efi
  mount "$ESPDEV" /target/boot/efi || ESPDEV=""
fi

ROOT_UUID=$(blkid -s UUID -o value "$ROOTDEV")
ESP_UUID=""
[ -n "$ESPDEV" ] && ESP_UUID=$(blkid -s UUID -o value "$ESPDEV" || true)
log "root UUID $ROOT_UUID esp UUID ${ESP_UUID:-none}"

{
  echo "UUID=$ROOT_UUID / ext4 defaults,noatime,errors=remount-ro 0 1"
  [ -n "$ESP_UUID" ] && echo "UUID=$ESP_UUID /boot/efi vfat umask=0077 0 1"
} > /target/etc/fstab

mkdir -p /target/boot/grub
cat > /target/boot/grub/grub.cfg <<EOF
set timeout=3
set default=0
insmod part_gpt
insmod ext2
search --no-floppy --fs-uuid --set=root $ROOT_UUID
menuentry "MoyeOS 1.0.0" {
    linux /vmlinuz root=UUID=$ROOT_UUID ro quiet console=tty0 console=ttyS0,115200
    initrd /initrd.img
}
menuentry "MoyeOS 1.0.0 (recovery)" {
    linux /vmlinuz root=UUID=$ROOT_UUID ro single console=tty0 console=ttyS0,115200
    initrd /initrd.img
}
EOF

# Bind-mount kernel filesystems for chroot tools (resize2fs, grub-install)
mount -t proc proc /target/proc 2>/dev/null || true
mount --bind /sys /target/sys 2>/dev/null || true
mount --bind /dev /target/dev 2>/dev/null || true

log "growing root filesystem to partition size"
chroot /target resize2fs "$ROOTDEV" || log "resize2fs failed (grow-root service will retry on boot)"

log "installing GRUB BIOS to $DISK"
chroot /target grub-install --target=i386-pc --recheck "$DISK" || \
  log "WARNING: BIOS grub-install failed"

if [ -n "$ESPDEV" ]; then
  log "installing GRUB UEFI (removable) to ESP"
  chroot /target grub-install --target=x86_64-efi --efi-directory=/boot/efi \
    --removable --no-nvram --recheck || log "WARNING: UEFI grub-install failed"
  # Signed shim chain when available (Secure Boot): prefer shim as BOOTX64
  SHIM=/target/usr/lib/shim/shimx64.efi.signed
  SGRUB=/target/usr/lib/grub/x86_64-efi-signed/grubx64.efi.signed
  if [ -f "$SHIM" ] && [ -f "$SGRUB" ]; then
    mkdir -p /target/boot/efi/EFI/BOOT /target/boot/efi/EFI/debian
    cp "$SHIM" /target/boot/efi/EFI/BOOT/BOOTX64.EFI
    cp "$SGRUB" /target/boot/efi/EFI/BOOT/grubx64.efi
    [ -f /target/usr/lib/shim/mmx64.efi ] && \
      cp /target/usr/lib/shim/mmx64.efi /target/boot/efi/EFI/BOOT/mmx64.efi
    for d in BOOT debian; do
      cat > "/target/boot/efi/EFI/$d/grub.cfg" <<EOF
search --no-floppy --fs-uuid --set=root $ROOT_UUID
set prefix=(\$root)/boot/grub
configfile \$prefix/grub.cfg
EOF
    done
  fi
fi

# Fresh identity on first boot
: > /target/etc/machine-id
rm -f /target/etc/ssh/ssh_host_*_key /target/etc/ssh/ssh_host_*_key.pub
sync
cp /tmp/moyeos-install.log /target/var/log/moyeos-install.log 2>/dev/null || true
log "MoyeOS root filesystem installed"
