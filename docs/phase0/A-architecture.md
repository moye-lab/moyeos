# A. MoyeOS v1.0 总体架构设计

日期：2026-12-09 · Phase 0 · 状态：待审查，未实施

## 产品定义（任务书定案）

以网络路由为核心、本地可视化桌面为主要交互、独立桌面应用为扩展的
Linux 网络操作系统。笔记本/PC 本地完整桌面，双击桌面图标打开独立
应用窗口完成网络配置、系统与应用管理；不要求 SSH、命令行、改配置
文件，不要求第二台电脑。浏览器 Web 面板不是桌面体验的替代品。

参考 iNextOS 仅限功能组织思路（桌面入口、应用商店一键装、路由功能
清单组织方式）；其形态是浏览器多窗口桌面，与 MoyeOS「本地真实桌面 +
独立应用窗口」明确不同，不复制其结构（来源见文末）。

## 分层架构

```text
1 Desktop Layer     Debian 13 / XFCE / LightDM / 启动器 / 桌面图标 / 系统设置
2 Application Layer Center / Mihomo Mgr / Docker Mgr / AdGuard Mgr /
                    WireGuard Mgr / Application Center（独立窗口进程）
3 Management Layer  Management API / 认证 / 授权 / 应用生命周期 /
                    配置管理 / 日志
4 Network Layer     Network Controller / 接口 / WAN-LAN / DHCP-DNS /
                    NAT / 防火墙 / 路由 / 流量监控
5 System Services   systemd / 网络后端(NM 或 networkd,见 E) / nftables /
                    dnsmasq / Docker Engine
6 Linux Kernel      网络栈 / 转发 / 路由表 / Netfilter
```

硬性边界：桌面与路由服务分离；应用窗口与后台服务分离；管理 API 与
特权网络操作分离；应用独立配置/数据目录；核心服务 systemd 管理；
前端不执行任意 root 命令；特权操作经受控 API/IPC；本地应用不依赖
浏览器与外网。

## 独立桌面应用模型

每个应用 = 独立进程 + 独立窗口 + 独立图标 + 菜单入口 + 窗口标题 +
最小化/最大化/关闭 + 离线启动 + 与后台服务独立通信。
不接受：只开 Firefox、浏览器标签、跳转远程 IP、网页快捷方式、
多图标打开同一通用网页。Web 技术可作界面实现，但必须真桌面集成
（框架选型见 D，推荐 Tauri 2 + Vue，Center 先行验证）。

## 应用包规范（初期 DEB/APT，不自创包格式）

每应用必须声明：应用 ID、名称、版本、图标、桌面入口（.desktop）、
主程序、后台服务定义（systemd unit，如需要）、权限声明、依赖清单、
配置目录、数据目录、日志目录、DEB 包、卸载逻辑、更新策略。
应用中心是图形化目录与管理界面，底层用 APT/DEB 成熟机制；
安装流程含版本/依赖检查、签名与完整性验证、服务注册、菜单与桌面
图标创建；卸载停服务、删程序与入口、询问保留配置/数据、
不得误删其他应用数据；更新含版本检查、完整性验证、失败恢复。

## 目录规范

```text
/etc/moyeos/                  系统级配置（root 写，644/600 分级）
/etc/moyeos/apps/<app-id>/    应用配置
/var/lib/moyeos/              系统状态（配置备份、回滚快照）
/var/lib/moyeos/apps/<app-id>/ 应用数据（应用间隔离）
/var/log/moyeos/              日志（或 journald 统一，文件为辅）
/usr/lib/moyeos/              内部程序与 IPC 契约版本文件
/run/moyeos/                  Unix socket（权限 660，组 moyeos）
~/.config/moyeos/             桌面用户偏好（非特权）
```

## 模块依赖图

见 G-module-dependencies.md（mermaid）。

## 首发范围与非目标

首发：x86-64、Debian 13、XFCE、完整本地桌面、基础路由、独立应用
框架、Center、应用中心、图形化安装 ISO、QCOW2。
非首发阻塞：NAS 存储、媒体中心、虚拟机平台、计费、企业集群、
K8s、多节点、全型号笔记本兼容保证。ARM64 后续。

## 来源

- iNextOS 产品组织（浏览器桌面、应用商店、路由功能清单）：
  https://www.inextos.com/llms.txt
  https://www.inextos.com/products/inextos
  （仅作功能组织参考；其浏览器桌面形态为本项目明确不采用的方向）
