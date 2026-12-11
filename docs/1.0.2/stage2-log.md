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
