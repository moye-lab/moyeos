#!/usr/bin/env python3
"""把 MoyeOS 1.0.2 深蓝桌面装进一个根文件系统（单一安装路径）。

镜像构建（image/build-disk-image.sh，ROOTFS=构建目录）与测试镜像
guest 自注入（ROOTFS=/）共用本脚本，防"测试装的和发布装的不是
一套"。内容：原生双 xfce4-panel（左应用栏 deskbar + 底部 Dock/
tasklist，窗口管理全 XFCE 原生，不自研 Shell）、状态组件与壁纸
autostart、自生成壁纸/图标、GTK 深蓝样式、统一启动器。

用户配置播种到 /etc/skel 与已存在的 /home/moye：moye 已有 XFCE
panel 配置时先备份到 ~/.config/moyeos/pre-1.0.2-xfce/（只备一次），
不静默吞掉用户布局。重启布局保持靠 XFCE 自己的 xfconf 落盘。

用法：install-desktop.py <ROOTFS> [--src <desktop目录>]
"""
import os
import shutil
import sys

ICONS = "/usr/share/icons/hicolor/512x512/apps"
# (插件号, .desktop 文件名, Name, Comment, Exec, Icon)
LEFT = [
    (11, "moyeos-center", "MoyeOS Center", "MoyeOS 本地网络管理中心（独立窗口）",
     "moyeos-launch center", "moyeos-center"),
    (12, "moyeos-app-center", "应用中心", "安装与管理 MoyeOS 应用（本地应用中心）",
     "moyeos-launch app-center", "moyeos-app-center"),
    (13, "moyeos-mihomo-manager", "Mihomo", "Mihomo Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-mihomo-manager", "moyeos-mihomo-manager-gray"),
    (14, "moyeos-docker-manager", "Docker", "Docker Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-docker-manager", "moyeos-docker-manager-gray"),
    (15, "moyeos-adguard-manager", "AdGuard", "AdGuard Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-adguard-manager", "moyeos-adguard-manager-gray"),
    (16, "moyeos-wireguard-manager", "WireGuard", "WireGuard Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-wireguard-manager", "moyeos-wireguard-manager-gray"),
    (18, "moyeos-settings", "系统设置", "XFCE 系统设置",
     "moyeos-launch settings", "moyeos-settings"),
]
DOCK = [
    (22, "moyeos-files", "文件", "文件管理器（Thunar）", "moyeos-launch files", "moyeos-files"),
    (23, "moyeos-browser", "浏览器", "网页浏览器", "moyeos-launch browser", "moyeos-browser"),
    (24, "moyeos-terminal", "终端", "XFCE 终端", "moyeos-launch terminal", "moyeos-terminal"),
    (25, "moyeos-center", "MoyeOS Center", "MoyeOS 本地网络管理中心（独立窗口）",
     "moyeos-launch center", "moyeos-center"),
    (26, "moyeos-app-center", "应用中心", "安装与管理 MoyeOS 应用（本地应用中心）",
     "moyeos-launch app-center", "moyeos-app-center"),
    (27, "moyeos-settings", "系统设置", "XFCE 系统设置", "moyeos-launch settings", "moyeos-settings"),
]


def desktop_file(name, comment, exec_, icon):
    return ("[Desktop Entry]\nType=Application\n"
            f"Name={name}\nComment={comment}\nExec={exec_}\n"
            f"Icon={ICONS}/{icon}.png\nTerminal=false\nCategories=Network;\n")


def launcher_plugin(pid, fn, show_label):
    return (f'    <property name="plugin-{pid}" type="string" value="launcher">\n'
            f'      <property name="items" type="array">\n'
            f'        <value type="string" value="{fn}.desktop"/>\n'
            f'      </property>\n'
            f'      <property name="show-label" type="bool" value="{str(show_label).lower()}"/>\n'
            f'      <property name="disable-tooltips" type="bool" value="false"/>\n'
            f'    </property>\n')


