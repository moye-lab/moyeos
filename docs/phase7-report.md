# Phase 7 代码报告（MoyeOS 1.0.0，代码部分）

状态分级：已实现 / 已编译 / 自动化测试通过 / 虚拟机实测通过 /
真机实测通过。本轮只到自动化测试通过；镜像/ISO 构建与 VM 验收
不在本轮（由后续构建轮次做），SLAAC 修复未经 VM 复测，不冒充通过。

## IPv6 SLAAC 根因假设与修复

Phase 4/5 现象：dnsmasq 日志 `router advertisement on ens4`、
LAN 有 fd00:50::1/64，客户端（dhcpcd、accept_ra=2、等 30s）
只有 fe80 地址。代码层找到三个叠加阻断点，按可能性排序：

1. **LAN 无链路本地地址（主因假设）**：生成的 LAN .network 是
   `LinkLocalAddressing=no`，路由器在 LAN 上没有 fe80::/10 地址。
   RA 必须以链路本地地址为源（RFC 4861 要求主机丢弃非链路
   本地源的 RA），dnsmasq 即使“启用 RA”也发不出有效 RA，
   或以 ULA 为源被客户端内核丢弃。WAN 同样关了链路本地，
   accept_ra/ND 一并受损。
2. **nftables input 丢 Router Solicitation**：input 默认 drop，
   ICMPv6 放行集只有 echo/nd-router-advert/nd-neighbor-*，
   没有 nd-router-solicit——客户端 RS 永远到不了路由器，
   只能等周期 RA。RA 本身是路由器 output（无 output 链、
   默认 accept），不是被 input 挡的。ICMPv6 错误报文
   （packet-too-big 等）此前也未放行。
3. **IPv6 转发未即时生效**：sysctl.d 写了
   `net.ipv6.conf.all.forwarding=1`，但 apply 时只
   `sysctl -w` 了 IPv4，重启前 IPv6 转发不开，RA 的
   Router Lifetime 前提不成立。另外 dnsmasq
   `bind-interfaces`+`listen-address` 只绑单播地址，
   收不到 ff02::2 组播 RS，constructor RA 模式本身脆弱。

修复（单一 RA 所有者 = systemd-networkd）：

- LAN .network：`LinkLocalAddressing=ipv6`（WAN 同改）、
  `IPv6SendRA=yes` + `[IPv6SendRA]`（M/O 位关、SLAAC only、
  RouterLifetimeSec=1800、RDNSS 下发 DNS 指向 LAN ::1，
  DHCP 关闭时 EmitDNS=no）+ `[IPv6Prefix]`
  （Prefix/OnLink/AddressAutoconfiguration/Assign=no/生命周期）。
  RA 关闭时显式 `IPv6SendRA=no`。
- dnsmasq 删除 `enable-ra` 与 constructor dhcp-range/option6，
  只做 IPv4 DHCP + DNS 转发（仍监听 LAN IPv6 供 DNS 查询）。
- nftables input 放行 ND 全套（含 nd-router-solicit）+
  ICMPv6 错误 + MLD；forward 放行 ICMPv6 错误/echo。
- apply 即时 `sysctl -w` IPv6 转发 + WAN `accept_ra=2`
  （转发模式下接受上游 RA）；IPv6 开启时即使 NAT/防火墙关
  也生成转发 sysctl；健康检查增加 LAN IPv6 地址确认。

## 系统更新 / 备份恢复 / 日志

- 更新：`GET /api/v1/system/update`（缓存/本地列表统计）、
  `POST .../update/check`（netd 固定 argv `apt-get update` +
  `apt list --upgradable` 解析，缓存）、`POST .../update/apply`
  （`apt-get -y -o Dpkg::Options::=--force-confold upgrade`，
  非交互、25 分钟超时、输出尾部 8KB、reboot_required 检测、
  不自动重启）。全部鉴权，经 netd 白名单 IPC 新增
  update_status/update_check/update_apply。
