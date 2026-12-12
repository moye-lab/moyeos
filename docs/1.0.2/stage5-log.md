# MoyeOS 1.0.2 阶段 5 + 今晚真机测试交付日志

日期：2026-12-12。分支 `v1.0.2`。定位：**今晚飞牛 VM qcow2 +
宏碁 ISO 真机测试交付，交付优先；72h 不拦交付，正式发布在用户
反馈之后。无合并/推送/发布。**

## 交付文件（~/workspace/moyeos/dist/）

| 文件 | 大小 | SHA256 |
|---|---|---|
| `MoyeOS-1.0.2-amd64.qcow2` | 1,838,612,480 | `31c6051d44939adb22aacaa37ec3233e0b0da9e14363dbb55086aa4cbd1969d0` |
| `MoyeOS-1.0.2-amd64.iso` | 2,679,111,680 | `0207f9685ce51a6c4ee6ee7d0a21a885dee708ae62f58bd6859721fc6bb76c51` |

另有 `SHA256SUMS` 与交付说明（飞牛导入/宏碁 ISO 擦盘警告/
测试清单）。**干净从零构建**：`MOYEOS_CLEAN=1` debootstrap →
apt 三阶段（包清单 `image/packages.txt` 单源）→ rootfs →
qcow2 + root.tar.gz → ISO（钉死 Debian netinst 重制）。
panel/netd 前端 `npm ci` 后构建、Center cargo release 构建，
版本 1.0.2 全线（panel/netd/Center/manifests/os-release/ISO
菜单）。镜像内 `/usr/share/moyeos/build-info.json`：clean_rootfs
true、源码 rev、输入指纹、panel/netd/center 哈希。指纹覆盖
脚本/二进制/核心/desktop/apps/deploy/packages.txt；过期缓存
默认停（`MOYEOS_ALLOW_STALE=1` 才放行）。Debian 源滚动，
不承诺逐字可复现（04 §6 口径）。

## 1. Greeter 密码登录（头号，根因找到并修复）

stage4 未验通的真凶不是 setup 密码：stage4 镜像无
AccountsService，lightdm-gtk-greeter 用户列表为空，退化成
**空白手动登录用户名框**，自动输入把密码打进了用户名框
（截图 `stage5-greeter-username-empty-before-fix.png`；
faillock 为空、lightdm 日志 `username 'testpass123'`）。
setup 密码本身一直是对的（`passwd -S moye` = P 未锁；
libcrypt 验 shadow 与 setup 密码一致、错密码不一致）。

修复：`accountsservice` 入包清单 + greeter 配置
（`greeter-hide-users=false` 等）。交付镜像 VM 实测：
登录界面预选 `moye`、密码框聚焦（截图
`stage5-greeter-moye-preselected.png`），sendkey 只打密码 →
XFCE 会话起来，**greeter_password_login_xfce_up PASS**。
真机今晚仍须人工确认（清单第 1 项）。

左栏图标：行高 44 装不下 icon 38+标签被挤没；改
nrows=3/size=58（宽 174）/icon 32。交付 VM 桌面截图时
帧缓冲还在登录壁纸过渡，**图标修复未取得视觉证据**，
今晚清单第 2 项人工看。

## 2. 安全

- **Host 白名单设置 UI/API**：Center 系统页「允许的访问域名」，
  `GET/PUT /api/v1/settings/allowed-hosts`（须登录，域名校验，
  最多 20），持久化 `/var/lib/moyeos/allowed-hosts.json`，
  保存即生效，与 `MOYEOS_ALLOWED_HOSTS` 取并集。交付 VM：
  PUT 后该 Host 放行、未列域名 403，PASS。单测覆盖非法输入/
  未登录拒绝。
- **Bundle 校验**：manifest `files` 逐文件 SHA256、夹带未声明
  文件拒绝、符号链接/子目录拒绝、单文件 32MiB/整包 64MiB/
  64 文件上限；官方 bundle 哈希由 `image/gen-bundle-hashes.py`
  刷新、单测钉死。交付 VM 手工 API 装 Docker Manager 成功
  （harness 首轮字段名写错 `id` 应为 `bundle_id`，已修）。
- **Cookie/代理边界复核**：Cookie HttpOnly+SameSite=Strict、
  12h、登录 5 次锁 5 分钟；无 Secure（局域网 HTTP，如实）。
  不信任 X-Forwarded-For 等转发头定来源（带转发头反而按
  远程处理）；隧道下 RemoteAddr 是本机 cloudflared，须挂
  Cloudflare Access，文档/交付说明明说。
- **可选自签 HTTPS：延期**（今晚不冒风险上半成品）。理由：
  第二监听+证书生成/指纹 UI+Cookie Secure 条件化需要完整
  一轮验收；现口径局域网 HTTP + 隧道 TLS 终止 + Access。
- **签名设计**：`docs/1.0.2/signing-design.md`（Ed25519、
  索引签名、第三方公钥导入、升级回退；本版只有完整性校验位，
  无签名代码/在线商店，如实）。

## 3. 构建与文档

`docs/build-apps.md`（干净克隆重建 Center/Manager/panel/镜像）、
`docs/维护手册.md`（状态/日志/分层排查/备份范围）、README 与
CHANGELOG 如实标注 1.0.2 未正式发布与限制。

## 4. 交付镜像回归（无注入、无串口 root，harness
tests/stage5_delivery_vm.py，宿主重启打断两轮后干净轮）

PASS：health 版本 1.0.2、setup（系统密码+关自动登录）、面板
登录、白名单 PUT/放行/拒绝、SSH 开启后 ssh 登录、
build-info、passwd 未锁、shadow 与 setup 密码一致/错密码
拒绝、bundle 安装（手工 API 补证）、旁路预检、远程 plain
apply 被拒（guarded 要求，正确行为）、重启后面板恢复、
greeter 预选 moye + 密码登录 XFCE。
FAIL（如实）：① harness bundle 字段名错（已修，手工补证
PASS）；② 旁路 guarded apply 健康检查 DNS 超时回滚——
user-net 下上游 223.5.5.5 不可达（沙箱出站只走代理），
回滚本身正确、面板仍可达；旁路转发真证据在 stage3/4
（39/39、48/48），今晚真机清单第 5 项再验。双网卡 smoke
本轮未跑（stage3 Part C 75/0 覆盖同代码网络面）。

## 5. 72h 长跑：未启动，启动说明

1.0.1 长跑已暂停、自动复活关（用户定调）。1.0.2 长跑脚本
已备好（daemon/supervisor 副本改指 1.0.2 镜像、端口
14769/14770 与旧跑分离，`vm-tmp/stage5/stability-72h-1.0.2/`）。
今晚不启动的理由：宿主机约每小时重启，单轮不间断 72h 在
本机不成立；且今晚真机反馈可能改镜像，在可能被取代的镜像
上跑 72h 是浪费。启动方法：把脚本目录移到
`~/workspace/moyeos/stability-72h-1.0.2/`，跑
`python3 supervisor.py --wait`，并给它挂每小时 revive cron
（同 1.0.1 机制）；中断即清零重计、不拼接。

## 未测/限制汇总

真机（宏碁 Wi-Fi/触摸板/亮度/显卡、飞牛导入）、左栏图标
视觉、1366×768/125% 缩放、ISO 真机安装、72h、可选 HTTPS、
应用签名实现。全部等今晚反馈或后续阶段，不冒充。
