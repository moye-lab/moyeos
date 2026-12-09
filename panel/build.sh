#!/usr/bin/env bash
# MoyeOS Phase 1 构建：前端 -> 内嵌 panel；同时构建 netd。
# 产物：dist/moyeos-panel、dist/moyeos-netd（linux/amd64）
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
GO_BIN="${GO:-go}"
command -v "$GO_BIN" >/dev/null 2>&1 || { echo "错误：未找到 Go 工具链" >&2; exit 1; }
command -v npm >/dev/null 2>&1 || { echo "错误：未找到 npm" >&2; exit 1; }
echo "==> 构建前端"
(cd panel/frontend && { [ -f package-lock.json ] && npm ci || npm install; } && npm run build)
echo "==> Go 测试"
"$GO_BIN" test ./...
echo "==> 构建二进制"
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o dist/moyeos-panel ./panel
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o dist/moyeos-netd ./netd
ls -lh dist/moyeos-panel dist/moyeos-netd
