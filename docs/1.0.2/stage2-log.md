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

## 步骤 5：Docker 参数化 + 清理矩阵 + sysctl 所有权 + bootRecover

- `netd/docker.go`：DOCKER-USER 按接口对参数化（主路由 LAN↔WAN
  +WAN2 补漏——1.0.1 Docker 在跑时故障切换转发会被 FORWARD DROP
  吃掉，运行时规则不在 golden 里；旁路由同口两条）；清理按
  comment=moyeos 解析 `iptables -S` 逐条删（上一模式/接口残留
  一并带走），Docker/用户规则不碰，绝不 flush。无 nft 文件时
  运行时收尾：停 moyeos-nftables、显式 `nft delete table inet
  moyeos`、清自己 DOCKER-USER 规则（apply 与回滚后重启共用）。
- sysctl 所有权（08 §2）：接管前读运行时原值落盘
  （sysctl-ownership.json，先落盘再动运行时；读不到/非数值拒绝
  盲接管；状态损坏不装空集），已接管不覆盖原值，退出写回运行时
  原值，Docker 在跑时 ip_forward 保持 1 并释放所有权；快照含
  所有权，失败回滚运行时跟着快照走（accept_ra 这类不进生成
  文件的键同样管）。
- bootRecover 按模式：router/bypass 全量（修旧"有 WAN/LAN"触发
  漏旁路由），desktop 只对账文件集不重启 NM，未选无动作；
  确认窗口裁定在它之前（步骤 4）。
- 测试（假系统模拟 sysctl/iptables/nft/服务）：旁路由→桌面矩阵
  逐项（原值写回、Docker 例外、只删自己规则、表删、服务停、文件
  净、所有权释放、无 flush）、无 Docker 回 0、主路由 IPv6→旁路由
  v6 键恢复+原值不被覆盖、WAN2 四条、健康失败回滚 sysctl 与
  Docker 规则回快照、bootRecover 三模式。
- `go vet ./... && go test ./...` 全过，golden 逐字不变。

## Part A 交付面：步骤 6 UI 需要的 API/IPC 变更

netd IPC 新增（Panel 尚未接 HTTP，步骤 6 接）：
- `preflight_config {config}` → checks[](ok/warning/unknown/error)、
  blocking、旧/新管理 IP、management_ip_changes。unknown/warning
  必须在预览原样展示，不许翻成"网关不存在/地址空闲"。
- `apply_config_guarded {config, second_confirmation}` → ApplyResult
  + pending{id, deadline_unix, seconds_remaining, 旧/新模式与 IP}。
  **Panel 义务**：按来源决定走哪条——远程（LAN/隧道，非回环）且
  应用可能改变可达性（管理 IP 变化是下限）必须走 guarded，本机
  桌面可走普通 apply；二次确认弹窗明示旧/新地址+180 秒自动恢复。
- `confirm_apply {id}` / `rollback_pending_apply {id}`；状态
  `get_status.pending_apply` 带 id 与剩余秒数（新地址重连后 UI
  靠它弹确认，不依赖旧页面内存）。窗口内其他变更返回
  `pending_confirmation` 错误码。
- `prepare_downgrade {confirm}`（设置页降级入口用）。
- Config 新增 `mode`/`bypass{interface,address,gateway,dns_mode}`；
  校验会拒绝旁路由+DHCP/主路由功能等，UI 表单别提供这些组合。
- NetworkState 新增 mode/management_ip/gateway/bypass_interface/
  dns_mode/dns_service/nat_configured/forwarding_configured；
  reasons 新增 mode_unselected、networkd_bypass_not_generated、
  bypass_dhcp_must_be_off、stale_routing_files。接口列表旁路由口
  owner=systemd-networkd（role 仍 unused/local，UI 按 mode 显示）。
- 客户端提示文案数据：旁路由网关=管理 IP，DNS=moyeos 时管理 IP、
  upstream 时主路由；IPv6 不经旁路由必须明说（02 §3）。

## Part A 诚实限制（未做/未测）

- 全部证据是单测+假系统：真 networkd/NM/nft/Docker/客户端回程/
  ICMP Redirect 抓包/180 秒真值/upstream 真解析都在阶段 3 VM
  （05 §3、08 §6），本 Part 一项没冒充。沙箱无 netlink、没装
  dnsmasq，生成语法未过后端工具（真机 apply 管线会跑并回滚）。
- Docker 后启动/重启重建链后 MoyeOS 规则是否存活未测：现在只在
  apply/bootRecover 对账，若阶段 3 证明会丢，需要补恢复机制
  （如 netd 周期对账或 Docker 启动钩子），已在代码注释标明。
- 主路由容器出网疑点（nft forward 未放行 Docker 桥）未动 golden，
  阶段 3 实测裁定后走说明+批准。
- netd 被 systemctl stop 期间确认窗口不走表：下次启动才裁定
  到期回滚（08 §1 已记录取舍）。
- 旁路由 input 只放同网段+回环+established：Wi-Fi 口/其他网段
  入站管理会被 drop（隧道类出站连接不受影响），真机若疼再议。
