package main

// 桌面 intent（1.0.2 阶段 4）：左应用栏「应用中心」/未安装 Manager
// 要把 Center 打开到应用页。Center 是 Tauri 独立窗口、固定加载
// 127.0.0.1:8090，启动器没有登录 Cookie 也改不了它的 URL，所以
// 启动器经回环留一张"打开哪一页"的便签，前端登录后取走并跳转。
//
// 安全口径：POST 只认回环来源（桌面本机进程），且仍过 Host/Origin
// 白名单中间件——恶意网页带恶意 Origin 打 127.0.0.1 会被拦；页面
// 是固定白名单枚举，不携带任何数据/命令/URL，便签 2 分钟过期、
// 取走即清。GET 必须登录（前端在已登录会话里轮询）。

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

var desktopPages = map[string]bool{
	"overview": true, "apps": true, "system": true, "traffic": true,
	"devices": true, "diagnostics": true,
}

type desktopIntent struct {
	mu   sync.Mutex
	page string
	at   time.Time
}

func (d *desktopIntent) set(page string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.page, d.at = page, time.Now()
}

func (d *desktopIntent) take() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	page := d.page
	d.page = ""
	if page == "" || time.Since(d.at) > 2*time.Minute {
		return ""
	}
	return page
}

func (s *server) desktopIntentHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		if !isLoopbackRequest(r) {
			writeError(w, http.StatusForbidden, "loopback_only",
				"桌面 intent 只接受本机桌面进程")
			return
		}
		var body struct {
			Page string `json:"page"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil ||
			!desktopPages[body.Page] {
			writeError(w, http.StatusBadRequest, "invalid_page", "页面不在白名单")
			return
		}
		s.intent.set(body.Page)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "page": body.Page})
	case http.MethodGet:
		s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"page": s.intent.take()})
		})(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "方法不允许")
	}
}
