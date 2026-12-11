# 阶段 3 实施/验收日志

## Part A：增量测试镜像 + 单网卡旁路由真 VM 核心考试（2026-12-11）

分支 v1.0.2，代码 HEAD 34c0a15（本 Part 产品代码零改动，见下
"bug 与设计修正"）。证据等级：**虚拟机实测**（QEMU TCG 三机，
真 systemd/NM/networkd/nft/dnsmasq/客户端回程），不是真机实测。
脚本 `tests/stage3_build_test_image.py` + `tests/stage3_bypass_vm.py`，
原始日志 `tests/logs/stage3-partA-2026-12-11/`（evidence+results），
工作目录 `~/workspace/moyeos/vm-tmp/stage3/`（与 72h 长跑目录/端口
完全分离，hub 14770）。干净轮 39/39 PASS、0 FAIL（1104 秒；首轮
33 PASS+6 个 harness 断言假失败，证据本身全过，修断言后整轮重跑，
首轮日志保留在 vm-tmp/stage3/partA-run1-*.log）。

### 测试镜像（如实标注：增量，不是全量构建、不是发布）

- 基底正式版 `MoyeOS-1.0.1-amd64.qcow2`，SHA256
  `6cb7d195…d3785` 构建前/后/考试后三次核对一致，原文件未动。
- v1.0.2 前端 `npm run build`（vue-tsc+vite）→ 内嵌 panel +
  netd（`go vet ./... && go test ./...` 全过，golden 未动）。
  1.0.2 相对 1.0.1 只动 panel/netd/前端代码，二进制注入覆盖全部
  增量；桌面/单元/包是 1.0.1 原样。代码 appVersion 仍 "1.0.1"
  （发布时再升），health 如实报 1.0.1。
- 产物 `~/workspace/moyeos/vm-tmp/stage3/MoyeOS-1.0.2-stage3-test-amd64.qcow2`
  SHA256 `437b31eb…bdc1`，串口 root 自动登录（仅测试）+ 标记文件
  `/etc/moyeos-stage3-test-image`（基底/HEAD/二进制哈希）。
- **--core-only**：lightdm/docker/containerd/cups/ModemManager/
  avahi/xrdp 被 mask（主机与 72h 长跑共享 cgroup，见下）；
  NM/networkd/netd/panel/dnsmasq/nft 未动。**Part B 的 Docker/
  桌面考试必须不用 --core-only 重建**，本 Part 结论不覆盖它们。
- 注入教训（承重，写进构建脚本注释）：宿主机 debugfs 1.47.0
  静默写坏——新目录 ext4 校验和坏、symlink 参数顺序相反、且大
  二进制大小对内容错（guest 里 panel/netd SEGV 循环、sha256
  不符，查了一下午的"开机慢"真凶）。改 guest 自注入（直启
  init=/bin/bash + user 网 curl 宿主机 HTTP + guest 内 SHA256
  校验），不要再对这个镜像用 debugfs。

### 拓扑（同一虚拟二层，真家庭局域网形态）

```
[上游主路由 VM] 192.168.31.1 真 dnsmasq DHCP(.100-.200)+DNS，
    ip_forward=1，"外网" 198.51.100.10/32 在 lo（HTTP，记录源 IP；
    /big 4MiB 定值、/slow 45 秒滴流），IPv6 fd00:31::1/64+2001:db8::10
[MoyeOS VM] 单网卡 ens3，旁路由 192.168.31.2/24，网关 .1（1536M）
[客户端 VM] DHCP 拿 .200，默认网关手动改 .2
```

二层是 harness 自带的 Python hub（QEMU socket 协议 4 字节长度+帧，
广播如傻瓜交换机）：**QEMU 自己的 socket listen 实证只收一个
peer**（第二台 VM 无 DHCP/ARP），三机改 connect hub。目的地
198.51.100.10 在网段外，客户端只能经默认网关到达——同网段直连
冒充不了转发。辅助机是 1.0.1-test 镜像 init=/bin/bash（沿用
1.0.1 三机套件做法），MoyeOS 正常 systemd 开机。镜像无 tcpdump，
抓包用客户端 AF_PACKET 原始套接字全程记录。

### 逐项（39/39，原始证据在日志）

- 开机/向导 API：单口 NM 先从主路由拿 DHCP；setup/login；
  `network/detected` 报 wired=1、recommended=bypass。预检好配置
  不拦（gateway ARP 有应答）；**IP 冲突真拦截**：地址设成活客户
  端 .200 → `address_conflict error "192.168.31.200 is already
  in use by 52:54:00:00:31:13"`、blocking=true。
