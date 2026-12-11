# 阶段 2 实施日志（Part A：网络核心步骤 1-5）

分支 v1.0.2，起点 0d3631d。main（1.0.1）冻结，不合并/不推送/不发布，
不动桌面。72 小时 QEMU 长跑占用内存，本 Part 不跑 QEMU/VM：所有证据为
单元测试 + go vet，VM 三机/真 Docker 验收在阶段 3（05/08 §6），
不得把本日志的单测结论读成虚拟机实测通过。

工具链：`~/workspace/toolchains/go/bin/go`。每步门槛：
`go vet ./... && go test ./...`，主路由 golden 逐字不变（步骤 1 起）。

## 步骤 0：审查补充（08）+ 02/05/06 修订

- 新增 `08-审查补充.md`：180 秒确认窗口定案（netd 持久化状态，
  推翻 06 D2 倾向）、sysctl 所有权（含 conf.all.send_redirects 内核
  OR 语义修正、Docker 例外）、桌面清理矩阵、迁移/降级、预检不确定性
  口径、真 Docker 与 upstream 本机解析专项测试设计。
- 修订 02 §3/§4/§5、05 §1/§3、06 D2。实读确认两个镜像事实：
  resolv.conf 出厂为 NM 符号链接（不能假设 resolved stub）；
  1.0.1 Docker 验收只验容器列出，主路由容器出网疑点记 05 §1。
- 无代码改动。

## 步骤 1：主路由 golden test（核心零改动时生成）

- 新增 `netd/golden_test.go` + `netd/testdata/golden/`（9 用例 54 文件）：
  双口+DHCP、完整版（IPv6 RA/SLAAC、LAN/非 LAN VLAN、网桥、端口转发
  tcp/tcpudp/禁用、自定义防火墙含 v6 源/icmp/禁用、静态路由 LAN+WAN、
  DNS 上游带端口）、静态 WAN+WAN2 故障切换、无 DHCP/NAT/防火墙+IPv6、
  NAT-only、firewall-only、部分初始化（只 LAN/只 WAN）、空默认。
  配置自带字面量不复用测试辅助函数；文件集增减或任一字节变化即失败，
  报错含首个差异字节。重新生成需 `MOYEOS_UPDATE_GOLDEN=1` 且按 05 §1
  先说明+批准。
- 生成命令：`MOYEOS_UPDATE_GOLDEN=1 go test ./netd/ -run TestGenerateFilesGoldenRouter`
  （在 4bbc20d 之上，核心代码仍是 1.0.1 原样）。
- 变异自检：golden nftables.conf 末尾加一个空格 → 测试失败并指出文件；
  还原后 `go vet ./... && go test ./...` 全过（apps/ipc/netd/panel）。

## 步骤 2：配置模型 + 迁移 + 校验分支

- `internal/ipc/ipc.go`：`Mode`（router/bypass/desktop，Version 仍 1、
  可选字段）+ `BypassConfig`（interface/address/gateway/dns_mode，
  不复用 wan/lan 角色）+ `prepare_downgrade` IPC。
- 新增 `netd/mode.go`：effectiveMode（旧配置有路由角色→router 含
  部分初始化，空/只有 local→未选）、校验分支（bypass 拒 DHCP/路由
  角色/主路由功能静默忽略/无 NAT/网关出网段/网络广播地址//32/
  Wi-Fi·Docker 口/注入名；desktop 拒 DHCP/路由角色/主路由功能；
  未知 mode 与 router+bypass 歧义拒绝）、严格迁移（未知字段拒绝+
  整份校验，能解析≠兼容；失败绝不覆盖原文件；合法旧配置只写一次
  `pre-1.0.2.json.bak`，persist 覆盖前强制成立）、降级守卫
  （bypass/desktop 无备份明确拒绝，有备份先恢复下发旧配置，
  router 剥 mode）。
- `netd/config.go` load/persist/loadLatestBackup 接严格解码；
  `netd/main.go` 接 prepare_downgrade（applyMu 串行）。
- 测试 `netd/mode_test.go`：推断、16 种 bypass 拒绝+桌面/歧义、
  旧配置/部分初始化迁移（原文不动、备份只写一次）、5 种不兼容
  （未知字段/mode/非法组合/截断/Version2，原文件原样+
  config_load_failed）、降级三路（无备份拦/有备份恢复真下发/
  router 剥字段）。
