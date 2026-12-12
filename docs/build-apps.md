# 从干净克隆重建 MoyeOS（build-apps）

目标口径（04 §6）：Debian 源滚动更新，不承诺逐字可复现；承诺
干净克隆按本文能构建出功能等价镜像，输入指纹可查
（镜像内 `/usr/share/moyeos/build-info.json`）。

## 工具链

```bash
# Debian/Ubuntu amd64，root 构建（rootfs 需 chown 系统 uid）
apt-get install -y debootstrap qemu-utils fdisk e2fsprogs dosfstools \
  mtools xorriso python3 gzip curl tar coreutils util-linux \
  build-essential pkg-config libwebkit2gtk-4.1-dev libgtk-3-dev \
  libayatana-appindicator3-dev librsvg2-dev
# Go >= 1.22、Node >= 20、Rust stable（rustup）
go version; node -v; cargo --version
```

## 1. 前端 + panel + netd

```bash
panel/build.sh        # npm ci + vite build（内嵌）→ go test → dist/moyeos-{panel,netd}
```

## 2. Center（Tauri）+ 四个 Manager

Manager 是 `apps/<id>/<id>` 的 Python 脚本（无编译），改完必须刷
bundle 哈希，否则安装被拒：

```bash
python3 image/gen-bundle-hashes.py          # 刷新 manifest files 哈希
python3 image/gen-bundle-hashes.py --check  # 只查不改
cd center/src-tauri && cargo build --release   # → target/release/moyeos-center
```

Center 是独立窗口壳，加载 `http://127.0.0.1:8090` 的同一套前端
（`tauri.conf.json`），本身不含业务逻辑。

## 3. 第三方核心（钉死版本+哈希）

```bash
image/fetch-cores.sh            # mihomo/AdGuardHome → ../cores，哈希不符不装
image/fetch-cores.sh --verify   # 只校验
```

## 4. 磁盘镜像（qcow2）

```bash
MOYEOS_CLEAN=1 image/build-disk-image.sh
# 产物 dist/MoyeOS-<版本>-amd64.qcow2 + disk-build/root.tar.gz（给 ISO）
```

- `MOYEOS_CLEAN=1` 删缓存 rootfs 从零 debootstrap（发布镜像必须）。
- 不带 CLEAN 时若输入指纹（脚本/二进制/核心/desktop/apps/deploy/
  packages.txt 全覆盖）与缓存不一致，**默认直接停**；只有显式
  `MOYEOS_ALLOW_STALE=1` 才警告放行复用旧 rootfs。
- 包清单单一来源 `image/packages.txt`。

## 5. 安装 ISO

```bash
MOYEOS_CLEAN=1 image/build-iso-1.0.sh
# 产物 ../dist/MoyeOS-<版本>-amd64.iso（MOYEOS_ISO_OUT 可改）
```

基于钉死 SHA256 的 Debian netinst 重制，离线安装；安装器写盘前
校验 root.tar.gz 哈希。

## 6. 验收最低集

```bash
go vet ./... && go test ./...
python3 image/gen-bundle-hashes.py --check
```

VM 验收 harness 在 `tests/stage*.py`（旁路由/双网卡/桌面/greeter），
日志与截图在 `docs/1.0.2/`。未测项如实写进 stage 日志，不冒充。
