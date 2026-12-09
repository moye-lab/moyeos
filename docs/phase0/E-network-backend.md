# E. 网络配置后端技术选型

候选 A：NetworkManager 全后端（D-Bus 管理）。
候选 B：systemd-networkd 管路由接口 + NetworkManager 管桌面连接
（Wi-Fi 等明确分配的接口）。
候选 C：netd 直接 netlink（原 Phase 1 方案，未批准为最终架构）。

| 维度 | A NM 全管 | B networkd+NM 分工 | C netlink 直配 |
|---|---|---|---|
| WAN DHCP/静态/PPPoE | 强(PPPoE 原生) | DHCP/静态强, PPPoE 弱 | 全自研 |
| VLAN/网桥 | 支持 | 支持且声明式清晰 | 全自研 |
| Wi-Fi 桌面连接 | 最佳 | NM 负责, 同 A | 自研 supplicant 集成 |
| 配置声明式/回滚 | 连接 profile, 回滚需自研编排 | .network 文件天然声明式, 易备份回滚 | 全自研 |
| 重启恢复 | 成熟 | 成熟 | 自研 |
| 所有权冲突 | 单所有者最简单 | 按接口划分所有者, 须严格清单 | 与 NM 冲突须禁用 NM |
| 桌面集成 | 图标/通知原生 | 路由接口不在桌面图标显示(可接受) | 无 |
| 维护成本 | 低 | 低-中 | 高(重写网络栈) |

## 推荐：B（systemd-networkd 路由接口 + NM 桌面连接）

理由：路由接口声明式配置最利于备份/校验/回滚与重启恢复；
Wi-Fi 与桌面连接保留 NM 的成熟体验；所有权按接口角色清单
单义划分（WAN/LAN→networkd，本机连接→NM，未使用→无人管），
禁止争抢。PPPoE 是 B 的短板：若首发必须 PPPoE 拨号，
该接口改由 NM 管理（所有权清单中例外标注），或 Phase 3
原型实测后调整。Network Controller 只做统一模型、编排、
备份、验证、应用、回滚，不重写网络栈。

## dnsmasq / nftables / systemd-resolved 冲突处理

- dnsmasq 负责 LAN DHCP + DNS 转发，绑定 LAN 接口地址；
- systemd-resolved 的 stub listener（127.0.0.53:53）与 dnsmasq
  冲突：MoyeOS 内置 DNS 启用时，resolved 设 DNSStubListener=no
  或停用 resolved，/etc/resolv.conf 指向本机 dnsmasq；
  AdGuard Manager 接管 DNS 时同理互斥，须用户确认（见 F）。
- nftables 由 Controller 独占生成 MoyeOS 表（inet moyeos），
  不与 Docker 的 iptables/nft 规则混写；Docker 共存规则在
  Phase 3/5 实测。
- 上游 DNS 来自 WAN DHCP 或用户配置，dnsmasq server= 指向之。

## 配置生成示例（推荐后端，Phase 3 原型验证对象）

WAN DHCP：.network 中 [Match] Name=eth0 / [Network] DHCP=yes
LAN 静态：[Match] Name=eth1 / [Network] Address=192.168.50.1/24
VLAN：.netdev Kind=vlan Id=10 + .network VLAN= 引用
网桥：.netdev Kind=bridge + 成员口 Bridge= 引用
以上为 networkd 声明式文件形态，校验用 networkctl / systemd-analyze
（Phase 3 实测，本阶段未验证生成器）。
