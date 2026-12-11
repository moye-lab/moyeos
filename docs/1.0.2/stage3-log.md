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