- rp_filter=2、DNS 健康探测认 SERVFAIL、桌面健康无静态门槛：
  都是设计取舍，阶段 3 VM 记录实测结论。
- Panel HTTP 与前端零改动（步骤 6）；桌面零改动；镜像包清单
  零改动（ARP 自带，不需要 arping；ip/ping/iptables 为现有依赖
  ——iptables 在镜像里由 docker.io 依赖带入，阶段 3 VM 核对）。

## 步骤 6：三种模式状态 + 初始化 UI（Part B）

- Panel 接线 `panel/network_modes.go`：`GET /network/detected`
  （只读检测：有线/Wi-Fi、当前 IPv4、/proc/net/route 默认网关、
  resolv.conf DNS 滤回环、推荐模式）、`POST /network/preflight`
  （checks 原样透传 + 服务端路由决定 remote/guarded_required）、
  `apply-guarded`（二次确认 Panel 先拦、netd 再强制）、
  `pending/confirm|rollback`、`prepare-downgrade`；status 本就带
  pending_apply。全部 requireAuth + hostOriginCheck，OpenAPI 同步。
  netd 错误码保留透传（pending_confirmation/pending_id_mismatch
  →409），前端按码给人话+可展开原文。
- **08 §1 Panel 义务落在服务端，前端绕不过**：远程 = 非回环
  **或带转发头**（Cf-Connecting-Ip/X-Forwarded-For/X-Real-Ip/
  Forwarded——隧道从 127.0.0.1 进来也算远程；Tauri/本机浏览器
  裸回环算本机）。可达性比对整份（模式/旁路由口址网关 DNS 模式/
  路由接口/DHCP 开关/NAT/防火墙/IPv6/VLAN/网桥/故障切换/静态
  路由；同 IP 换网关同样拦），空切片/顺序/未启用残留参数规范化，
  远程改端口转发/DHCP 池/DNS 上游不误拦。普通 apply 远程改
  可达性 → 409 guarded_apply_required，不到 netd。三个后门一并
  堵：远程普通回滚（目标未知）、远程恢复网络不同的备份、
  bypass/desktop 远程降级确认，1.0.2 只许本机（限制，见下）；
  待确认窗口内的 pending/rollback 远程照常（那是恢复旧入口）。
- 前端（同一份供 Tauri+LAN 浏览器，沿用现风格，无视觉改版）：
  向导第一屏三卡（单口推荐旁路由+USB 网卡/VLAN 说明、不再红框
  死路；双口主路由；Wi-Fi-only 桌面；不可选的卡禁用并说为什么）
  → 按模式表单（旁路由预填检测口/地址/网关/DNS，明说预填地址
  可能是 DHCP 的、建议池外地址）→ 预检预览（unknown/warning
  中文口径+netd 原文逐字、只有 error 拦、影响清单含被移除的
  主路由功能、旧/新管理地址、guarded 时 180 秒说明+二次确认
  勾选）→ 应用（连接因换址断开时明说新地址与窗口，不报失败）
  → 成功页大字客户端填法（网关=管理 IP、DNS 按模式、IPv6 不经
  旁路由、主路由 DHCP 未动）。待确认横幅 Center+向导都在
  （倒计时、确认/立即恢复、模式与旧新地址），有窗口时不把人
  塞进向导。首页模式/初始化原因人话（原文可展开）/管理 IP/
  网关/DHCP/DNS/NAT/转发实际下发状态+切换入口；系统页降级
  检查/执行；主路由页在 bypass/desktop 下只看不动、应用被拦
  并指路。docker0 172.17.0.1 修出局域网列表（lanIPsFrom 只收
  真实接口私有 IPv4）；接口列表旁路由口标 bypass/networkd。
- 测试 `panel/network_modes_test.go`（假 netd 真 unix socket+
  真 IPC）：来源六路（含隧道头）、可达性七路（含前端整份回传
  不误拦）、远程/隧道普通 apply 409 且不到 netd、本机放行、
  远程只改 DNS 放行、preflight unknown 原样+路由决定、guarded
  无二次确认 400、pending 两端点、status 带 pending、错误码
  409 透传、六新端点未登录 401/恶意 Host 403/跨源 403、降级
  远程守卫、route/resolv 解析+推荐+docker0 过滤。
  `go vet ./... && go test ./...` 全过，前端 `npm run build`
  （vue-tsc+vite）过。
- 诚实限制：UI 未在 VM/真机点过（阶段 3 截图+操作）；远程
  回滚/恢复异网备份/降级确认只许本机是 1.0.2 取舍（要远程做
  得给 netd 加 guarded 变体，未做）；自定义防火墙规则/端口转发
  不进可达性比对（主路由 input 基础放行 LAN 在自定义规则前，
  已读生成代码确认；旁路由无自定义规则）；转发头判定宁严勿松
  （本机若经反代访问会被当远程，多走一次确认窗口）；预检原文
  是 netd 英文，中文只解读口径不改写结论；连通性探针/在线设备
  口径（02 §8 首页探针）本步未加，状态页明说去诊断页测。

