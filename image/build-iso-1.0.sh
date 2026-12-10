#!/usr/bin/env bash
# MoyeOS 1.0.0 install ISO builder.
# Remasters the official Debian 13 netinst ISO: injects preseed-1.0.cfg,
# install-rootfs.sh and the compressed MoyeOS root partition image
# (disk-build/root.img from build-disk-image.sh). Installation is fully
# offline; d-i only asks for the target disk, then late_command writes
# the MoyeOS root filesystem and installs GRUB (BIOS + UEFI).
set -euo pipefail
BASE="$(cd "$(dirname "$0")/.." && pwd)"

# Pinned Debian installer base. Bump version + SHA256 together (from the
# official SHA256SUMS next to the ISO) and re-test the install; a
# different netinst is rejected unless MOYEOS_NETINST_SHA256 is set to
# that ISO's hash explicitly. See image/BUILD-DEPS.md.
DEBIAN_NETINST_VERSION="13.8.0"
DEBIAN_NETINST_SHA256="3770c7a54890f7574a68a8b402e553806a81d6bccfb379554caad3a9a857931e"
NETINST="${MOYEOS_NETINST:-$BASE/../iso-build/debian-$DEBIAN_NETINST_VERSION-amd64-netinst.iso}"
NETINST_SHA256="${MOYEOS_NETINST_SHA256:-$DEBIAN_NETINST_SHA256}"
ROOTIMG="${MOYEOS_ROOTIMG:-$BASE/disk-build/root.img}"
OUT="${MOYEOS_ISO_OUT:-$BASE/../dist/MoyeOS-1.0.0-amd64.iso}"
WORK="${MOYEOS_ISO_WORK:-/root/moyeos-iso-build-1.0.0}"
log() { echo "[moyeos-iso] $*"; }
die() { echo "[moyeos-iso] ERROR: $*" >&2; exit 1; }
[ -f "$NETINST" ] || die "netinst ISO missing: $NETINST"
[ -f "$ROOTIMG" ] || die "root image missing: $ROOTIMG (run build-disk-image.sh first)"
[ -f "$BASE/image/preseed-1.0.cfg" ] || die "preseed missing: $BASE/image/preseed-1.0.cfg"
[ -f "$BASE/image/install-rootfs.sh" ] || die "installer script missing: $BASE/image/install-rootfs.sh"
for t in xorriso python3 gzip e2fsck resize2fs sha256sum stat dd; do
  command -v "$t" >/dev/null || die "missing host tool: $t (see image/BUILD-DEPS.md)"
done

# Clean build: MOYEOS_CLEAN=1 drops the whole work dir (cached
# root.img.gz + extracted netinst) so nothing stale can leak in.
if [ "${MOYEOS_CLEAN:-0}" = 1 ]; then
  if [ -z "$WORK" ] || [ "$WORK" = "/" ]; then
    die "refusing MOYEOS_CLEAN with unsafe MOYEOS_ISO_WORK=$WORK"
  fi
  log "MOYEOS_CLEAN=1: removing $WORK"
  rm -rf "$WORK"
fi
mkdir -p "$WORK" "$(dirname "$OUT")"

log "verifying Debian $DEBIAN_NETINST_VERSION netinst SHA256"
NETINST_ACTUAL_SHA256="$(sha256sum "$NETINST" | awk '{print $1}')"
[ "$NETINST_ACTUAL_SHA256" = "$NETINST_SHA256" ] \
  || die "netinst SHA256 mismatch for $NETINST: got $NETINST_ACTUAL_SHA256, pinned $NETINST_SHA256 (wrong/corrupt Debian ISO; see image/BUILD-DEPS.md)"

# Cache invalidation for the compressed root image: reuse root.img.gz
# only when the fingerprint of the current root.img (size + mtime)
# matches the one recorded when it was compressed. A rebuilt root.img
# therefore always produces a fresh root.img.gz; MOYEOS_CLEAN=1 forces
# it unconditionally.
ROOTIMG_FINGERPRINT="$(stat -c '%s %y' "$ROOTIMG")"
if [ -f "$WORK/root.img.gz" ] \
   && [ -f "$WORK/root.img.fingerprint" ] \
   && [ "$(cat "$WORK/root.img.fingerprint")" = "$ROOTIMG_FINGERPRINT" ]; then
  log "reusing cached root.img.gz (root image unchanged)"
else
  log "shrinking + compressing root image (installer grows it back)"
  cp --sparse=always "$ROOTIMG" "$WORK/root-shrink.img"
  e2fsck -fy "$WORK/root-shrink.img" >/dev/null 2>&1 || true
  resize2fs -M "$WORK/root-shrink.img"
  gzip -1 -c "$WORK/root-shrink.img" > "$WORK/root.img.gz.tmp"
  mv "$WORK/root.img.gz.tmp" "$WORK/root.img.gz"
  rm -f "$WORK/root-shrink.img"
  printf '%s\n' "$ROOTIMG_FINGERPRINT" > "$WORK/root.img.fingerprint"
fi
ls -lh "$WORK/root.img.gz"
# Manifest the installer verifies before overwriting the target disk.
gzip -t "$WORK/root.img.gz" || die "root.img.gz failed gzip integrity check"
(cd "$WORK" && sha256sum root.img.gz > root.img.gz.sha256)
log "root.img.gz SHA256 manifest: $(cat "$WORK/root.img.gz.sha256")"

