# I. 关键技术原型与测试证据

日期：2026-12-09。状态用语：已实现/已编译/自动化测试通过/
虚拟机实测通过/真机实测通过，严格区分。

## 原型 1：独立桌面窗口

代码：prototypes/phase0/desktop-window/（独立进程窗口程序 +
.desktop 入口）。沙箱无 GTK/Qt/Tauri 工具链（rustc 缺失、
GTK -dev 未装、apt 经代理超时），故用 tkinter 作窗口壳替身，
只验证桌面集成机制，不验证最终框架（选型见 D）。

实测（Xvfb :99, 900x600）：

```text
SHOT (900, 600) (232, 236, 241)   # 截图导航区像素, 窗口已渲染
WINDOW_OK mapped and closed cleanly
截图: prototypes/phase0/desktop-window/screenshot-xvfb.png
```

结论：独立进程/独立窗口/标题/离线启动/.desktop 入口机制
**虚拟机外沙箱实测通过**；Tauri/GTK/Qt 本体**未测试**，
Phase 2 须补工具链实测构建与资源占用。

## 原型 2：双网卡路由（netns 拓扑）

沙箱内 `ip netns add` 被拒（setns: Operation not permitted），
故在 QEMU 客户机（MoyeOS 0.2.0 overlay, 串口登录）内运行
prototypes/phase0/routing-netns/routing-proto.sh：
wan/router/client 三个 netns，dnsmasq DHCP+DNS 转发、
nftables NAT+forward 策略、ip_forward。
客户机预装 dnsmasq（/usr/sbin/dnsmasq）与 nftables v1.1.3；
apt 在线装包失败（镜像源不可达），不影响原型（组件已预装）。

实测输出（2026-12-09 17:28 CST, 客户机内）：

```text
NFT_RULES_LOADED
udhcpc: lease of 192.168.50.104 obtained from 192.168.50.1
inet 192.168.50.104/24 scope global v-rclient
default via 192.168.50.1 dev v-rclient
leases: ce:c7:fc:77:19:0f 192.168.50.104
DNS_ANSWER_BYTES 48 c6336401        # = 198.51.100.1, 经 router 转发
HTTP through NAT: moyeos-wan-ok     # LAN 客户端经 NAT 访问 WAN 服务
ROUTING_PROTO_DONE
```

结论：dnsmasq + nftables + ip_forward 组合 **虚拟机实测通过**
（DHCP 发租约、DNS 转发、NAT 上网三项）。真实双网卡、
WAN DHCP/PPPoE、VLAN/网桥、多 WAN **未测试**，Phase 3 验证。

## 原型 3：网络后端配置形态

NetworkManager 与 systemd-networkd 在 Debian 13 均为常规组件；
客户机现用 NM（0.2.0 实测联网）。networkd 声明式配置示例
见 E；配置生成器与校验工具 **未测试**，Phase 3 原型验证
WAN DHCP/LAN 静态/VLAN/网桥/Wi-Fi/重启恢复/所有权冲突。

## 未测试清单（不得冒充通过）

Tauri/GTK/Qt 构建与运行、真实笔记本全部硬件、真实双网卡路由、
PPPoE、VLAN/网桥/多 WAN、Docker 与 nftables 共存、
图形化 ISO 安装、系统更新与签名。
