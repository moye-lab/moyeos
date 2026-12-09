#!/usr/bin/env python3
"""Phase 0 prototype: independent desktop window (not a browser tab).

Purpose: prove the desktop-integration mechanics MoyeOS requires —
own process, own window, title, .desktop entry, offline start —
in the sandbox where GTK/Qt/Tauri toolchains are unavailable.
This does NOT validate the final framework choice (see
docs/phase0/D-desktop-framework.md); tkinter is a stand-in shell.
"""
import tkinter as tk

root = tk.Tk()
root.title("MoyeOS Center (Phase 0 prototype)")
root.geometry("720x440")
root.minsize(520, 340)

nav = tk.Frame(root, width=170, bg="#e8ecf1")
nav.pack(side="left", fill="y")
for item in ["系统概览", "网络接口", "WAN/LAN", "DHCP/DNS", "防火墙",
             "路由管理", "设备列表", "流量监控", "网络诊断",
             "应用管理", "系统管理"]:
    tk.Label(nav, text=item, anchor="w", bg="#e8ecf1",
             font=("sans-serif", 11)).pack(fill="x", padx=12, pady=3)

body = tk.Frame(root)
body.pack(side="right", expand=True, fill="both")
tk.Label(body, text="MoyeOS Center", font=("sans-serif", 20, "bold")).pack(
    anchor="w", padx=20, pady=(18, 4))
tk.Label(body, text="Phase 0 独立桌面窗口原型：独立进程、独立窗口、离线启动。\n"
                    "此处不显示任何伪造的系统数据。",
         justify="left", font=("sans-serif", 11)).pack(anchor="w", padx=20)

# Self-terminate for headless verification after the window is mapped.
root.after(8000, root.destroy)
root.mainloop()
print("WINDOW_OK mapped and closed cleanly")
