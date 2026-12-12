# MoyeOS

MoyeOS 是以**网络路由为核心**、以**本地可视化桌面为主要交互方式**、
以**独立桌面应用为扩展方式**的 Linux 网络操作系统（Debian 13 衍生）。

普通笔记本或 PC 装上 MoyeOS，开机直接进入本地完整图形桌面，
双击桌面图标打开独立应用窗口，用自己的屏幕、键盘和触摸板完成
网络配置、系统管理与应用管理。不要求日常使用 SSH、命令行或
手动改配置文件，也不要求连接第二台电脑。路由核心独立后台运行，
桌面退出、管理中心关闭都不影响网络转发。

## 1.0.2（真机测试交付，未正式发布）

1.0.2 正在真机测试：单网卡旁路由模式（与主路由/桌面共三模式，
远程改地址 180 秒确认窗口）、深蓝双面板桌面（左应用栏+Dock）、
Host 域名白名单设置页、应用 bundle 整包哈希校验。正式发布在
真机反馈与 72 小时长跑之后；在此之前请勿把 1.0.2 当正式版分发。
已知限制：可选自签 HTTPS 未做（局域网 HTTP + 隧道 TLS 终止，
经隧道务必挂 Cloudflare Access）；应用签名只有设计文档
（`docs/1.0.2/signing-design.md`），无在线商店；Wi-Fi/触摸板/
亮度/真机显卡以真机测试为准。证据见 `docs/1.0.2/stage*-log.md`。

## 当前可下载版本：1.0.1

两种发行形式（x86-64）：

| 形式 | 文件 | 大小 | SHA256 |
|---|---|---|---|
| 预装虚拟机镜像 | `MoyeOS-1.0.1-amd64.qcow2` | 1,841,823,744 字节 | `6cb7d1959141be630487934e38e5985db86115a6b042c3309a0a591518ed3785` |
| 图形安装 ISO | `MoyeOS-1.0.1-amd64.iso` | 2,681,733,120 字节 | `c2d2cfbcb06014f3c188978adabeb4f59e5ae68864f5641fa3504f16bd04d28d` |

下载位置与分发关系（两个仓库发的是同一批 1.0.1 文件，只是切分方式不同）：

- **GitHub Release v1.0.1**：提供**完整的 qcow2 单文件**，下载后直接校验
  上表 SHA256 即可。ISO 超过 GitHub 单资产 2GB 上限，GitHub 上没有 ISO。
- **Gitea Release v1.0.1**：qcow2 与 ISO 都以**分片**形式提供
  （qcow2 分片 `part00`–`part19` 共 20 片、ISO 分片 `part00`–`part28`
  共 29 片）。**ISO 只能从 Gitea Release 下载分片**；
  须下齐全部 ISO 分片、按分片序号顺序拼接成
  `MoyeOS-1.0.1-amd64.iso` 后，再校验上表 ISO 的 SHA256，
  一致才可写入 U 盘。qcow2 分片同理，拼接后校验 qcow2 的 SHA256。
  完整性以拼接后整文件的 SHA256 校验为准。

历史版本 1.0.0 的 Release 保留不覆盖（qcow2 SHA256
`3b990760b37cda47f1a9bdcb31e458fa8f34c7ee33ba54183fad34a01ad2c5f8`、
ISO SHA256 `cab7faab945609892fbd3095c5fd188a93f7619bf72c36b5b31d6311759ceae6`）；
1.0.0 ISO 的完整安装未验证，新装请用 1.0.1。

### 安装方式一：QCOW2（虚拟机，推荐先试）

1. 把 qcow2 导入飞牛 NAS / PVE / QEMU 虚拟机（2 核、4GB 内存起，
   双网卡：WAN + LAN；Legacy BIOS 与 UEFI 均可）。
2. 开机自动进 XFCE 桌面（首次自动登录），双击桌面
   **Center** 图标，按提示设置管理员密码完成账号初始化
   （无默认密码，初始化后自动登录关闭）。无显示器时也可用
   局域网其他设备浏览器打开 `http://<MoyeOS的LAN-IP>:8090` 完成
   同一套 UI 的首次初始化。
