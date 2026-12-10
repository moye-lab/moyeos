# MoyeOS 安全审计（Phase 7，1.0.0 前）

范围：panel / netd / internal/apps / internal/ipc / apps 清单与脚本 /
deploy units / image 构建与 preseed / center（Tauri）。
方法：源码通读 + 关键词扫描（密钥、默认密码、0.0.0.0 绑定、
exec/shell、权限位）+ 路由/IPC 白名单逐项核对 + 新增回归测试。
状态分级：本报告结论为代码审计 + 自动化测试，未做真机/VM 复测。

## 已修复发现

| # | 严重度 | 发现 | 修复 |
|---|---|---|---|
| 1 | 高 | netd 配置校验对接口名只查空格/斜杠，换行/引号可注入生成的 networkd/NM/nftables 配置（root 写文件） | 接口名统一 `^[A-Za-z0-9_.\-]{1,15}$` 白名单；LAN 地址强制 IPv4 CIDR。测试 `TestValidateIfaceNameInjection` |
| 2 | 中 | 应用 manifest 的 name/description/version 原样进入 .desktop 与 systemd unit，`service.args` 以空格拼进 ExecStart，换行可注入 unit/desktop 条目 | Validate 拒绝控制字符与含空白/引号的 service 参数。测试 `TestManifestInjectionRejected` |
| 3 | 中 | panel 监听地址可由 `MOYEOS_ADDR=0.0.0.0:8090` 误暴露管理面到 LAN/WAN，无任何拦截 | 非回环监听默认拒绝启动，须显式 `MOYEOS_ALLOW_REMOTE=1`。测试 `TestValidateListenAddr` |
| 4 | 中 | preseed late_command 在首次初始化前就把安装用户加入 docker 组（等同 root），与磁盘镜像的“初始化后才给 docker”设计矛盾 | preseed 只加 ssl-cert，docker 组仍由 complete_setup 授予 |
| 5 | 低 | `/etc/moyeos/netd.json` 与应用 registry.json 为 0644（网络拓扑本机任意用户可读） | persist/registry/构建脚本/install.sh 统一 0600 |
| 6 | 低 | netd IPC 单请求行无上限（组内进程可耗尽内存）；apply/rollback 并发可竞态写生成文件 | 请求上限 1MiB；apply/rollback/restore 串行化互斥 |
| 7 | 低 | panel 无 Origin 校验（仅靠 SameSite=Strict Cookie 防 CSRF） | 带 Origin 头的跨源请求一律 403（纵深防御）。测试 `TestOriginCheck` |
| 8 | 低 | 应用 bundle 内程序/图标为符号链接时会被跟随复制并以 0755 安装 | copyFile 拒绝符号链接与非普通文件。测试 `TestInstallRejectsSymlinkProgram` |

## 核查通过（无发现）

- 密钥/默认密码：仓库无真实密钥、无公开默认密码；系统账号与 root
  镜像内锁定，首次初始化才设密码。`image/vm-acceptance*.py` 中的
  `testpass123` 仅为 VM 验收脚本自设的初始化密码，不进镜像。
- 绑定地址：panel 默认 127.0.0.1:8090；Mihomo mixed/controller、
  AdGuard Web/DNS 均只绑 127.0.0.1；无 0.0.0.0 监听（测试脚本除外）。
- panel 路由鉴权：除 health、setup/status、setup（仅回环+仅未初始化）、
  login、logout 外全部 requireAuth，含 Phase 7 新增的
  update/logs/backup 路由（测试 `TestPhase7RoutesRequireAuth`）。
- netd IPC：方法白名单、socket 0660 属组 moyeos、无任意命令接口；
  新增 update/logs/backup 方法均为固定 argv（apt/journalctl）、
  单元白名单、行数/输出截断、超时。diagnose/service_control/
  wg_* 参数校验沿用 Phase 4。
- 路径穿越：bundle_id/app id/WG 名/日志单元/备份内 app id 均有
  白名单正则；备份恢复严格 JSON（DisallowUnknownFields）+
  format/version 校验 + 配置全量 validate，失败回滚不落盘。
- 备份内容：只含 netd 配置与应用注册表清单，不含管理员密码哈希、
  系统密码、WireGuard 私钥（测试断言无 password 字段）。
- 文件权限：二进制 0755、unit 0644、admin.json/WG 配置/备份
  0600、/etc/wireguard 0700、netd StateDirectory 0700；
  panel unit 有 NoNewPrivileges/ProtectSystem=strict 等沙箱项。
- 登录：PBKDF2-HMAC-SHA256（210k 迭代、随机盐）、失败锁定、
  会话随机令牌 + HttpOnly + SameSite=Strict Cookie。

## 残余风险（已知接受 / 待后续）

1. 桌面用户 `moye` 初始化后同时在 sudo、docker、moyeos 组，
   等同 root：可直接调用 netd 全部白名单方法。这是单用户桌面
   路由 OS 的既定模型，panel 鉴权防的是网络侧与未初始化阶段，
   不是防本机已登录用户。
2. ssh/xrdp 随镜像启用。网络配置应用前没有 nftables 表，
   初始化后密码登录的 ssh/xrdp 对所连网络可见；应用后 WAN
   input 默认 drop、LAN 全放行（LAN 视为可信）。如需收紧，
   后续可加“仅 LAN ssh”自定义规则或默认关 xrdp。
3. apt 升级无事务回滚：`apt-get upgrade`（非 dist-upgrade、
   --force-confold）失败时只能看输出尾部人工处理；不自动重启，
   界面提示 reboot_required。升级前建议先下载备份。
4. 备份文件无加密/签名，含网络拓扑；恢复入口需登录鉴权，
   但拿到备份文件的人可改配置再诱导恢复——按敏感文件保管。
5. Tauri Center 的 CSP 为 null，窗口加载本机 http://127.0.0.1:8090；
   会话 Cookie 无 Secure 标志（回环 http 的必然结果）。
   若将来开放远程管理，必须先上 HTTPS 并复审这两项。
6. 登录锁定按来源 IP 计数，回环场景所有本机请求同 IP，
   恶意本机进程可触发锁定造成拒绝服务（可用性问题，非越权）。
7. 应用 bundle 无签名，安装即注册 root systemd 服务；
   信任边界是 /usr/share/moyeos/bundles 的 root 所有权。
   应用仓库/签名仍是未实现项。
8. ISO 路径陈旧：`image/build-moyeos-iso.sh` 仍是 0.1.0 重制包
   （引用仓库不存在的 modify-iso-root.py 等），preseed 只装
   panel 不装 netd/Center；`image/inject-into-root.py` 是
   0.5.0 增量注入专用。Phase 7 ISO 构建须刷新这条链，
   不能直接沿用。
9. panel 未校验 Host 头（DNS rebinding 纵深）：Origin 校验 +
   SameSite=Strict + 回环绑定已大幅收窄，远程开放前补 Host 白名单。
