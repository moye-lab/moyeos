"""MoyeOS 桌面共享库（1.0.2 阶段 4）。

安装位置 /usr/local/lib/moyeos/moyeos_desktop.py，供 moyeos-launch、
状态组件与四个 Manager 共用：应用安装状态、人话错误翻译、GTK 深蓝
样式加载、Gtk.Application 单实例、以及无第三方依赖的 X11 窗口查找/
激活（Center 是 Tauri 二进制、无 single-instance 插件，单实例靠
启动器先找已有窗口并 _NET_ACTIVE_WINDOW 切换，不引 wmctrl/xdotool）。

安全边界：本库只读系统状态、启动固定白名单程序、发 EWMH 窗口消息；
特权操作仍只走 netd IPC / Panel API，这里没有任何 root/shell 通道。
"""
import ctypes
import os
import re

DESKTOP_DIR = os.environ.get("MOYEOS_DESKTOP_DIR", "/usr/share/moyeos/desktop")
APPS_LIB = os.environ.get("MOYEOS_APPS_LIB", "/usr/local/lib/moyeos/apps")
PANEL_URL = os.environ.get("MOYEOS_PANEL_URL", "http://127.0.0.1:8090")

# 左栏 Manager：id -> (显示名, 窗口标题)。名称完整，不截断不缩写。
MANAGERS = {
    "moyeos-mihomo-manager": ("Mihomo", "Mihomo Manager"),
    "moyeos-docker-manager": ("Docker", "Docker Manager"),
    "moyeos-adguard-manager": ("AdGuard", "AdGuard Manager"),
    "moyeos-wireguard-manager": ("WireGuard", "WireGuard Manager"),
}


def app_installed(app_id):
    """已安装 = netd 应用生命周期落下的程序文件在（registry.json 是
    0600，桌面用户读不了；程序文件是同一事务的产物，可靠且可读）。"""
    return os.path.isfile(os.path.join(APPS_LIB, app_id, app_id))


def installed_signature():
    return tuple(app_installed(a) for a in sorted(MANAGERS))


# ---------------------------------------------------------------- 人话错误
_HUMAN = [
    (r"Connection refused|ECONNREFUSED|\[Errno 111\]",
     "服务还没有运行（端口上没有进程在听）。先点「启动服务」；刚启动的话等几秒再刷新。"),
    (r"timed out|Timeout|ETIMEDOUT|\[Errno 110\]",
     "等服务响应超时了。机器忙的时候会慢，稍等再刷新；一直超时再看日志。"),
    (r"No such file or directory|\[Errno 2\]",
     "要读的文件还不存在（多半是服务还没启动过、配置还没生成）。"),
    (r"Permission denied|\[Errno 13\]|EACCES",
     "没有权限。系统级配置只能经 MoyeOS 网络核心修改，桌面程序不直接写。"),
    (r"netd IPC|netd\.sock|netd_unavailable",
     "MoyeOS 网络核心（netd）没有响应，配置没有被修改。重启机器或在 Center 系统管理里看日志。"),
    (r"Docker Engine 不可达|docker\.sock",
     "Docker 服务没有运行（或还没起来）。等开机完成再刷新；一直这样看 Center 里的系统日志。"),
    (r"HTTP 401|HTTP 403|Unauthorized|Forbidden",
     "服务拒绝了请求（未登录或权限不够）。"),
    (r"HTTP 404|404",
     "服务里没有这个对象（可能已被删除，或版本对不上）。刷新列表再试。"),
    (r"HTTP 409|conflict",
     "和当前状态冲突（例如同名对象已存在、容器正在运行）。"),
    (r"HTTP 5\d\d",
     "服务内部出错了。原文在详细信息里，日志在 Center 系统管理。"),
    (r"Name or service not known|Temporary failure in name resolution|gaierror",
     "域名解析不出来（DNS 不通）。先确认这台机器自己能上网。"),
    (r"Network is unreachable|\[Errno 101\]",
     "网络不可达：这台机器现在没有到目标的路由。先在 Center 看网络状态。"),
    (r"JSON|json|Expecting value",
     "服务返回的内容看不懂（可能还没完全起来）。稍等再刷新。"),
]


def human_error(raw, context=""):
    """原始错误 -> (人话, 原文)。人话说清发生了什么+下一步，原文永远
    保留在「详细信息」里，不吞证据。context 是调用方知道的场景句，
    优先于通用映射。"""
    text = str(raw).strip()
    if context:
        return context, text
    for pat, msg in _HUMAN:
        if re.search(pat, text):
            return msg, text
    return "操作没有成功。原文在详细信息里；重试一次还这样，把详细信息发出来看。", text