3. 账号初始化不等于网络初始化：按首次向导在 WAN/LAN 页分配
   网卡角色并应用（接口为空/DHCP 关闭时界面会明确显示路由
   尚未初始化），LAN 设备即可自动获取 IP、解析 DNS、经 NAT 上网。

### 安装方式二：ISO（真机/虚拟机安装）

ISO 不在 GitHub 上：从 **Gitea Release v1.0.1** 下载全部 29 个
ISO 分片（`part00`–`part28`），按序号拼接为
`MoyeOS-1.0.1-amd64.iso` 并校验 SHA256
`c2d2cfbcb06014f3c188978adabeb4f59e5ae68864f5641fa3504f16bd04d28d`
一致后再继续。

1. ISO 写入 U 盘（Ventoy 或 dd），从 U 盘启动，选
   “MoyeOS 1.0.1 Install”（BIOS 与 UEFI 均可）。
2. 安装器只问目标磁盘（**所选磁盘将被清空，先备份**），
   全程离线，不下载软件包；时区预设 Asia/Shanghai，
   用户账号在首次开机初始化时创建。
3. **已知限制**：安装尾声 Debian 安装器可能弹 “Media change /
   Please insert the media labeled Debian NETINST” 对话框，
   此时**直接按回车**即可继续（磁盘此时已装好）；彻底无人值守
   抑制该对话框尚未做。
4. 安装完成重启进桌面，同样双击 Center 完成初始化。

## 功能

- **桌面**：XFCE 完整桌面、中文界面与 Fcitx5 输入法、Firefox ESR、
  LightDM 图形登录；应用均为独立窗口（Tauri/GTK），不是浏览器标签。
- **MoyeOS Center**：系统概览、网络接口、WAN/LAN、DHCP/DNS、
  防火墙、NAT/端口转发、静态路由、VLAN、在线设备、流量监控、
  网络诊断、应用管理、系统管理（更新/备份恢复/日志）。
- **路由核心**：systemd-networkd 管路由接口、NetworkManager 管
  桌面/Wi-Fi 连接（单所有者，不抢网卡）；dnsmasq DHCP/DNS 转发、
  nftables NAT/防火墙、IPv4 转发、IPv6 **仅 SLAAC**
  （networkd RA，M/O 位关、RDNSS 下发 DNS）；
  **不支持 DHCPv6-PD**——不向上游请求前缀委派，也不以 DHCPv6
  给 LAN 分配地址，LAN 前缀为配置中设定的前缀。
  配置变更走校验→备份→应用→健康检查→失败自动回滚，重启自恢复
  （此回滚只针对网络配置，不含下面的 APT 系统更新）。
- **系统更新**：Center 内检查并执行 APT 更新
  （`apt-get upgrade`，非 dist-upgrade、不自动删包、不自动重启，
  需重启时界面提示）。**APT 更新没有回滚**：dpkg 层面无事务回滚，
  升级失败只能看输出人工处理。升级前下载的配置备份也不是系统
  快照，恢复不了已升级的软件包。
- **备份恢复**：备份 JSON 只含 netd 网络配置与已安装应用清单
  （应用 id/名称/版本/是否预装）。**不含**管理员与系统密码及
  密码哈希、WireGuard 私钥、各应用的配置与数据（Mihomo/AdGuard
  配置、Docker 容器/镜像/卷等）、系统文件与软件包。恢复时网络
  配置经校验后应用，非预装应用只从本机已有 bundle 重装，
  无 bundle 的如实列为 skipped；密码保持不变。备份文件未加密、
  含网络拓扑，按敏感文件保管。