def panel_xml():
    plugins = "".join(launcher_plugin(p, f, False) for p, f, *_ in LEFT)
    plugins += "".join(launcher_plugin(p, f, False) for p, f, *_ in DOCK)
    left_ids = [11, 12, 13, 14, 15, 16, 17, 18]
    dock_ids = [21, 22, 23, 24, 25, 26, 27, 29, 28, 30, 31]
    ids = lambda xs: "".join(f'          <value type="int" value="{i}"/>\n' for i in xs)  # noqa: E731
    return f'''<?xml version="1.0" encoding="UTF-8"?>
<!-- MoyeOS 1.0.2：panel-1 左应用栏（deskbar，图标+悬停完整名称），
     panel-2 底部 Dock（启动器菜单+常用应用+tasklist 真实窗口+
     systray+时钟）。原生 xfce4-panel，窗口最小化/最大化/切换/
     快捷键全是 XFCE 自己的。左栏 length 91 给底部 Dock 让角。2026-12-12 飞牛真测+VM 复现：launcher 的 show-label=true 是"用标签代替图标"（XFCE 语义），任何 nrows/size 组合都只有文字没图标（nrows3/size64、nrows2/size76 实测）；改 show-label=false 图标立现、未安装灰图标可辨，完整名称走 tooltip（disable-tooltips=false）。左栏 nrows=1/size=72/icon=40。 -->
<channel name="xfce4-panel" version="1.0">
  <property name="configver" type="int" value="2"/>
  <property name="panels" type="array">
    <value type="int" value="1"/>
    <value type="int" value="2"/>
    <property name="panel-1" type="empty">
      <property name="position" type="string" value="p=12;x=0;y=0"/>
      <property name="position-locked" type="bool" value="true"/>
      <property name="mode" type="uint" value="2"/>
      <property name="nrows" type="uint" value="1"/>
      <property name="size" type="uint" value="72"/>
      <property name="icon-size" type="uint" value="40"/>
      <property name="length" type="double" value="91"/>
      <property name="length-adjust" type="bool" value="true"/>
      <property name="autohide-behavior" type="uint" value="0"/>
      <property name="background-style" type="uint" value="1"/>
      <property name="background-rgba" type="string" value="rgba(5,20,51,0.94)"/>
      <property name="enter-opacity" type="uint" value="100"/>
      <property name="leave-opacity" type="uint" value="100"/>
      <property name="plugin-ids" type="array">
{ids(left_ids)}      </property>
    </property>
    <property name="panel-2" type="empty">
      <property name="position" type="string" value="p=8;x=0;y=0"/>
      <property name="position-locked" type="bool" value="true"/>
      <property name="mode" type="uint" value="0"/>
      <property name="nrows" type="uint" value="1"/>
      <property name="size" type="uint" value="58"/>
      <property name="icon-size" type="uint" value="38"/>
      <property name="length" type="double" value="100"/>
      <property name="length-adjust" type="bool" value="true"/>
      <property name="autohide-behavior" type="uint" value="0"/>
      <property name="background-style" type="uint" value="1"/>
      <property name="background-rgba" type="string" value="rgba(5,20,51,0.94)"/>
      <property name="enter-opacity" type="uint" value="100"/>
      <property name="leave-opacity" type="uint" value="100"/>
      <property name="plugin-ids" type="array">
{ids(dock_ids)}      </property>
    </property>
  </property>
  <property name="plugins" type="empty">
{plugins}    <property name="plugin-17" type="string" value="separator">
      <property name="style" type="uint" value="0"/>
      <property name="expand" type="bool" value="true"/>
    </property>
    <property name="plugin-21" type="string" value="whiskermenu"/>
    <property name="plugin-28" type="string" value="separator">
      <property name="style" type="uint" value="0"/>
      <property name="expand" type="bool" value="false"/>
    </property>
    <property name="plugin-29" type="string" value="tasklist">
      <property name="show-labels" type="bool" value="true"/>
      <property name="grouping" type="uint" value="0"/>
      <property name="flat-buttons" type="bool" value="true"/>
      <property name="show-handle" type="bool" value="false"/>
      <property name="show-wireframes" type="bool" value="false"/>
      <property name="window-scrolling" type="bool" value="false"/>
      <property name="include-all-workspaces" type="bool" value="false"/>
      <property name="show-only-minimized" type="bool" value="false"/>
      <property name="sort-order" type="uint" value="0"/>
    </property>
    <property name="plugin-30" type="string" value="systray">
      <property name="square-icons" type="bool" value="true"/>
    </property>
    <property name="plugin-31" type="string" value="clock">
      <property name="mode" type="uint" value="2"/>
      <property name="digital-layout" type="uint" value="3"/>
      <property name="digital-time-format" type="string" value="%H:%M"/>
      <property name="digital-date-format" type="string" value="%m月%d日 周%a"/>
      <property name="tooltip-format" type="string" value="%Y-%m-%d %H:%M:%S"/>
    </property>
  </property>
</channel>
'''


XSETTINGS = '''<?xml version="1.0" encoding="UTF-8"?>
<channel name="xsettings" version="1.0">
  <property name="Gtk" type="empty">
    <property name="FontName" type="string" value="Noto Sans CJK SC 10.5"/>
    <property name="MonospaceFontName" type="string" value="DejaVu Sans Mono 10.5"/>
    <property name="EnableEventSounds" type="bool" value="false"/>
  </property>
  <property name="Net" type="empty">
    <property name="EnableEventSounds" type="bool" value="false"/>
  </property>
</channel>
'''