- 备份：`GET /api/v1/system/backup` 下载 JSON
  （netd 配置 + 应用注册表，无密码/私钥）；
  `POST .../backup/restore`（1MiB 上限）经 netd
  restore_backup：严格校验 → 应用网络（失败自动回滚）→
  落盘且旧配置备份可 rollback → 应用从本机 bundle 重装，
  无 bundle 的如实列 skipped。
- 日志：`GET /api/v1/system/logs?unit=&lines=`，netd
  get_logs 固定 argv journalctl，单元白名单
  （moyeos-*、systemd-networkd、NetworkManager、docker、
  ssh、lightdm、moyeos-app-*），行数上限 500、输出 64KB。
- Center 系统管理页接真实数据：更新状态/包列表/检查/升级
  （确认框）、备份下载/文件恢复、日志选择与刷新。

## 安全审计

见 `docs/security-audit.md`：8 项已修复（接口名配置注入、
manifest unit/desktop 注入、panel 非回环监听拦截、preseed
docker 组、权限收紧、IPC 请求上限与并发串行化、Origin 校验、
bundle 符号链接），9 项残余风险记录在案。

## 版本

panel/netd/应用 manifest/Center（Tauri+Cargo）/前端/
build-disk-image/preseed 统一 1.0.0。README 未改（父任务处理）；
`image/inject-into-root.py` 与 vm-acceptance-phase45 为
0.5.0 历史专用脚本，未改。

## 验证

- `go vet ./...` 通过
- `go test -count=1 ./...` 通过（internal/apps、netd、panel；
  新增 SLAAC 生成、apt 解析/固定 argv、日志白名单、
  备份往返与非法备份拒绝、Phase 7 路由鉴权、监听地址、
  Origin、manifest 注入、符号链接等测试）
- 前端 `npm run build`（vue-tsc + vite）通过

## 未完成

1. SLAAC 修复未 VM 复测（需三 VM 拓扑重跑 client_ipv6_slaac，
   并确认 networkd RA 间隔/RS 响应与 dhcpcd 行为）。
2. apt 升级/备份恢复/日志未在真实镜像上实测（仅 fake runner
   单测）；升级无回滚，见审计残余风险 3。
3. 镜像/ISO 构建、README、发布不在本轮；ISO 链陈旧问题
   见审计残余风险 8。

## 构建与虚拟机验收（后续轮次补记）

- 全量构建：`image/build-disk-image.sh` 从零 debootstrap 端到端跑通
  （非增量注入），产出 `MoyeOS-1.0.0-amd64.qcow2`
  1,837,629,440 字节，SHA256
  `3b990760b37cda47f1a9bdcb31e458fa8f34c7ee33ba54183fad34a01ad2c5f8`，
  qemu-img check 无错误。
- VM 验收：三机拓扑 39 项全 PASS（`image/vm-acceptance-1.0.py`），
  含 client_ipv6_slaac（SLAAC 修复实测通过）、DHCP/DNS/NAT、
  端口转发、在线设备、四个 Manager 独立窗口、杀 panel 转发继续、
  重启恢复、更新/备份/日志 API。
- 安装 ISO：`image/build-iso-1.0.sh` 基于 Debian 13 netinst 重制，
  内嵌压缩 root 分区镜像，离线安装；preseed 只问目标磁盘，
  late_command 写 rootfs 并装 GRUB（BIOS+UEFI）。
  `MoyeOS-1.0.0-amd64.iso` ISO 见 README，SHA256
  `cab7faab945609892fbd3095c5fd188a93f7619bf72c36b5b31d6311759ceae6`，
  BIOS+UEFI 双启动项验证通过。ISO 完整安装 VM 实测见下。
- ISO 安装实测（如实）：QEMU TCG 文本模式多次跑通 preseed 全流程
  至分区/基础系统/apt/Finishing，late_command 已开始写 MoyeOS
  rootfs（目标盘 os-release 为 MoyeOS 1.0.0）；但 TCG 无 KVM
  速度下 rootfs 写入未在 90 分钟超时内完成，**ISO 完整安装后
  启动未验证通过**，不冒充。真机/飞牛虚拟机安装速度正常预期，
  需在真机验收时确认。已修复的安装器问题：locale 引导参数、
  root 密码 preseed、/proc/mounts 字段、d-i 无 gzip（借基础
  系统 gzip）、root 镜像 shrink 后写入。

