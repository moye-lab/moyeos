package main

// Phase 7 netd 白名单方法：系统更新（apt）、日志（journalctl）、
// 备份导出/恢复。全部固定 argv + 超时 + 输出截断，无任意命令接口。
//
// 更新策略：check = apt-get update + apt list --upgradable 解析；
// apply = apt-get upgrade -y（非 dist-upgrade，不自动删包），
// DEBIAN_FRONTEND=noninteractive + --force-confold 保留本地配置。
// apt 升级没有事务回滚（dpkg 层面），失败时如实返回输出尾部，
// 是否重启看 /var/run/reboot-required，不自动重启。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"moyeos/internal/apps"
	"moyeos/internal/ipc"
)

// cmdRunner 执行固定 argv 命令（可注入测试）；env 为追加环境变量。
type cmdRunner func(ctx context.Context, env []string, name string, args ...string) (string, error)

func realCmdRunner(ctx context.Context, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func (s *server) runCmdOrDefault() cmdRunner {
	if s.runCmd != nil {
		return s.runCmd
	}
	return realCmdRunner
}

var aptEnv = []string{"DEBIAN_FRONTEND=noninteractive", "LC_ALL=C"}

func tailString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return "…(truncated)\n" + s[len(s)-max:]
}

func (s *server) rebootRequired() bool {
	path := s.rebootRequiredPath
	if path == "" {
		path = "/var/run/reboot-required"
	}
	_, err := os.Stat(path)
	return err == nil
}

