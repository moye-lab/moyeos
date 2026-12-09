#!/usr/bin/env bash
# MoyeOS 0.1.0 ISO 本地重制脚本
# 在当前目录生成 MoyeOS-0.1.0-amd64.iso：
# 下载官方 Debian 13.8.0 netinst（SHA512 校验）-> 注入 preseed/面板/启动菜单
# -> 按原 ISO 的 El Torito 参数复刻打包（BIOS+UEFI 双启动、isohybrid）。
# 可重复运行：已下载且校验通过的 netinst 会跳过下载。
set -euo pipefail

KIT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
NETINST="debian-13.8.0-amd64-netinst.iso"
NETINST_SHA512="825d85a068532854f81c2d99a1890d8dfa969beeafd2ace976d86fb22ca5a3b0e4012f8b681682e668db3b883bd5f4e3dcdbdb2685f945a27aef0230558eaadb"
URLS=(
  "https://cdimage.debian.org/debian-cd/current/amd64/iso-cd/${NETINST}"
  "https://cdimage.debian.org/cdimage/archive/13.8.0/amd64/iso-cd/${NETINST}"
)
OUT="MoyeOS-0.1.0-amd64.iso"
WORK=".moyeos-build"

log() { printf '\n==> %s\n' "$*"; }
die() { printf '错误：%s\n' "$*" >&2; exit 1; }

# ---------- 前置检查 ----------
command -v python3 >/dev/null 2>&1 || die "缺少 python3，请先安装：sudo apt-get install -y python3"
command -v sha512sum >/dev/null 2>&1 || die "缺少 sha512sum（coreutils），请先安装 coreutils"
for f in preseed.cfg moyeos-panel moyeos-panel.service modify-iso-root.py dedupe.py; do
  [ -f "$KIT_DIR/$f" ] || die "重制包不完整，缺少 $f（请确认在解包目录里运行）"
done

if ! command -v xorriso >/dev/null 2>&1; then
  log "未找到 xorriso，尝试自动安装"
  SUDO=""
  [ "$(id -u)" -ne 0 ] && SUDO="sudo"
  if command -v apt-get >/dev/null 2>&1; then
    $SUDO apt-get install -y xorriso || { $SUDO apt-get update && $SUDO apt-get install -y xorriso; } \
      || die "xorriso 自动安装失败，请手动执行：sudo apt-get update && sudo apt-get install -y xorriso"
  else
    die "未找到 xorriso 且没有 apt-get，请手动安装 xorriso 后重跑"
  fi
fi

# 磁盘空间提醒（netinst + 解包 + 输出 ISO，约需 2.5GB）
AVAIL_KB="$(df -Pk . | awk 'NR==2 {print $4}')"
if [ "${AVAIL_KB:-0}" -lt 2621440 ]; then
  printf '警告：当前目录可用空间不足 2.5GB，构建可能失败（可用 %s KB）\n' "$AVAIL_KB" >&2
fi

# ---------- 下载并校验 netinst ----------
verify_netinst() {
  [ -f "$1" ] && [ "$(sha512sum "$1" | awk '{print $1}')" = "$NETINST_SHA512" ]
}

if verify_netinst "$NETINST"; then
  log "已有 $NETINST 且 SHA512 校验通过，跳过下载"
else
  [ -f "$NETINST" ] && { log "已有 $NETINST 但校验不通过，移开后重新下载"; mv -f "$NETINST" "${NETINST}.invalid"; }
  DOWNLOADED=0
  for url in "${URLS[@]}"; do
    log "下载 $url"
    rm -f "${NETINST}.part"
    if command -v curl >/dev/null 2>&1; then
      curl -fL --retry 3 -o "${NETINST}.part" "$url" || continue
    elif command -v wget >/dev/null 2>&1; then
      wget -O "${NETINST}.part" "$url" || continue
    else
      die "缺少 curl 和 wget，请先安装其一：sudo apt-get install -y curl"
    fi
    if verify_netinst "${NETINST}.part"; then
      mv -f "${NETINST}.part" "$NETINST"
      DOWNLOADED=1
      break
    fi
    printf '警告：该地址下载的文件 SHA512 校验不通过，尝试下一个地址\n' >&2
    rm -f "${NETINST}.part"
  done
  [ "$DOWNLOADED" -eq 1 ] || die "Debian netinst 下载或校验失败，请检查网络后重跑（脚本可重复运行）"
  log "下载完成，SHA512 校验通过"
fi

# ---------- 解包并注入 ----------
log "解包 netinst 到 $WORK/iso-root"
rm -rf "$WORK"
mkdir -p "$WORK/iso-root"
xorriso -osirrox on -indev "$NETINST" -extract / "$WORK/iso-root" >/dev/null 2>&1 \
  || die "xorriso 解包失败"
chmod -R u+w "$WORK/iso-root"

# isohybrid MBR 取自原 ISO 前 432 字节（与原镜像一致）
dd if="$NETINST" of="$WORK/isohybrid.bin" bs=432 count=1 status=none

log "注入 preseed、面板与启动菜单"
python3 "$KIT_DIR/modify-iso-root.py" "$WORK/iso-root"
python3 "$KIT_DIR/dedupe.py" "$WORK/iso-root"

# ---------- 复刻打包（原 ISO El Torito 参数：BIOS isolinux + UEFI efi.img） ----------
log "打包 $OUT"
rm -f "${OUT}.tmp"
xorriso -as mkisofs \
  -r -V "MoyeOS 0.1.0 amd64" \
  -J -joliet-long -cache-inodes \
  -isohybrid-mbr "$WORK/isohybrid.bin" \
  -b isolinux/isolinux.bin -c isolinux/boot.cat \
  -boot-load-size 4 -boot-info-table -no-emul-boot \
  -eltorito-alt-boot -e boot/grub/efi.img -no-emul-boot \
  -isohybrid-gpt-basdat -isohybrid-apm-hfsplus \
  -o "${OUT}.tmp" "$WORK/iso-root" \
  || die "xorriso 打包失败（中间文件保留在 $WORK 供排查）"
mv -f "${OUT}.tmp" "$OUT"

# ---------- 验证 ----------
log "验证启动项（应同时有 BIOS 与 UEFI）"
REPORT="$(xorriso -indev "$OUT" -report_el_torito plain 2>/dev/null)"
printf '%s\n' "$REPORT"
printf '%s\n' "$REPORT" | grep -q "BIOS" || die "验证失败：缺少 BIOS 启动项"
printf '%s\n' "$REPORT" | grep -q "UEFI" || die "验证失败：缺少 UEFI 启动项"

log "验证 ISO 内关键文件"
for p in /preseed.cfg /moyeos/moyeos-panel /moyeos/moyeos-panel.service; do
  xorriso -indev "$OUT" -find "$p" -exec lsdl -- 2>/dev/null | grep -q . \
    || die "验证失败：ISO 内缺少 $p"
  printf '  存在 %s\n' "$p"
done

rm -rf "$WORK"

log "完成"
ls -lh "$OUT"
sha256sum "$OUT"
cat <<'EOF'

说明：重制 ISO 的 SHA256 可能与制作者本地版不同（打包时间戳不同），
这不代表内容有问题；以上面的双启动项验证和关键文件清单为准。
下一步：把 MoyeOS-0.1.0-amd64.iso 挂载到虚拟机光驱启动安装。
EOF