- `go vet ./... && go test ./...` 全过，golden 逐字不变。

## 步骤 3：DNS/DHCP 解耦

- 新增 `netd/bypass.go`：模式生成分派（主路由主体不碰）、旁路由
  纯 DNS dnsmasq（回环+管理 IP、bind-interfaces、零 dhcp- 行）、
  upstream 不生成 dnsmasq/不关 stub、桌面只生成 Docker unmanaged。
- DNS 归属（08 §6(b)）：镜像 resolv.conf 出厂归 NM、resolved 未必
  在跑，故 netd 显式写标记文件——dnsmasq 在跑指 127.0.0.1、
  upstream 指主路由网关；不管 DNS 时只把自己留下的标记文件恢复为
  NM 符号链接，用户手改的不动。dnsmasq 校验/启停改按生成文件
  对账，不再绑 DHCP 开关；resolved 在跑才 try-restart。
- 测试：纯 DNS 无 DHCP 行、upstream 无 dnsmasq、桌面单文件、
  resolv.conf 三段流转（网关→NM 链接→用户文件不动→主路由回
  127.0.0.1）。真解析（getent/curl）是阶段 3 VM 项，单测不冒充。
- `go vet ./... && go test ./...` 全过，golden 逐字不变。

## 步骤 4：旁路由生成 + 预检 + 健康检查 + 180 秒确认窗口 + 状态

- 生成（`netd/bypass.go`）：bypass.network（静态/网关/本机 v6 RA）、
  nft（同口只转出网流量、masquerade、Docker 桥独立规则放行、input
  只开同网段 8090/22/3389/+53、只 flush 自己的表）、sysctl
  （ip_forward=1、conf.all+接口 send_redirects=0、rp_filter=2，
  不开 v6 转发）。sysctl 运行时值改从生成文件派生（`netd/sysctl.go`），
  写死版会给旁路由顺手开 v6 转发。managed 集加 bypass.network。
  沙箱无 netlink 跑不了 `nft -c`、没装 dnsmasq：生成语法未在本机
  后端校验，apply 管线在真机跑 `nft -c`/`dnsmasq --test` 失败即
  回滚，阶段 3 VM 是决定性校验——如实记未测。
- 预检 `preflight_config`（`netd/preflight.go`，只读）：校验/接口
  存在/ARP 冲突（自带 AF_PACKET 探测，排除本机持有与本机 MAC，
  无应答 warning 不报空闲）/网关（ARP 优先，ping 只作正向佐证，
  沉默 unknown 不拦）/管理 IP 变化；主路由静态 WAN 网关出网段在
  预检补拦（不进 validateConfig，免旧配置加载失败）。固定 argv。
- 健康检查按模式分派：旁路由查地址/默认路由 via 网关/网关 ARP 或
  ping/DNS 有响应（SERVFAIL 算服务在，不拿外网当回滚理由）；
  无 LAN 不再免检。桌面无静态门槛（DHCP 异步，文件对账已做）。
- 180 秒窗口（`netd/pending.go`，08 §1）：`apply_config_guarded`
  （强制二次确认、旧配置先落盘 applying、应用后 awaiting_confirm、
  netd 独立定时器）/`confirm_apply`/`rollback_pending_apply`；
  超时强制恢复旧配置（跳健康检查、失败不回滚到新配置、状态保留
  重试）；窗口内拦其他变更；状态带 pending（重连拿 id）；netd
  启动先裁定（未到期续剩余时间、到期/applying 立即回滚并拦
  bootRecover）。窗口时长 IPC 不能改，仅测试注入。
- 状态按模式（02 §7）：router 定义原样+mode_unselected；bypass 查
  文件逐字+DHCP 关；desktop 查无残留路由文件；模式字段
  mode/management_ip/gateway/dns_service/nat/forwarding。
- 测试：生成逐项、预检诚实口径七路、ARP 帧/DNS 查询格式、健康
  分派、状态三模式+残留、窗口时序（超时恢复旧 IP+文件、确认落定、
  错 id、窗口内拦截、netd 重启未到期续跑/到期回滚/applying 残留）。
  短窗口注入；180 秒真值阶段 3 VM 实测一轮。
- `go vet ./... && go test ./...` 全过，`go test -race ./netd/` 全过
  （首轮 race 慢速下测试窗口余量太小假失败一次，放宽后过），
  golden 逐字不变。