- **首批应用**：Mihomo Manager、Docker Manager、AdGuard Manager、
  WireGuard Manager，应用中心安装后生成桌面图标与菜单入口，
  关窗口不停止后台服务，卸载不误删其他应用数据。
  各应用默认不接管系统流量/DNS/默认路由。各应用实际实现范围：
  - **Docker Manager**：已实现容器/镜像列表、选中容器
    start/stop/restart、容器日志（经 Docker Unix socket，
    该权限等同 root，界面有明示）。未实现：创建/删除容器、
    拉取镜像、exec、卷/网络管理、compose。
    1.0.1 修复：当前桌面会话未带 docker 组权限时，GUI 经 `sg`
    以 docker 组重新执行自身，避免 socket 权限不足打不开。
  - **Mihomo Manager**：已实现安全默认配置（仅监听
    127.0.0.1、DNS 关闭、无 TUN）、服务启停/重启、查看与导入
    配置（导入不做内容审查，导入后手动重启）、切换 Selector
    分组节点。未实现：订阅管理、节点延迟测试、规则编辑。
  - **AdGuard Manager**：默认禁用（不启动核心、不碰 DNS 53）；
    已实现启用/停用开关、状态查看、查看配置，启用后 DNS 绑
    127.0.0.1:5353、Web 绑 127.0.0.1:3000，绝不自动接管 53。
    未实现：过滤列表管理、上游编辑（在 AdGuard Web 界面做）。
  - **WireGuard Manager**：已实现经 netd 列出/创建/启动/停止/
    删除隧道，密钥对由 netd 生成、GUI 不接触私钥，默认不改
    系统默认路由。未实现：Peer 管理、二维码/客户端配置导出、
    配置导入 GUI。
- **桌面图标（1.0.1）**：Center 与四个 Manager 各有独立图标，
  桌面用短名（Center / Mihomo / Docker / AdGuard / WireGuard）
  防名称截断，菜单保留全名。
- **安全**：无公开默认密码，首次启动初始化；管理 API 全部鉴权，
  1.0.1 局域网 Web 管理默认开启（无显示器可用，见文末），
  WAN 公网来源一律拒绝、Center 系统页可关闭局域网 Web；
  特权操作经 netd 白名单 IPC，前端不执行任意 root 命令。
  1.0.1 起 SSH 与 xrdp（远程桌面）**默认关闭**，需要时在
  Center 里手动开启（开启后密码登录对所连网络可见，用完建议
  关回）；1.0.0 镜像中二者随系统启用。1.0.1 起 panel 增加
  Host/Origin 白名单（本机与局域网管理入口，
  `MOYEOS_ALLOWED_HOSTS` 可显式追加），防 DNS rebinding 与跨源请求。
  详见 `docs/security-audit.md`。

## 验证状态（不冒充）

- 虚拟机实测通过（1.0.1，详见 `docs/1.0.1-network-acceptance.md`）：
  双网卡三机拓扑 49/49（WAN DHCP/网关、LAN 客户端 DHCP/DNS、
  NAT、IPv6 SLAAC、VLAN、静态路由、端口转发、nft 流量计数、
  关面板转发继续、netd 被杀自恢复、WAN/LAN 断线与重启恢复、
  坏配置自动回滚、Docker 重启不破坏规则）；完整图形启动下
  5 个桌面启动器全为已信任；远程桌面（xrdp）独立会话修复后
  完整登录存活 75 秒以上、本地与 RDP 双会话共存；局域网
  统一 UI 登录；ISO 的 BIOS 与 UEFI 完整安装+目标盘启动均
  PASS（安装尾声 Media change 对话框需按回车，见上；
  安装器自己重启进新系统的那一跳未自动化实测，ISO 装出的
  系统只验了开机与面板健康，桌面/路由证据来自同源 qcow2）。
- 1.0.0 镜像三机拓扑 39 项验收全过，见 `docs/phase7-report.md`。
- 真机未测：宏碁 EC-471G 硬件适配按
  `docs/hardware-test-checklist.md` 逐项验收，擦盘前单独确认并备份。