- 应用（本机 API 普通 apply，远程 180 秒是下一 Part）：
  applied+health ok+initialized=true+reasons=[]；静态 .2/24、
  default via .1；networkctl 认 10-moyeos-bypass.network、
  NM 报 ens3:unmanaged；sysctl 实读 ip_forward=1、
  conf.all+ens3 send_redirects=0、rp_filter=2、v6 转发=0；
  sysctl-ownership.json 落盘。
- nft 真加载：`nft list table inet moyeos` 全表在（input/forward
  drop、masquerade、Docker 桥规则）；生成语法过真 nft -c 与
  dnsmasq --test（apply 管线内，阶段 2 的"未过后端工具"关闭）。
- 转发/NAT/回程：客户端 ping+HTTP 通；**masquerade 源=管理 IP**
  ——上游 HTTP 日志全部 `src=192.168.31.2`（/big×3、/slow、
  panel-stopped、after-rollback、after-reboot），无 .200；
  4MiB 下载 sha256 `b4f72b99…103b` 一致（回程经 MoyeOS 的真
  证据）；45 秒长连接滴流完整；nft 同口规则计数 >0（注：ct
  established 在前，计数只数新连接首包，4 包不代表流量少）。
- 无 ICMP Redirect：客户端全程抓包 type=5 共 0 帧（echo 8/0、
  ARP 都看得见，抓包不是瞎的），路由无 redirect 缓存。
- 防火墙：同网段 8090 通；未开放口 18099 超时（drop 非 refused）；
  其他网段源 192.168.99.100 访问 8090 超时。
- DHCP：MoyeOS 无 67 监听、dnsmasq.conf 无 dhcp-range；客户端
  重新 dhcpcd 仍从 .1 拿 .200+网关 .1（主路由租约不受影响），
  上游 dnsmasq 日志/租约在案。
- DNS moyeos：客户端经 .2 解析；本机 resolv.conf=127.0.0.1
  （带标记），`getent ahostsv4`+curl 域名通。
- DNS upstream：apply 成功；dnsmasq.conf 消失、服务 inactive、
  resolved inactive（如实，本机解析不依赖它）；resolv.conf=
  192.168.31.1，本机 getent+curl 通（08 §6(b) 核心项关闭）；
  客户端 DNS 指 .1 正常、.2:53 无应答；切回 moyeos 成功。
  未测：切桌面后 NM 解析恢复（桌面/切换在下一 Part）。
- IPv6：客户端手动 fd00:31::100/64+默认 via fd00:31::1，
  HTTP 到 2001:db8::10 成功且服务端见 src=fd00:31::100 本人；
  MoyeOS v6 转发=0、无 v6 路由——直达主路由实证。如实限制：
  手动地址/路由，**RA/SLAAC 未测**（上游没发 RA），不冒充。
- 错误网关回滚：网关填 .254 → `health check failed, rolled
  back: gateway 192.168.31.254 not answering…`；旧 .2/网关 .1/
  netd.json 原样，客户端转发+管理口都在。
- 关面板：stop moyeos-panel 后客户端 HTTP+DNS 照常（转发不依赖
  面板）；重启面板恢复。
- 重启恢复：systemctl reboot 后不重新 apply，.2/默认路由/nft
  全表/sysctl/resolv.conf/dnsmasq/initialized=true 全回，
  客户端 HTTP+DNS+4MiB 校验再过。

### bug 与设计修正

- **产品代码：零 bug、零改动**。旁路由生成/预检/健康/回滚/DNS
  归属/所有权在真 networkd/NM/nft/dnsmasq 下首轮即全对；golden
  未动（主路由容器出网疑点在 Part B 真 Docker 时裁定，用户已
  批准真 bug 直接改+标注）。
- 设计/原稿修正（harness 与构建层）：① QEMU socket listen 单
  peer，原稿"socket/mcast 同二层"需自带 hub；② debugfs 注入
  不可用（见上），image/inject-into-root.py 的 symlink 顺序也
  是反的（旧测试镜像显然手工补过），后续镜像工作走 guest 注入；
  ③ 计数器口径：bypass-forward 只数新连接，验收别拿它当流量。
- 观察（不拦）：MoyeOS ens3 有两个 fe80（networkd+内核），无害；
  getent hosts 先回 v6，文档/脚本用 ahostsv4；health 15 秒在
  TCG+共享 CPU 下够用（apply 含 NM/networkd 重启未超时）。

