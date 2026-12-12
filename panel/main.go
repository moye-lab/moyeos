// MoyeOS Center / Panel（Phase 1）。
//
// 单二进制：提供鉴权 API 并内嵌 Vue 前端。
// 默认只监听 127.0.0.1:8090（本地桌面使用）；MOYEOS_ADDR 可覆盖。
// 除 health/setup/login 外，所有 API 必须登录。
// 网络特权操作经 netd 白名单 IPC，本进程不执行任何系统命令。
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"moyeos/internal/ipc"
)

const (
	appName    = "MoyeOS"
	appVersion = "1.0.2"
)

//go:embed frontend/dist
var frontendFS embed.FS

type server struct {
	auth   *authStore
	netd   *netdClient
	intent desktopIntent
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var e apiError
	e.Error.Code = code
	e.Error.Message = message
	writeJSON(w, status, e)
}

func methodOnly(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "该接口只支持 "+method)
			return
		}
		next(w, r)
	}
}

func onlyGET(next http.HandlerFunc) http.HandlerFunc { return methodOnly(http.MethodGet, next) }

// requireAuth 鉴权中间件：未初始化返回 409 setup_required，未登录 401。
func (s *server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.auth.setupRequired() {
			writeError(w, http.StatusConflict, "setup_required", "尚未完成首次初始化")
			return
		}
		if validLocalToken(r) {
			next(w, r)
			return
		}
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || !s.auth.validSession(cookie.Value) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "请先登录")
			return
		}
		next(w, r)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, 64*1024)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求格式错误")
		return false
	}
	return true
}

// networkState 查询 netd 的网络初始化状态；netd 不可用时如实
// 返回未初始化 + 原因，绝不默认报已初始化。
func (s *server) networkState() (ipc.NetworkState, error) {
	var status ipc.Status
	// health/setup-status 高频调用，netd 无响应时 2 秒内如实降级。
	if err := s.netd.callTimeout(ipc.MethodGetStatus, nil, &status, 2*time.Second); err != nil {
		return ipc.NetworkState{Reasons: []string{"netd_unavailable"}}, err
	}
	if status.Network.Reasons == nil {
		status.Network.Reasons = []string{}
	}
	return status.Network, nil
}

// setupState 区分账号初始化与网络初始化：setup_required/
// account_setup_done 只谈账号，network_initialized 只谈路由。
func (s *server) setupState() map[string]any {
	ns, err := s.networkState()
	state := map[string]any{
		"setup_required":      s.auth.setupRequired(),
		"account_setup_done":  !s.auth.setupRequired(),
		"network_initialized": ns.Initialized,
		"network":             ns,
	}
	if err != nil {
		state["network_state_error"] = err.Error()
	}
	return state
}

func (s *server) healthHandler(w http.ResponseWriter, r *http.Request) {
	body := s.setupState()
	body["status"] = "ok"
	body["name"] = appName
	body["version"] = appVersion
	body["time"] = time.Now().Format(time.RFC3339)
	writeJSON(w, http.StatusOK, body)
}

func (s *server) setupStatusHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.setupState())
}

type passwordRequest struct {
	Password string `json:"password"`
	Confirm  string `json:"confirm,omitempty"`
}

