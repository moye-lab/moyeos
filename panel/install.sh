#!/usr/bin/env bash
# MoyeOS Panel v0.1 安装 / 卸载脚本（幂等，可重复运行）。
# 用法：
#   sudo ./install.sh [二进制路径]   默认依次找 ./dist/moyeos-panel、./moyeos-panel
#   sudo ./install.sh --uninstall
set -euo pipefail

BIN_DEST="/usr/local/bin/moyeos-panel"
UNIT_DEST="/etc/systemd/system/moyeos-panel.service"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

die() {
  echo "错误：$*" >&2
  exit 1
}

[ "$(id -u)" -eq 0 ] || die "请用 sudo 运行：sudo ./install.sh"
command -v systemctl >/dev/null 2>&1 || die "未找到 systemctl，本脚本只支持 systemd 系统（如 Debian 13）"

if [ "${1:-}" = "--uninstall" ]; then
  systemctl disable --now moyeos-panel.service 2>/dev/null || true
  rm -f "$UNIT_DEST" "$BIN_DEST"
  systemctl daemon-reload
  echo "MoyeOS Panel 已卸载（服务、二进制与 unit 均已删除）。"
  exit 0
fi

# 定位待安装的二进制
SRC="${1:-}"
if [ -z "$SRC" ]; then
  if [ -f "$SCRIPT_DIR/dist/moyeos-panel" ]; then
    SRC="$SCRIPT_DIR/dist/moyeos-panel"
  elif [ -f "$SCRIPT_DIR/moyeos-panel" ]; then
    SRC="$SCRIPT_DIR/moyeos-panel"
  else
    die "找不到二进制文件，请先构建（./build.sh）或指定路径：sudo ./install.sh /path/to/moyeos-panel"
  fi
fi
[ -f "$SRC" ] || die "二进制文件不存在：$SRC"

ARCH="$(uname -m)"
if [ "$ARCH" != "x86_64" ]; then
  echo "警告：当前架构为 $ARCH，本项目 v0.1 只构建了 linux/amd64 二进制，服务可能无法启动。" >&2
fi

echo "安装二进制：$SRC -> $BIN_DEST"
install -m 0755 "$SRC" "$BIN_DEST"

echo "写入 systemd unit：$UNIT_DEST"
cat > "$UNIT_DEST" <<'UNIT'
[Unit]
Description=MoyeOS Panel (personal, read-only)
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/moyeos-panel
Environment=MOYEOS_ADDR=0.0.0.0:8090
Restart=on-failure
RestartSec=3
DynamicUser=yes
NoNewPrivileges=yes
PrivateTmp=yes
ProtectHome=yes
ProtectSystem=strict
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
LockPersonality=yes

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable moyeos-panel.service >/dev/null
systemctl restart moyeos-panel.service

# 等服务起来并自检
for _ in 1 2 3 4 5; do
  if systemctl is-active --quiet moyeos-panel.service; then
    break
  fi
  sleep 1
done
systemctl is-active --quiet moyeos-panel.service \
  || die "服务未能启动，请查看日志：journalctl -u moyeos-panel -n 50 --no-pager"

if command -v curl >/dev/null 2>&1; then
  if curl -fsS --max-time 5 http://127.0.0.1:8090/api/v1/health >/dev/null; then
    echo "健康检查通过：http://127.0.0.1:8090/api/v1/health"
  else
    die "服务已启动但健康检查失败，请查看日志：journalctl -u moyeos-panel -n 50 --no-pager"
  fi
else
  echo "提示：未安装 curl，跳过健康检查。"
fi

echo "安装完成。浏览器打开 http://<本机局域网IP>:8090 即可访问面板。"
echo "注意：v0.1 无鉴权，只限可信局域网，禁止端口转发或暴露到公网。"
