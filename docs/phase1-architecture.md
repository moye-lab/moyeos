# MoyeOS Phase 1 架构说明（新旧变化 + IPC 契约）

日期：2026-12-09。分支 `phase-1`，未合并 main，未改 v0.2.0 Release。

## 新旧架构变化

| 方面 | 0.2.0（旧） | Phase 1（新） |
|---|---|---|
| 定位形态 | 只读仪表盘 | MoyeOS Center 框架（左导航 11 页） |
| 默认密码 | `moye`/`moyeos` 公开 | 无默认密码，首次初始化设置 |
| panel 监听 | `0.0.0.0:8090` 无鉴权 | `127.0.0.1:8090` + 登录鉴权 |
| panel 运行身份 | DynamicUser | 专用用户 `moyeos-panel` + `moyeos` 组 |
| 网络核心 | 无（NetworkManager 全管） | `moyeos-netd` 独立 root 服务（骨架） |
| 特权边界 | 无写操作 | panel→netd 白名单 IPC，无任意命令 |
| 配置模型 | 无 | 统一模型（接口角色 wan/lan/local/unused、DHCP、DNS）+ 校验/备份/回滚 |
| 桌面入口 | 快捷方式打开面板 | 快捷方式打开 Center（同地址） |
| 未实现页面 | 无（只有仪表盘） | 明确「开发中」，不伪造数据 |

不变：Debian 13 + XFCE 桌面、Go + Vue 3 + TypeScript、
单二进制内嵌前端、开机即用预装镜像形态、Docker/xrdp/SSH 预装、
apt 国内源、BIOS/UEFI 双启动。

## 服务关系

```text
XFCE 桌面 ──快捷方式──> 浏览器 127.0.0.1:8090 ──> moyeos-panel
                                                      │ Unix socket
                                                      │ 白名单 JSON IPC
                                                 moyeos-netd (root)
                                                      │
                                    /etc/moyeos/netd.json（配置）
                                    /var/lib/moyeos-netd/backups（备份）
                                    complete_setup: chpasswd/usermod/删自动登录
桌面/panel 退出或崩溃 ──✗──> 不影响 netd
```

## IPC 契约

- 传输：Unix socket `/run/moyeos/netd.sock`（属组 `moyeos`，0660），
  每行一个 JSON：请求 `{"method": "...", "params": {...}}`，
  响应 `{"ok": true, "result": {...}}` 或
  `{"ok": false, "error": {"code": "...", "message": "..."}}`。
- 类型定义：`internal/ipc/ipc.go`（panel 与 netd 共用）。

| 方法 | 参数 | 结果 | 说明 |
|---|---|---|---|
| `ping` | - | `{pong, version}` | 存活探测 |
| `get_status` | - | `Status` | 版本/初始化状态/配置版本/运行时间 |
| `get_interfaces` | - | `{interfaces[]}` | 真实接口 + 配置中的角色 |
| `get_config` | - | `Config` | 当前配置模型 |
| `validate_config` | `Config` | `{valid}` | 仅校验 |
| `apply_config` | `Config` | `ApplyResult` | 校验+备份+持久化，`applied_to_network=false` |
| `rollback_config` | - | `ApplyResult` | 恢复最近备份到配置文件 |
| `complete_setup` | `{password}` | `CompleteSetupResult` | 仅一次：设系统密码/加 docker 组/删自动登录 |

配置模型 `Config`：`version=1`、`interfaces[]`（name、role、
ipv4{mode: dhcp/static/pppoe/none, address(CIDR), gateway, dns[]}）、
`dhcp{enabled, pool_start, pool_end, lease_seconds}`、
`dns{upstreams[]}`。校验规则见 `netd/config.go: validateConfig`
（角色枚举、接口名唯一、静态地址 CIDR、DHCP 需 LAN 且地址池有序等）。

## panel API 分层

- 公开：`GET /api/v1/health`、`GET /api/v1/setup/status`、
  `POST /api/v1/setup`（回环+未初始化）、`POST /api/v1/login`、
  `POST /api/v1/logout`。
- 鉴权后：`GET /api/v1/system/info`、`/system/resources`、
  `/network/interfaces`、`/netd/status`（经 IPC 代理 netd 状态）。
- 统一结构化错误 `{error:{code,message}}`；未知 API 404 JSON。

## 仓库布局变化

```text
go.mod            模块根（module moyeos）
panel/            Center 后端 + frontend/（Vue）
netd/             网络核心守护进程
internal/ipc/     IPC 契约与配置模型
deploy/           systemd 单元（panel/netd）
image/            镜像构建脚本
docs/             报告与说明
```
