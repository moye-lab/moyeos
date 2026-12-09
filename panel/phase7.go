package main

// Phase 7 系统管理 API：系统更新、备份/恢复、日志。
// 全部 requireAuth（见 main.go 路由），特权动作经 netd 白名单 IPC，
// panel 本身不执行任何系统命令。

import (
	"encoding/json"
	"fmt"
	"net/http"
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
	var res ipc.RestoreBackupResult
	if err := s.netd.call(ipc.MethodRestoreBackup, backup, &res); err != nil {
		writeError(w, http.StatusBadRequest, "restore_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