- **未测试 / 已知限制（不标记通过）**：72 小时稳定性未启动；
  真实硬件与 Wi-Fi 所有权未测；WAN 地址实际变化未诱发验证；
  应用签名仓库/升级/失败回滚/仓库不可用未实现或未测
  （本地 bundle 形态）；备份恢复全程、dnsmasq 崩溃、断电/
  反复重启/磁盘满/配置损坏、更新中断、1.0.0→1.0.1 升级
  通道未测；性能未测（TCG 数据无参考价值）；PPPoE、
  策略路由/QoS、多 WAN 实际故障切换、网桥 VM 验证、
  DHCPv6-PD（IPv6 只有 SLAAC）、APT 更新回滚未完成；
  1.0.1 qcow2 为增量注入重打包镜像，非干净环境从零重建；
  ISO 只测了 20GB 虚拟盘一种容量；以及上文各 Manager
  标注的未实现项。

## 仓库结构

```text
panel/    管理后端 + frontend/（Vue 3，单二进制内嵌前端）
center/   MoyeOS Center 独立窗口（Tauri 2 + Vue）
netd/     网络核心守护进程（白名单 IPC、配置生成/回滚）
apps/     应用 bundle（Center 与四个 Manager、示例应用）
internal/ 应用框架与 IPC 契约
deploy/   systemd 单元
image/    镜像/ISO 构建脚本、preseed、VM 验收脚本
docs/     各阶段报告、安全审计、真机测试清单
```

## 版本历史

- **1.0.1**：桌面图标各应用独立化+桌面短名
  防截断；Docker Manager 经 `sg` 以 docker 组重执行；
  SSH/xrdp 默认关闭、Center 内开关；panel Host/Origin 白名单；
  账号初始化与网络初始化分离（首次向导分配 WAN/LAN，接口为空/
  DHCP 关闭时不宣称路由已初始化）；NIC 所有权划分
  （WAN/LAN 归 systemd-networkd、Wi-Fi/未分配归 NetworkManager、
  docker0/veth*/br-* 归 Docker，见 `docs/network-ownership.md`）；
  OpenAPI JSON 规格在 `/openapi.json`（无 Swagger UI，
  `/docs`、`/swagger` 等返回 404 JSON，不回落 SPA）；
  目录权限逐个定（`/etc/moyeos` 0750 等，见
  `docs/security-audit.md` 权限表）。
  远程桌面独立会话（本地/RDP 双 XFCE 会话共存）、启动器登录时
  幂等信任、nft 流量计数、ISO 改 rootfs 解包方案并实测
  BIOS/UEFI 完整安装+启动。详见 `CHANGELOG.md` 与
  `docs/1.0.1-network-acceptance.md`。
- **1.0.0**：Phase 7 发行版。全量 debootstrap 构建 qcow2 +
  离线安装 ISO；IPv6 SLAAC 修复；系统更新/备份恢复/日志；
  安全审计整改。VM 39 项验收全过，真机待验。
- **0.5.0**：Center 网络 GUI + 四个 Manager 应用（VM 31/32，
  IPv6 SLAAC 客户端未过，1.0.0 已修复）。
- **0.4.0**：应用框架 + Network Core（双网卡路由 VM 实测）。
- **0.3.0**：安全基础、Tauri 独立窗口 Center、netd 骨架。
- **0.2.0**：开机即用预装镜像 + 只读面板（历史版本，含公开默认密码）。
- **0.1.0**：Debian netinst 重制安装 ISO（历史版本）。

> 1.0.1：局域网 Web 管理默认开启——无显示器时用局域网其他设备浏览器打开
> `http://<MoyeOS的LAN-IP>:8090` 即可管理（含首次初始化，初始化后 setup 接口关闭）；
> 管理 API 必须登录，WAN 公网来源一律拒绝，Host/Origin 白名单防 DNS rebinding；
> Center 系统页可关闭局域网 Web。SSH/xrdp 默认关闭，系统页可开启（仅建议局域网）。

> UI 统一：本地 Tauri Center 窗口与局域网浏览器（PC/手机）加载同一份前端、
> 同一套后端 API/登录/业务逻辑，仅做响应式适配，不存在第二套远程界面；
> 一处改配置另一处即时可见，关闭 Center/退出桌面不影响远程 UI 与路由核心。
