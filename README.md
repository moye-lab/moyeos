# MoyeOS

MoyeOS 是一个**个人开发项目**：基于 Debian 13 + XFCE 的桌面系统，配上自研的
Web 管理面板，做成**开机即用的预装镜像**——导入虚拟机（或写入旧笔记本硬盘），
开机直接进登录界面，不走安装器、不选镜像源、不分区、不在线下载上千个软件包。

## 系统定位

先把定位说清楚，避免误会：

- 这是 **Debian 衍生系统 + 自有管理面板**，不是从零开发的操作系统内核，
  也不是面向公众的发行版。本仓库是它的**开发仓**：源码、镜像构建脚本、
  开发报告都在这里，镜像文件放在 Release 里。
- 目标用户只有一个人：作者自己。运行环境先是飞牛 NAS 虚拟机，
  之后是家里一台闲置旧笔记本（宏碁 EC-471G，i3 / 10GB / 120GB SSD）。
- 核心诉求是「把想法做出来」：一个自己能掌控、开箱即用、带自有面板的
  个人桌面系统。复杂度由镜像构建阶段吃掉，使用阶段只剩开机和登录。
- 当前阶段**不做**：应用商店、路由模式、ARM64 适配、公开发行。
  这些在最初的任务书里出现过，评估后已明确收窄，见开发报告。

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

## 安全边界

- 面板 v0.1.0 **没有登录鉴权**，只允许在可信局域网使用，禁止暴露公网。
  加入任何写操作之前必须先加鉴权。
- xrdp 不要把 3389 直接暴露公网；不在局域网时走已有的远程路线，
  且只在临时测试时开启映射。
- docker 组权限等同 root，只限自己使用。
- 默认密码是公开写在本文档里的，镜像只供个人测试，登录后立即修改。

## 仓库结构

```text
panel/    管理面板源码（Go 后端 + Vue 3 前端，单二进制内嵌前端）
image/    镜像构建脚本（预装 qcow2 构建、0.1.0 ISO 制作、preseed）
docs/     开发报告
```

## 版本历史

- **0.2.0**（2026-12-09）：预装 qcow2 磁盘镜像，开机即用。
  QEMU 实测 Legacy BIOS 与 UEFI 双启动通过，面板与 SSH 可用。
- **0.1.0**（2026-12-09）：安装 ISO（Debian netinst 重制 + preseed）。
  飞牛虚拟机实测暴露三个问题：预设国外镜像源连不上需手动换源、
  安装器步骤多、在线下载 1344 个包极慢。由此改走预装镜像形态，
  ISO 形态不再继续。

详细过程、验证结果与已知限制见 `docs/development-report.md`。
