# D. 桌面应用框架技术选型

候选：GTK（原生）/ Qt / Tauri 2 + Vue / WebKitGTK 自封装壳。
Debian 13 包可用性核查：libwebkit2gtk-4.1-dev 在 trixie 存在
（2.54.x，4.0 已移除，Tauri 1 不可构建、Tauri 2 正对 4.1）；
libgtk-3-dev、libgtk-4-dev、Qt6、dnsmasq、nftables、
network-manager 均为 Debian 13 常规包（webkit 项经检索核实，
其余为发行版常规组件、未逐一查版本号，标注未逐项核实）。

| 维度 | GTK 原生 | Qt | Tauri 2 + Vue | WebKitGTK 自封装 |
|---|---|---|---|---|
| 独立窗口体验 | 原生最佳 | 原生佳 | 真独立窗口 | 真独立窗口 |
| 桌面集成 | XFCE 同源最佳 | 佳(主题需调) | 图标/菜单/托盘支持 | 需自研 |
| 资源占用 | 低 | 中 | 低-中(WebKit 进程) | 低-中 |
| 离线 | 是 | 是 | 是(资源内嵌) | 是 |
| 安全边界 | 进程权限自控 | 同左 | capability 权限模型 | 全自研易漏 |
| 与 Go API 通信 | HTTP/Unix socket | 同左 | HTTP/Unix socket 或 Rust 桥 | 同左 |
| 开发效率 | 低(全原生 UI) | 中 | 高(复用现有 Vue) | 中 |
| 维护成本 | 高(每应用原生) | 中高 | 中(Rust 工具链) | 高(自维护壳) |
| 打包升级 | DEB | DEB | DEB/AppImage 官方 bundler | DEB 自制 |
| 托盘/菜单/图标 | 原生 | 原生 | 支持(appindicator) | 自研 |

## 推荐：Tauri 2 + Vue（统一应用框架）

理由：满足独立窗口硬要求；复用现有 Vue 3 前端资产与开发效率；
Debian 13 的 webkit2gtk-4.1 与 Tauri 2 匹配（已核实）；
capability 权限模型利于安全边界；官方 bundler 出 DEB。
代价与风险：需引入 Rust 工具链（沙箱未装、未实测构建）；
WebKitGTK 安全更新依赖 Debian；每应用一个 WebKit 进程的内存
占用须在 EC-471G（10GB）上实测。GTK 原生作为备选：若 Tauri
原型在 Phase 2 构建/资源实测不达标，回退 GTK + WebKitGTK 壳
或纯 GTK。Qt 不推荐：与 XFCE 集成与现有资产复用均不占优，
且引入第二套 UI 体系。最终确认以 Phase 2 原型实测为准，
本推荐不等于已验证。
