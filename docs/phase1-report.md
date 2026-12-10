# MoyeOS Phase 1 报告（基础系统 + Phase 2 框架地基）

日期：2026-12-09。分支：phase-1-v1（基于 phase-0-v1）。
状态用语严格区分：已实现 / 已编译 / 自动化测试通过 /
虚拟机实测通过 / 真机实测通过。

## 半成品复用决策（phase-1 分支 1a1018f）

审查后整体复用（cherry-pick 至 phase-1-v1），理由：设计与
Phase 0 安全模型一致且测试通过。复用内容：

- panel 鉴权与首次初始化（PBKDF2-HMAC-SHA256 210k 迭代、
  回环限制、登录锁定、HttpOnly 会话 Cookie）；
- panel 默认监听 127.0.0.1:8090；
- netd 白名单 IPC（Unix socket、固定 argv 的 chpasswd/usermod、
  无任意 shell）、配置模型与备份/校验/应用/回滚存储机制；
- Center 前端左侧导航框架（本阶段由 11 页扩为任务书 16 页：
  系统概览/网络接口/WAN-LAN/DHCP/DNS/防火墙/NAT/端口转发/
  路由管理/VLAN/网桥/在线设备/流量监控/网络诊断/应用管理/
  系统管理；概览与接口为真实数据，其余明确显示开发中）；
- 镜像构建脚本的无默认密码/自动登录初始化设计。

修正项：桌面入口原为 xdg-open 打开浏览器（违反独立窗口要求），
改为 /usr/local/bin/moyeos-center；构建脚本路径改为仓库相对；
版本号统一 0.3.0；镜像预装 libwebkit2gtk-4.1-0、dnsmasq、
nftables（dnsmasq 默认禁用，Phase 3 由 Network Controller 管理）。

## 独立桌面窗口（Tauri 2 可行性证据）

沙箱实测：apt 安装 libwebkit2gtk-4.1-dev 成功，rustup 安装
Rust stable 成功，`cargo build --release` 构建 moyeos-center
成功（9m22s，二进制 8.1MB）。Xvfb 下启动 Center 独立窗口
进程存活（RSS 约 141MB），窗口加载本机 panel
http://127.0.0.1:8090。结论：Tauri 2 路线在沙箱**已编译、
沙箱窗口实测通过**；真机资源占用与桌面集成**未测试**。

Center 形态：独立进程/独立窗口/独立图标/桌面与菜单入口
（moyeos-center.desktop），关闭窗口不影响 panel/netd。
前端资产由 panel 内嵌提供（同源 Cookie 鉴权），不依赖外网。

## 安全基础

见 docs/phase1-security-report.md。无公开默认密码、首次启动
初始化、panel 仅回环、IPC 白名单，本阶段未开放网络写操作。

## 测试

- Go 单元测试：`go test ./...` panel 与 netd 均 ok，
  `go vet ./...` 通过。
- 前端构建：Vite build 成功。
- 沙箱运行：health 返回 setup_required=true；
  未初始化时 system/info 返回 409。

## 镜像与虚拟机验证

镜像：MoyeOS-0.3.0-amd64.qcow2，1,798,373,376 字节，
SHA256 ca1fdbf2a5af288362e7d9a46b4fa6b19f2945166d154827abeb5d7965aecca9
（未覆盖 0.2.0）。构建复用缓存 rootfs 并注入新 panel/netd/
Center 二进制；全新构建路径已在构建脚本中更新。

QEMU 虚拟机实测（overlay，原镜像未污染）：

- Legacy BIOS 启动，systemd 串口日志确认
  moyeos-netd.service、moyeos-panel.service 均 Started，
  lightdm 启动中；
- panel 运行期间 hostfwd 外部连接 8090 失败，证明仅回环监听；
- 客户机内（init=/bin/bash）确认 Center 二进制与
  .desktop 入口存在、Exec=/usr/local/bin/moyeos-center、
  PRETTY_NAME=MoyeOS 0.3.0、netd socket
  /run/moyeos/netd.sock（root:moyeos 0660）、
  panel 监听 127.0.0.1:8090；
- 客户机内完整流程实测通过：health setup_required=true；
  未初始化访问 system/info 返回 409；POST /setup 返回
  setup_done/system_password_set/autologin_removed 均为 true；
  登录后 system/info 返回 MoyeOS 0.3.0 真实数据；
  netd/status 经 IPC 返回 setup_done=true；
  错误密码登录返回 401；初始化后 moye 加入 docker 组；
- 桌面 GUI 内双击打开 Center 未在虚拟机实测（沙箱 Xvfb
  窗口存活已测），真机未测试。

## 未完成事项

- Phase 3：Network Controller 真实网络配置（networkd 后端、
  WAN/LAN、DHCP/DNS、NAT、防火墙、回滚实测）未开始；
  netd 本阶段只做配置存储与 IPC，不改真实网络。
- Phase 2 完整应用框架（应用注册/安装/卸载/应用中心）未做，
  本阶段仅 Center 单应用地基。
- 真机（EC-471G）全部硬件未测试。
- 图形化安装 ISO、系统更新、签名未做（Phase 7）。
- Center 前端资产内嵌进 Tauri 二进制（当前由 panel 提供）
  为后续优化项。
