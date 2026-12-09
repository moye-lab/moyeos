# Phase 2（应用框架）+ Phase 3（Network Core）报告

分支 `phase-2-3`（自 `phase-1-v1` a998c50）。镜像 0.4.0。
状态分级：已实现 / 已编译 / 自动化测试通过 / 虚拟机实测通过 / 真机实测通过。
未实测不写通过；虚拟机结果不证明真机硬件。

## 镜像

```text
MoyeOS-0.4.0-amd64.qcow2
大小 1801977856 字节
SHA256 5086ae4a4917b2432123723a3f140a263efd52c0bb6336c7a1306add7d692556
qemu-img check: No errors were found on the image.
```

构建方式（如实说明）：0.4.0 镜像由 `image/inject-into-root.py` 在 0.3.0
根文件系统上增量注入新 panel/netd 二进制、systemd 单元、应用 bundle 与
注册表后重新组装；`image/build-disk-image.sh` 已同步更新到 0.4.0 内容
（dnsmasq/nftables 单元、bundle、注册表、启用 networkd 等），但本轮
**没有**从零 debootstrap 全量重跑该脚本。全量构建验证列入未完成项。
VM 验收用的是同内容 + 串口 root 自动登录的测试镜像
（`--test-autologin`，不交付）；正式镜像无此后门。

## Phase 2 应用框架

实现（`internal/apps/`，netd 经白名单 IPC 暴露）：

- Manifest 规范：`id/name/version/description/icon/exec`、可选
  `service{exec,args}`、`permissions`、`dependencies`。ID 正则
  `^[a-z][a-z0-9-]{1,63}$`；exec/icon/service exec 必须是裸文件名；
  bundle 目录名必须等于 manifest ID；路径穿越一律拒绝。
- 安装来源限于 `/usr/share/moyeos/bundles/<bundle-id>`（本阶段本地
  bundle，不做远程仓库/签名）。安装落位：程序
  `/usr/local/lib/moyeos/apps/<id>/`、图标 hicolor 512、配置
  `/etc/moyeos/apps/<id>`、数据 `/var/lib/moyeos/apps/<id>`、日志
  `/var/log/moyeos/apps/<id>`、桌面入口 `/usr/share/applications` +
  `/etc/skel/Desktop` + `/home/moye/Desktop`、可选 systemd 单元
  `moyeos-app-<id>.service`（注入 `MOYEOS_APP_CONFIG/DATA/LOG`）。
  注册表 `/var/lib/moyeos/apps/registry.json` 原子写。重装即升级，
  保留配置/数据。
- 卸载：停用服务、删单元/程序/桌面入口/图标/注册项；默认保留
  配置/数据/日志，`purge=true` 才删；路径只由校验过的 ID 派生；
  预装应用不可卸载。
- Center 预装注册（`apps/moyeos-center`，0.4.0）；示例应用
  `moyeos-hello`（GTK3 独立窗口 + `--daemon` 心跳服务）。
- Center 应用管理页读真实注册表，可安装 hello、卸载非预装应用。

状态：已实现、已编译、自动化测试通过（安装/卸载生命周期、第二应用
不受影响、数据保留/purge、穿越与坏 manifest 拒绝、预装不可卸载）、
虚拟机实测通过（见下）。真机未测。

## Phase 3 Network Core

实现（`netd/generate.go` + `netd/apply.go`，白名单 IPC，无任意 shell）：

- 配置生成：systemd-networkd 管路由接口（WAN DHCP/静态、LAN 静态
  `ConfigureWithoutCarrier=yes`），NetworkManager 对路由接口
  unmanaged（桌面连接仍归 NM，一套所有权不打架）。
- dnsmasq DHCP+DNS 转发（`moyeos-dnsmasq.service`）：地址池、
  网关/DNS 选项、上游 `server=`（支持 `IP#端口`）、租约文件；
  DHCP/DNS 启用时关闭 systemd-resolved stub 监听解 53 冲突，
  dnsmasq 监听 127.0.0.1 与 LAN 地址。
- nftables（`moyeos-nftables.service`，`inet moyeos` 表）：input/
  forward 默认 drop、LAN 放行、established/related、LAN→WAN 转发、
  WAN masquerade；IPv4/IPv6 forwarding sysctl。Docker 共存：向
  `DOCKER-USER` 插入带注释的放行规则（本轮 VM 中该链只有 RETURN、
  转发照常工作，规则插入未在 VM 中实际观察到，见未完成项）。
- 应用流程：校验 → 快照全部受管文件与 resolv.conf → 写生成文件 →
  `dnsmasq --test` / `nft -c -f` 语法校验 → 按所有权顺序重启服务 →
  健康检查（LAN 地址就位、dnsmasq active）→ 成功持久化 / 失败恢复
  快照并重启、自动回滚。开机恢复：netd 启动后按已存配置重新生成
  并拉起网络服务。
- 校验：本阶段至多一个 WAN + 一个 LAN；LAN 必须静态；DHCP 需 LAN
  与至少一个 DNS 上游；地址池在 LAN 子网内且不含 LAN 地址。
- Panel API（全部鉴权、经白名单 IPC）：`GET /api/v1/network/config`、
  `POST /api/v1/network/validate|apply|rollback`、
  `GET /api/v1/apps`、`POST /api/v1/apps/install|uninstall`。
- Center WAN/LAN、DHCP、DNS 页为真实表单（接口下拉来自真实接口
  列表、LAN CIDR、地址池、上游 DNS、应用/回滚、已存配置展示）；
  防火墙/NAT 页仍为占位说明（基础规则自动启用）；其余未实现页
  明示「开发中」，无假数据。

状态：已实现、已编译、自动化测试通过、虚拟机实测通过（见下）。
真机未测。

