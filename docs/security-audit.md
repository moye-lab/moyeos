# MoyeOS 安全审计（Phase 7，1.0.0 前）

范围：panel / netd / internal/apps / internal/ipc / apps 清单与脚本 /
deploy units / image 构建与 preseed / center（Tauri）。
方法：源码通读 + 关键词扫描（密钥、默认密码、0.0.0.0 绑定、
exec/shell、权限位）+ 路由/IPC 白名单逐项核对 + 新增回归测试。
状态分级：本报告结论为代码审计 + 自动化测试，未做真机/VM 复测。

> 1.0.1 补记（开发分支 `fix-1.0.1`，未发布）：下文“已修复发现”
> 与“残余风险”为 1.0.0 发行时状态，不回改历史；其中残余风险
> 2（ssh/xrdp 默认启用）与 9（panel 未校验 Host）已在 1.0.1
> 分支修复，见文末“1.0.1 补记”。1.0.0 下载镜像仍为原状态。
> 分发完整性：GitHub Release v1.0.0 提供完整 qcow2 单文件，
> Gitea Release v1.0.0 提供 qcow2 与 ISO 的分片（ISO 仅在
> Gitea）；分片拼接后须校验整文件 SHA256——qcow2
> `3b990760b37cda47f1a9bdcb31e458fa8f34c7ee33ba54183fad34a01ad2c5f8`、
> ISO `cab7faab945609892fbd3095c5fd188a93f7619bf72c36b5b31d6311759ceae6`。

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
- 备份内容：只含 netd 网络配置与已安装应用清单
  （id/名称/版本/是否预装），不含管理员密码哈希、系统密码、
  WireGuard 私钥（测试断言无 password 字段），也不含各应用
  配置与数据（Mihomo/AdGuard 配置、Docker 容器/镜像/卷）、
  系统文件与软件包——备份不是系统快照，恢复不了这些内容；
  非预装应用恢复时只从本机已有 bundle 重装。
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
2. ssh/xrdp 随镜像启用（**1.0.1 分支已改默认关闭**，见文末补记；
   1.0.0 镜像仍为此状态）。网络配置应用前没有 nftables 表，
   初始化后密码登录的 ssh/xrdp 对所连网络可见；应用后 WAN
   input 默认 drop、LAN 全放行（LAN 视为可信）。如需收紧，
   后续可加“仅 LAN ssh”自定义规则或默认关 xrdp。
3. apt 升级无事务回滚：`apt-get upgrade`（非 dist-upgrade、
   --force-confold）失败时只能看输出尾部人工处理；不自动重启，
   界面提示 reboot_required。升级前建议先下载备份，但须知
   备份只含网络配置与应用清单、不含软件包，**不能回滚升级**。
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
9. panel 未校验 Host 头（DNS rebinding 纵深，**1.0.1 分支已补
   Host/Origin 白名单**，见文末补记；1.0.0 仍为此状态）：
   Origin 校验 + SameSite=Strict + 回环绑定已大幅收窄，
   远程开放前补 Host 白名单。

## 1.0.1 补记（开发分支，未发布、未 VM 复测）

- **SSH/xrdp 默认关闭**：1.0.1 起二者默认不启用，需要时在
  Center 内手动开关。残余风险 2 因此收窄为“用户主动开启后”
  的暴露面：开启期间密码登录对所连网络可见（网络配置应用后
  WAN input 默认 drop、LAN 视为可信），用完应关回。
  1.0.0 已下载镜像不受此修复覆盖。
- **panel Host/Origin 白名单**：Host 必须为 127.0.0.1 /
  localhost / ::1（`MOYEOS_ALLOWED_HOSTS` 可显式追加主机名，
  追加即扩大信任面，须谨慎）；Origin 若存在，其 host 同样
  须在白名单，否则 403。残余风险 9 在 1.0.1 分支关闭；
  原发现 7 的 Origin 校验被此白名单取代并加强。
- **Docker Manager `sg` 重执行**：当前桌面会话未带 docker 组
  权限时，GUI 经 `sg` 以 docker 组重新执行自身。这只激活
  用户已有的 docker 组成员资格，不给非成员新增权限；
  Docker socket 等同 root 的既有风险不变（见残余风险 1）。
- **桌面图标与短名**：Center 与四个 Manager 改独立图标、
  桌面短名（Center/Mihomo/Docker/AdGuard/WireGuard）、菜单
  全名，纯显示修复，无权限面变化。
- **应用实现范围（安全相关口径）**：Docker Manager 已实现
  容器/镜像列表、容器 start/stop/restart、日志，未实现
  创建/删除/拉取/exec/卷与网络管理；Mihomo Manager 默认
  仅 127.0.0.1、无 TUN、不接管流量/DNS，配置导入不做内容
  审查（导入的配置可改变其监听行为，须用户自审），未实现
  订阅/延迟测试/规则编辑；AdGuard Manager 默认禁用，启用后
  DNS 127.0.0.1:5353、Web 127.0.0.1:3000、绝不自动接管 53，
  未实现过滤列表/上游编辑；WireGuard Manager 经 netd
  创建/启停/删除隧道、私钥不经 GUI、默认不改默认路由，
  未实现 Peer 管理与客户端配置导出。
- **IPv6 口径**：仅 SLAAC（networkd RA，M/O 位关），
  不支持 DHCPv6-PD（不向上游请求前缀委派、无 DHCPv6 地址
  分配）；文档与界面不得宣称 PD 能力。
- 本补记为文档准确性修订，未新增自动化/VM/真机验证结论；
  上述 1.0.1 修复待 1.0.1 构建后复测。

## 1.0.1 补记：局域网 Web

