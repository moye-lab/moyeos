# NIC 所有权划分（1.0.1）

每个接口只有一个管理者，禁止 systemd-networkd、NetworkManager、
Docker 多方抢同一接口。划分由 netd 生成文件持久化到 `/etc`，
重启后仍生效，不依赖桌面或 panel 启动。

| 接口类型 | 管理者 | 依据 |
|---|---|---|
| 已分配 WAN / WAN2 / LAN | systemd-networkd | `/etc/systemd/network/10-moyeos-{wan,wan2,lan}.network` 精确 `Name=` 匹配；同时写入 NetworkManager `unmanaged-devices` |
| VLAN 父口、网桥与成员口 | systemd-networkd | `20-moyeos-*.netdev/.network`；父口/网桥/成员口同样 NM unmanaged |
| Wi-Fi（`wl*`） | NetworkManager | 不生成 networkd 文件、不进 unmanaged 名单；校验拒绝分配为 WAN/WAN2/LAN（可作 `local` 本机上行） |
| 未分配 / `local` / `unused` 有线口 | NetworkManager | 同上：无 networkd 文件、不进 unmanaged 名单 |
| `docker0`、`veth*`、`br-*`（Docker 自定义网桥） | Docker | 恒写入 NM `unmanaged-devices` 模式（镜像/安装器预装 `deploy/10-moyeos-unmanaged.conf`，netd apply 时重生成并加入已分配路由口）；校验拒绝分配为 WAN/WAN2/LAN 或网桥成员；networkd 只精确匹配已分配口名，不会接管 |
| `lo` | kernel | 校验拒绝分配为路由口 |

## 应用与重启顺序

- apply：写生成文件 → 回读校验落盘内容 → 后端语法校验 →
  重启 NetworkManager（释放已 unmanaged 的路由口）→
  enable + 重启 systemd-networkd（接管路由口）→ dnsmasq /
  nftables → 健康检查；失败自动回滚快照并按恢复形态重启后端。
- 重启：生成文件在 `/etc` 持久化；`systemd-networkd`、
  `moyeos-dnsmasq`、`moyeos-nftables` 已 enable；
  netd 开机 `bootRecover` 按已保存配置重新生成并下发
  （含回读校验），桌面/panel 未启动也不影响转发。
- Docker 共存：nftables 表只管 MoyeOS 转发；Docker 的
  `DOCKER-USER` 链放行规则由 netd 幂等维护（comment=moyeos），
  不改 docker0 地址/网桥本身。

## 状态报告

- `GET /api/v1/network/interfaces` 与 netd `get_interfaces`
  每口报告 `role` + `owner`（`systemd-networkd` /
  `NetworkManager` / `Docker` / `kernel`），前端接口页展示。
- 账号初始化（`account_setup_done`）与网络初始化
  （`network_initialized`）是两个独立状态：后者仅当配置接口
  非空、WAN/LAN 已分配、DHCP 启用，且 networkd（WAN/LAN）、
  NM unmanaged、dnsmasq、nftables 生成文件落盘且与当前配置
  生成结果一致时为 true；否则 `network.reasons` 列明原因
  （如 `interfaces_empty`、`dhcp_disabled`、
  `dnsmasq_not_generated`）。Center 首次向导在账号创建后
  引导 WAN/LAN 分配，应用结果须
  `applied_to_network + config_persisted + persist_verified +
  network_initialized` 全 true 才宣称网络已初始化。

## 未验证

以上为代码 + 自动化测试结论；1.0.1 镜像 VM/真机复测
（含 Wi-Fi、Docker 网桥实机共存、重启后所有权）待构建后补记，
不冒充已验证。
