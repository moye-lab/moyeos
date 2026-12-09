# Phase 4 + Phase 5 报告（MoyeOS 0.5.0）

状态分级：已实现 / 已编译 / 自动化测试通过 / 虚拟机实测通过 / 真机实测通过。
真机（Acer EC-471G）未测，属 Phase 6，擦盘前须单独确认并提醒备份。

## 镜像

- `MoyeOS-0.5.0-amd64.qcow2`，1,840,971,776 字节，虚拟容量 20 GiB
- SHA256 `8bf27fcf0cfa5d6f7f95d86b0fe164228f61f1b1a8fad34ef5f82923db85b641`
- `qemu-img check` 无错误
- 构建方式：增量注入（`image/inject-into-root.py` 把新 panel/netd/应用包/核心注入 0.4.0 根文件系统后重组装），与 0.4.0 相同做法；`image/build-disk-image.sh` 已同步 0.5.0 内容但本轮未从零 debootstrap 重跑——如实标注，未验证全量构建。
- VM 验收用同内容加串口 root 自动登录的测试镜像（`--test-autologin`），正式镜像无此后门。

## Phase 4 Center 网络 GUI

全部页面真实数据 + 应用流程（登录鉴权、白名单 IPC、备份/健康检查/自动回滚沿用 Phase 3）：

| 项 | 状态 |
|---|---|
| 防火墙：nftables 规则查看 + 自定义规则（input/forward、accept/drop、proto/src/dst_port） | 虚拟机实测通过（规则出现在 nft 表与 API 返回） |
| NAT/端口转发 DNAT | 虚拟机实测通过（上游经 WAN:18080 到达 LAN 客户端 18082 服务） |
| 静态路由 | 虚拟机实测通过（10.10.0.0/16 via 192.168.50.254 出现在路由表） |
| 在线设备（DHCP 租约 + ARP 合并） | 虚拟机实测通过（API 显示客户端租约） |
| 流量监控（接口计数器 + 刷新速率） | 已实现、已编译；页面未在 VM 内人工点验 |
| 网络诊断 ping/DNS/traceroute（固定 argv，无任意 shell） | 虚拟机实测通过（ping、DNS 经 API 返回） |
| IPv6 基础（LAN ULA 地址 + dnsmasq RA/DHCPv6 stateless） | LAN 地址与 RA 配置虚拟机实测通过；客户端 SLAAC 地址获取**未通过**（见下） |
| VLAN | 虚拟机实测通过（ens4.10 + 192.168.60.1/24） |
| 网桥 | 配置生成已实现、自动化测试通过；VM 未验 |
| 多 WAN/故障切换 | 配置模型 + 备 WAN RouteMetric=200 生成已实现、自动化测试通过；实际切换未验 |
| 路由/DHCP/DNS/NAT 回归 | 虚拟机实测通过（客户端 DHCP、经 NAT 访问上游、DNS 转发） |

未实现并在界面标注开发中：PPPoE、策略路由、QoS、历史流量、系统更新/应用仓库/签名/备份恢复（Phase 7）。

### IPv6 SLAAC 未通过说明

dnsmasq 日志确认 RA 已启用（`router advertisement on ens4`），LAN 侧 fd00:50::1/64 正常；但测试客户端（init=/bin/bash + dhcpcd）在 accept_ra=2 并等待 30 秒后仍只有 fe80 地址。原因未定位（可能与 ra-stateless,slaac 的前缀通告方式或客户端 dhcpcd 行为有关），不冒充通过，后续单独排查。

## Phase 5 四个 Manager 应用

经 Phase 2 应用框架安装（桌面图标、独立 GTK 窗口、后端 systemd 服务、卸载清理）：

| 应用 | 状态 |
|---|---|
| Mihomo Manager | 虚拟机实测通过：安装、服务、核心 API 127.0.0.1:9090/version 返回 v1.19.34、独立窗口启动、关 GUI 服务存活。默认配置仅监听 127.0.0.1:7890/9090、DNS 关闭、无 TUN，不接管系统流量/DNS |
| Docker Manager | 虚拟机实测通过：安装、独立窗口、测试容器经 Docker Unix socket API 列出（GUI 同一路径；未人工看 GUI 列表）。界面明示 docker 权限等同 root |
| AdGuard Manager | 虚拟机实测通过：安装、独立窗口、默认禁用（无进程、无 5353 监听、不碰 53）、卸载干净。启用流程（5353 + Web 127.0.0.1:3000）未用真实核心验 |
| WireGuard Manager | 虚拟机实测通过：安装、独立窗口、经 netd 白名单 IPC 创建 wg0（10.8.0.1/24）并启动、接口存在。默认不改默认路由 |

预装核心（镜像内 `/usr/local/bin/`）：

- Mihomo Meta v1.19.34（linux amd64 compatible），SHA256 `5b6644c487e5dffae86b0e0e9bb5cec445579a3a9d03977c09576fee2aeefc01`
- AdGuard Home v1.0.2（上游 --version 输出），SHA256 `0efd9ef6ab5e87568ce9d52553cb827d83361a287e82b43376efdd84a81f1ab2`
- wireguard-tools、traceroute 取自 Debian trixie 软件包

未实现：Mihomo 订阅/延迟测速、Docker 创建/删除/拉取/compose、AdGuard 过滤器管理、WireGuard peer 管理/配置导入 GUI/二维码、应用目录/升级/签名/DEB 生命周期。

## VM 验收证据（最终一轮，32 项）

PASS：upstream_ready、router_boot、panel_0_5_0、setup、apply_phase4_config、lan_and_wan、ipv6_lan_addr、static_route、vlan_iface、custom_fw_rule、client_dhcp、client_nat_dns、devices_shows_lease、firewall_api_rules、diagnose_ping_dns、apply_port_forward、port_forward_reaches_client、install×4、mihomo_core_api、adguard_default_disabled、window×4、service_survives_gui_close、docker_test_container_listed、wireguard_tunnel_up、uninstall_adguard_clean、routing_still_works。
FAIL：client_ipv6_slaac（见上）。

验收脚本 `image/vm-acceptance-phase45.py`（三 VM 拓扑：上游 DHCP/DNS/HTTP — 路由器双网卡 — LAN 客户端）。

## 自动化测试

- `go vet ./...` 通过
- `go test -count=1 ./...` 通过（internal/apps、netd、panel）
- 四个 Manager `--selftest` 均 exit 0
- 前端 `npm run build` 通过（panel 内嵌）

## 安全边界

- 前端不执行任意 root/shell；特权操作经 netd 白名单 IPC（新增 get_devices/get_firewall/diagnose/service_control/wg_*，参数严格校验、固定 argv）
- service_control 仅允许 `moyeos-app-<合法id>` 与 docker/moyeos-dnsmasq/moyeos-nftables
- WireGuard 配置 0600、名称白名单、无默认路由 AllowedIPs
- 面板仍仅本机访问 + 登录鉴权；远程 API 默认不对所有网卡开放

## 未完成清单

1. IPv6 客户端 SLAAC 未通过，待排查
2. 网桥 VM 验证、多 WAN 实际故障切换验证
3. AdGuard 真实启用、Mihomo 订阅/测速、Docker 写操作扩展、WG peer/导入
4. 全量 debootstrap 构建未重跑（增量注入）
5. Phase 6 真机 EC-471G 全部未测；Phase 7 图形安装 ISO/更新/签名/备份恢复未做
