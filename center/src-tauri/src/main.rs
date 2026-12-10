// MoyeOS Center — 独立桌面应用窗口（Tauri 2 + WebKitGTK）。
//
// 窗口加载本机 panel 服务 http://127.0.0.1:8090（Vue 前端由 panel
// 内嵌提供，鉴权 Cookie 同源）。不依赖外网、不依赖第二台电脑；
// 关闭窗口不影响 panel/netd 后台服务与路由核心。
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

fn main() {
    tauri::Builder::default()
        .run(tauri::generate_context!())
        .expect("error while running MoyeOS Center");
}