## 1.0.1 补记（文档准确性修订，未发布）

本节为 1.0.1 开发分支（`fix-1.0.1`）的补记，不改动上文
1.0.0 记录。本轮只修订文档（README、`docs/security-audit.md`、
本补记），未改代码、未提交、未新增 VM/真机验证结论；
1.0.1 修复的状态为“已在分支实现、待构建复测”，不冒充通过。

### 1.0.1 修复

- 桌面图标：Center 与四个 Manager 各用独立图标，桌面短名
  （Center / Mihomo / Docker / AdGuard / WireGuard）防名称
  截断，菜单保留全名。
- Docker Manager：当前桌面会话未带 docker 组权限时，GUI 经
  `sg` 以 docker 组重新执行自身，避免 Docker socket 权限
  不足。Docker socket 等同 root 的风险不变。
- SSH/xrdp：默认关闭，需要时在 Center 内手动开关；1.0.0
  镜像中二者随系统启用，远程桌面登录问题在 1.0.1 的复测
  须以“Center 开启后登录全程”为准，尚未交付验证。
- panel Host/Origin 白名单：Host 仅 127.0.0.1 / localhost /
  ::1（`MOYEOS_ALLOWED_HOSTS` 可显式追加），Origin 的 host
  同样须在白名单，否则 403，防 DNS rebinding 与跨源请求。

### 准确性口径（与 README/审计一致）

- 四个 Manager 实现范围：Docker 已实现容器/镜像列表、容器
  start/stop/restart、日志，未实现创建/删除/拉取镜像/exec/
  卷与网络管理/compose；Mihomo 已实现安全默认配置（仅
  127.0.0.1、DNS 关、无 TUN）、服务启停/重启、配置查看与
  导入（不审查内容）、Selector 节点切换，未实现订阅管理/
  延迟测试/规则编辑；AdGuard 默认禁用，已实现启用/停用、
  状态与配置查看，启用后 DNS 127.0.0.1:5353、Web
  127.0.0.1:3000、绝不自动接管 53，未实现过滤列表/上游
  编辑；WireGuard 已实现经 netd 列出/创建/启动/停止/删除
  隧道、私钥不经 GUI、默认不改默认路由，未实现 Peer 管理/
  二维码与客户端配置导出/配置导入 GUI。
- IPv6 仅 SLAAC（networkd RA，M/O 位关、RDNSS 下发 DNS），
  不支持 DHCPv6-PD：不向上游请求前缀委派，也不以 DHCPv6
  给 LAN 分配地址。上文 SLAAC 修复与 VM 结论不变。
- 备份只含 netd 网络配置与已安装应用清单（id/名称/版本/
  是否预装）；不含管理员/系统密码及哈希、WireGuard 私钥、
  各应用配置与数据（Mihomo/AdGuard 配置、Docker 容器/
  镜像/卷）、系统文件与软件包。恢复时非预装应用只从本机
  bundle 重装、无 bundle 列 skipped，密码不变。备份未加密。
- APT 更新（`apt-get upgrade`，非 dist-upgrade）无回滚：
  无 dpkg 事务回滚、失败人工处理、不自动重启；配置备份
  不是系统快照，不能回滚已升级软件包。网络配置的
  校验→备份→应用→健康检查→失败回滚不适用于 APT 更新。
- 1.0.0 分发：GitHub Release v1.0.0 提供完整 qcow2 单文件；
  Gitea Release v1.0.0 提供 qcow2 与 ISO 分片，ISO 仅在
  Gitea，须下齐分片按序拼接后校验整文件 SHA256——qcow2
  `3b990760b37cda47f1a9bdcb31e458fa8f34c7ee33ba54183fad34a01ad2c5f8`、
  ISO
  `cab7faab945609892fbd3095c5fd188a93f7619bf72c36b5b31d6311759ceae6`。
  两处为同一批 1.0.0 文件，仅切分方式不同。
