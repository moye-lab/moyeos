// moyeos-netd — MoyeOS 网络核心守护进程（Phase 2/3）。
//
// 独立于 XFCE/浏览器/panel 生命周期，以 root 运行，通过 Unix socket
// 提供白名单 IPC。Phase 3 起真实下发网络配置（systemd-networkd +
// dnsmasq + nftables，校验/备份/健康检查/自动回滚），并负责应用
// 安装/卸载生命周期。禁止任意命令执行接口。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"moyeos/internal/apps"
	"moyeos/internal/ipc"
)

const version = "1.0.2"

type server struct {
	store        *configStore
	applier      *applier
	apps         *apps.Manager
	setupMarker  string
	autologinCfg string
	startedAt    time.Time
	// 以下为可注入钩子（测试用），默认执行真实系统动作。
	setPassword func(username, password string) error
	addToGroup  func(username, group string) error
	removeFile  func(path string) error
	// Phase 7
	runCmd             cmdRunner
	rebootRequiredPath string
	applyMu            sync.Mutex    // apply/rollback/restore 串行化，防并发写生成文件
	pendingPath        string        // 180 秒确认窗口状态文件（空=状态目录默认）
	confirmWindow      time.Duration // 0=180s；仅测试注入短窗口，IPC 不能改
	pendingTimer       *time.Timer
	updateMu           sync.Mutex // apt check/apply 互斥 + 缓存保护
	updateCache        *ipc.UpdateStatus
}

