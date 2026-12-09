# MoyeOS 开发报告

记录 MoyeOS 从想法到预装镜像的完整过程、关键决策、验证结果与已知限制。
日期均为 2026-12-09。

## 1. 起源与定位收窄

最初的任务书设想了一个模块化 Linux 网络操作系统：Debian 13 + XFCE、
Vue 3 + TypeScript 前端、Go 后端、管理中心、应用商店、路由模式、
x86-64 + ARM64 双架构、最终公开发行。

评估结论：按原规模等于长期维护一个 Linux 发行版 + 应用商店 + 签名软件源
+ 路由系统 + 多设备 ARM64 适配，个人时间和精力承受不起；且任务书的
Phase 0 只验证了已知组件（Debian + XFCE + NetworkManager + nftables +
最小 Go API），真正的难点（桌面网络管理与路由模式的冲突、软件源签名、
设备适配）一个都没碰。

作者澄清动机：主要是自己想开发、享受把想法做出来，目的尚不明确，
家里有一台闲置旧笔记本可作测试机。据此收窄为**个人版 MoyeOS**：

- 只做 x86-64，先在飞牛 NAS 虚拟机测试，再上旧笔记本
- Debian 13 + XFCE + 自有管理面板
- 不做应用商店、路由模式、ARM64、公开发行

## 2. 管理面板 v0.1.0

- Go 标准库后端 + Vue 3 / TypeScript / Vite 前端，前端内嵌进单个二进制
- 只读仪表盘：系统版本、主机名、内核、架构、运行时间、CPU / 内存 /
  根分区使用率、网卡状态与流量
- 接口：`GET /api/v1/health`、`/api/v1/system/info`、
  `/api/v1/system/resources`、`/api/v1/network/interfaces`
- 默认监听 `0.0.0.0:8090`，可用 `MOYEOS_ADDR` 覆盖
- 验证：前端生产构建通过、10 个 Go 测试通过、`go vet` 通过、
  本机实跑四接口均 200 且为真实数据、未知接口结构化 404、
  POST 健康检查结构化 405
- 限制：**无登录鉴权**，只许局域网使用；加任何写操作前必须先加鉴权

## 3. 0.1.0 安装 ISO 与实测教训

交付形态第一次纠正：作者要的是「底层系统做好后提供镜像文件」，
不是手动装 Debian 再装面板。于是基于官方 Debian 13.8 amd64 netinst
重制安装 ISO（765MiB，preseed 预置 XFCE、中文输入法、Firefox、
Docker、xrdp、SSH、面板，BIOS + UEFI 双启动项，QEMU BIOS 冒烟
到安装器加载通过）。ISO 直链交付失败（大文件上传被拒），改走小体积
制作包在飞牛本地生成，生成与校验成功。

飞牛虚拟机（Legacy BIOS、2 核 / 4GB / 桥接）实装暴露三个问题：

1. **镜像源预设错误**：preseed 写的是国外源 deb.debian.org，
   家里网络直连不上，被迫在安装器里手动换中科大源。
2. **安装器步骤多**：建账号、选分区、换源，与「开机即用」诉求不符。
3. **在线下载极慢**：netinst 形态要下载 1344 个软件包，
   进度过半后预估剩余时间仍超过 1 小时。

结论：安装 ISO 形态作废，改做预装磁盘镜像。飞牛里那次安装只作备胎，
未作为后续前提。

## 4. 0.2.0 预装镜像

形态：预装好的 qcow2 磁盘镜像，导入飞牛虚拟机直接开机进登录界面。
构建脚本见 `image/build-disk-image.sh`。

- Debian 13 trixie + XFCE，预装清单与 0.1.0 preseed 一致：
  Fcitx5 中文输入法、Noto CJK、Firefox ESR、NetworkManager DHCP、
  SSH、curl、sudo、Docker + docker-compose、xrdp、面板开机自启
- apt 源预设中科大 `mirrors.ustc.edu.cn`
- 默认账号 `moye` / `moyeos`（sudo + docker + ssl-cert 组），root 锁定
- GPT 分区：BIOS boot + ESP 512MiB + ext4 根分区，fstab 用 UUID；
  GRUB 同时装 BIOS 与 UEFI 两条启动路
- 首次开机：自动扩容根分区到整盘、生成 SSH host key；
  machine-id 置空、apt 缓存与日志已清理
- 产物：`MoyeOS-0.2.0-amd64.qcow2`，1,795,489,792 字节（1.67GiB，
  压缩 qcow2），虚拟容量 20GiB，`qemu-img check` 通过
- SHA256：`821a47a8d1c1ba0fdfab60fd3be40aea2ba1fdf54fc1ee25bfeddce56c459a3b`

构建方法：debootstrap + chroot 装包 → `mkfs.ext4 -d` 生成根分区镜像
→ mtools 生成 ESP（signed shim + grub，removable 路径）→ GPT raw
组装并嵌入 GRUB BIOS → `qemu-img convert -c` 压缩。

### 验证结果（QEMU TCG，overlay 副本启动）

- **Legacy BIOS：通过**，串口日志到登录提示，面板与 SSH 均通
- **UEFI（OVMF）：通过**，同样到登录提示，面板与 SSH 均通
- **面板：通过**，`/api/v1/health` 返回 200，
  `/api/v1/system/info` 返回真实数据（主机名 moyeos、
  OS 名 MoyeOS 0.2.0、内核 6.12.121+deb13-amd64）
- **SSH：通过**，host key 为首次开机自动生成

### 已知限制

- 桌面 GUI 登录、xrdp 实际连接、Docker 运行、中文输入法未做交互验证
  （日志显示 lightdm / xrdp 服务已启动），待飞牛虚拟机实测
- Secure Boot 未验证（OVMF 测试用非 Secure Boot 固件）
- 自动扩容服务未用扩容后的虚拟盘实测
- 面板仍为 v0.1.0 无鉴权版，仅限局域网
- 构建时裁剪了 man/doc 与中英文以外 locale 以控制体积

## 5. 交付通道记录

- 大文件直链上传被拒（765MB ISO 与 100MB 分片均失败）
- localhost.run 临时隧道直拉实测极慢，弃用
- 最终走甲骨文 Gitea 私有仓库 Release；单文件超过 Cloudflare
  上传上限（413），故以 90MB 分片存放，下载后合并校验 SHA256

## 6. 下一步

1. 飞牛虚拟机导入 0.2.0 镜像，验收桌面 / 输入法 / Firefox /
   Docker / xrdp / SSH / 面板逐项可用
2. 验收通过后上旧笔记本真机，验 Wi-Fi、显示、声音、 suspend
3. 面板加登录鉴权（任何写操作的前提）
4. 之后一次只加一个扩展功能，验完再加下一个
