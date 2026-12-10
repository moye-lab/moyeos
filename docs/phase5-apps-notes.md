# Phase 5 Manager 应用说明

四个单文件 Python3 GTK3 应用，位于 `apps/moyeos-{mihomo,docker,adguard,wireguard}-manager/`，
manifest version 0.5.0，service args 均为 `--daemon`，图标复用 moyeos-hello 的 icon.png。
每个脚本三种形态：无参数开独立 GTK 窗口（中文标签、刷新按钮、状态文本区）、
`--daemon` 后台、`--selftest` 无显示自检打印 ok 退出 0。无假数据：查询失败一律在
状态区显式报错（核心缺失、socket 权限不足、控制器不可达等）。

netd IPC 客户端为复制进每个单文件包的共享片段：Unix socket
`/run/moyeos/netd.sock`，一行 JSON 请求 `{"method","params"}`、一行 JSON 响应
`{"ok","result"}` / `{"ok":false,"error":{"code","message"}}`。
为便于测试，路径可用环境变量覆盖（生产默认不变）：`MOYEOS_NETD_SOCK`、
`MOYEOS_MIHOMO_BIN`、`MOYEOS_MIHOMO_API`、`MOYEOS_ADGUARD_BIN`、`MOYEOS_DOCKER_SOCK`。

## Mihomo Manager（moyeos-mihomo-manager）

- 已实现：daemon 确保 `$MOYEOS_APP_CONFIG/config.yaml` 存在（缺失时生成安全默认：
  mixed-port 7890、bind-address 127.0.0.1、allow-lan false、mode rule、
  log-level info、external-controller 127.0.0.1:9090、dns enable false、
  proxies []、PROXY select 分组仅含 DIRECT、rules MATCH,DIRECT；无 TUN）。
  核心 `/usr/local/bin/mihomo` 存在时 `os.execv(mihomo -d <configdir>)`，
  systemd 直接管理核心；缺失时空转心跳 + 写 status.json（core_present=false），
  每 5 秒复查，核心出现后自动 exec。GUI 查 `/version`、`/proxies` 显示版本与
  分组/节点树；按钮：刷新、启动/停止/重启服务（netd `service_control`，
  unit `moyeos-app-moyeos-mihomo-manager`）、查看配置、导入配置
  （文件选择器拷贝 YAML，旧配置留 `config.yaml.bak`，导入后提示手动重启）、
  切换到选中节点（`PUT /proxies/<group> {"name": node}`，已实现；
  仅 Selector 分组可切换，失败显式报错）。
- 安全：默认不接管系统流量/DNS，GUI 顶部明示。导入配置不做内容审查，
  GUI 提示用户确认导入配置不接管 DNS/流量；配置目录写入权限不足时显式报错。
- 未实现：节点延迟测试、订阅管理、规则编辑。

## Docker Manager（moyeos-docker-manager）

- 已实现：daemon 空转心跳，周期（10 秒）写 `$MOYEOS_APP_DATA/status.json`
  （docker socket 是否可达、Server 版本或真实错误）。GUI 经 Unix socket
  `/var/run/docker.sock` 直连 Docker Engine API（http.client 自定义连接，
  无外部依赖）：`GET /version`、`/containers/json?all=1`（名称/镜像/状态/详情
  列表）、`/images/json`、选中容器 start/stop/restart
  （`POST /containers/<id>/...`，204/304 均报完成）、日志
  （`GET .../logs?stdout=1&stderr=1&tail=100`，剥 8 字节多路复用帧头，
  TTY 原始流原样显示）。socket 不存在/权限不足显式报错。
- 安全：GUI 顶部突出警告「Docker socket 权限等同 root」；manifest 权限含
  `docker-socket` 声明。Docker Engine 是独立系统服务，关闭 GUI/daemon
  不停止容器。
- 未实现：创建/删除容器、拉取镜像、exec、卷/网络管理。

## AdGuard Manager（moyeos-adguard-manager）