func newServer() *server {
	configPath := envOr("MOYEOS_NETD_CONFIG", "/etc/moyeos/netd.json")
	backupDir := envOr("MOYEOS_NETD_BACKUP_DIR", "/var/lib/moyeos-netd/backups")
	stateDir := envOr("MOYEOS_NETD_STATE_DIR", "/var/lib/moyeos-netd")
	prefix := os.Getenv("MOYEOS_NETD_PREFIX")
	healthWait := 15 * time.Second
	if v := os.Getenv("MOYEOS_HEALTH_TIMEOUT_SEC"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			healthWait = time.Duration(n) * time.Second
		}
	}
	return &server{
		store: newConfigStore(configPath, backupDir),
		applier: &applier{
			prefix: prefix, backupDir: backupDir, run: realRunner,
			healthWait: healthWait, now: time.Now,
		},
		apps:         apps.NewManager(prefix),
		setupMarker:  filepath.Join(stateDir, "setup-done"),
		pendingPath:  filepath.Join(stateDir, "pending-apply.json"),
		autologinCfg: envOr("MOYEOS_AUTOLOGIN_CFG", "/etc/lightdm/lightdm.conf.d/50-moyeos-autologin.conf"),
		startedAt:    time.Now(),
		setPassword:  realSetPassword,
		addToGroup:   realAddToGroup,
		removeFile:   os.Remove,
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// realSetPassword 用固定 argv 调用 chpasswd，密码经 stdin 传入，无 shell。
func realSetPassword(username, password string) error {
	cmd := exec.Command("/usr/sbin/chpasswd")
	cmd.Stdin = strings.NewReader(username + ":" + password + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("chpasswd: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func realAddToGroup(username, group string) error {
	cmd := exec.Command("/usr/sbin/usermod", "-aG", group, username)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("usermod: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *server) setupDone() bool {
	_, err := os.Stat(s.setupMarker)
	return err == nil
}

func errResp(code, msg string) ipc.Response {
	return ipc.Response{OK: false, Error: &ipc.Error{Code: code, Message: msg}}
}

func okResp(result any) ipc.Response {
	raw, err := json.Marshal(result)
	if err != nil {
		return errResp("internal", err.Error())
	}
	return ipc.Response{OK: true, Result: raw}
}

// applyInProgress 用 TryLock 探 applyMu：拿到说明没人在跑（立刻还），
// 拿不到说明 apply/rollback 正在进行。不阻塞状态查询。
func (s *server) applyInProgress() bool {
	if s.applyMu.TryLock() {
		s.applyMu.Unlock()
		return false
	}
	return true
}

// handle 分发白名单方法；未知方法一律拒绝。
func (s *server) handle(req ipc.Request) ipc.Response {
	if !ipc.Allowlist[req.Method] {
		return errResp("method_not_allowed", fmt.Sprintf("method %q not in allowlist", req.Method))
	}
	switch req.Method {
	case ipc.MethodPing:
		return okResp(map[string]any{"pong": true, "version": version})
	case ipc.MethodGetStatus:
		cfg, err := s.store.load()
		if err != nil {
			return errResp("config_load_failed", err.Error())
		}
		ns := computeNetworkState(cfg, s.applier.prefix)
		var pending *ipc.PendingApplyInfo
		if p, perr := s.loadPending(); perr == nil && p != nil {
			pending = pendingInfo(p)
		}
		return okResp(ipc.Status{
			Version:            version,
			SetupDone:          s.setupDone(),
			AccountSetupDone:   s.setupDone(),
			NetworkInitialized: ns.Initialized,
			Network:            ns,
			ConfigVersion:      cfg.Version,
			UptimeSeconds:      int64(time.Since(s.startedAt).Seconds()),
			PendingApply:       pending,
			ApplyInProgress:    s.applyInProgress(),
		})
	case ipc.MethodGetInterfaces:
		return okResp(map[string]any{"interfaces": s.interfaces()})
	case ipc.MethodGetConfig:
		cfg, err := s.store.load()
		if err != nil {
			return errResp("config_load_failed", err.Error())
		}
		return okResp(cfg)
	case ipc.MethodValidateConfig:
		var cfg ipc.Config
		if err := json.Unmarshal(req.Params, &cfg); err != nil {
			return errResp("invalid_params", err.Error())
		}
		if err := validateConfig(cfg); err != nil {
			return errResp("validation_failed", err.Error())
		}
		return okResp(map[string]any{"valid": true})
	case ipc.MethodApplyConfig:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		if err := s.pendingGuard(); err != nil {
			return errResp("pending_confirmation", err.Error())
		}
		var cfg ipc.Config
		if err := json.Unmarshal(req.Params, &cfg); err != nil {
			return errResp("invalid_params", err.Error())
		}
		res, err := s.applier.applyNetwork(cfg)
		if err != nil {
			// 应用失败已自动回滚；新配置不落盘。
			return errResp("apply_failed", err.Error())
		}
		backupPath, verified, err := s.store.persistVerified(cfg)
		if err != nil {
			// 网络已应用但配置未可靠落盘：如实报告，重启后会
			// 回到旧保存配置，不得宣称保存/初始化完成。
			return errResp("persist_failed_after_apply",
				"network applied but config save/verify failed (will not survive reboot): "+err.Error())
		}
		res.ConfigPersisted = true
		res.PersistVerified = verified
		if backupPath != "" {
			res.BackupPath = backupPath
		}
		// 以落盘配置复核初始化状态（不信任请求参数）。
		res.Network = s.networkState()
		res.NetworkInitialized = res.Network.Initialized
		res.Note = applyNote(res.Network)
		return okResp(res)
	case ipc.MethodRollbackConfig:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		if err := s.pendingGuard(); err != nil {
			return errResp("pending_confirmation", err.Error())
		}
		cfg, backupPath, err := s.store.loadLatestBackup()
		if err != nil {
			return errResp("rollback_failed", err.Error())
		}
		res, err := s.applier.applyNetwork(cfg)
		if err != nil {
			return errResp("rollback_failed", err.Error())
		}
		_, verified, err := s.store.persistVerified(cfg)
		if err != nil {
			return errResp("persist_failed_after_apply",
				"rollback applied but config save/verify failed (will not survive reboot): "+err.Error())
		}
		res.ConfigPersisted = true
		res.PersistVerified = verified
		res.BackupPath = backupPath
		res.Network = s.networkState()
		res.NetworkInitialized = res.Network.Initialized
		res.Note = "rolled back to backup config and re-applied to network; " +
			applyNote(res.Network)
		return okResp(res)
	case ipc.MethodListApps:
		list, err := s.apps.List()
		if err != nil {
			return errResp("list_apps_failed", err.Error())
		}
		return okResp(map[string]any{"apps": list})
	case ipc.MethodInstallApp:
		var p ipc.InstallAppParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		entry, err := s.apps.Install(p.BundleID)
		if err != nil {
			return errResp("install_app_failed", err.Error())
		}
		return okResp(entry)
	case ipc.MethodUninstallApp:
		var p ipc.UninstallAppParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		if err := s.apps.Uninstall(p.ID, p.Purge); err != nil {
			return errResp("uninstall_app_failed", err.Error())
		}
		return okResp(map[string]any{"uninstalled": p.ID})
	case ipc.MethodStoreCatalog:
		var p ipc.StoreCatalogParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return errResp("invalid_params", err.Error())
			}
		}
		return okResp(s.storeCatalog(p.Entries))
	case ipc.MethodStoreInstall, ipc.MethodStoreUninstall, ipc.MethodStoreUpgrade:
		var p ipc.StoreParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		op := map[string]string{ipc.MethodStoreInstall: "install",
			ipc.MethodStoreUninstall: "uninstall", ipc.MethodStoreUpgrade: "upgrade"}[req.Method]
		res, err := s.storeOp(op, p.ID, p.Entry)
		if err != nil {
			return errResp("store_op_failed", err.Error())
		}
		return okResp(res)
	case ipc.MethodGetDevices:
		return okResp(map[string]any{"devices": s.devices()})
	case ipc.MethodGetFirewall:
		out, err := s.applier.run("nft", "list", "table", "inet", "moyeos")
		if err != nil {
			return okResp(map[string]any{"rules": "", "error": out})
		}
		return okResp(map[string]any{"rules": out})
	case ipc.MethodDiagnose:
		var p ipc.DiagnoseParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.diagnose(p)
	case ipc.MethodServiceControl:
		var p ipc.ServiceControlParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.serviceControl(p)
	case ipc.MethodWGList:
		return s.wgList()
	case ipc.MethodWGCreate:
		var p ipc.WGCreateParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.wgCreate(p)
	case ipc.MethodWGControl:
		var p ipc.WGControlParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.wgControl(p)
	case ipc.MethodWGDelete:
		return s.wgDelete(req.Params)
	case ipc.MethodUpdateStatus:
		return s.updateStatus()
	case ipc.MethodUpdateCheck:
		return s.updateCheck()
	case ipc.MethodUpdateApply:
		return s.updateApply()
	case ipc.MethodGetLogs:
		var p ipc.GetLogsParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.getLogs(p)
	case ipc.MethodExportBackup:
		return s.exportBackup()
	case ipc.MethodRestoreBackup:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		if err := s.pendingGuard(); err != nil {
			return errResp("pending_confirmation", err.Error())
		}
		return s.restoreBackup(req.Params)
	case ipc.MethodPrepareDowngrade:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		if err := s.pendingGuard(); err != nil {
			return errResp("pending_confirmation", err.Error())
		}
		var p ipc.PrepareDowngradeParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return errResp("invalid_params", err.Error())
			}
		}
		return s.prepareDowngrade(p)
	case ipc.MethodPreflightConfig:
		var p ipc.PreflightParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return okResp(s.preflight(p.Config))
	case ipc.MethodApplyGuarded:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		var p ipc.GuardedApplyParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.applyGuarded(p)
	case ipc.MethodConfirmApply:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		var p ipc.ConfirmApplyParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.confirmApply(p.ID)
	case ipc.MethodRollbackPending:
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		var p ipc.ConfirmApplyParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp("invalid_params", err.Error())
		}
		return s.rollbackPending(p.ID)
	case ipc.MethodCompleteSetup:
		return s.completeSetup(req.Params)
	}
	return errResp("method_not_allowed", "unreachable")
}