- Panel 监听 0.0.0.0:8090，局域网 Web 默认开启（无头设备需求），Center 系统页可关闭。
- WAN 防护三层：来源 IP 必须为回环/私有/链路本地（公网来源 403）；Host 白名单
  （回环/私有 IP 字面量、localhost、moyeos.local）防 DNS rebinding；路由配置应用后
  nftables input 策略 drop、仅 LAN 接口放行。Origin 同白名单。
- 首次 setup 可经局域网完成（仅未初始化时，完成后 409 关闭）；全部管理 API 需登录。
- SSH/xrdp 默认关闭，开启需在 Center 系统页显式操作并有风险提示。

## 1.0.1 补记：权限逐目录审计（未发布、未 VM 复测）

起因：systemd 报 `/etc/moyeos` 已存在但 mode 0770 与
`ConfigurationDirectory` 默认 0755 不符。0770 不是设计权限，
是构建机 umask 把 `mkdir -p` 建成 0770 的残留。修法不是一刀切
0755，而是逐目录定权限，unit 声明、镜像构建、安装脚本、
代码 MkdirAll/Chmod 四处对齐（测试 `TestDeployPermissionModes`）：

| 路径 | 权限 | 属主 | 理由 |
|---|---|---|---|
| `/etc/moyeos` | 0750 | root:moyeos | netd `ConfigurationDirectoryMode=0750`；组内可穿越到 apps/，组外不可见拓扑配置 |
| `/etc/moyeos/netd.json` | 0600 | root:moyeos | 网络拓扑，仅 root（netd）读写 |
| `/etc/moyeos/dnsmasq.conf`、`nftables.conf` | 0640 | root | 生成文件，只由 root 服务（dnsmasq/nft）读 |
| `/etc/moyeos/apps` | 0710 | root:moyeos | 仅穿越不列目录 |
| `/etc/moyeos/apps/<id>` | 0750 | moye | 桌面 GUI 写自己的应用配置 |
| `/var/lib/moyeos` | 0710 | moyeos-panel:moyeos | panel `StateDirectoryMode=0710`；仅穿越，使 moye 能到达应用数据目录（此前 0700 panel 属主，moye 穿越不进自己的数据目录） |
| `/var/lib/moyeos/admin.json` | 0600 | moyeos-panel | 管理员密码哈希 |
| `/var/lib/moyeos/apps` | 0710 | root:moyeos | 仅穿越 |
| `/var/lib/moyeos/apps/registry.json` | 0600 | root:moyeos | 应用注册表，netd 读写 |
| `/var/lib/moyeos/apps/<id>` | 0750 | moye | 应用数据 |
| `/var/lib/moyeos-netd`（含 backups/） | 0700 | root:moyeos | netd `StateDirectoryMode=0700`；配置备份、dnsmasq 租约、setup 标记（0600） |
| `/var/log/moyeos` / `apps` / `apps/<id>` | 0750 / 0710 / 0750 | root:moyeos / root:moyeos / moye | 应用日志 |
| `/run/moyeos` | 0750 | root:moyeos | netd `RuntimeDirectoryMode=0750`（此前 0755） |
| `/run/moyeos/netd.sock` | 0660 | root:moyeos | 白名单 IPC，仅 moyeos 组（panel、桌面用户）；组缺失/chown 失败时收紧 0600 fail closed（此前留 0660 root:root） |
| `/run/docker.sock` | 0660（Docker 默认，未改） | root:docker | panel 用户不在 docker 组；桌面用户 moye 在 docker 组（等同 root，残余风险 1）；仓库无任何 chmod docker.sock |
| `/etc/wireguard` / `<name>.conf` | 0700 / 0600 | root | WireGuard 私钥 |
| networkd/NM/sysctl/resolved 生成文件 | 0644 | root | 需 systemd-network 用户、NM、systemd-sysctl 读取；内容无密钥 |
| 二进制 / unit / NM unmanaged conf | 0755 / 0644 / 0644 | root | 常规 |

- systemd 用户：netd root:moyeos（下发网络/应用生命周期/设系统
  密码，IPC 白名单无任意命令）；panel moyeos-panel:moyeos +
  NoNewPrivileges/ProtectSystem=strict 等沙箱；dnsmasq/nftables
  root（读 0640 生成配置、绑 53/写规则）；应用后台服务 root
  （残余风险 7 的签名边界不变）；Center/Manager GUI 为 moye。
- 无 777：deploy units、install.sh、build-disk-image.sh 经测试
  扫描无 `777`；代码权限位均为 0600/0640/0644/0660/0700/0710/
  0750/0755。
- IPC 白名单不变：netd 方法白名单 + socket 0660 moyeos 组；
  panel 侧同样校验白名单后才发请求。
- OpenAPI：`GET /openapi.json` 与 `/api/v1/openapi.json` 返回
  真实 OpenAPI 3 JSON 规格（无密钥，仍受 loopback/LAN 来源与
  Host 白名单约束，管理 API 本身仍须登录）；不提供 Swagger
  UI/Redoc，`/docs`、`/swagger*`、`/redoc*`、`/api/docs`
  一律显式 404 JSON，绝不回落 SPA HTML（测试
  `TestOpenAPISpecJSONNotSPA`、`TestDocsPaths404JSONNotSPA`）。
- 账号与网络初始化分离：`account_setup_done` 与
  `network_initialized` 独立报告（health/setup/status/netd
  status）；接口为空、DHCP 关闭或 dnsmasq/nftables 未生成时
  网络状态为未初始化并列明 reasons，界面不得宣称路由已初始化。
  NIC 所有权见 `docs/network-ownership.md`。
- 本补记为代码 + 自动化测试结论，未做 1.0.1 镜像 VM/真机复测。