// setupHandler 首次初始化：仅回环、仅未初始化时可用。
func (s *server) setupHandler(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) && !isPrivateRequest(r) {
		writeError(w, http.StatusForbidden, "lan_only", "首次初始化只能在本机或局域网完成")
		return
	}
	if !s.auth.setupRequired() {
		writeError(w, http.StatusConflict, "already_setup", "已完成初始化")
		return
	}
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Confirm != "" && req.Confirm != req.Password {
		writeError(w, http.StatusBadRequest, "password_mismatch", "两次输入的密码不一致")
		return
	}
	if err := validateNewPassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if err := s.auth.createAdmin(req.Password); err != nil {
		if errors.Is(err, errAlreadySetup) {
			writeError(w, http.StatusConflict, "already_setup", "已完成初始化")
			return
		}
		writeError(w, http.StatusInternalServerError, "setup_failed", err.Error())
		return
	}
	// 经 netd 设置系统账号密码并关闭自动登录；失败不回滚管理员创建，
	// 但必须如实报告，界面提示用户处理。
	var result ipc.CompleteSetupResult
	netdErr := s.netd.call(ipc.MethodCompleteSetup,
		ipc.CompleteSetupParams{Password: req.Password}, &result)
	token, err := s.auth.newSession()
	if err == nil {
		setSessionCookie(w, token)
	}
	// 账号初始化完成 ≠ 网络初始化完成：如实附带网络状态，
	// 前端据此进入 WAN/LAN 向导，不得宣称路由已初始化。
	ns, nsErr := s.networkState()
	resp := map[string]any{
		"setup_done":          true, // 兼容旧字段，仅指账号
		"account_setup_done":  true,
		"network_initialized": ns.Initialized,
		"network":             ns,
		"system_password_set": netdErr == nil && result.SystemPasswordSet,
		"autologin_removed":   netdErr == nil && result.AutologinRemoved,
	}
	if netdErr != nil {
		resp["netd_error"] = netdErr.Error()
	}
	if nsErr != nil {
		resp["network_state_error"] = nsErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) loginHandler(w http.ResponseWriter, r *http.Request) {
	if s.auth.setupRequired() {
		writeError(w, http.StatusConflict, "setup_required", "尚未完成首次初始化")
		return
	}
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ok, locked := s.auth.login(clientKey(r), req.Password)
	if locked {
		writeError(w, http.StatusTooManyRequests, "login_locked", "登录失败次数过多，请稍后再试")
		return
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_password", "密码错误")
		return
	}
	token, err := s.auth.newSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session_failed", err.Error())
		return
	}
	setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{"logged_in": true})
}

func (s *server) logoutHandler(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.auth.dropSession(cookie.Value)
	}
	clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"logged_in": false})
}