// parseUpgradable 解析 `apt list --upgradable` 输出（LC_ALL=C）：
// pkg/suite candidate arch [upgradable from: current]
func parseUpgradable(out string) []ipc.UpgradablePackage {
	pkgs := []ipc.UpgradablePackage{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Listing") || strings.HasPrefix(line, "WARNING") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || !strings.Contains(fields[0], "/") {
			continue
		}
		name, _, _ := strings.Cut(fields[0], "/")
		p := ipc.UpgradablePackage{Name: name, Candidate: fields[1], Arch: fields[2]}
		if i := strings.Index(line, "[upgradable from: "); i >= 0 {
			rest := line[i+len("[upgradable from: "):]
			p.Current = strings.TrimSuffix(strings.TrimSpace(rest), "]")
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}

func (s *server) aptListUpgradable(ctx context.Context) ([]ipc.UpgradablePackage, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := s.runCmdOrDefault()(ctx, aptEnv, "apt", "list", "--upgradable")
	if err != nil {
		return nil, fmt.Errorf("apt list --upgradable: %v: %s", err, tailString(strings.TrimSpace(out), 2000))
	}
	return parseUpgradable(out), nil
}

func (s *server) updateStatusResult(pkgs []ipc.UpgradablePackage, checkedAt, note string) ipc.UpdateStatus {
	const maxListed = 200
	listed := pkgs
	if len(listed) > maxListed {
		listed = listed[:maxListed]
	}
	if listed == nil {
		listed = []ipc.UpgradablePackage{}
	}
	return ipc.UpdateStatus{
		Version: version, CheckedAt: checkedAt, Upgradable: len(pkgs),
		Packages: listed, RebootRequired: s.rebootRequired(), Note: note,
	}
}

// updateStatus 返回缓存状态；无缓存时只读本地软件源列表统计
// （不联网、不 apt-get update），并注明可能过期。
func (s *server) updateStatus() ipc.Response {
	s.updateMu.Lock()
	cached := s.updateCache
	s.updateMu.Unlock()
	if cached != nil {
		st := *cached
		st.RebootRequired = s.rebootRequired()
		return okResp(st)
	}
	pkgs, err := s.aptListUpgradable(context.Background())
	if err != nil {
		return errResp("update_status_failed", err.Error())
	}
	return okResp(s.updateStatusResult(pkgs, "",
		"尚未联网检查，以下为本地软件源列表统计，可能过期；点“检查更新”刷新。"))
}

func (s *server) updateCheck() ipc.Response {
	if !s.updateMu.TryLock() {
		return errResp("update_in_progress", "已有更新检查/升级在进行")
	}
	defer s.updateMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	out, err := s.runCmdOrDefault()(ctx, aptEnv, "apt-get", "update")
	if err != nil {
		return errResp("update_check_failed",
			fmt.Sprintf("apt-get update: %v: %s", err, tailString(strings.TrimSpace(out), 2000)))
	}
	pkgs, err := s.aptListUpgradable(context.Background())
	if err != nil {
		return errResp("update_check_failed", err.Error())
	}
	st := s.updateStatusResult(pkgs, time.Now().Format(time.RFC3339), "")
	s.updateCache = &st
	return okResp(st)
}

func (s *server) updateApply() ipc.Response {
	if !s.updateMu.TryLock() {
		return errResp("update_in_progress", "已有更新检查/升级在进行")
	}
	defer s.updateMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	out, err := s.runCmdOrDefault()(ctx, aptEnv, "apt-get",
		"-y", "-o", "Dpkg::Options::=--force-confold",
		"-o", "Acquire::Retries=3", "upgrade")
	res := ipc.UpdateApplyResult{
		OK: err == nil, OutputTail: tailString(strings.TrimSpace(out), 8000),
		RebootRequired: s.rebootRequired(), Upgradable: -1,
	}
	if pkgs, lerr := s.aptListUpgradable(context.Background()); lerr == nil {
		res.Upgradable = len(pkgs)
		st := s.updateStatusResult(pkgs, time.Now().Format(time.RFC3339), "")
		s.updateCache = &st
	}
	if err != nil {
		res.OutputTail = tailString(fmt.Sprintf("apt-get upgrade: %v\n%s", err, res.OutputTail), 8000)
	}
	return okResp(res)
}

// ---- 日志 ----

var logUnitAllowlist = map[string]bool{
	"moyeos-panel": true, "moyeos-netd": true, "moyeos-dnsmasq": true,
	"moyeos-nftables": true, "systemd-networkd": true,
	"NetworkManager": true, "docker": true, "ssh": true, "lightdm": true,
}

func validLogUnit(u string) bool {
	u = strings.TrimSuffix(u, ".service")
	return logUnitAllowlist[u] || appUnitRe.MatchString(u)
}

func (s *server) getLogs(p ipc.GetLogsParams) ipc.Response {
	unit := strings.TrimSuffix(p.Unit, ".service")
	if !validLogUnit(unit) {
		return errResp("unit_not_allowed", fmt.Sprintf("unit %q 不在日志白名单", p.Unit))
	}
	lines := p.Lines
	if lines <= 0 {
		lines = 100
	}
	if lines > 500 {
		lines = 500
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := s.runCmdOrDefault()(ctx, []string{"LC_ALL=C"}, "journalctl",
		"-u", unit, "-n", strconv.Itoa(lines), "--no-pager", "-o", "short-iso")
	if err != nil && strings.TrimSpace(out) == "" {
		return errResp("logs_failed", fmt.Sprintf("journalctl %s: %v", unit, err))
	}
	return okResp(ipc.GetLogsResult{
		Unit: unit, Lines: lines, Log: tailString(strings.TrimSpace(out), 64*1024),
	})
}

// ---- 备份导出/恢复 ----

func (s *server) exportBackup() ipc.Response {
	cfg, err := s.store.load()
	if err != nil {
		return errResp("config_load_failed", err.Error())
	}
	list, err := s.apps.List()
	if err != nil {
		return errResp("list_apps_failed", err.Error())
	}
	backupApps := []ipc.BackupApp{}
	for _, e := range list {
		backupApps = append(backupApps, ipc.BackupApp{
			ID: e.Manifest.ID, Name: e.Manifest.Name,
			Version: e.Manifest.Version, Preinstalled: e.Preinstalled,
		})
	}
	return okResp(ipc.Backup{
		Format: "moyeos-backup", FormatVersion: 1,
		ExportedAt:    time.Now().Format(time.RFC3339),
		MoyeOSVersion: version, Config: cfg, Apps: backupApps,
	})
}

func validateBackup(b ipc.Backup) error {
	if b.Format != "moyeos-backup" {
		return fmt.Errorf("format must be moyeos-backup")
	}
	if b.FormatVersion != 1 {
		return fmt.Errorf("unsupported backup format_version %d", b.FormatVersion)
	}
	if len(b.Apps) > 64 {
		return fmt.Errorf("too many apps in backup")
	}
	seen := map[string]bool{}
	for _, a := range b.Apps {
		if !apps.ValidID(a.ID) || seen[a.ID] {
			return fmt.Errorf("invalid or duplicate app id %q", a.ID)
		}
		seen[a.ID] = true
		if strings.ContainsAny(a.Name+a.Version, "\n\r\x00") {
			return fmt.Errorf("app %s: invalid name/version", a.ID)
		}
	}
	return validateConfig(b.Config)
}

// restoreBackup 校验→应用网络配置（失败自动回滚到当前形态）→
// 落盘（旧配置自动备份为 latest，可 rollback_config）→
// 从本机 bundle 重装应用（无 bundle 的如实列入 skipped）。
func (s *server) restoreBackup(params json.RawMessage) ipc.Response {
	var b ipc.Backup
	dec := json.NewDecoder(strings.NewReader(string(params)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return errResp("invalid_backup", err.Error())
	}
	if err := validateBackup(b); err != nil {
		return errResp("invalid_backup", err.Error())
	}
	res, err := s.applier.applyNetwork(b.Config)
	if err != nil {
		return errResp("restore_failed", "应用备份配置失败，已回滚到当前配置: "+err.Error())
	}
	backupPath, verified, err := s.store.persistVerified(b.Config)
	if err != nil {
		return errResp("persist_failed_after_apply",
			"backup config applied but save/verify failed (will not survive reboot): "+err.Error())
	}
	if backupPath != "" {
		res.BackupPath = backupPath
	}
	installed := []string{}
	skipped := []string{}
	for _, a := range b.Apps {
		if a.Preinstalled {
			skipped = append(skipped, a.ID+"（预装，跳过）")
			continue
		}
		if _, err := s.apps.Install(a.ID); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s（%v）", a.ID, err))
			continue
		}
		installed = append(installed, a.ID)
	}
	ns := s.networkState()
	return okResp(ipc.RestoreBackupResult{
		AppliedToNetwork:   res.AppliedToNetwork,
		ConfigPersisted:    true,
		PersistVerified:    verified,
		NetworkInitialized: ns.Initialized,
		Network:            ns,
		BackupPath:         res.BackupPath,
		AppsInstalled:      installed, AppsSkipped: skipped,
		Note: "备份已恢复并回读校验；恢复前配置已备份，可用回滚恢复。备份不含密码/私钥，管理员与系统密码不变。" +
			applyNote(ns),
	})
}