### 未测（本 Part 范围外或如实欠账）

真 Docker 五项、180 秒确认窗口真值、双网卡主路由 49 项回归、
桌面模式与 bypass→desktop→bypass 残留、UI 截图/向导点击、
IPv6 RA/SLAAC、Wi-Fi、真机。iptables/DOCKER-USER 在 Docker
masked 下未碰（Part B）。

### 环境与交接（Part B）

- 主机 2026-12-11 多次重启，72h 长跑被 supervisor 复活数次并与
  本考试共享 6G cgroup：我们的 VM 设 oom_score_adj=800（OOM 只
  杀考试机，实证一次，72h 三机完好），全程未杀/未碰 72h。干净轮
  前半独占、重启段 72h 已复活（只变慢）。考试结束三机已停，
  overlay 在 vm-tmp/stage3/（下轮 harness 自动重建 overlay）。
- 复用：`tests/stage3_bypass_vm.py` 的 hub/VM 类/上游服务可直接
  扩（Docker 需先不用 --core-only 重建镜像：构建脚本去掉该旗标
  即可，约 2 分钟；内存按 72h 是否在跑调 mem=，核心版 896M 也
  能开机但慢）。端口 14770/18765，串口 sock 在 vm-tmp/stage3/。
- 无合并/推送/发布；桌面未动。

---

## Part B：真 Docker 五项 + 180 秒真值 + 模式往返 + UI 截图（2026-12-11）

**结论：Docker/往返 48/48、180 秒真值 20/20、UI 向导 11/11，
QEMU TCG 虚拟机实测（非真机）。途中抓到并修掉 7 个真 bug（见下），
每个都有发现轮原始日志 + 修复后干净轮。**

### 镜像与拓扑

- 全量测试镜像（不用 --core-only，Docker/lightdm/containerd/xrdp
  全启用）：1.0.1 正式 qcow2（SHA256 6cb7d195…，构建前后校验）
  + guest 自注入 1.0.2 panel/netd + 串口 root 自动登录（测试专用）。
  按修复进度共建 5 版：Docker/窗口干净轮跑 fixes2
  （84292fae…），UI 干净轮跑 fixes5（bc5185ef…，含其后三个
  UI/回滚修复；Docker/窗口未在 fixes5 重跑——其后改动只碰
  前端 refresh/CSS、回滚重启顺序与失败日志，回滚顺序由 UI
  真机回滚 + 单测覆盖，如实标注）。
- 拓扑同 Part A（L2 hub、上游 192.168.31.1 / MoyeOS .2 / 客户端
  .200 / 网外 198.51.100.10:18081），MoyeOS 768M、辅机 256M、
  oom_score_adj=800。UI 轮单机 user-net（10.0.2.15，hostfwd
  18770）+ 无头 Chromium，浏览器在客机看是非回环远程连接。
- 容器诚实标注：考试局域网离线、镜像不带容器镜像，容器是
  `docker import` 的 scratch 等价静态 Go 探针
  （tests/stage3_ctrprobe）。Docker 本体、docker0、iptables、
  DNAT、发布端口、resolv.conf 注入全是真的；容器 userland 是
  最小的。`-p 18088:8080 --restart unless-stopped`。

### 真 Docker 五项 + 开机顺序（干净轮 run7，48/48，1760 秒）

1. Docker 在跑时应用旁路由、同口转发：PASS（DOCKER-USER 两条
   moyeos 标记规则、sysctl 全对）。
2. 客户端回程：PASS（4MiB 校验和一致，整轮 AF_PACKET 无
   ICMP Redirect）。
3. 容器出站到上游、容器 DNS、发布端口（客户端访问）：PASS。
4. `systemctl restart docker`：PASS（规则本身扛过重启、容器
   回来、转发/DNS/发布端口全通）。**整机重启则抓到真 bug**
   （下 #4），修后 PASS：20:55:53 netd boot recovery →
   20:56:54 docker0 才建 → 20:57:12 journal
   `docker reconciliation: DOCKER-USER moyeos rules restored`，
   转发/容器/DNS 全通。
5. 切桌面清理保 Docker：PASS（见往返审计），容器不重启出站/
   发布端口照常。

### 模式往返 bypass→desktop→bypass + 桌面模式（同 run7）