func (s *server) systemInfoHandler(w http.ResponseWriter, r *http.Request) {
	info, err := collectSystemInfo()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "system_info_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *server) resourcesHandler(w http.ResponseWriter, r *http.Request) {
	res, err := collectResources()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "resources_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) interfacesHandler(w http.ResponseWriter, r *http.Request) {
	ifaces, err := collectInterfaces()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "interfaces_failed", err.Error())
		return
	}
	// 以 netd 已保存配置标注角色与所有者；netd 不可用时保留
	// 按接口类型推导的默认所有者（Docker/Wi-Fi/kernel/NM）。
	var cfg ipc.Config
	if err := s.netd.callTimeout(ipc.MethodGetConfig, nil, &cfg, 2*time.Second); err == nil {
		roles := map[string]ipc.Role{}
		for _, ic := range cfg.Interfaces {
			roles[ic.Name] = ic.Role
		}
		for i := range ifaces {
			if role, ok := roles[ifaces[i].Name]; ok {
				ifaces[i].Role = string(role)
				ifaces[i].Owner = ipc.InterfaceOwner(ifaces[i].Name, role)
			}
			// 旁路由口不在 interfaces 角色里（02 §1 刻意不复用
			// wan/lan），但它归 systemd-networkd，界面如实标。
			if cfg.Bypass != nil && effectiveModeOf(cfg) == ipc.ModeBypass &&
				ifaces[i].Name == cfg.Bypass.Interface {
				ifaces[i].Role = "bypass"
				ifaces[i].Owner = ipc.OwnerNetworkd
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": ifaces})
}

// ---- Phase 2/3: 网络配置与应用管理（鉴权后经 netd 白名单 IPC） ----

func (s *server) networkConfigHandler(w http.ResponseWriter, r *http.Request) {
	var cfg ipc.Config
	if err := s.netd.call(ipc.MethodGetConfig, nil, &cfg); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *server) networkApplyHandler(w http.ResponseWriter, r *http.Request) {
	var cfg ipc.Config
	if !decodeJSON(w, r, &cfg) {
		return
	}
	// 08 §1 Panel 义务：远程 + 可能改变可达性不许走普通 apply，
	// 必须经预览二次确认走 apply-guarded（180 秒确认窗口）。
	// 这道门在服务端，前端绕不过；本机桌面（裸回环）不受限。
	if isRemoteRequest(r) {
		old, err := s.currentConfig()
		if err != nil {
			writeNetdError(w, err)
			return
		}
		if mayAffectReachability(old, cfg) {
			writeError(w, http.StatusConflict, "guarded_apply_required",
				"远程应用可能改变管理入口可达性的配置，必须先预检、二次确认并走 180 秒确认窗口（/api/v1/network/apply-guarded）")
			return
		}
	}
	var res ipc.ApplyResult
	if err := s.netd.call(ipc.MethodApplyConfig, cfg, &res); err != nil {
		writeNetdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) networkValidateHandler(w http.ResponseWriter, r *http.Request) {
	var cfg ipc.Config
	if !decodeJSON(w, r, &cfg) {
		return
	}
	var res map[string]any
	if err := s.netd.call(ipc.MethodValidateConfig, cfg, &res); err != nil {
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) networkRollbackHandler(w http.ResponseWriter, r *http.Request) {
	// 回滚目标是上一份备份、Panel 事先看不到它会不会换管理地址：
	// 远程直接回滚等于绕过 180 秒确认窗口（08 §1）。待确认窗口内
	// 的恢复走 /pending/rollback（那本来就是恢复旧入口）；普通
	// 回滚 1.0.2 只许本机，如实记为限制。
	if isRemoteRequest(r) {
		writeError(w, http.StatusConflict, "guarded_apply_required",
			"回滚到上一份配置可能改变管理地址，远程不能绕过确认窗口直接执行：请在本机桌面操作，或在向导里把目标配置经预检+二次确认+180 秒窗口应用")
		return
	}
	var res ipc.ApplyResult
	if err := s.netd.call(ipc.MethodRollbackConfig, nil, &res); err != nil {
		writeError(w, http.StatusBadRequest, "rollback_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) appsListHandler(w http.ResponseWriter, r *http.Request) {
	var res json.RawMessage
	if err := s.netd.call(ipc.MethodListApps, nil, &res); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) appsInstallHandler(w http.ResponseWriter, r *http.Request) {
	var req ipc.InstallAppParams
	if !decodeJSON(w, r, &req) {
		return
	}
	var res json.RawMessage
	if err := s.netd.call(ipc.MethodInstallApp, req, &res); err != nil {
		writeError(w, http.StatusBadRequest, "install_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) appsUninstallHandler(w http.ResponseWriter, r *http.Request) {
	var req ipc.UninstallAppParams
	if !decodeJSON(w, r, &req) {
		return
	}
	var res json.RawMessage
	if err := s.netd.call(ipc.MethodUninstallApp, req, &res); err != nil {
		writeError(w, http.StatusBadRequest, "uninstall_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- Phase 4: 设备/防火墙/诊断（鉴权后经 netd 白名单 IPC） ----

func (s *server) devicesHandler(w http.ResponseWriter, r *http.Request) {
	var res json.RawMessage
	if err := s.netd.call(ipc.MethodGetDevices, nil, &res); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) firewallHandler(w http.ResponseWriter, r *http.Request) {
	var res json.RawMessage
	if err := s.netd.call(ipc.MethodGetFirewall, nil, &res); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) diagnoseHandler(w http.ResponseWriter, r *http.Request) {
	var req ipc.DiagnoseParams
	if !decodeJSON(w, r, &req) {
		return
	}
	var res ipc.DiagnoseResult
	if err := s.netd.call(ipc.MethodDiagnose, req, &res); err != nil {
		writeError(w, http.StatusBadRequest, "diagnose_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) netdStatusHandler(w http.ResponseWriter, r *http.Request) {
	var status ipc.Status
	if err := s.netd.call(ipc.MethodGetStatus, nil, &status); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func staticHandler() http.Handler {
	sub, err := fs.Sub(frontendFS, "frontend/dist")
	if err != nil {
		log.Fatalf("embed frontend: %v", err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET")
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		if clean != "/" {
			if f, err := sub.Open(strings.TrimPrefix(clean, "/")); err == nil {
				_ = f.Close()
				w.Header().Set("X-Content-Type-Options", "nosniff")
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		data, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "frontend_missing", "前端文件未内嵌，请先构建前端")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	})
}

func (s *server) newMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", onlyGET(s.healthHandler))
	mux.HandleFunc("/api/v1/setup/status", onlyGET(s.setupStatusHandler))
	mux.HandleFunc("/api/v1/setup", methodOnly(http.MethodPost, s.setupHandler))
	mux.HandleFunc("/api/v1/login", methodOnly(http.MethodPost, s.loginHandler))
	mux.HandleFunc("/api/v1/logout", methodOnly(http.MethodPost, s.logoutHandler))
	mux.HandleFunc("/api/v1/system/info", onlyGET(s.requireAuth(s.systemInfoHandler)))
	mux.HandleFunc("/api/v1/system/resources", onlyGET(s.requireAuth(s.resourcesHandler)))
	mux.HandleFunc("/api/v1/network/interfaces", onlyGET(s.requireAuth(s.interfacesHandler)))
	mux.HandleFunc("/api/v1/netd/status", onlyGET(s.requireAuth(s.netdStatusHandler)))
	mux.HandleFunc("/api/v1/network/config", onlyGET(s.requireAuth(s.networkConfigHandler)))
	mux.HandleFunc("/api/v1/network/validate", methodOnly(http.MethodPost, s.requireAuth(s.networkValidateHandler)))
	mux.HandleFunc("/api/v1/network/apply", methodOnly(http.MethodPost, s.requireAuth(s.networkApplyHandler)))
	mux.HandleFunc("/api/v1/network/rollback", methodOnly(http.MethodPost, s.requireAuth(s.networkRollbackHandler)))
	mux.HandleFunc("/api/v1/network/detected", onlyGET(s.requireAuth(s.networkDetectedHandler)))
	mux.HandleFunc("/api/v1/network/preflight", methodOnly(http.MethodPost, s.requireAuth(s.networkPreflightHandler)))
	mux.HandleFunc("/api/v1/network/apply-guarded", methodOnly(http.MethodPost, s.requireAuth(s.networkApplyGuardedHandler)))
	mux.HandleFunc("/api/v1/network/pending/confirm", methodOnly(http.MethodPost, s.requireAuth(s.networkPendingConfirmHandler)))
	mux.HandleFunc("/api/v1/network/pending/rollback", methodOnly(http.MethodPost, s.requireAuth(s.networkPendingRollbackHandler)))
	mux.HandleFunc("/api/v1/network/prepare-downgrade", methodOnly(http.MethodPost, s.requireAuth(s.networkPrepareDowngradeHandler)))
	mux.HandleFunc("/api/v1/network/devices", onlyGET(s.requireAuth(s.devicesHandler)))
	mux.HandleFunc("/api/v1/network/firewall", onlyGET(s.requireAuth(s.firewallHandler)))
	mux.HandleFunc("/api/v1/network/diagnose", methodOnly(http.MethodPost, s.requireAuth(s.diagnoseHandler)))
	mux.HandleFunc("/api/v1/apps", onlyGET(s.requireAuth(s.appsListHandler)))
	mux.HandleFunc("/api/v1/apps/install", methodOnly(http.MethodPost, s.requireAuth(s.appsInstallHandler)))
	mux.HandleFunc("/api/v1/apps/uninstall", methodOnly(http.MethodPost, s.requireAuth(s.appsUninstallHandler)))
	mux.HandleFunc("/api/v1/store/catalog", onlyGET(s.requireAuth(s.storeCatalogHandler)))
	mux.HandleFunc("/api/v1/store/install", methodOnly(http.MethodPost, s.requireAuth(s.storeOpHandler("install"))))
	mux.HandleFunc("/api/v1/store/uninstall", methodOnly(http.MethodPost, s.requireAuth(s.storeOpHandler("uninstall"))))
	mux.HandleFunc("/api/v1/store/upgrade", methodOnly(http.MethodPost, s.requireAuth(s.storeOpHandler("upgrade"))))
	mux.HandleFunc("/api/v1/store/job", onlyGET(s.requireAuth(s.storeJobHandler)))
	mux.HandleFunc("/api/v1/system/update", onlyGET(s.requireAuth(s.updateStatusHandler)))
	mux.HandleFunc("/api/v1/system/update/check", methodOnly(http.MethodPost, s.requireAuth(s.updateCheckHandler)))
	mux.HandleFunc("/api/v1/system/update/apply", methodOnly(http.MethodPost, s.requireAuth(s.updateApplyHandler)))
	mux.HandleFunc("/api/v1/system/remote", onlyGET(s.requireAuth(s.remoteStatusHandler)))
	mux.HandleFunc("/api/v1/system/remote/toggle", methodOnly(http.MethodPost, s.requireAuth(s.remoteToggleHandler)))
	mux.HandleFunc("/api/v1/settings/allowed-hosts", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			s.requireAuth(s.allowedHostsGetHandler)(w, r)
		} else if r.Method == http.MethodPut {
			s.requireAuth(s.allowedHostsPutHandler)(w, r)
		} else {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET/PUT")
		}
	})
	mux.HandleFunc("/api/v1/system/logs", onlyGET(s.requireAuth(s.logsHandler)))
	mux.HandleFunc("/api/v1/system/backup", onlyGET(s.requireAuth(s.backupExportHandler)))
	mux.HandleFunc("/api/v1/system/backup/restore", methodOnly(http.MethodPost, s.requireAuth(s.backupRestoreHandler)))
	mux.HandleFunc("/api/v1/network/status", onlyGET(s.requireAuth(s.netdStatusHandler)))
	mux.HandleFunc("/api/v1/desktop/intent", s.desktopIntentHandler)
	// OpenAPI：真实 JSON 规格；文档 UI 路径显式 404 JSON，
	// 绝不回落 SPA HTML（见 openapi.go）。
	mux.HandleFunc("/openapi.json", onlyGET(openAPIHandler))
	mux.HandleFunc("/api/v1/openapi.json", onlyGET(openAPIHandler))
	for _, p := range []string{
		"/docs", "/docs/", "/swagger", "/swagger/",
		"/swagger-ui", "/swagger-ui/", "/swagger.json",
		"/redoc", "/redoc/", "/api/docs", "/api/docs/",
		"/api/openapi.json", "/api/swagger", "/api/swagger/",
	} {
		mux.HandleFunc(p, noDocsUIHandler)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "接口不存在")
	})
	mux.Handle("/", staticHandler())
	return hostOriginCheck(mux)
}

// hostOriginCheck 防 DNS rebinding + CSRF：Host 必须在白名单
// （127.0.0.1/localhost/::1，MOYEOS_ALLOWED_HOSTS 可追加逗号分隔主机名），
// Origin 若存在其 host 也必须在白名单。恶意域名解析到 127.0.0.1 时
// Host 为恶意域名，直接 403（setup 同样受此保护，不只靠 RemoteAddr）。
func allowedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" || host == "moyeos.local" || host == "moyeos" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return true
	}
	for _, extra := range strings.Split(os.Getenv("MOYEOS_ALLOWED_HOSTS"), ",") {
		if strings.TrimSpace(extra) != "" && strings.EqualFold(host, strings.TrimSpace(extra)) {
			return true
		}
	}
	for _, extra := range persistedAllowedHosts() {
		if strings.EqualFold(host, extra) {
			return true
		}
	}
	return false
}

func hostOriginCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRequest(r) {
			if !isPrivateRequest(r) {
				writeError(w, http.StatusForbidden, "wan_blocked", "管理界面仅限局域网访问")
				return
			}
			if !lanWebEnabled() {
				writeError(w, http.StatusForbidden, "lan_web_disabled", "局域网 Web 访问已关闭")
				return
			}
		}
		if !allowedHost(r.Host) {
			writeError(w, http.StatusForbidden, "host_not_allowed", "Host 不在白名单（防 DNS rebinding）")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !allowedHost(u.Host) {
				writeError(w, http.StatusForbidden, "cross_origin", "跨源请求被拒绝")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// validateListenAddr 默认只允许回环监听；绑非回环必须显式
// MOYEOS_ALLOW_REMOTE=1（审计：MOYEOS_ADDR 可被误设为 0.0.0.0
// 把管理面暴露到 LAN/WAN）。
func validateListenAddr(addr string) error {
	if os.Getenv("MOYEOS_ALLOW_REMOTE") == "1" {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid MOYEOS_ADDR %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsUnspecified() {
		return nil // LAN Web 默认开；WAN 由来源校验+nftables 拦截
	}
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("MOYEOS_ADDR %q is not loopback; set MOYEOS_ALLOW_REMOTE=1 to expose the panel beyond this machine", addr)
	}
	return nil
}

func main() {
	addr := os.Getenv("MOYEOS_ADDR")
	if addr == "" {
		addr = "0.0.0.0:8090"
	}
	adminPath := os.Getenv("MOYEOS_ADMIN_FILE")
	if adminPath == "" {
		adminPath = "/var/lib/moyeos/admin.json"
	}
	if err := validateListenAddr(addr); err != nil {
		log.Fatalf("%v", err)
	}
	s := &server{auth: newAuthStore(adminPath), netd: newNetdClient()}
	initLocalToken()
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.newMux(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      31 * time.Minute, // apt upgrade / network apply 可达数分钟（仅回环）
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("%s Center v%s listening on %s (auth required, setup_required=%v)",
		appName, appVersion, addr, s.auth.setupRequired())
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("listen %s: %v", addr, err)
	}
}