- 已实现：默认禁用。daemon 检查 `$MOYEOS_APP_CONFIG/enabled` 标志：不存在时
  仅空转心跳 + status.json，不启动 AdGuard、不触碰 DNS 53；标志存在但核心
  `/usr/local/bin/AdGuardHome` 缺失时同样空转并记录原因；两者齐备时生成最小
  配置（若缺失）后 `os.execv(AdGuardHome -c <config>/AdGuardHome.yaml
  -w <data> --no-check-update)`。最小配置：http 127.0.0.1:3000、dns 绑
  127.0.0.1:5353、上游/Bootstrap 223.5.5.5、protection/filtering 开、
  filters []、users []。GUI 显示核心/标志/配置/服务状态，探测
  `http://127.0.0.1:3000/control/status`（HTTP 码或不可达原因显式显示）；
  按钮：刷新、启用/停用（写/删标志 + netd `service_control` restart；
  写标志失败显式报错）、查看配置（突出 upstream/filter 相关行 + 全文）。
- 安全：GUI 明示 53 与 moyeos-dnsmasq DHCP/DNS 冲突，默认 5353 避开，
  接管 53 需先停 dnsmasq 且本应用绝不自动接管。
- 未验证：最小 AdGuardHome.yaml 未经真实核心验证（核心由镜像注入，
  沙箱无此二进制）；users 为空时核心可能要求初始设置流程，首次启用后
  需在 Web 界面核对。未实现：过滤列表管理、上游编辑（走 AdGuard Web 界面）。

## WireGuard Manager（moyeos-wireguard-manager）

- 已实现：daemon 空转心跳 + status.json（隧道由 netd 管理）。GUI 经 netd IPC：
  `wg_list {}` 列表（名称/地址/状态/公钥，兼容结果为列表或
  `{tunnels:[...], show:...}`，show 存在时显示 wg show 输出）、创建表单
  （名称校验 `^[A-Za-z0-9_-]{1,15}$`、地址须带前缀、端口 1–65535 可留空）
  → `wg_create {name,address,listen_port?}`、启动/停止 →
  `wg_control {name,action:up|down}`、删除（确认对话框）→ `wg_delete {name}`。
  netd 错误码/信息与 socket 权限问题显式显示。
- 安全：密钥对由 netd（root）生成并写 `/etc/wireguard/<name>.conf`，
  GUI 不接触私钥；默认不改变系统默认路由（AllowedIPs 仅隧道网段、
  Table=off 由 netd 侧保证），GUI 明示。
- 未实现：Peer 管理、二维码/客户端配置导出。

## 验证情况（沙箱实测）

- `python3 -m py_compile` 四脚本通过；`--selftest` 四个均打印 ok 退出 0。
- `--daemon` 以 `MOYEOS_APP_*` 指向 /tmp 目录各跑 3 秒（timeout 124 =
  保持存活）：mihomo 生成默认配置、心跳记录核心缺失、status.json 正确；
  docker status.json 记录 socket 不存在；adguard 记录未启用不触碰 53；
  wireguard 心跳正常。
- 假核心脚本验证 exec 路径：mihomo `FAKE-CORE args: -d <configdir>`；
  adguard 启用+假核心 `FAKE-CORE args: -c .../AdGuardHome.yaml -w <data>
  --no-check-update` 且生成最小配置；启用但核心缺失时空转不退出。
- 假 netd Unix socket 验证 `wg_list`/`service_control` 请求格式与错误响应
  处理；假 Docker Unix socket 验证 `/version`、容器列表、start 204、
  日志帧头剥离；假 mihomo HTTP 控制器验证 `/version`、`/proxies`、
  节点切换 PUT 204。
- GUI 未实测：沙箱有 Xvfb 但无 PyGObject（`No module named 'gi'`），
  `xvfb-run` 启动报 Gtk unavailable 退出 2。窗口代码按 GTK3 API 编写，
  需在装有 python3-gi 的镜像/真机验证。
- 真实 mihomo / AdGuardHome 核心、真实 Docker Engine、真实 netd
  wg_* 方法均未在本沙箱验证（均由父任务/镜像侧提供）。
