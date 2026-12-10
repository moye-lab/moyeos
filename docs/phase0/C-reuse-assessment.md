# C. 现有仓库复用与重写评估

范围：repo main（8f763d8）全部代码/脚本/文档，逐文件已读。
另：被取消的 Phase 1 半成品保留在 phase-1 分支（1a1018f，WIP 提交，
未合并），含 panel 鉴权、netd 骨架、Center 导航、0.3.0 测试镜像
（dist/MoyeOS-0.3.0-phase1-amd64.qcow2）与三份 Phase 1 报告；
其复用价值在下表单独标注，是否采用待 Phase 1 审查决定。

| 模块 | 现状 | 结论 | 理由 |
|---|---|---|---|
| panel/main.go (166行) | HTTP 服务 0.0.0.0:8090, 无鉴权, 只读 API | 重写为 Management API | 监听与鉴权不符合 F；路由/分层需重构；健康检查与结构化错误可借鉴 |
| panel/system.go (313行) | /proc 读 CPU/内存/磁盘/网卡 | 保留并迁移 | 真实数据读取已实测，Center 概览/接口页直接复用 |
| panel/system_test.go | 10 测试 | 保留 | 随 system.go 迁移 |
| panel/frontend (Vue3, App.vue 211行) | 只读仪表盘单页 | 界面重写, 技术栈保留 | 独立窗口框架内复用 Vue 组件与样式基础；单页结构弃用 |
| panel/install.sh/uninstall.sh/build.sh | 面板安装/构建 | 部分保留 | 构建流程可用；安装改为 DEB/应用包规范后重写 |
| panel/moyeos-panel.service | systemd unit | 保留改造 | 加权限收敛、localhost、依赖关系 |
| image/build-disk-image.sh (450行) | debootstrap 预装 qcow2, 双启动实测 | 保留并扩展 | 已验证的构建管线是资产；加 netd/后端/dnsmasq/nftables 与首启初始化 |
| image/build-moyeos-iso.sh + preseed.cfg | 0.1.0 netinst 重制 | 保留作参考 | 图形化 ISO 需新方案（离线包集），preseed 经验可复用 |
| .github/workflows/release-image.yml | Gitea 分片合并发 Release | 保留 | 发布管线已实测；Phase 7 再正规化 |
| README/docs 两份报告 | 定位与开发记录 | 保留更新 | 历史记录不删，定位随 v1.0 更新 |
| phase-1 分支半成品 | 鉴权/首启 setup/netd IPC 骨架/Center 导航/0.3.0 镜像, VM 串口日志显示 panel 仅监听 127.0.0.1、setup_required、账号锁定 | 候选复用, 须审查 | 方向与 F 一致；但未经完整验收, 且 Center 仍是浏览器形态, 与独立窗口要求冲突的部分要改 |

## 差距摘要（对照 v1.0 任务书）

已实现且实测：Debian13+XFCE 中文桌面、开机即用 qcow2、只读面板
真实数据、双站发布。已编译未完整验收：phase-1 鉴权/netd 骨架。
未实现：独立桌面应用框架、应用中心、Network Controller 与真实
路由功能（WAN/LAN/DHCP/NAT/防火墙）、图形化 ISO、系统更新、
真机适配。浏览器面板形态与 v1.0 独立窗口要求冲突，是主要重写项。

## iNextOS 参考边界

仅参考功能组织（桌面入口、应用商店、路由清单）；其浏览器桌面形态
明确不采用，不复制结构。来源：https://www.inextos.com/llms.txt
