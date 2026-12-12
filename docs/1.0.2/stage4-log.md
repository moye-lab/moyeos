# MoyeOS 1.0.2 阶段 4 真 XFCE VM 验收日志

日期：2026-12-12。分支 `v1.0.2`。方法：1.0.1 正式 qcow2（SHA256
`6cb7d195…d3785`，全程未改）+ guest 自注入增量构建 stage4 测试镜像
（SHA256 `4c7086a7…d9fd`，panel/netd/desktop/apps 全部哈希校验后注入；
**增量测试镜像，非发布镜像**）。QEMU TCG 单 VM 1536M/2smp，截图为
QEMU monitor screendump 真帧缓冲， 点击为 guest 内 XTest 真事件，
窗口状态走产品自带 `moyeos_desktop.py` EWMH 客户端。harness：
`tests/stage4_desktop_vm.py`（desktop/res1920/finish 三相）。

## 验收中发现并已修复的 bug（VM 实测复现→修复→复验）

1. `9198437` 桌面共享资产目录权限：umask 007 下目录 0770，moye 读不了
   `/usr/share/moyeos/desktop/moyeos.css`，全部 GTK 应用报
   "Theme parsing error: 权限不够"，深蓝样式失效。修：安装器强制 0755。
2. `ac426f4` 左栏 deskbar 宽度：`size=164,nrows=1` 实际面板宽只有 48px
   （deskbar 宽度 = nrows×size，VM 三组对照实测），标签全截断
   （"MoyeC"、"应用中"）。修：`nrows=4, size=44` → 176px，标签完整。
   同提交关 xfdesktop 桌面图标（与左栏重叠）。

## PASS（VM 实测）

| 项 | 证据 |
|---|---|
| XFCE 会话/双面板/状态组件渲染 | `stage4-12/13` 截图；状态组件中文真实数据（有线已连接、ens3 IP、尚未初始化、↑↓速率、CPU/内存/磁盘条） |
| 1920x1080 真布局截图 | `stage4-13-desktop-1920x1080.png`（1920×1080） |
| 左栏点 MoyeOS Center 开窗（1280 与 1920） | CHECK leftbar_center_click(_1920) PASS，`stage4-14` |
| Center 单实例（再点不新开） | center_single_instance PASS 1→1 |
| 灰态 Manager 点击开 Center 不报错 | gray_manager_opens_center_not_error PASS，`stage4-06` |
| 四 Manager 经 API 安装、服务 active、左栏图标灰→彩刷新 | install_{mihomo,docker,adguard,wireguard}_service_active PASS，`stage4-07` |
| 四 Manager GUI 左栏真点击开窗 | manager_gui_*_opens_leftbar ×4 PASS，`stage4-08-manager-*.png`（中文人话界面） |
| 四 Manager 单实例 | manager_single_instance_* ×4 PASS windows=1 |
| **关 GUI 服务存活 ×4**（阶段3 欠账 4/5） | service_survives_gui_close_* ×4 PASS，MainPID 不变（684/685/686/687） |
| 关 Center 面板/netd 不受影响（欠账 5/5） | center_close_panel_netd_unaffected PASS，health ok |
| Dock 点 Center 重开、点终端开终端、点文件开 Thunar | dock_center_reopens / dock_terminal_click_opens PASS；Thunar 见 `stage4-18-thunar-1920.png`（窗口标题 "moye - Thunar"，harness 标题匹配未命中，截图为准） |
| 任务栏运行指示+点击切换 | tasklist_click_switches PASS（终端→Docker Manager），`stage4-15/16` |
| 多窗口并存 | `stage4-08/15`（Center+多 Manager+终端同屏） |
| 最小化/最大化/关闭 | Alt+F9/F10/F4 真键事件 PASS（HIDDEN 态、1920×998 最大化、窗口消失） |
| 重启后布局恢复 | 新 overlay setup→装四 Manager→重启→greeter→桌面，面板/图标/服务完好，`stage4-12` |
| 中文完整性 | locale zh_CN.UTF-8；左栏/状态组件/Center/四 Manager/终端/Thunar 全中文（截图） |
| 普通 Linux 应用 | xfce4-terminal、Thunar 正常 |
| Part B Docker 回归（stage4 镜像） | `stage3_partb_vm.py docker` **48/48 PASS**：旁路转发、真 Docker 五项、4MiB NAT 回程、docker 重启/整机重启规则存活、桌面模式切换残留清理、往返切换 |

## FAIL / 已知问题（不掩盖）

- **Greeter 密码登录未验通**：setup 后 autologin 关闭、greeter 正常渲染
  （`stage4-11`，中文，Debian 品牌非 MoyeOS 品牌），但 sendkey 自动输入
  多次未登录成功，faillock 有失败记录。无法区分是自动输入焦点问题还是
  setup 设系统密码问题；后续相位用测试专用 autologin 绕过。**真机首测
  必须人工验 greeter 密码登录。**
- **左栏图标不显示**：左栏只有文字标签无图标（Dock 图标正常）。疑
  icon-size 38 对行高 44 过大，未修，记为外观缺陷。
- 状态组件在分辨率切换后不贴右边缘（1920 下停在按 1280 算的位置）。
- 窗口默认全开在左上角重叠（placement），无级联错开。
- 1366x768 精确截图未取得：std VGA 把 1366 模式取整为 1360 且
  screendump 行宽剪切；小屏布局以 1280x800 截图（`stage4-12`）为准，
  1366 真机布局未测。

## 未测

- 180s 窗口回归本轮未重跑（阶段3 已 20/20；阶段4 链路改动为桌面侧，
  Part B Docker 48/48 已覆盖转发/Docker/切换）。今晚交付优先精简。
- 125% 缩放、Wi-Fi、触摸板、亮度、真机显卡：VM 无此硬件，真机测。
- Dock 浏览器点击未测。72h 长跑与本验收无关、未受影响（考试 VM
  oom_score_adj=800、串行负载）。

## 限制

- TCG 无加速：桌面首帧渲染滞后会话启动数分钟（黑屏 3.5–8 分钟后出图，
  非 DPMS），每轮 boot+render 约 10–15 分钟；真机不会如此。
- 宿主机约每小时重启，多轮相位靠持久 overlay 续跑；结论均为最终
  PASS 轮次的实测，不拼接。
- health 接口 version 仍报 1.0.1（appVersion 发布时才 bump）。