## VM 验收（QEMU TCG 三机拓扑，image/vm-acceptance.py）

拓扑：上游 VM（10.0.2.2，DHCP 服务 + DNS 应答 + HTTP 标记）—socket—
路由器 VM（WAN ens3 DHCP / LAN ens4 192.168.50.1/24）—socket—
LAN 客户端 VM（init=/bin/bash，dhcpcd）。沙箱 UDP 被拦、QEMU user-net
DNS（10.0.2.3）在此环境不应答，故 WAN 侧用真实第二台 VM；上游 DNS
应答为测试应答（example.com → 93.184.216.34），证明的是 dnsmasq
转发链路，不是公网 DNS 可达性。

逐项结果（证据原文节选）：

| 项 | 结果 | 证据 |
|---|---|---|
| 上游 VM 就绪 | PASS | `MOYEOS-NAT-OK`（本机 curl 标记服务） |
| 路由器启动/串口 shell | PASS | `READY42` |
| 首次开机 setup | PASS | `{"autologin_removed":true,"setup_done":true,"system_password_set":true}` |
| 未鉴权访问网络配置 | PASS | `unauth:401` |
| 应用网络配置 API | PASS | `{"applied_to_network":true,"health":"ok","note":"network config applied: systemd-networkd + dnsmasq + nftables"}` |
| LAN 地址 | PASS | `ens4 UP 192.168.50.1/24` |
| WAN DHCP | PASS | `ens3 UP 10.0.2.157/24`、`default via 10.0.2.2 dev ens3 proto dhcp` |
| nft masquerade | PASS | `oifname "ens3" masquerade`，forward/input policy drop |
| NM unmanaged | PASS | `ens3:unmanaged`、`ens4:unmanaged` |
| ip_forward / dnsmasq 监听 | PASS | `net.ipv4.ip_forward = 1`；dnsmasq 监听 `127.0.0.1:53` 与 `192.168.50.1:53` |
| Center 预装注册 | PASS | `{"id":"moyeos-center",...,"preinstalled":true}` |
| 安装 hello | PASS | `{"id":"moyeos-hello","version":"0.1.0",...}` |
| hello 桌面入口+服务 | PASS | 两个 `.desktop` 存在、服务 active、心跳 `moyeos-hello daemon alive` |
| hello 独立窗口 | PASS | 真实 X（DISPLAY=:0）启动，`window_exit:124`（timeout 杀掉=窗口存活） |
| 客户端 DHCP 租约 | PASS | `leased 192.168.50.158 for 86400 seconds`、`default via 192.168.50.1` |
| 客户端 DNS 经路由器 | PASS | `Server: 192.168.50.1`、`Name: example.com`、`Address: 93.184.216.34` |
| 客户端 HTTP 经 NAT | PASS | `MOYEOS-NAT-OK` |
| 杀 panel 后转发继续 | PASS | panel inactive、netd/dnsmasq active，客户端仍 `MOYEOS-NAT-OK` |
| 坏配置拒绝并回滚 | PASS | `health check failed, rolled back: LAN interface ens99 not found`、HTTP 400、ens4 仍 `192.168.50.1/24` |
| 回滚后客户端在线 | PASS | `MOYEOS-NAT-OK` |
| 卸载 hello 保留数据 | PASS | `{"uninstalled":"moyeos-hello"}`、桌面入口消失、数据 `keepme` 保留、服务 inactive |
| 路由器重启 shell | PASS | `READY242` |
| 重启后配置恢复 | PASS | ens4 `192.168.50.1/24`、networkd/dnsmasq/netd active、masquerade 在 |
| 重启后客户端在线+DNS | PASS | `MOYEOS-NAT-OK`；DNS 应答 `Server: 192.168.50.1`、`Name: example.com` |

自动化测试：`go test -count=1 ./...` 全过（internal/apps、netd、
panel），`go vet ./...` 无输出。前端 `npm run build`（vue-tsc+Vite）
在本阶段开发中通过；panel 二进制内嵌前端。

观察到的问题（如实记录）：

- 首次开机（尚无路由配置时）systemd-networkd 为 inactive，apply 与
  重启恢复后 active。无配置时 NM 管桌面、不影响使用，原因未深查。
- `DOCKER-USER` 链在本轮 VM 中只有 RETURN，未观察到 MoyeOS 插入的
  放行规则；转发仍正常。Docker 共存规则的实际插入未验证。
- panel 会话在内存中，panel 重启后需重新登录（设计现状）。
- Center 前端资源仍由 panel 提供，未内嵌进 Tauri 二进制。

## 未完成

- Phase 4 Center 完整化：防火墙自定义规则、NAT/端口转发 UI、静态
  路由、VLAN、网桥、在线设备/租约 UI、流量监控、网络诊断、IPv6
  管理、多 WAN/故障切换、PPPoE。
- Phase 5 应用：Mihomo Manager、Docker Manager、AdGuard Manager、
  WireGuard Manager；应用中心目录/升级/签名/DEB 生命周期（本阶段
  只有本地 bundle 安装卸载）。
- Phase 6 真机：EC-471G 显示/分辨率/亮度/键盘/触摸板/Wi-Fi/有线/
  HDMI/合盖/睡眠唤醒全部未测；需用户亲自安装，擦盘前单独确认并
  提醒备份。
- Phase 7：0.4.0 图形安装 ISO、系统更新、应用仓库/签名、安全审计、
  构建自动化、备份恢复、升级测试；`build-disk-image.sh` 全量
  debootstrap 构建未在本轮重跑（0.4.0 为增量注入组装）。
- Docker 共存规则插入、AdGuard DNS 冲突处理、systemd-resolved
  完整行为仅部分验证。
