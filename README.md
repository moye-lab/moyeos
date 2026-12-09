# MoyeOS

MoyeOS 是以**网络路由为核心**、以**本地可视化桌面为主要交互方式**、
以**模块化应用为扩展方式**的 Linux 网络操作系统（Debian 13 衍生）。

它不沿用传统软路由的设计：笔记本自己的屏幕、键盘、触摸板就是
完整的管理界面——开机进图形登录与 XFCE 桌面，本地打开 MoyeOS Center
完成 WAN/LAN、DHCP、防火墙、端口转发等全部日常管理；
远程 Web 管理只是辅助，没有第二台电脑、没有外接显示器也能独立使用。
路由核心独立后台运行，桌面退出或管理中心崩溃不影响网络转发。

## 系统定位

- 这是 **Debian 衍生系统 + 自有网络核心与管理中心**，
  不是从零开发的操作系统内核。本仓库是它的**开发仓**：
  源码、镜像构建脚本、开发报告都在这里，镜像文件放在 Release 里。
- 首发目标：x86-64 笔记本与普通 PC。先飞牛 NAS 虚拟机验证，
  再上闲置旧笔记本（宏碁 EC-471G，i3 / 10GB / 120GB SSD）真机验证。
- 当前 0.2.0 是**阶段性验证形态**：开机即用预装镜像 + 只读管理面板，
  已实测进桌面、面板数据正常；路由核心与完整本地管理按
  `docs/product-direction-and-gap-report.md` 的方案与差距报告分阶段实施，
  未实现的功能不冒充已实现。
- 复杂度由镜像构建阶段吃掉：导入虚拟机（或写入旧笔记本硬盘），
  开机直接进登录界面，不走安装器、不选镜像源、不分区、
  不在线下载上千个软件包。

## 当前版本：0.2.0 预装镜像

`MoyeOS-0.2.0-amd64.qcow2`（Release 附件，虚拟容量 20GB，导入后可扩容，
首次开机自动扩根分区）。因单文件超过 Cloudflare 上传上限，Release 里以
90MB 分片形式存放，下载后合并并校验 SHA256：

```text
821a47a8d1c1ba0fdfab60fd3be40aea2ba1fdf54fc1ee25bfeddce56c459a3b
```

预装内容（全部开机自启，零手动配置）：

- XFCE 完整桌面、中文界面、Asia/Shanghai、主机名 `moyeos`
- Fcitx5 中文输入法 + Noto CJK 字体、Firefox ESR
- NetworkManager（DHCP 自动联网）
- Docker（docker.io + docker-compose，用户已在 docker 组）
- xrdp 远程桌面、OpenSSH、curl、sudo
- MoyeOS 管理面板（端口 8090，桌面有快捷方式）
- apt 源预设中科大镜像 `mirrors.ustc.edu.cn`
- 默认账号 `moye` / `moyeos`（sudo + docker 组），root 锁定；登录后请改密码
- Legacy BIOS 与 UEFI 双启动；machine-id 与 SSH host key 首次开机自动生成

## Phase 1（开发分支 phase-1，未发布）

安全基础 + Center 框架 + netd 骨架：无默认密码（首次开机桌面自动登录，
在本地 Center 设置管理员/系统密码后自动关闭自动登录）、panel 只监听
127.0.0.1:8090 且全部 API 鉴权、netd 白名单 IPC（不改真实网络）。
详见 `docs/phase1-security-report.md`、`docs/phase1-architecture.md`、
`docs/phase1-test-report.md`。下方 0.2.0 说明为历史版本，默认密码仅适用于它。

## 安全边界（0.2.0 历史版本）

- 面板 v0.1.0 **没有登录鉴权**，只允许在可信局域网使用，禁止暴露公网。
- xrdp 不要把 3389 直接暴露公网；不在局域网时走已有的远程路线，
  且只在临时测试时开启映射。
- docker 组权限等同 root，只限自己使用。
- 默认密码是公开写在本文档里的，镜像只供个人测试，登录后立即修改。

## 仓库结构

```text
panel/    MoyeOS Center 后端 + frontend/（Vue 3，单二进制内嵌前端）
netd/     网络核心守护进程（白名单 IPC，Phase 1 不改真实网络）
internal/ panel 与 netd 共用的 IPC 契约
deploy/   systemd 单元
image/    镜像构建脚本（预装 qcow2 构建、0.1.0 ISO 制作、preseed）
docs/     开发报告与 Phase 1 报告
```

## 版本历史

- **0.4.0**（phase-2-3 分支，未发布）：应用框架（manifest/注册表/
  安装卸载生命周期、Center 预装注册、示例应用 moyeos-hello）+
  Network Core（systemd-networkd 路由接口、NM unmanaged、dnsmasq
  DHCP/DNS、nftables NAT/基础防火墙、校验/备份/健康检查/自动回滚、
  开机恢复）。QEMU 三机拓扑实测：客户端 DHCP/DNS/NAT、杀 panel
  转发继续、坏配置回滚、重启恢复全过。详见
  `docs/phase2-3-report.md`。真机未测。
- **0.3.0**（phase-1-v1 分支）：安全基础、Tauri 独立窗口 Center、netd 骨架。
- **0.2.0**（2026-12-09）：预装 qcow2 磁盘镜像，开机即用。
  QEMU 实测 Legacy BIOS 与 UEFI 双启动通过，面板与 SSH 可用。
- **0.1.0**（2026-12-09）：安装 ISO（Debian netinst 重制 + preseed）。
  飞牛虚拟机实测暴露三个问题：预设国外镜像源连不上需手动换源、
  安装器步骤多、在线下载 1344 个包极慢。由此改走预装镜像形态，
  ISO 形态不再继续。

详细过程、验证结果与已知限制见 `docs/development-report.md`。
