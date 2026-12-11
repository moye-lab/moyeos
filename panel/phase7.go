package main

// Phase 7 系统管理 API：系统更新、备份/恢复、日志。
// 全部 requireAuth（见 main.go 路由），特权动作经 netd 白名单 IPC，
// panel 本身不执行任何系统命令。

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"moyeos/internal/ipc"
)

func (s *server) updateStatusHandler(w http.ResponseWriter, r *http.Request) {
	var res ipc.UpdateStatus
	if err := s.netd.call(ipc.MethodUpdateStatus, nil, &res); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) updateCheckHandler(w http.ResponseWriter, r *http.Request) {
	var res ipc.UpdateStatus
	// apt-get update 可能较慢，给 4 分钟。
	if err := s.netd.callTimeout(ipc.MethodUpdateCheck, nil, &res, 4*time.Minute); err != nil {
		writeError(w, http.StatusBadGateway, "update_check_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) updateApplyHandler(w http.ResponseWriter, r *http.Request) {
	var res ipc.UpdateApplyResult
	// apt-get upgrade 上限与 netd 侧 25 分钟对齐。
	if err := s.netd.callTimeout(ipc.MethodUpdateApply, nil, &res, 26*time.Minute); err != nil {
		writeError(w, http.StatusBadGateway, "update_apply_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) logsHandler(w http.ResponseWriter, r *http.Request) {
	unit := r.URL.Query().Get("unit")
	if unit == "" {
		unit = "moyeos-netd"
	}
	lines := 100
	if v := r.URL.Query().Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_lines", "lines 必须是正整数")
			return
		}
		lines = n
	}
	var res ipc.GetLogsResult
	if err := s.netd.call(ipc.MethodGetLogs,
		ipc.GetLogsParams{Unit: unit, Lines: lines}, &res); err != nil {
		writeError(w, http.StatusBadRequest, "logs_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// backupExportHandler 下载备份 JSON（netd 配置 + 应用注册表，无密钥）。
func (s *server) backupExportHandler(w http.ResponseWriter, r *http.Request) {
	var backup ipc.Backup
	if err := s.netd.call(ipc.MethodExportBackup, nil, &backup); err != nil {
		writeError(w, http.StatusServiceUnavailable, "netd_unavailable", err.Error())
		return
	}
	data, err := json.MarshalIndent(backup, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export_failed", err.Error())
		return
	}
	filename := fmt.Sprintf("moyeos-backup-%s.json", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(append(data, '\n'))
}

func (s *server) backupRestoreHandler(w http.ResponseWriter, r *http.Request) {
	var backup ipc.Backup
	if !decodeJSONLimit(w, r, &backup, 1<<20) {
		return
	}
	if backup.Format != "moyeos-backup" || backup.FormatVersion != 1 {
		writeError(w, http.StatusBadRequest, "invalid_backup", "不是有效的 MoyeOS 备份文件（format/format_version 不符）")
		return
	}
	// 备份里的网络配置若会改变可达性，远程恢复等于绕过确认窗口
	// （08 §1）：远程只许恢复网络部分不变的备份，其余本机操作。
	if isRemoteRequest(r) {
		old, err := s.currentConfig()
		if err != nil {
			writeNetdError(w, err)
			return
		}
		if mayAffectReachability(old, backup.Config) {
			writeError(w, http.StatusConflict, "guarded_apply_required",
				"这份备份的网络配置与当前不同（模式/地址/网关等），远程恢复可能失联且没有确认窗口保护：请在本机桌面恢复")
			return
		}
	}
	var res ipc.RestoreBackupResult
	if err := s.netd.call(ipc.MethodRestoreBackup, backup, &res); err != nil {
		writeError(w, http.StatusBadRequest, "restore_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- 远程访问开关（SSH/xrdp 默认关闭，用户显式开启） ----

var remoteServices = []string{"ssh", "xrdp"}

func (s *server) remoteStatusHandler(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, unit := range remoteServices {
		var res ipc.ServiceControlResult
		if err := s.netd.call(ipc.MethodServiceControl,
			ipc.ServiceControlParams{Unit: unit, Action: "status"}, &res); err != nil {
			out[unit] = map[string]any{"active": false, "state": "unknown", "error": err.Error()}
		} else {
			out[unit] = map[string]any{"active": res.Active, "state": res.State}
		}
	}
	out["lan_web"] = map[string]any{"enabled": lanWebEnabled(), "ips": lanIPs(), "port": 8090}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) remoteToggleHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Enabled bool   `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Service == "lan_web" {
		if req.Enabled {
			_ = os.Remove(lanWebFile())
		} else if err := os.WriteFile(lanWebFile(), []byte("disabled\n"), 0o600); err != nil {
			writeError(w, http.StatusInternalServerError, "lan_web_toggle_failed", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"service": "lan_web", "enabled": req.Enabled})
		return
	}
	if req.Service != "ssh" && req.Service != "xrdp" {
		writeError(w, http.StatusBadRequest, "invalid_service", "service 必须是 ssh 或 xrdp")
		return
	}
	action := "disable"
	if req.Enabled {
		action = "enable"
	}
	units := []string{req.Service}
	if req.Service == "xrdp" {
		units = []string{"xrdp-sesman", "xrdp"}
		if !req.Enabled {
			units = []string{"xrdp", "xrdp-sesman"}
		}
	}
	var last ipc.ServiceControlResult
	for _, unit := range units {
		if err := s.netd.call(ipc.MethodServiceControl,
			ipc.ServiceControlParams{Unit: unit, Action: action}, &last); err != nil {
			writeError(w, http.StatusBadGateway, "remote_toggle_failed", err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"service": req.Service, "enabled": req.Enabled, "state": last.State})
}

// ---- LAN Web 访问（默认开，可关；WAN 来源一律拒绝） ----

func isPrivateRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func lanWebFile() string {
	if v := os.Getenv("MOYEOS_LAN_WEB_FILE"); v != "" {
		return v
	}
	return "/var/lib/moyeos/lan-web-disabled"
}

func lanWebEnabled() bool {
	_, err := os.Stat(lanWebFile())
	return os.IsNotExist(err)
}

func lanIPs() []string {
	// 只收真实接口的私有 IPv4：docker0 172.17.0.1 不是局域网
	// 管理地址（1.0.1 实测混入列表，02 §8 修；见 lanIPsFrom）。
	ifaces, err := collectInterfaces()
	if err != nil {
		return nil
	}
	return lanIPsFrom(ifaces)
}