XFWM4 = '''<?xml version="1.0" encoding="UTF-8"?>
<channel name="xfwm4" version="1.0">
  <property name="general" type="empty">
    <property name="title_font" type="string" value="Noto Sans CJK SC Bold 10.5"/>
    <property name="workspace_count" type="int" value="2"/>
    <property name="use_compositing" type="bool" value="true"/>
    <property name="show_dock_shadow" type="bool" value="false"/>
    <property name="show_frame_shadow" type="bool" value="false"/>
    <property name="show_popup_shadow" type="bool" value="false"/>
    <property name="activate_action" type="string" value="bring"/>
    <property name="focus_new" type="bool" value="true"/>
  </property>
</channel>
'''

WHISKER = """button-icon=moyeos-menu
button-single-row=false
show-button-icon=true
show-button-title=false
launcher-icon-size=2
category-icon-size=1
item-icon-size=2
recent-items-max=8
favorites=xfce4-terminal.desktop,org.xfce.thunar.desktop,moyeos-center.desktop,moyeos-app-center.desktop
"""

GTK_CSS_USER = """/* MoyeOS 深蓝桌面：只 @import 系统样式（作用域见该文件头注）。
   用户自己的规则可以写在下面，覆盖顺序在后。 */
@import url("file:///usr/share/moyeos/desktop/moyeos.css");
"""


