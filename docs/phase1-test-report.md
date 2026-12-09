# MoyeOS Phase 1 测试报告

日期：2026-12-09。分支 `phase-1`。未测试项明确标注，不冒充通过。

## 自动化测试

命令：`go vet ./...`（无输出，通过）；`go test -v ./...`。

结果：21 个测试全部 PASS，0 FAIL。

```text
ok  moyeos          (panel: 鉴权/初始化/登录锁定/系统采集/API)
ok  moyeos/netd     (白名单/配置校验/备份回滚/complete_setup 仅一次)
?   moyeos/internal/ipc  [no test files]
```

覆盖要点：

- 初始化流程：未初始化 409、弱密码 400、初始化成功下发 HttpOnly
  会话、admin.json 权限 0600、重复初始化 409、非回环初始化 403。
- 鉴权：未登录 401、health 公开、5 次失败锁定 429（正确密码也被锁）、
  登录/退出会话失效。
- 密码哈希：PBKDF2 验证正确/错误密码、哈希不含明文。
- netd 白名单：`exec`/`run_command`/`shell`/空方法等一律
  `method_not_allowed`；`ping` 正常。
- 配置：合法模型通过；非法角色、重复接口、DHCP 池逆序、
  静态地址非 CIDR 被拒；apply 产生备份且
  `applied_to_network=false`；rollback 恢复上一配置；
  无备份 rollback 失败。
- complete_setup：设置 moye 密码、删除自动登录配置、第二次拒绝、
  status 反映 setup_done。

前端：`npm run build`（vue-tsc 类型检查 + Vite 构建）通过，
产物 index.html 0.41 kB、CSS 3.65 kB、JS 79.54 kB（gzip 31.47 kB）。

## 虚拟机验证

（见下方记录，镜像构建完成后填写实际结果）

## 未完成事项

- 网络写操作全部未开放：WAN/LAN 配置、DHCP/DNS 服务、NAT/防火墙、
  端口转发、静态路由、VLAN/网桥均未实现（页面为「开发中」）。
- 设备列表、流量监控、网络诊断、应用管理未实现。
- 系统管理仅 netd 状态只读展示；更新/日志/备份恢复界面未做。
- 远程管理未开放（panel 仅回环）；无 TLS。
- 管理员密码与系统密码未拆分；无改密界面；单用户。
- 真实笔记本（EC-471G）硬件未验证：屏幕/亮度/触摸板/Wi-Fi/合盖/休眠。
- UEFI 启动本阶段镜像未复测（0.2.0 已验双启动，构建管线未改启动部分）。
- 桌面 GUI 内实际点击初始化流程未做（以 curl 走同一 API 验证）。
