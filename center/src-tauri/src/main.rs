// MoyeOS Center — 独立桌面应用窗口（Tauri 2 + WebKitGTK）。
// 本机打开直达首页：读 panel 的本地令牌文件（0640 属组 moyeos）
// 经 URL 交给前端，前端以 X-MoyeOS-Local-Token 头调用 API，
// 不再显示网页式密码登录卡（桌面用户已系统登录鉴权；LAN/隧道
// 浏览器仍要密码）。窗口大小/位置记住，下次恢复。
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use tauri::{Manager, WebviewUrl, WebviewWindowBuilder, WindowEvent};

fn local_token() -> String {
    std::fs::read_to_string("/var/lib/moyeos/local-token")
        .map(|s| s.trim().to_string())
        .unwrap_or_default()
}

fn geom_path() -> std::path::PathBuf {
    let home = std::env::var("HOME").unwrap_or_else(|_| "/home/moye".into());
    std::path::PathBuf::from(home).join(".config/moyeos/center-window.json")
}

fn is_store() -> bool {
    std::env::args().any(|a| a == "--store")
        || std::env::args().next().map(|a| a.contains("moyeos-store")).unwrap_or(false)
}

fn main() {
    tauri::Builder::default()
        .setup(|app| {
            let token = local_token();
            let page = if is_store() { "&page=apps" } else { "" };
            let url = if token.is_empty() {
                format!("http://127.0.0.1:8090/?x=1{page}")
            } else {
                format!("http://127.0.0.1:8090/?local_token={token}{page}")
            };
            let (mut w, mut h, mut x, mut y) = (1180.0, 760.0, None, None);
            if let Ok(text) = std::fs::read_to_string(geom_path()) {
                if let Ok(v) = serde_json::from_str::<serde_json::Value>(&text) {
                    w = v["w"].as_f64().unwrap_or(w);
                    h = v["h"].as_f64().unwrap_or(h);
                    x = v["x"].as_f64();
                    y = v["y"].as_f64();
                }
            }
            let mut builder = WebviewWindowBuilder::new(
                app,
                "main",
                WebviewUrl::External(url.parse().unwrap()),
            )
            .title(if is_store() { "应用商店" } else { "MoyeOS Center" })
            .inner_size(w, h)
            .min_inner_size(900.0, 560.0)
            .resizable(true);
            if let (Some(x), Some(y)) = (x, y) {
                builder = builder.position(x, y);
            }
            let win = builder.build()?;
            let win2 = win.clone();
            win.on_window_event(move |event| {
                if let WindowEvent::CloseRequested { .. } = event {
                    if let (Ok(size), Ok(pos)) = (win2.inner_size(), win2.outer_position()) {
                        let scale = win2.scale_factor().unwrap_or(1.0);
                        let data = serde_json::json!({
                            "w": size.width as f64 / scale,
                            "h": size.height as f64 / scale,
                            "x": pos.x as f64 / scale,
                            "y": pos.y as f64 / scale,
                        });
                        let path = geom_path();
                        if let Some(dir) = path.parent() {
                            let _ = std::fs::create_dir_all(dir);
                        }
                        let _ = std::fs::write(path, data.to_string());
                    }
                }
            });
            Ok(())
        })
        .run(tauri::generate_context!())
        .expect("error while running MoyeOS Center");
}