def put(path, content, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(content)
    os.chmod(path, mode)


def copy(src, dst, mode=0o644):
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    shutil.copyfile(src, dst)
    os.chmod(dst, mode)


def seed_user(home):
    cfg = os.path.join(home, ".config")
    xfconf = os.path.join(cfg, "xfce4/xfconf/xfce-perchannel-xml")
    # 已有 panel 布局先备份一次，不静默吞
    old = os.path.join(xfconf, "xfce4-panel.xml")
    bak = os.path.join(cfg, "moyeos/pre-1.0.2-xfce")
    if os.path.exists(old) and "MoyeOS 1.0.2" not in open(old, encoding="utf-8",
                                                          errors="replace").read() \
            and not os.path.exists(bak):
        os.makedirs(bak, exist_ok=True)
        shutil.copytree(os.path.join(cfg, "xfce4"), os.path.join(bak, "xfce4"),
                        dirs_exist_ok=True)
    put(os.path.join(xfconf, "xfce4-panel.xml"), panel_xml())
    # 壁纸预置进 xfconf：不依赖 autostart 在首登时跑通（2026-12-12
    # 飞牛真测白壁纸：autostart 未生效+壁纸目录 0770）。monitor0/1 是
    # xfdesktop 的通用键，monitorVirtual-1 覆盖 virtio-gpu；登录时
    # moyeos-desktop-apply 再按真实显示器名/宽度校正档位。
    wp = "/usr/share/backgrounds/moyeos/moyeos-wallpaper-1920x1080.png"
    mons = ""
    for mon in ("monitor0", "monitor1", "monitorVirtual-1"):
        ws = "".join(
            f'        <property name="workspace{w}" type="empty">'
            f'<property name="last-image" type="string" value="{wp}"/>'
            f'<property name="image-style" type="int" value="5"/>'
            f'<property name="color-style" type="int" value="0"/>'
            f'</property>\n' for w in range(4))
        mons += (f'      <property name="{mon}" type="empty">\n{ws}'
                 f'      </property>\n')
    put(os.path.join(xfconf, "xfce4-desktop.xml"),
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        '<channel name="xfce4-desktop" version="1.0">\n'
        '  <property name="desktop-icons" type="empty">\n'
        '    <property name="style" type="int" value="0"/>\n'
        '  </property>\n'
        '  <property name="backdrop" type="empty">\n'
        '    <property name="screen0" type="empty">\n'
        + mons +
        '    </property>\n  </property>\n</channel>\n')
    put(os.path.join(xfconf, "xsettings.xml"), XSETTINGS)
    put(os.path.join(xfconf, "xfwm4.xml"), XFWM4)
    for pid, fn, name, comment, exec_, icon in LEFT + DOCK:
        put(os.path.join(cfg, f"xfce4/panel/launcher-{pid}/{fn}.desktop"),
            desktop_file(name, comment, exec_, icon))
    put(os.path.join(cfg, "xfce4/panel/whiskermenu-21.rc"), WHISKER)
    css = os.path.join(cfg, "gtk-3.0/gtk.css")
    if not os.path.exists(css) or "moyeos.css" in open(css, encoding="utf-8",
                                                       errors="replace").read():
        put(css, GTK_CSS_USER)
    else:  # 用户已有 gtk.css：把 import 加到最前，不覆盖他的规则
        text = open(css, encoding="utf-8").read()
        put(css, GTK_CSS_USER + "\n" + text)


def main():
    rootfs = sys.argv[1]
    src = os.path.dirname(os.path.abspath(__file__))
    if "--src" in sys.argv:
        src = sys.argv[sys.argv.index("--src") + 1]
    R = lambda p: os.path.join(rootfs, p.lstrip("/"))  # noqa: E731
    copy(f"{src}/moyeos_desktop.py", R("/usr/local/lib/moyeos/moyeos_desktop.py"))
    for n in ("moyeos-launch", "moyeos-status-widget", "moyeos-desktop-apply"):
        copy(f"{src}/{n}", R(f"/usr/local/bin/{n}"), 0o755)
    copy(f"{src}/moyeos.css", R("/usr/share/moyeos/desktop/moyeos.css"))
    copy(f"{src}/palette.json", R("/usr/share/moyeos/desktop/palette.json"))
    # 桌面用户必须能读共享样式/壁纸/图标：构建环境 umask 可能是 007，
    # makedirs 建出的目录会是 0770，moye 读 css 直接权限不够（stage4
    # VM 实测：所有 GTK 程序 Theme parsing error、深蓝样式全失效）。
    for n in os.listdir(f"{src}/assets"):
        if n.endswith(".png"):
            copy(f"{src}/assets/{n}", R(f"/usr/share/backgrounds/moyeos/{n}"))
    for n in os.listdir(f"{src}/assets/icons"):
        copy(f"{src}/assets/icons/{n}", R(f"{ICONS}/{n}"))
    # chmod 必须在所有 copy 之后：此前在拷壁纸前 chmod，backgrounds
    # 目录当时还不存在被 except 吞掉，copy 时 makedirs 以 umask 007
    # 建成 0770，moye 读不了壁纸；/usr/local/lib/moyeos 漏在名单外
    # 同样 0770，moyeos-launch import moyeos_desktop 直接失败、左栏
    # 点击无声无息（2026-12-12 飞牛真测 + 本机 VM 复现实证）。
    for d in ("/usr/local/lib/moyeos", "/usr/share/moyeos",
              "/usr/share/moyeos/desktop", "/usr/share/backgrounds",
              "/usr/share/backgrounds/moyeos", ICONS,
              "/usr/share/icons/hicolor/512x512", "/usr/share/icons/hicolor",
              "/usr/share/applications", "/etc/xdg/autostart"):
        try:
            os.chmod(R(d), 0o755)
        except OSError:
            pass
    put(R("/usr/share/applications/moyeos-center.desktop"),
        desktop_file("MoyeOS Center", "MoyeOS 本地网络管理中心（独立窗口）",
                     "moyeos-launch center", "moyeos-center"))
    put(R("/usr/share/applications/moyeos-app-center.desktop"),
        desktop_file("应用中心", "安装与管理 MoyeOS 应用（本地应用中心）",
                     "moyeos-launch app-center", "moyeos-app-center"))
    for name, exec_, comment in (
            ("moyeos-status-widget", "moyeos-status-widget", "MoyeOS 右侧状态组件"),
            ("moyeos-desktop-apply", "moyeos-desktop-apply", "MoyeOS 壁纸与左栏图标状态")):
        put(R(f"/etc/xdg/autostart/{name}.desktop"),
            "[Desktop Entry]\nType=Application\n"
            f"Name={comment}\nExec={exec_}\nTerminal=false\n"
            "X-GNOME-Autostart-enabled=true\n")  # 不写 OnlyShowIn：首登会话 XDG_CURRENT_DESKTOP 可能为空，真测 autostart 未生效
    seed_user(R("/etc/skel"))
    moye = R("/home/moye")
    if os.path.isdir(moye):
        seed_user(moye)
        # 构建期 chroot 外 uid 不可知时由构建脚本收尾 chown；guest 内直接修
        try:
            import pwd
            u = pwd.getpwnam("moye")
            for base, dirs, files in os.walk(os.path.join(moye, ".config")):
                os.chown(base, u.pw_uid, u.pw_gid)
                for f in files:
                    os.chown(os.path.join(base, f), u.pw_uid, u.pw_gid)
        except (KeyError, OSError, PermissionError):
            pass
    print(f"MoyeOS desktop installed into {rootfs}")


if __name__ == "__main__":
    main()
