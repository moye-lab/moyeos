# MoyeOS Phase 1 安全整改报告

日期：2026-12-09。范围：开工指令三项基础问题。网络写操作在本阶段
完成前未开放，Phase 1 结束时仍未开放（netd 不改真实网络）。

## 1. 移除固定公开默认密码：首次启动安全初始化

旧问题：0.2.0 镜像账号 `moye` / 密码 `moyeos` 公开写在 README。

新设计（已实施）：

- 镜像内 `moye` 账号密码**锁定**（`passwd -l moye`），root 锁定，
  不存在任何默认/公开密码；SSH/xrdp 在初始化前无密码可登录。
- 首次开机桌面**自动登录** `moye`（LightDM 配置
  `/etc/lightdm/lightdm.conf.d/50-moyeos-autologin.conf`），
  使用户无需密码即可到达本地桌面打开 MoyeOS Center。
  自动登录会话权限受限：无可用 sudo（密码锁定）、不在 docker 组
  （docker 组在初始化时才授予，避免等同 root 的权限暴露给未初始化会话）。
- Center 首次打开显示初始化页：设置管理员密码（≥8 位）。
  管理员密码以 PBKDF2-HMAC-SHA256（210000 次迭代、16 字节随机盐）
  存于 `/var/lib/moyeos/admin.json`（0600，属主 moyeos-panel）。
- 初始化同时经 netd 白名单 IPC `complete_setup`：
  设置系统账号 `moye` 密码为同一密码、加入 docker 组、
  删除自动登录配置、写初始化标记。`complete_setup` 仅可成功一次，
  重复调用拒绝。
- 初始化接口双重限制：仅未初始化时可用，且仅接受回环地址请求。
- 下次开机：图形登录用初始化时设置的密码；Center 登录同密码。

残余风险（如实说明）：

- 首次开机到完成初始化之间，任何能物理接触机器/虚拟机控制台的人
  都可以抢先完成初始化并设定密码。这是无默认密码方案的固有窗口，
  与路由器首次设置同类；应在可信环境完成首次初始化。
- 管理员密码与系统账号密码相同（单用户个人系统取舍）；
  后续可拆分。
- 会话令牌存内存，panel 重启后需重新登录（可接受）。

## 2. Panel 默认只监听 127.0.0.1:8090

- 代码默认值与 systemd unit 均为 `127.0.0.1:8090`
  （旧：`0.0.0.0:8090`）。`MOYEOS_ADDR` 仍可覆盖，
  覆盖即使用者自担暴露风险，文档明示。
- 远程管理本阶段不开放；后续如需，先有鉴权（已具备）再评估
  监听范围与 TLS。

## 3. 鉴权

- 除 `GET /api/v1/health`、`GET /api/v1/setup/status`、
  `POST /api/v1/setup`（回环+未初始化）、`POST /api/v1/login` 外，
  全部 API 需登录会话；未初始化返回 409，未登录返回 401。
- 会话 Cookie：随机 32 字节令牌、HttpOnly、SameSite=Strict、12 小时。
- 登录失败锁定：同一来源 5 次失败锁定 5 分钟（429）。

## 4. panel 与 netd 安全边界（IPC 契约）

- panel 以专用系统用户 `moyeos-panel` 运行（非 root、非 DynamicUser，
  以便持久化 `/var/lib/moyeos` 并加入 `moyeos` 组访问 socket），
  systemd 沙箱：NoNewPrivileges、ProtectSystem=strict、
  ProtectHome、PrivateTmp 等。
- netd 以 root 独立运行（需要设系统密码、写配置），
  与 XFCE/浏览器/panel 生命周期分离。
- IPC：Unix socket `/run/moyeos/netd.sock`，属组 `moyeos`、0660；
  每行一个 JSON 请求/响应；方法白名单：
  `ping`、`get_status`、`get_interfaces`、`get_config`、
  `validate_config`、`apply_config`、`rollback_config`、
  `complete_setup`。未知方法一律拒绝，**无任意命令执行接口**；
  panel 客户端同样校验白名单。
- netd 内部固定 argv 调用 `chpasswd`/`usermod`（无 shell、
  密码经 stdin），不接受调用方传入的命令或路径类参数
  （`complete_setup` 仅接受密码字段）。
- `apply_config` 本阶段仅校验+备份+持久化，
  结果中 `applied_to_network=false` 明示未改真实网络。

## 未做（安全相关）

- TLS（本机回环不需要；远程开放前必须）。
- 管理员/系统密码拆分、密码修改界面、多用户。
- netd 真实网络下发时的权限收敛（届时再评估 capability 拆分）。