rm -rf "$WORK/iso-root"
mkdir -p "$WORK/iso-root"
log "extracting netinst"
xorriso -osirrox on -indev "$NETINST" -extract / "$WORK/iso-root" >/dev/null 2>&1
chmod -R u+w "$WORK/iso-root"
dd if="$NETINST" of="$WORK/isohybrid.bin" bs=432 count=1 status=none

log "injecting MoyeOS preseed + rootfs"
cp "$BASE/image/preseed-1.0.cfg" "$WORK/iso-root/preseed.cfg"
mkdir -p "$WORK/iso-root/moyeos"
cp "$BASE/image/install-rootfs.sh" "$WORK/iso-root/moyeos/install-rootfs.sh"
cp "$WORK/root.img.gz" "$WORK/iso-root/moyeos/root.img.gz"
cp "$WORK/root.img.gz.sha256" "$WORK/iso-root/moyeos/root.img.gz.sha256"


# Embed preseed.cfg into installer initrds (d-i auto-loads /preseed.cfg
# from initrd; preseed/file=/cdrom/... proved unreliable in VM test).
python3 - "$WORK/iso-root" "$BASE/image/preseed-1.0.cfg" <<'PYEOF'
import pathlib, sys
root, preseed = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2]).read_bytes()
def newc(name, data):
    name_b = name.encode() + b"\0"
    fields = [0o100644, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(name_b), 0]
    hdr = b"070701" + b"".join(b"%08x" % f for f in [1] + fields)
    out = hdr + name_b
    out += b"\0" * ((-len(out)) % 4)
    out += data
    out += b"\0" * ((-len(data)) % 4)
    return out
archive = newc("preseed.cfg", preseed) + newc("TRAILER!!!", b"")
archive += b"\0" * ((-len(archive)) % 512)
for rel in ["install.amd/initrd.gz", "install.amd/gtk/initrd.gz"]:
    f = root / rel
    if f.exists():
        with open(f, "ab") as fh:
            fh.write(archive)
        print("preseed embedded into", rel)
PYEOF

python3 - "$WORK/iso-root" <<'PYEOF'
import pathlib, sys
root = pathlib.Path(sys.argv[1])
params = ('auto=true priority=critical preseed/file=/cdrom/preseed.cfg '
          'debian-installer/locale=en_US.UTF-8 keyboard-configuration/xkb-keymap=us '
          'netcfg/get_hostname=moyeos netcfg/get_domain= console-setup/ask_detect=false')
grub = root / 'boot/grub/grub.cfg'
text = grub.read_text()
entry = ("menuentry --hotkey=m 'MoyeOS 1.0.0 Install' {\n"
         "    set background_color=black\n"
         f"    linux    /install.amd/vmlinuz {params} vga=788 console=ttyS0,115200 --- quiet\n"
         "    initrd   /install.amd/gtk/initrd.gz\n}\n")
assert 'MoyeOS 1.0.0 Install' not in text
text = text.replace("menuentry --hotkey=g 'Graphical install' {",
                    'set default=0\nset timeout=5\nset timeout_style=menu\n' + entry +
                    "menuentry --hotkey=g 'Graphical install' {", 1)
grub.write_text(text)
(root / 'isolinux/moyeos.cfg').write_text(
    'label moyeos\n\tmenu label ^MoyeOS 1.0.0 Install\n\tmenu default\n'
    '\tkernel /install.amd/vmlinuz\n'
    f'\tappend {params} vga=788 console=ttyS0,115200 initrd=/install.amd/gtk/initrd.gz --- quiet\n')
menu = root / 'isolinux/menu.cfg'
m = menu.read_text().replace('Debian GNU/Linux installer menu (BIOS mode)',
                             'MoyeOS 1.0.0 installer menu (BIOS mode)')
m = m.replace('include gtk.cfg', 'include moyeos.cfg\ninclude gtk.cfg', 1)
menu.write_text(m)
gtk = root / 'isolinux/gtk.cfg'
gtk.write_text(gtk.read_text().replace('default installgui\n', '').replace('\tmenu default\n', ''))
iso = root / 'isolinux/isolinux.cfg'
iso.write_text(iso.read_text().replace('timeout 0', 'timeout 50'))
spk = root / 'isolinux/spkgtk.cfg'
s = spk.read_text().replace('timeout 300', 'timeout 50')
s = s.replace('ontimeout /install.amd/vmlinuz vga=788 initrd=/install.amd/gtk/initrd.gz speakup.synth=soft --- quiet',
              'ontimeout moyeos')
s = s.replace('otherwise speech synthesis will be started', 'otherwise MoyeOS 1.0.0 Install will be started')
spk.write_text(s)
print('iso-root modified')
PYEOF

log "packing ISO"
rm -f "$OUT.tmp"
xorriso -as mkisofs -r -V "MoyeOS 1.0.0 amd64" -J -joliet-long -cache-inodes \
  -isohybrid-mbr "$WORK/isohybrid.bin" \
  -b isolinux/isolinux.bin -c isolinux/boot.cat \
  -boot-load-size 4 -boot-info-table -no-emul-boot \
  -eltorito-alt-boot -e boot/grub/efi.img -no-emul-boot \
  -isohybrid-gpt-basdat -isohybrid-apm-hfsplus \
  -o "$OUT.tmp" "$WORK/iso-root"
mv "$OUT.tmp" "$OUT"
xorriso -indev "$OUT" -report_el_torito plain 2>/dev/null | grep -E 'BIOS|UEFI'
ls -lh "$OUT"
sha256sum "$OUT"
log "done: $OUT"
