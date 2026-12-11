#!/usr/bin/env bash
# MoyeOS Phase 1 安装：panel + netd（幂等）。用法：sudo ./install.sh [--uninstall]
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[ "$(id -u)" -eq 0 ] || { echo "请用 sudo 运行" >&2; exit 1; }
if [ "${1:-}" = "--uninstall" ]; then
  systemctl disable --now moyeos-panel.service moyeos-netd.service 2>/dev/null || true
  rm -f /etc/systemd/system/moyeos-panel.service /etc/systemd/system/moyeos-netd.service \
        /usr/local/bin/moyeos-panel /usr/local/sbin/moyeos-netd
  systemctl daemon-reload
  echo "已卸载（数据目录 /var/lib/moyeos* 保留）。"
  exit 0
fi
getent group moyeos >/dev/null || groupadd --system moyeos
id moyeos-panel >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin -g moyeos moyeos-panel
install -m 0755 "$ROOT/dist/moyeos-panel" /usr/local/bin/moyeos-panel
install -m 0755 "$ROOT/dist/moyeos-netd" /usr/local/sbin/moyeos-netd
install -m 0644 "$ROOT/deploy/moyeos-panel.service" /etc/systemd/system/
install -m 0644 "$ROOT/deploy/moyeos-netd.service" /etc/systemd/system/
# 目录权限逐个定（docs/security-audit.md 权限表）：/etc/moyeos
# 0750 root:moyeos 与 netd unit ConfigurationDirectoryMode=0750
# 对齐（防 systemd mode differs 警告）；apps/ 0710 仅穿越。
install -d -m 0750 -o root -g moyeos /etc/moyeos
install -d -m 0710 -o root -g moyeos /etc/moyeos/apps
[ -f /etc/moyeos/netd.json ] || printf '{\n  "version": 1,\n  "interfaces": [],\n  "dhcp": { "enabled": false, "lease_seconds": 86400 },\n  "dns": { "upstreams": [] }\n}\n' > /etc/moyeos/netd.json
chown root:moyeos /etc/moyeos/netd.json
chmod 600 /etc/moyeos/netd.json
# Docker 接口所有权：首次 apply 前 NM 也不得接管 docker0/veth*/br-*。
install -Dm 0644 "$ROOT/deploy/10-moyeos-unmanaged.conf" \
  /etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf
systemctl daemon-reload
systemctl enable --now moyeos-netd.service moyeos-panel.service
echo "完成：本地打开 http://127.0.0.1:8090（首次使用先完成初始化）"
