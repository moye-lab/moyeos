#!/usr/bin/env python3
"""把 MoyeOS 1.0.2 深蓝桌面装进一个根文件系统（单一安装路径）。

镜像构建（image/build-disk-image.sh，ROOTFS=构建目录）与测试镜像
guest 自注入（ROOTFS=/）共用本脚本，防"测试装的和发布装的不是
一套"。内容：桌面图标（xfdesktop，图标+完整名称直接在桌面上）+ 底部 Dock/
tasklist 原生 xfce4-panel（窗口管理全 XFCE 原生，不自研 Shell；
2026-12-13 用户真测否决左侧竖条「黑糊糊的一条」，图标改放桌面）、状态组件与壁纸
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
DESKTOP_APPS = [  # 直接放桌面 ~/Desktop（xfdesktop 图标+名称）
    (11, "moyeos-01-center", "Center", "MoyeOS Center 本地网络管理中心（独立窗口）",
     "moyeos-launch center", "moyeos-center"),
    (12, "moyeos-02-app-center", "应用商店", "应用商店：系统能装的应用都在这里",
     "moyeos-launch store", "moyeos-app-center"),
    (13, "moyeos-03-mihomo-manager", "Mihomo", "Mihomo Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-mihomo-manager", "moyeos-mihomo-manager"),
    (14, "moyeos-04-docker-manager", "Docker", "Docker Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-docker-manager", "moyeos-docker-manager"),
    (15, "moyeos-05-adguard-manager", "AdGuard", "AdGuard Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-adguard-manager", "moyeos-adguard-manager"),
    (16, "moyeos-06-wireguard-manager", "WireGuard", "WireGuard Manager 未安装——点开去应用中心安装",
     "moyeos-launch moyeos-wireguard-manager", "moyeos-wireguard-manager"),
    (18, "moyeos-07-settings", "系统设置", "XFCE 系统设置",
     "moyeos-launch settings", "moyeos-settings"),
    # 回收站用自有 .desktop 入口（统一图标+列内位置），xfdesktop
    # 自带 trash 图标关掉——主题绿桶与整列风格不一致（真测截图）。
    (19, "moyeos-08-trash", "回收站", "回收站（Thunar）",
     "thunar trash:///", "moyeos-trash"),
]
DOCK = [
    (22, "moyeos-files", "文件", "文件管理器（Thunar）", "moyeos-launch files", "moyeos-files"),
    (23, "moyeos-browser", "浏览器", "网页浏览器", "moyeos-launch browser", "moyeos-browser"),
    (24, "moyeos-terminal", "终端", "XFCE 终端", "moyeos-launch terminal", "moyeos-terminal"),
    (25, "moyeos-center", "MoyeOS Center", "MoyeOS 本地网络管理中心（独立窗口）",
     "moyeos-launch center", "moyeos-center"),
    (26, "moyeos-app-center", "应用商店", "应用商店：系统能装的应用都在这里",
     "moyeos-launch store", "moyeos-app-center"),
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
    plugins = "".join(launcher_plugin(p, f, False) for p, f, *_ in DOCK)
    dock_ids = [21, 22, 23, 24, 25, 26, 27, 28, 29, 32, 30, 31]
    ids = lambda xs: "".join(f'          <value type="int" value="{i}"/>\n' for i in xs)  # noqa: E731
    return f'''<?xml version="1.0" encoding="UTF-8"?>
<!-- MoyeOS 1.0.2：底部全宽任务栏（panel-2，length=100：启动器+
     常用应用靠左、tasklist 居中、systray+时钟最右）。应用图标在桌面上
     （xfdesktop ~/Desktop，图标+完整名称常显）——2026-12-13
     用户真测否决左侧竖条 panel。窗口管理全 XFCE 原生。 -->
<channel name="xfce4-panel" version="1.0">
  <property name="configver" type="int" value="2"/>
  <property name="panels" type="array">
    <value type="int" value="2"/>
    <property name="panel-2" type="empty">
      <property name="position" type="string" value="p=10;x=0;y=0"/>
      <property name="position-locked" type="bool" value="true"/>
      <property name="mode" type="uint" value="0"/>
      <property name="nrows" type="uint" value="1"/>
      <property name="size" type="uint" value="52"/>
      <property name="icon-size" type="uint" value="34"/>
      <property name="length" type="double" value="100"/>
      <property name="length-adjust" type="bool" value="false"/>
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
{plugins}    <property name="plugin-21" type="string" value="whiskermenu"/>
    <property name="plugin-28" type="string" value="separator">
      <property name="style" type="uint" value="0"/>
      <property name="expand" type="bool" value="true"/>
    </property>
    <property name="plugin-32" type="string" value="separator">
      <property name="style" type="uint" value="0"/>
      <property name="expand" type="bool" value="true"/>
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
    <property name="ThemeName" type="string" value="MoyeOS"/>
    <property name="IconThemeName" type="string" value="Adwaita"/>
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
    <property name="theme" type="string" value="MoyeOS"/>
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
    for mon in ("monitor0", "monitor1", "monitorVirtual-1", "monitorDP-1",
                "monitorHDMI-1", "monitoreDP-1", "monitorxrdp_0"):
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
        '    <property name="style" type="int" value="2"/>\n'
        '    <property name="icon-size" type="uint" value="44"/>\n'
        '    <property name="single-click" type="bool" value="true"/>\n'
        # show-* 在 file-icons 子层（xfdesktop SETTING_SHOW_* 实证）；
        # 写在 desktop-icons 层不生效——真测主文件夹/文件系统/
        # thinclient_ 可移动盘全漏在桌面上就是这个原因。回收站走
        # 自有 .desktop 入口，这里四个全关。
        '    <property name="file-icons" type="empty">\n'
        '      <property name="show-home" type="bool" value="false"/>\n'
        '      <property name="show-trash" type="bool" value="false"/>\n'
        '      <property name="show-filesystem" type="bool" value="false"/>\n'
        '      <property name="show-removable" type="bool" value="false"/>\n'
        '    </property>\n'
        '  </property>\n'
        '  <property name="backdrop" type="empty">\n'
        '    <property name="screen0" type="empty">\n'
        + mons +
        '    </property>\n  </property>\n</channel>\n')
    put(os.path.join(xfconf, "xsettings.xml"), XSETTINGS)
    put(os.path.join(xfconf, "xfwm4.xml"), XFWM4)
    for pid, fn, name, comment, exec_, icon in DOCK:
        put(os.path.join(cfg, f"xfce4/panel/launcher-{pid}/{fn}.desktop"),
            desktop_file(name, comment, exec_, icon))
    # 应用图标直接在桌面：~/Desktop/*.desktop，0755 + 登录时
    # moyeos-trust-launchers 写 metadata::trusted（无未信任弹窗）。
    # 去重（幂等）：bundle 安装会另写 ~/Desktop/<app-id>.desktop
    # （internal/apps），与这里编号入口同 Exec 同名——真测 Docker
    # 出现两个就是它。凡 Exec=moyeos-launch <目标> 且文件名不是
    # 编号正本的，一律清掉；旧 moyeos-panel.desktop 同理。
    desk = os.path.join(home, "Desktop")
    os.makedirs(desk, exist_ok=True)
    os.chmod(desk, 0o755)
    canonical = {f"{fn}.desktop" for _p, fn, *_ in DESKTOP_APPS}
    for fn in os.listdir(desk):
        if not fn.endswith(".desktop") or fn in canonical:
            continue
        try:
            text = open(os.path.join(desk, fn), encoding="utf-8",
                        errors="replace").read()
        except OSError:
            continue
        if fn == "moyeos-panel.desktop" or "Exec=moyeos-launch " in text or \
                any(f"X-MoyeOS-App-ID={a}" in text for a in (
                    "moyeos-mihomo-manager", "moyeos-docker-manager",
                    "moyeos-adguard-manager", "moyeos-wireguard-manager")):
            try:
                os.remove(os.path.join(desk, fn))
            except OSError:
                pass
    # Manager 入口不在预置里：未安装不出现在桌面（用户定调，取代
    # 灰显），装好后 moyeos-launch --refresh-icons 按安装状态生成，
    # 卸载即消失。预置只有 Center/应用商店/系统设置/回收站。
    manager_files = {"moyeos-03-mihomo-manager", "moyeos-04-docker-manager",
                     "moyeos-05-adguard-manager",
                     "moyeos-06-wireguard-manager"}
    for pid, fn, name, comment, exec_, icon in DESKTOP_APPS:
        if fn in manager_files:
            # 存量预置残留清掉（升级后未装 Manager 不再占桌面）
            try:
                os.remove(os.path.join(desk, f"{fn}.desktop"))
            except OSError:
                pass
            continue
        put(os.path.join(desk, f"{fn}.desktop"),
            desktop_file(name, comment, exec_, icon), 0o755)
    # 单列布局：xfdesktop 位置文件（组名=桌面文件全路径，row/col）。
    # 只在布局标记缺失时播种一次（旧布局图标散乱/双列的存量用户
    # 升级后归位）；之后用户自己拖动的位置不再覆盖。
    # 标记只由登录时 desktop-apply 写（它写完位置并 reload）；
    # 这里只播种位置文件不写标记——存量会话正在跑时 install
    # 先写标记会让 apply 跳过，旧散乱位置永远归不了位（VM 实测）。
    marker = os.path.join(cfg, "moyeos/desktop-layout-v2")
    if not os.path.exists(marker):
        # 组名路径按真实家目录写；skel 播种时 /etc/skel 路径对新
        # 用户不匹配则 xfdesktop 按编号文件名自动排单列，同样整齐。
        user_home = "/home/moye" if home.endswith("/home/moye") else home
        body = "[xfdesktop-version-4.10.3+-rcfile_format]\n4.10.3+=true\n"
        for row, (_p, fn, *_rest) in enumerate(DESKTOP_APPS):
            body += (f"[{user_home}/Desktop/{fn}.desktop]\n"
                     f"row={row}\ncol=0\n")
        for res in ("1920x1080", "1366x768"):
            put(os.path.join(cfg, f"xfce4/desktop/icons.screen0-{res}.rc"),
                body)
        put(os.path.join(cfg, "xfce4/desktop/icons.screen0.rc"), body)
    put(os.path.join(cfg, "xfce4/panel/whiskermenu-21.rc"), WHISKER)
    # 缩略图守护空闲也占 ~28MB（VM 实测），路由桌面不需要：用户级 mask
    tumbler = os.path.join(cfg, "systemd/user/tumbler.service")
    os.makedirs(os.path.dirname(tumbler), exist_ok=True)
    try:
        if os.path.islink(tumbler) or os.path.exists(tumbler):
            os.remove(tumbler)
        os.symlink("/dev/null", tumbler)
    except OSError:
        pass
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
        desktop_file("应用商店", "应用商店：系统能装的应用都在这里",
                     "moyeos-launch store", "moyeos-app-center"))
    for name, exec_, comment in (
            ("moyeos-status-widget", "moyeos-status-widget", "MoyeOS 右侧状态组件"),
            ("moyeos-desktop-apply", "moyeos-desktop-apply", "MoyeOS 壁纸与桌面图标状态")):
        put(R(f"/etc/xdg/autostart/{name}.desktop"),
            "[Desktop Entry]\nType=Application\n"
            f"Name={comment}\nExec={exec_}\nTerminal=false\n"
            "X-GNOME-Autostart-enabled=true\n")  # 不写 OnlyShowIn：首登会话 XDG_CURRENT_DESKTOP 可能为空，真测 autostart 未生效
    # MoyeOS GTK/xfwm4 主题：底座只做依赖，可见层全自有外观
    # （Thunar/设置/对话框/菜单/窗口装饰不再露原生脸）。
    theme_src = os.path.join(src, "gtk-theme", "MoyeOS")
    for base, _dirs, files in os.walk(theme_src):
        for fn in files:
            rel = os.path.relpath(os.path.join(base, fn), theme_src)
            copy(os.path.join(base, fn),
                 R(os.path.join("/usr/share/themes/MoyeOS", rel)))
    # 主题目录同样会被 umask 007 建成 0770：lightdm 用户与 moye 都
    # 读不到 gtk.css，Greeter 登录框回落 Adwaita 白框、原生应用也
    # 露白（fix3-final Greeter 截图实证，与上面壁纸/css 同一类坑，
    # 当时 chmod 名单漏了 themes）。整棵主题树显式 0755/0644。
    os.chmod(R("/usr/share/themes"), 0o755)
    for base, dirs, files in os.walk(R("/usr/share/themes/MoyeOS")):
        os.chmod(base, 0o755)
        for fn in files:
            os.chmod(os.path.join(base, fn), 0o644)
    # 登录 Greeter 同主题+壁纸，无发行版品牌
    put(R("/etc/lightdm/lightdm-gtk-greeter.conf"),
        "[greeter]\n"
        "background=/usr/share/backgrounds/moyeos/moyeos-wallpaper-1920x1080.png\n"
        "theme-name=MoyeOS\nicon-theme-name=Adwaita\n"
        "font-name=Noto Sans CJK SC 10.5\n"
        "indicators=~host;~spacer;~clock;~spacer;~session;~power\n"
        "clock-format=%m月%d日 %H:%M\nposition=50%,center 50%,center\n")
    # 无关自启隐藏（路由/NAS 不需要：锁屏/电源/打印/色彩/地理/
    # 无障碍/剪贴板/便签/nm-applet——状态组件已覆盖网络状态）。
    for name in ("light-locker", "xfce4-power-manager", "print-applet",
                 "xiccd", "geoclue-demo-agent", "orca-autostart",
                 "xfce4-clipman-plugin-autostart", "xfce4-notes-autostart",
                 "nm-applet", "at-spi-dbus-bus"):
        put(R(f"/etc/xdg/autostart/{name}.desktop"),
            "[Desktop Entry]\nType=Application\n"
            f"Name={name} (MoyeOS disabled)\nHidden=true\n"
            "X-GNOME-Autostart-enabled=false\n")
    seed_user(R("/etc/skel"))
    moye = R("/home/moye")
    if os.path.isdir(moye):
        seed_user(moye)
        # 构建期 chroot 外 uid 不可知时由构建脚本收尾 chown；guest 内直接修
        try:
            import pwd
            u = pwd.getpwnam("moye")
            for base, dirs, files in list(os.walk(os.path.join(moye, ".config"))) + list(os.walk(os.path.join(moye, "Desktop"))):
                os.chown(base, u.pw_uid, u.pw_gid)
                for f in files:
                    os.chown(os.path.join(base, f), u.pw_uid, u.pw_gid)
        except (KeyError, OSError, PermissionError):
            pass
    print(f"MoyeOS desktop installed into {rootfs}")


if __name__ == "__main__":
    main()