// completeSetup 首次初始化（仅一次）：设置 moye 系统密码、加入 docker 组、
// 关闭桌面自动登录。重复调用拒绝。
func (s *server) completeSetup(params json.RawMessage) ipc.Response {
	if s.setupDone() {
		return errResp("already_setup", "setup already completed")
	}
	var p ipc.CompleteSetupParams
	if err := json.Unmarshal(params, &p); err != nil {
		return errResp("invalid_params", err.Error())
	}
	if len(p.Password) < 8 || strings.ContainsAny(p.Password, "\n\r:") {
		return errResp("invalid_password", "password must be >= 8 chars, no newline/colon")
	}
	if err := s.setPassword("moye", p.Password); err != nil {
		return errResp("set_password_failed", err.Error())
	}
	_ = s.addToGroup("moye", "docker") // docker 组不存在时不阻断初始化
	_ = s.addToGroup("moye", "moyeos") // 本地桌面应用经 netd 白名单 IPC 管理服务/隧道
	removed := s.removeFile(s.autologinCfg) == nil
	if err := os.MkdirAll(filepath.Dir(s.setupMarker), 0o700); err != nil {
		return errResp("internal", err.Error())
	}
	if err := os.WriteFile(s.setupMarker, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return errResp("internal", err.Error())
	}
	return okResp(ipc.CompleteSetupResult{SystemPasswordSet: true, AutologinRemoved: removed})
}

