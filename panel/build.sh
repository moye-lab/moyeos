#!/usr/bin/env bash
# MoyeOS Panel 构建脚本：先构建前端，再把前端内嵌进 Go 单二进制。
# 产物：dist/moyeos-panel（linux/amd64）
# 可用环境变量指定工具：GO=/path/to/go ./build.sh
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

die() {
  echo "错误：$*" >&2
  exit 1
}

GO_BIN="${GO:-go}"
command -v "$GO_BIN" >/dev/null 2>&1 || die "未找到 Go 工具链（可用 GO=/path/to/go 指定）"
command -v npm >/dev/null 2>&1 || die "未找到 npm，请先安装 Node.js"

echo "==> 构建前端（Vue 3 + TypeScript + Vite）"
cd frontend
if [ -f package-lock.json ]; then
  npm ci
else
  npm install
fi
npm run build
cd ..

echo "==> 运行 Go 测试"
"$GO_BIN" test ./...

echo "==> 构建后端二进制 dist/moyeos-panel"
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o dist/moyeos-panel .

echo "构建完成：dist/moyeos-panel"
ls -lh dist/moyeos-panel