桌面残留审计对开机基线逐项 PASS：sysctl 运行时值精确恢复
（send_redirects all/ens3 回 1、rp_filter ens3=2/all=0、
IPv6 转发 0；ip_forward=1 因 Docker 在跑——基线时 Docker 已
开机即为 1，本轮证明「不破坏 Docker」，基线 0→例外保留的
转换由单测覆盖，VM 未隔离）、MoyeOS nft 表消失、DOCKER-USER
的 moyeos 规则消失但链与 Docker 规则保留、无 MoyeOS 的
networkd/dnsmasq/nft/sysctl/resolved 文件、NM unmanaged 只剩
Docker 模式、resolv.conf 回 NM 符号链接、NM 接管 ens3 DHCP
拿到 .183、本机 DNS/上网通、面板在 DHCP 地址可达、状态
desktop 且无转发配置。再回旁路由：状态/4MiB 转发/容器出站
DNS 全 PASS。另测 dns_mode=upstream 本机解析 + upstream→桌面
第二条腿（08 §6(b)4）：PASS。
已知限制（Docker 本性，非 bug）：容器 resolv.conf 是启动时
快照，切桌面/改管理 IP 后旧容器 DNS 指旧地址，容器重启才
刷新（netd 不擅自重启用户容器）；出站与发布端口不受影响，
harness 记录了旧快照并显式重启容器复测 PASS。

### 180 秒真值（干净轮 run5，20/20，1834 秒，真 180 秒未注入）

- 远程（客户端 .200，非回环）普通 apply 改 IP：409
  guarded_apply_required，PASS。
- 远程 guarded .2→.3，响应随地址切换丢失；客机 1 秒 watcher
  实测 awaiting_confirm 窗口 **179.8 秒**。窗口内同时重启
  Panel+netd：同一 pending id、同一 deadline（不重新发 180
  秒），新 IP 活、旧 IP 没。到期自动恢复：deadline 后 196 秒
  观察到恢复完成（TCG 下回滚 apply 本身的时长，含重启后 boot
  recovery 重应用；窗口本身是 179.8 秒，两者分开记），旧
  .2/配置/服务全回、pending 清、journal 有
  `confirm window expired`，客户端在旧 IP 管理+转发+DNS 通。
- 确认路径：再次远程 guarded .2→.3，客户端经新地址 .3 登录、
  读 pending id、窗口内确认；越过原 deadline 后配置仍 .3、
  无回滚，.3 上转发/管理/DNS 通。

### UI 单网卡向导（干净轮 run6，11/11，真截图）

无头 Chromium 经 hostfwd 走完整首次向导，截图+页面文本在
tests/logs/stage3-partB-2026-12-11/ui/：建账号 → 单网卡模式卡
（检测 1 个有线口、主路由卡禁用并说明、旁路由推荐选中）→
旁路由表单预填 10.0.2.15/24·10.0.2.2·10.0.2.3 → 预检预览
（ARP/网关正常、远程 180 秒横幅、非阻断）→ 勾二次确认应用
→ 「旁路由已应用（等你确认）」+ 待确认横幅（截图时还剩 172
秒）→ 点确认保留 → Center 显示旁路由。诚实边界：user-net
证明向导/panel/netd 全流程，不证明转发（转发在三机轮）；
沙箱里 QEMU slirp DNS 10.0.2.3 是死的（客机探针 6 秒超时
实证），向导 DNS 上游改指客机内测试应答器 127.0.0.2:53——
流程全真，只有上游解析器是测试替身，日志明记。截图逐张
目检过（模式卡、完成卡）。

### 真 bug（全部已修 + 回归单测，golden 未动）

1. **Panel IPC 180 秒超时假报应用失败**（run1）：慢机器上
   网络 apply 超 180 秒，UI 说失败而应用其实成功了；guarded
   时更危险（确认窗口已在跑却报失败）。修：网络变更方法
   Panel 端 600 秒，名单收进 ipc.NetworkMutationMethods。
2. **netd 服务端 IPC 180 秒截止 → EOF**（run6 desktop_apply）：
   同一病的另一端，响应写不回去。修：解码到网络变更方法后
   连接截止放宽到 900 秒，两端共用同一份名单防再漂移。
3. **容器 DNS 被 Docker 悄悄换成 8.8.8.8**（run5）：旁路由
   resolv.conf 只有 127.0.0.1，Docker 剔回环后无剩余就塞
   Google DNS——容器 DNS 绕过 MoyeOS、局域网名全挂。修：
   resolv.conf 写 127.0.0.1+管理 IP，nft input 放行
   docker0/br-* 的 53（moyeos-docker-dns）。修后容器
   resolv.conf=192.168.31.2，重启/整机重启后都通。
   **主路由模式大概率同病，未在 Part B 改**（golden 锁定 +
   双网卡容器验收在 Part C；代码注释已标，Part C 必测必修）。
