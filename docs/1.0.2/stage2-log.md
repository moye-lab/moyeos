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