func (s *server) interfaces() []ipc.InterfaceState {
	cfg, _ := s.store.load()
	roles := map[string]ipc.Role{}
	for _, ic := range cfg.Interfaces {
		roles[ic.Name] = ic.Role
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return []ipc.InterfaceState{}
	}
	out := make([]ipc.InterfaceState, 0, len(ifaces))
	for _, iface := range ifaces {
		st := ipc.InterfaceState{
			Name: iface.Name,
			Up:   iface.Flags&net.FlagUp != 0,
			MAC:  iface.HardwareAddr.String(),
			IPs:  []string{},
			Role: ipc.RoleUnused,
		}
		if r, ok := roles[iface.Name]; ok {
			st.Role = r
		}
		st.Owner = ipc.InterfaceOwner(st.Name, st.Role)
		if effectiveMode(cfg) == ipc.ModeBypass && cfg.Bypass != nil && cfg.Bypass.Interface == st.Name {
			st.Owner = ipc.OwnerNetworkd
		}
		if addrs, err := iface.Addrs(); err == nil {
			for _, a := range addrs {
				st.IPs = append(st.IPs, a.String())
			}
		}
		sort.Strings(st.IPs)
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func serveConn(s *server, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(180 * time.Second))
	// 单请求上限 1MiB（备份恢复最大），防无界行耗尽内存。
	reader := bufio.NewReaderSize(conn, 64*1024)
	enc := json.NewEncoder(conn)
	for {
		line, err := readLineCapped(reader, 1<<20)
		if len(line) > 0 {
			var req ipc.Request
			var resp ipc.Response
			if jerr := json.Unmarshal(line, &req); jerr != nil {
				resp = errResp("invalid_request", jerr.Error())
			} else {
				if ipc.LongRunningMethods[req.Method] {
					// 连接 deadline 跟 Panel 同口径放宽（再加余量）：
					// 否则执行成功、响应却写不出去（网络变更 Part B
					// 实证 EOF；商店 docker pull 超 180 秒同理实证，
					// 容器已起任务却误报失败）。Panel 商店超时 25
					// 分钟，这里给 30 分钟。
					_ = conn.SetDeadline(time.Now().Add(1800 * time.Second))
				}
				resp = s.handle(req)
			}
			if enc.Encode(resp) != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// setupSocketPerms 设置 netd.sock 权限：属组 moyeos、0660，
// 只有 moyeos 组（panel、桌面用户）可调用白名单 IPC。
// 组不存在或 chown 失败时收紧为 0600（fail closed），绝不
// 留下 0660 root:root 或更宽权限；返回错误供日志告警。
func setupSocketPerms(socketPath, group string) error {
	grp, err := user.LookupGroup(group)
	if err != nil {
		_ = os.Chmod(socketPath, 0o600)
		return fmt.Errorf("lookup group %s: %w (socket tightened to 0600)", group, err)
	}
	gid, err := strconv.Atoi(grp.Gid)
	if err != nil {
		_ = os.Chmod(socketPath, 0o600)
		return fmt.Errorf("parse gid of %s: %w (socket tightened to 0600)", group, err)
	}
	if err := os.Chown(socketPath, 0, gid); err != nil {
		_ = os.Chmod(socketPath, 0o600)
		return fmt.Errorf("chown socket to %s: %w (socket tightened to 0600)", group, err)
	}
	return os.Chmod(socketPath, 0o660)
}

func main() {
	socketPath := envOr("MOYEOS_NETD_SOCKET", ipc.DefaultSocketPath)
	// /run/moyeos 为 RuntimeDirectoryMode=0750 root:moyeos；
	// 此处 MkdirAll+Chmod 与 unit 对齐（无 systemd 时同样收紧）。
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o750); err != nil {
		log.Fatalf("mkdir socket dir: %v", err)
	}
	if filepath.Base(filepath.Dir(socketPath)) == "moyeos" {
		_ = os.Chmod(filepath.Dir(socketPath), 0o750)
	}
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		log.Fatalf("listen %s: %v", socketPath, err)
	}
	if err := setupSocketPerms(socketPath, "moyeos"); err != nil {
		log.Printf("warning: %v", err)
	}

	s := newServer()
	// 已安装系统目录权限对齐：镜像 umask 残留的 /etc/moyeos 0770
	// 等在此收紧到权限表（unit ConfigurationDirectoryMode=0750 /
	// StateDirectoryMode=0700），消除 systemd mode differs 警告。
	// 仅当目录名确为 moyeos/moyeos-netd 时 chmod，防误改自定义路径。
	if filepath.Base(filepath.Dir(s.store.configPath)) == "moyeos" {
		_ = os.Chmod(filepath.Dir(s.store.configPath), 0o750)
	}
	if filepath.Base(filepath.Dir(s.setupMarker)) == "moyeos-netd" {
		_ = os.Chmod(filepath.Dir(s.setupMarker), 0o700)
	}
	log.Printf("moyeos-netd %s listening on %s", version, socketPath)
	// 开机恢复：按已保存配置重新下发网络（桌面/panel 未启动也不影响转发）。
	go func() {
		// 08 §1：确认窗口先裁定——已到期/应用中途死掉就恢复旧配置，
		// 绝不先把未确认的新配置再下发一遍。
		if s.recoverPending() {
			return
		}
		cfg, err := s.store.load()
		if err != nil {
			log.Printf("boot recovery: load config: %v", err)
			return
		}
		if err := s.applier.bootRecover(cfg); err != nil {
			log.Printf("boot recovery: %v", err)
		} else if effectiveMode(cfg) != "" {
			log.Printf("boot recovery: network config re-applied")
		}
	}()
	// DOCKER-USER 周期对账：开机 Docker 晚于 netd 建桥，bootRecover
	// 时无链可写（阶段 3 Part B 实证，见 docker.go）。独立于上面
	// 的恢复分支——pending 回滚后同样要对账当前配置。
	go s.dockerReconcileLoop()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		_ = ln.Close()
		_ = os.Remove(socketPath)
		os.Exit(0)
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			return
		}
		go serveConn(s, conn)
	}
}

// readLineCapped 读取一行，超过上限即报错（丢弃该连接）。
func readLineCapped(r *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > max {
			return nil, fmt.Errorf("request too large (>%d bytes)", max)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}