4. **桌面切换后无 IPv4、NM 永不 DHCP**（run5）：restartServices
   永远 NM 先重启，networkd 静态地址还在，NM 认成
   "connected (externally)"，networkd 随后撤址。修：按目标
   有无 networkd 接口定顺序（桌面 networkd 先撤址）。
5. **整机重启丢 DOCKER-USER 规则**（run6）：netd boot
   recovery 完成时 Docker 还没建链，规则无处可加且永不补；
   那轮转发靠 FORWARD 恰好 ACCEPT 才活（首开机是 DROP），
   不可依赖。修：netd 15 秒周期对账（只碰 moyeos 标记规则；
   桌面/无链/已对时无操作；也覆盖 Docker 后装/链被 flush）。
   不把 netd 排在 Docker 后面——路由不该等 Docker。
6. **慢机器上向导被踢回 Center**（UI run1）：refresh() 一次
   跑好几秒，3 秒定时器叠第二个，后完成的把人从向导踢出/
   重置步骤，截图实证（向导卡可点、截图已是 Center）。修：
   refresh 重入跳过 + 在向导时不许改 view。
7. **回滚恢复路径同 #4 顺序病**（UI run2）：首次向导应用
   失败（slirp DNS 死、健康检查 DNS 超时）回滚后 ens3 只剩
   fe80、无 IPv4。修：restartServicesAfterRestore 按恢复后
   有无 .network 文件定顺序；同时 apply 失败写 journal
   （此前远程失败连接已断、journal 无据，run3 靠它定位：
   `apply mode=bypass failed at health check: DNS server …`，
   且回滚后 DHCP 正常回来、用户看到错误页）。另修 UI 完成卡
   长文本 nowrap 叠字（run5 截图，.info dd 改换行，Center
   内核行同病一并好）。

观察（不拦）：pending confirm/rollback 的 HTTP 响应把 netd 的
confirmed 等字段解码进 ApplyResult 丢掉了（200 + 近空结果），
前端只看 HTTP 成功，功能无碍；guarded 应用时在飞的 fetch
可能挂在死 TCP 上较久（UI run2 600 秒），真实用户重开页面
即可见待确认横幅，是否加前端超时留后续决定；健康检查 DNS
探针要求上游 2 秒内应答、总窗 15 秒，慢上游会回滚——设计上
是「DNS 端到端通才算数」，如实记录不擅自放宽。

### 环境事故（如实，非产品问题）

主机多次重启（Docker run4、窗口 run2、UI run4 中途全灭重跑）；
1408M 考试机被 OOM 杀一次（oom_score_adj=800 生效，72h 完好，
此后 768M）；辅机 192M 开不了机（回 256M）；宿主 go1.27 工具链
compile 被外部清理，fixes5 的 panel 用 go1.22 构建（go.mod 即
1.22，测试镜像而已）。72h 全程未杀未碰（其间被其 operator
正常停/复活数次）。harness 自身的坑修了三个：中文 locale 下
"No such file" 永不匹配、串口回显命令含标记串导致假阳性、
bcrypt 登录 curl 超时给太短。

### 未测（Part C / 欠账）

双网卡主路由回归（含**主路由容器出站/DNS 与 golden 裁定**——
#3 的回环 DNS 病大概率同在，周期对账已覆盖主路由规则但双
网卡真机证据还没有；#4/#7 顺序修复对 router→desktop 也要
回归）、真机（EC-471G/宏碁）、Wi-Fi、IPv6 RA/SLAAC、
ip_forward 基线 0 的 VM 隔离转换、桌面视觉（未动）。
无合并/推送/发布。

### 证据

tests/logs/stage3-partB-2026-12-11/：三轮干净日志+results
JSON、ui/ 截图与页面文本、discovery/ 发现轮日志（run1 IPC
超时、run5 容器 DNS+桌面 DHCP、run6 重启丢规则+netd EOF、
UI run1 向导被踢、run2 回滚无 IPv4、run5 叠字截图）、fixes5
镜像构建日志。harness：tests/stage3_partb_vm.py（docker/window
两相）、stage3_partb_ui_vm.py + stage3_partb_ui.js、
stage3_ctrprobe/。go vet ./... + go test ./... 全过
（netd 6.375s / panel 6.180s / internal 全过）。
