#!/usr/bin/env bash
# MoyeOS Panel 卸载脚本（幂等，可重复运行）。
set -euo pipefail

[ "$(id -u)" -eq 0 ] || { echo "错误：请用 sudo 运行：sudo ./uninstall.sh" >&2; exit 1; }

systemctl disable --now moyeos-panel.service 2>/dev/null || true
rm -f /etc/systemd/system/moyeos-panel.service /usr/local/bin/moyeos-panel
systemctl daemon-reload
echo "MoyeOS Panel 已卸载（服务、二进制与 unit 均已删除）。"
