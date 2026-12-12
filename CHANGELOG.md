# Changelog

## 1.0.2（未正式发布，真机测试交付）

- 三种网络模式：主路由（双网卡）/ 旁路由（单网卡，同网段转发+
  NAT，客户端网关指向 MoyeOS）/ 桌面；远程改可达性强制 180 秒
  确认窗口（重启不重发、超时自动恢复）；IP 冲突/网关预检拦截。
- 深蓝桌面：原生双 xfce4-panel 左应用栏（图标+完整名称）+底部
  Dock/tasklist、状态组件、统一启动器与单实例、未安装 Manager
  灰显；登录界面预选 moye 用户。
- 安全：Host 域名白名单可在 Center 系统页设置（保存即生效，
  不再手写 systemd 配置）；应用 bundle 整包校验（manifest 文件
  清单 SHA256、夹带文件拒绝、大小上限）；构建指纹全覆盖、过期
  缓存默认停、镜像内 build-info.json。
- 修复一批真 VM 抓到的潜伏 bug：Docker 在跑时端口转发/容器
  出网与 DNS、切桌面 DHCP 地址不撤、LAN 无链路本地致 SLAAC
  失效、回滚后无 IPv4、向导被刷新踢出等（见 stage3 日志）。
- 未做/限制：可选自签 HTTPS 延期；应用签名仅设计；72 小时
  长跑与真机结论待补，不冒充已通过。

## 1.0.1（2026-12-11）

1.0.0 用户虚拟机实测 + 独立审计后的整改版。1.0.0 Release 保留为历史版本，不覆盖。

### 发行文件

| 文件 | 大小 | SHA256 |
|---|---|---|
| `MoyeOS-1.0.1-amd64.qcow2` | 1,841,823,744 字节 | `6cb7d1959141be630487934e38e5985db86115a6b042c3309a0a591518ed3785` |
| `MoyeOS-1.0.1-amd64.iso` | 2,681,733,120 字节 | `c2d2cfbcb06014f3c188978adabeb4f59e5ae68864f5641fa3504f16bd04d28d` |

GitHub Release 提供完整 qcow2 单文件；ISO 超过 GitHub 单资产 2GB 上限，
只在 Gitea Release 以分片提供（qcow2 `part00`–`part19`、ISO `part00`–`part28`，
按序号拼接后校验上表 SHA256）。

### 修复与整改

- **网络初始化状态**：账号初始化与网络初始化分离。接口为空 / DHCP 关闭时
  界面明确显示路由尚未初始化及原因，首次向导引导分配 WAN/LAN；配置保存后
  验证写入磁盘并应用成功，失败显示具体原因并自动回滚。
- **网卡所有权**：WAN/LAN 路由接口归 systemd-networkd、Wi-Fi/未分配归
  NetworkManager、docker0/veth*/br-* 归 Docker，单所有者不抢网卡
  （`docs/network-ownership.md`）。
- **局域网 Web 管理（统一 UI）**：默认开启，无显示器时局域网设备浏览器打开
  `http://<MoyeOS的LAN-IP>:8090` 即可管理（含首次初始化，初始化后 setup
  接口关闭）。本地 Tauri Center 与浏览器加载同一份前端、同一套后端
  API/登录/业务逻辑，仅响应式适配；管理 API 必须登录，WAN 公网来源拒绝，
  Center 系统页可关闭局域网 Web。
- **远程桌面**：根因是本地与 RDP 的 XFCE 会话同用户共用
  `/run/user/1000/bus` 冲突退出；xrdp 改独立 runtime/D-Bus 会话，
  完整登录实测存活 75 秒以上、双会话共存。SSH/xrdp 默认关闭，
  Center 系统页手动开启。
- **桌面**：Center 与四个 Manager 独立图标 + 桌面短名防截断；启动器在
  登录时幂等标记已信任，不再弹「未信任的程序启动器」；账号组
  （docker/moyeos）首次登录即生效，Docker Manager 另有 `sg` 重执行兜底；
  应用管理页已安装应用不再显示安装按钮；网络接口表格不再挤压换行。
- **安全**：panel Host/Origin 白名单防 DNS rebinding 与跨源请求；
  目录/文件权限逐个定（`/etc/moyeos` 0750、`netd.json` 0600、
  netd/docker socket 0660 等，修复 ConfigurationDirectory 权限警告，
  不做整目录 755/777）；`/openapi.json` 返回真实 JSON 规格，
  `/docs`、`/swagger` 等返回明确 404，不再回落 SPA 页面冒充 API 文档。
- **路由证据**：nft forward/masquerade 规则加流量计数器；版本报告统一
  1.0.1（os-release、更新/备份 API）。
- **ISO 安装器**：dd 分区镜像覆写方案不可行（安装器持有 base 系统打开
  文件，覆写会被游离元数据回写损坏），改为 rootfs 解包到已挂载目标；
  借 base 系统 GNU tar；分区配方加 BIOS Boot Partition；GRUB/完整性
  失败即中止并保留安装日志到目标 `/var/log`。BIOS 与 UEFI 完整安装 +
  目标盘启动均已在虚拟机实测 PASS。
- **构建依赖**：依赖清单、核心程序固定版本 + SHA256、缺文件停止构建
  （见 `image/BUILD-DEPS.md`）。

### 已知限制 / 未测试（不标记通过）

- ISO 安装尾声 Debian 安装器可能弹 “Media change / Please insert the
  media labeled Debian NETINST” 对话框，**直接按回车**即可继续；
  彻底无人值守抑制未做，安装器自己重启进新系统的那一跳未自动化实测。
  ISO 装出的系统只验了开机与面板健康，桌面/双网卡路由证据来自同源
  qcow2；ISO 只测了 20GB 虚拟盘一种容量。
- 72 小时稳定性未启动；真实硬件（宏碁 EC-471G）与 Wi-Fi 所有权未测；
  性能未测。
- WAN 地址实际变化未诱发验证（DHCP 失效/恢复、网关丢失、DNS 上游失效、
  LAN 断线恢复、坏配置回滚已实测）。
- 应用签名仓库/升级/失败回滚/仓库不可用未实现或未测（本地 bundle）；
  备份恢复全程、dnsmasq 崩溃恢复、断电/反复重启/磁盘满/配置损坏、
  更新中断、1.0.0→1.0.1 升级通道未测——1.0.1 请全新安装/换镜像，
  网络配置可先用 Center 备份 JSON 导出再导入（备份不含密码/私钥/
  应用数据，见 README）。
- 1.0.1 qcow2 为增量注入重打包镜像，非干净环境从零重建。
- PPPoE、策略路由/QoS、多 WAN 实际故障切换、网桥 VM 验证、
  DHCPv6-PD（IPv6 只有 SLAAC）、APT 更新回滚未完成；各 Manager
  未实现项见 README。

### 验收

双网卡三机拓扑 49/49、图形启动、局域网统一 UI、xrdp 完整登录、
权限/OpenAPI、故障注入、ISO BIOS/UEFI 安装+启动，分类证据见
`docs/1.0.1-network-acceptance.md`（自动化 / VM / LAN 客户端 /
真实硬件 / 未测试严格区分）。

## 1.0.0（2026-12-10）

首个发行版：Debian 13 + XFCE 完整桌面、路由核心、Center + 四个
Manager 独立应用、预装 qcow2 + 离线安装 ISO。VM 39 项验收全过；
ISO 完整安装当时未验证（1.0.1 已修复并实测），真机待验。