## 步骤 7：单网卡三机 netns 测试（Part B；开发期证据，不是 VM 验收）

脚本 `tests/netns_bypass_test.py`，日志/抓包/生成配置
`tests/logs/netns-bypass-2026-12-11/`。72 小时 QEMU 长跑在跑
（开工时 available 462MB、TCG 占满 CPU），QEMU 明显不安全，
没碰它；走 netns。沙箱硬限制全部实测后才定路线，不假设：
setns 被拦（ip netns 用不了，节点改 unshare -n 常驻 agent）、
内核无 bridge 模块（二层用用户态 AF_PACKET 学习型交换，兼抓包）、
**NETLINK_NETFILTER 被 seccomp 拦 EPERM + iptables-legacy 表
不存在**（nft/NAT/防火墙/DOCKER-USER 一概加载不了）、seccomp
拦私网 connect、非回环 TCP 重写去出站代理、UDP sendto 全拦
（127/8 转发被内核丢，试过 route_localnet+accept_local 仍丢）。
所以局域网 TEST-NET-3 203.0.113.0/24 寻址替代，流量真 ICMP
（内核栈）+ 裸帧 UDP（端点裸套接字、转发是内核路由），
dnsmasq/主路由 DHCP·DNS 为 Python 真协议替代，主路由 NAT 用
回程路由替代，networkd/NM/systemd 不在 netns 跑（地址/路由
按生成文件等价下发）。配置是 netd 代码真生成
（`netd/export_configs_test.go`，MOYEOS_EXPORT_CONFIGS 导出），
脚本解析 bypass.network/sysctl/dnsmasq.conf 原文。

逐项（19 项：PASS 11 / FAIL 0 / 未测 7 / 观察 1；证据等级=
netns 内核实测，VM 验收仍在阶段 3）：

- PASS 生成文件下发：sysctl 逐字 1/0/0/2（原值 0/1/1/2）、
  静态地址+默认网关正确；dnsmasq.conf 无 dhcp-range。
- PASS DHCP 默认关+主路由租约不受影响：真 discover/offer/
  request/ack，抓包 DHCP 应答源 MAC 只有主路由，客户端拿
  .100 后手动改网关 .2。
- PASS 同口转发：ping 通（ttl 递减见日志），抓包进旁路由口
  110 帧（client→bypass MAC）、同口出 110 帧（bypass→
  upstream MAC）；100×1200B UDP 逐包回显完整。
- PASS 无 ICMP Redirect（0 帧）+ 对照实验 send_redirects=1
  时 Redirect 真出现（1 帧，源旁路由）——证明抓包看得见、
  conf.all+接口一起关是承重件（08 §2 实证）。
- PASS DNS moyeos 客户端经管理 IP 解析；PASS DNS upstream
  客户端+本机都指主路由、旁路由 53 不答、生成集无 dnsmasq。
  本机 127.0.0.1 getent 沙箱 UDP 全拦测不了，VM 测。
- PASS 重启恢复等价（运行时拆光→按生成文件重下发，ping
  断→通）；bootRecover 本体 Go 单测+VM。
- PASS 切桌面运行时清理：sysctl 写回原值、地址清、不再转发；
  桌面生成集只剩 unmanaged。nft 表/DOCKER-USER 清理未测。
- 观察 Panel/Center 缺席仍转发（netns 从来没有它们，弱证据）。
- 未测 masquerade（服务端看到源 .100 不是 .2，生成规则没被
  内核执行过）、未测回程经 MoyeOS（无 NAT 回程直达 110 帧，
  预期现象，证明 NAT 承重；绝不报成通过）、未测 TCP/HTTP
  大文件长连接、未测 nft 加载/防火墙 drop、未测真 Docker
  （无 docker 且 netfilter 被拦，iptables 结构都模拟不了，
  没拿假结构冒充）、未测 IPv6、未测 dnsmasq 本体。
- 错误回滚/180 秒窗口：netns 里演 IP 恢复是演戏，不做；
  证据是真 netd 代码 Go 测试当轮重跑 9/9 PASS（日志同目录
  go-rollback-window-tests.log）：窗口到期恢复旧配置、确认
  落定、netd 重启续跑/到期回滚、健康失败回滚 sysctl 与
  Docker 规则、清理矩阵、bootRecover、预检口径。短窗口注入，
  180 秒真值+远程重连阶段 3 VM 实测一轮。

阶段 3 VM 必须仍证明（netns 一项不替代）：真私网三机 +
networkd/NM/systemd 真行为、nft -c 与规则真加载、masquerade
源=管理 IP、NAT 后回程经旁路由（TCP 大文件/长连接）、防火墙
默认 drop 与管理口、dnsmasq 本体（纯 DNS/upstream 本机 getent
五项）、真 Docker 五项（08 §6(a)）、180 秒真值+断浏览器/重启
Panel·netd、IP 冲突预检真拦截、网关填错健康回滚、重启/
关面板仍转发、bypass→desktop→bypass 残留、IPv6 直达实证、
UI 截图与单口向导全程、双网卡主路由 49 项回归。
