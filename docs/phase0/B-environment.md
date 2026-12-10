# B. 开发环境与能力评估

日期：2026-12-09 · 全部为沙箱实测输出，非推测

## 沙箱环境（实测）

```text
OS        Ubuntu 24.04.5 LTS, kernel 7.0.0-56-generic x86_64
CPU/RAM   4 vCPU（共享配额约 1.5 核）/ 7.8 GiB
Disk      150G 总量, 123G 可用
Go        go1.22.2 linux/amd64
Node/npm  v24.22.1 / 10.9.4
Rust      未安装（rustc/cargo MISSING）→ Tauri 构建需先装工具链
gcc/g++   13.3.0
Python    3.12.3（tkinter 可用, PyGObject 未装）
QEMU      8.2.2（TCG 软件模拟, 无 KVM 加速证据）
Xvfb      可用（桌面窗口原型已在此验证）
iproute2  6.1.0
nft       二进制存在但沙箱 netlink 被拒: Operation not permitted
dnsmasq   沙箱未装; apt-get update 经出站代理 >3 分钟未完成（已终止）
nmcli     未装; networkctl 存在（systemd 255, Ubuntu 侧）
GTK/Qt    运行时 libgtk-3 存在, -dev 头文件未装; Qt/WebKitGTK 库未装
```

## 能力与限制（实测结论）

- 子代理：可用（本 Phase 0 即由子代理执行，可再分派一层）；
  隔离工作树：git branch/worktree 可用，本阶段用独立分支 phase-0-v1。
- 网络命名空间：沙箱内 `ip netns add` 被拒（setns: Operation not
  permitted）；user+net namespace 可创建 veth，但多 netns 拓扑不可行
  → 路由原型改在 QEMU 客户机内运行（见 I）。
- 出站：经 HTTP 代理，apt/大文件下载慢且易重置；镜像构建已有
  重试缓存机制（现有 build-disk-image.sh）。
- 真实硬件：无。笔记本屏幕/触摸板/Wi-Fi/休眠只能用户真机验收。
- 构建：Go/Vue 前端/QEMU 镜像构建均已在本环境实际完成过（0.2.0）；
  Rust/Tauri、GTK/Qt 原生构建未在此环境验证过，属未测试项。
- 持续任务：后台进程与定时任务可用；长构建可后台运行并回收结果。

## 结论

环境足以支撑 Phase 1–5 的代码、自动化测试、虚拟机验证与镜像构建；
桌面框架原生构建（Tauri/GTK/Qt）需在 Phase 2 前补工具链并实测；
真机相关结论一律留待 Phase 6 用户验收。