def error_block(raw, context="", log_hint="Center → 系统管理 → 日志"):
    """Manager 文本区统一错误块：人话在前，详细信息/日志入口在后。"""
    msg, detail = human_error(raw, context)
    return f"{msg}\n\n详细信息：{detail}\n日志：{log_hint}"


def service_line(ok, res):
    """netd service_control 结果 -> 人话状态行（不把原始 JSON 甩给用户；
    失败时原文跟在详细信息里）。"""
    if not ok:
        msg, detail = human_error(res)
        return f"{msg}\n详细信息：{detail}"
    if isinstance(res, dict):
        state = res.get("state") or ("active" if res.get("active") else "未知")
        label = {"active": "运行中", "inactive": "已停止", "failed": "启动失败",
                 "activating": "正在启动", "deactivating": "正在停止"}.get(state, state)
        return label + (f"（{state}）" if label != state else "")
    return str(res)


# ---------------------------------------------------------------- GTK 样式
def load_gtk_css():
    """加载 MoyeOS 深蓝 GTK CSS（与 Vue 同一色板）。失败不拦窗口。"""
    try:
        import gi
        gi.require_version("Gtk", "3.0")
        gi.require_version("Gdk", "3.0")
        from gi.repository import Gdk, Gtk
        prov = Gtk.CssProvider()
        prov.load_from_path(os.path.join(DESKTOP_DIR, "moyeos.css"))
        Gtk.StyleContext.add_provider_for_screen(
            Gdk.Screen.get_default(), prov,
            Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
        return True
    except Exception:  # noqa: BLE001 - 样式缺失绝不能让管理窗口打不开
        return False


def run_single_instance(app_id, build_window):
    """Gtk.Application 唯一 ID 单实例：重复启动时已有进程收到
    activate，把现有窗口呈现到前面，不开第二个窗口。
    build_window(app) 返回 Gtk.Window（已连接内容，未 show 亦可）。
    无会话总线等异常时回退普通 Gtk.main（窗口照常开，如实降级）。"""
    import gi
    gi.require_version("Gtk", "3.0")
    gi.require_version("Gio", "2.0")
    from gi.repository import Gio, Gtk
    load_gtk_css()
    app = Gtk.Application(application_id="io.moyeos." + app_id.replace("-", "_"),
                          flags=Gio.ApplicationFlags.FLAGS_NONE)
    state = {"win": None}

    def on_activate(a):
        if state["win"] is None:
            win = build_window(a)
            state["win"] = win
            a.add_window(win)
            win.connect("destroy", lambda *_: state.__setitem__("win", None))
        state["win"].show_all()
        state["win"].present()

    app.connect("activate", on_activate)
    try:
        return app.run([])
    except Exception:  # noqa: BLE001
        win = build_window(None)
        win.connect("destroy", Gtk.main_quit)
        win.show_all()
        Gtk.main()
        return 0


# ---------------------------------------------------------------- X11 (EWMH)
class X11:
    """ctypes 直连 libX11 的最小 EWMH 客户端：列窗口、按标题/类找、
    激活、最小化/最大化/关闭。桌面启动器单实例切换与验收共用，
    镜像不新增 wmctrl/xdotool 依赖。"""

    def __init__(self, display=None):
        self.x = ctypes.CDLL("libX11.so.6")
        x = self.x
        x.XOpenDisplay.restype = ctypes.c_void_p
        x.XInternAtom.restype = ctypes.c_ulong
        x.XDefaultRootWindow.restype = ctypes.c_ulong
        x.XGetWindowProperty.restype = ctypes.c_int
        x.XFetchName.restype = ctypes.c_int
        self.d = x.XOpenDisplay(display.encode() if display else None)
        if not self.d:
            raise RuntimeError("cannot open X display")
        self.root = x.XDefaultRootWindow(self.d)

    def atom(self, name):
        return self.x.XInternAtom(self.d, name.encode(), False)

    def _prop(self, win, name):
        actual = ctypes.c_ulong()
        fmt = ctypes.c_int()
        n = ctypes.c_ulong()
        after = ctypes.c_ulong()
        data = ctypes.c_void_p()
        r = self.x.XGetWindowProperty(
            self.d, win, self.atom(name), 0, 1 << 20, False, 0,
            ctypes.byref(actual), ctypes.byref(fmt), ctypes.byref(n),
            ctypes.byref(after), ctypes.byref(data))
        if r != 0 or not data.value:
            return None, 0, 0
        return data, n.value, fmt.value

    def windows(self):
        data, n, _ = self._prop(self.root, "_NET_CLIENT_LIST")
        if not data:
            return []
        arr = (ctypes.c_ulong * n).from_address(data.value)
        out = list(arr)
        self.x.XFree(data)
        return out

    def title(self, win):
        data, n, _ = self._prop(win, "_NET_WM_NAME")
        if data:
            s = ctypes.string_at(data.value, n).decode("utf-8", "replace")
            self.x.XFree(data)
            return s
        name = ctypes.c_char_p()
        if self.x.XFetchName(self.d, win, ctypes.byref(name)) and name.value:
            s = name.value.decode("utf-8", "replace")
            self.x.XFree(name)
            return s
        return ""

    def wm_class(self, win):
        data, n, _ = self._prop(win, "WM_CLASS")
        if not data:
            return ""
        s = ctypes.string_at(data.value, n).replace(b"\0", b" ").decode("utf-8", "replace")
        self.x.XFree(data)
        return s.strip()

    def states(self, win):
        data, n, _ = self._prop(win, "_NET_WM_STATE")
        if not data:
            return []
        arr = (ctypes.c_ulong * n).from_address(data.value)
        names = []
        for a in arr:
            self.x.XGetAtomName.restype = ctypes.c_char_p
            nm = self.x.XGetAtomName(self.d, a)
            if nm:
                names.append(nm.decode())
        self.x.XFree(data)
        return names

    def geometry(self, win):
        root = ctypes.c_ulong()
        gx, gy = ctypes.c_int(), ctypes.c_int()
        gw, gh, bw, dep = (ctypes.c_uint() for _ in range(4))
        self.x.XGetGeometry(self.d, win, ctypes.byref(root), ctypes.byref(gx),
                            ctypes.byref(gy), ctypes.byref(gw), ctypes.byref(gh),
                            ctypes.byref(bw), ctypes.byref(dep))
        return gx.value, gy.value, gw.value, gh.value

    def find(self, title=None, wm_class=None, contains=False):
        hits = []
        for w in self.windows():
            t, c = self.title(w), self.wm_class(w)
            ok = True
            if title is not None:
                ok = (title in t) if contains else (t == title)
            if ok and wm_class is not None:
                ok = wm_class.lower() in c.lower()
            if ok:
                hits.append(w)
        return hits

    def _client_msg(self, win, msg_type, data_longs):
        class Event(ctypes.Structure):
            _fields_ = [("type", ctypes.c_int), ("serial", ctypes.c_ulong),
                        ("send_event", ctypes.c_int), ("display", ctypes.c_void_p),
                        ("window", ctypes.c_ulong), ("message_type", ctypes.c_ulong),
                        ("format", ctypes.c_int), ("data", ctypes.c_long * 5),
                        ("pad", ctypes.c_char * 96)]
        ev = Event()
        ev.type = 33  # ClientMessage
        ev.display = self.d
        ev.window = win
        ev.message_type = self.atom(msg_type)
        ev.format = 32
        for i, v in enumerate(data_longs[:5]):
            ev.data[i] = v
        # SubstructureRedirectMask | SubstructureNotifyMask
        self.x.XSendEvent(self.d, self.root, False, (1 << 20) | (1 << 19),
                          ctypes.byref(ev))
        self.x.XFlush(self.d)

    def activate(self, win):
        self.x.XMapRaised(self.d, win)
        self._client_msg(win, "_NET_ACTIVE_WINDOW", [1, 0, 0, 0, 0])

    def minimize(self, win):
        self.x.XIconifyWindow(self.d, win, 0)
        self.x.XFlush(self.d)

    def set_maximized(self, win, on=True):
        self._client_msg(win, "_NET_WM_STATE",
                         [1 if on else 0, self.atom("_NET_WM_STATE_MAXIMIZED_VERT"),
                          self.atom("_NET_WM_STATE_MAXIMIZED_HORZ"), 1, 0])

    def close(self, win):
        self._client_msg(win, "_NET_CLOSE_WINDOW", [0, 1, 0, 0, 0])

    def active(self):
        data, n, _ = self._prop(self.root, "_NET_ACTIVE_WINDOW")
        if not data or not n:
            return None
        v = ctypes.c_ulong.from_address(data.value).value
        self.x.XFree(data)
        return v or None
