// MoyeOS Panel v0.1 — 个人版只读管理面板。
//
// 单二进制：同时提供只读 API 并内嵌 Vue 前端静态文件。
// v0.1 无鉴权，只允许在可信局域网内使用，禁止暴露到公网。
// 后续加入任何写操作之前，必须先加鉴权。
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

const (
	appName    = "MoyeOS"
	appVersion = "0.1.0"
)

//go:embed frontend/dist
var frontendFS embed.FS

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

// onlyGET 限制接口为只读；非 GET 一律返回统一错误结构。
func onlyGET(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "该接口只支持 GET")
			return
		}
		next(w, r)
	}
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"name":    appName,
		"version": appVersion,
		"time":    time.Now().Format(time.RFC3339),
	})
}

func systemInfoHandler(w http.ResponseWriter, r *http.Request) {
	info, err := collectSystemInfo()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "system_info_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func resourcesHandler(w http.ResponseWriter, r *http.Request) {
	res, err := collectResources()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "resources_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func interfacesHandler(w http.ResponseWriter, r *http.Request) {
	ifaces, err := collectInterfaces()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "interfaces_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": ifaces})
}

// staticHandler 提供内嵌前端；未知非 API 路径回退到 index.html（单页应用）。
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
		// 首页与 SPA 回退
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

func newMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", onlyGET(healthHandler))
	mux.HandleFunc("/api/v1/system/info", onlyGET(systemInfoHandler))
	mux.HandleFunc("/api/v1/system/resources", onlyGET(resourcesHandler))
	mux.HandleFunc("/api/v1/network/interfaces", onlyGET(interfacesHandler))
	// 未知 API 路径也返回统一 JSON 错误，而不是前端页面。
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "接口不存在")
	})
	mux.Handle("/", staticHandler())
	return mux
}

func main() {
	addr := os.Getenv("MOYEOS_ADDR")
	if addr == "" {
		addr = "0.0.0.0:8090"
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           newMux(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("%s Panel v%s listening on %s (read-only, no auth, LAN only)", appName, appVersion, addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("listen %s: %v", addr, err)
	}
}
