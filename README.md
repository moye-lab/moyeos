# MoyeOS

MoyeOS 是以**网络路由为核心**、以**本地可视化桌面为主要交互方式**、
以**独立桌面应用为扩展方式**的 Linux 网络操作系统（Debian 13 衍生）。

普通笔记本或 PC 装上 MoyeOS，开机直接进入本地完整图形桌面，
双击桌面图标打开独立应用窗口，用自己的屏幕、键盘和触摸板完成
网络配置、系统管理与应用管理。不要求日常使用 SSH、命令行或
手动改配置文件，也不要求连接第二台电脑。路由核心独立后台运行，
桌面退出、管理中心关闭都不影响网络转发。

## 当前版本：1.0.0

两种发行形式（x86-64）：

| 形式 | 文件 | 大小 | SHA256 |
|---|---|---|---|
| 预装虚拟机镜像 | `MoyeOS-1.0.0-amd64.qcow2` | 1,837,629,440 字节 | `3b990760b37cda47f1a9bdcb31e458fa8f34c7ee33ba54183fad34a01ad2c5f8` |
| 图形安装 ISO | `MoyeOS-1.0.0-amd64.iso` | 2,829,811,712 字节 | `cab7faab945609892fbd3095c5fd188a93f7619bf72c36b5b31d6311759ceae6` |

### 安装方式一：QCOW2（虚拟机，推荐先试）

1. 把 qcow2 导入飞牛 NAS / PVE / QEMU 虚拟机（2 核、4GB 内存起，
   双网卡：WAN + LAN；Legacy BIOS 与 UEFI 均可）。
2. 开机自动进 XFCE 桌面（首次自动登录），双击桌面
   **MoyeOS Center** 图标，按提示设置管理员密码完成首次初始化
   （无默认密码，初始化后自动登录关闭）。
3. 在 Center 的 WAN/LAN 页分配网卡角色并应用，LAN 设备即可
   自动获取 IP、解析 DNS、经 NAT 上网。

### 安装方式二：ISO（真机/虚拟机安装）

1. ISO 写入 U 盘（Ventoy 或 dd），从 U 盘启动，选
   “MoyeOS 1.0.0 Install”。
2. 安装器只问目标磁盘（**所选磁盘将被清空，先备份**），
   全程离线，不下载软件包；时区预设 Asia/Shanghai，
   用户账号在首次开机初始化时创建。
3. 安装完成重启进桌面，同样双击 MoyeOS Center 完成初始化。

## 功能

- **桌面**：XFCE 完整桌面、中文界面与 Fcitx5 输入法、Firefox ESR、
  LightDM 图形登录；应用均为独立窗口（Tauri/GTK），不是浏览器标签。
- **MoyeOS Center**：系统概览、网络接口、WAN/LAN、DHCP/DNS、
  防火墙、NAT/端口转发、静态路由、VLAN、在线设备、流量监控、
  网络诊断、应用管理、系统管理（更新/备份恢复/日志）。
- **路由核心**：systemd-networkd 管路由接口、NetworkManager 管
  桌面/Wi-Fi 连接（单所有者，不抢网卡）；dnsmasq DHCP/DNS 转发、
  nftables NAT/防火墙、IPv4 转发、IPv6 SLAAC（networkd RA）；
  配置变更走校验→备份→应用→健康检查→失败自动回滚，重启自恢复。
- **首批应用**：Mihomo Manager、Docker Manager、AdGuard Manager、
  WireGuard Manager，应用中心安装后生成桌面图标与菜单入口，
  关窗口不停止后台服务，卸载不误删其他应用数据。
  各应用默认不接管系统流量/DNS/默认路由。
- **安全**：无公开默认密码，首次启动初始化；管理接口默认只监听
  127.0.0.1 且全部鉴权；特权操作经 netd 白名单 IPC，
  前端不执行任意 root 命令；远程管理默认不对所有网卡开放。
  详见 `docs/security-audit.md`。

## 验证状态（不冒充）

- 虚拟机实测通过：1.0.0 镜像三机拓扑 39 项验收全过
  （setup、DHCP/DNS/NAT、IPv6 SLAAC、端口转发、在线设备、
  四个 Manager 独立窗口、杀 panel 转发继续、重启恢复、
  更新/备份/日志 API）。详见 `docs/phase7-report.md`。
- 真机未测：宏碁 EC-471G 硬件适配按
  `docs/hardware-test-checklist.md` 逐项验收，擦盘前单独确认并备份。
- 已知未完成：PPPoE、策略路由/QoS、多 WAN 实际故障切换、
  网桥 VM 验证、应用仓库签名与 DEB 生命周期。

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

- **1.0.0**：Phase 7 发行版。全量 debootstrap 构建 qcow2 +
  离线安装 ISO；IPv6 SLAAC 修复；系统更新/备份恢复/日志；
  安全审计整改。VM 39 项验收全过，真机待验。
- **0.5.0**：Center 网络 GUI + 四个 Manager 应用（VM 31/32，
  IPv6 SLAAC 客户端未过，1.0.0 已修复）。
- **0.4.0**：应用框架 + Network Core（双网卡路由 VM 实测）。
- **0.3.0**：安全基础、Tauri 独立窗口 Center、netd 骨架。
- **0.2.0**：开机即用预装镜像 + 只读面板（历史版本，含公开默认密码）。
- **0.1.0**：Debian netinst 重制安装 ISO（历史版本）。
