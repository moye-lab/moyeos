package main

// 180 秒确认窗口（docs/1.0.2/08 §1，绑定性）。本机健康检查不等于
// 远程可达：唯一能证明远程可达的，是用户经新地址重新连进来确认。
//
// 状态机：保存完整旧配置落盘（applying）→ 应用新配置+落盘 →
// awaiting_confirm + netd 内独立倒计时 → confirm 落定 / 超时强制
// 恢复旧配置。Panel 重启、浏览器断开不在链路里；netd 重启时读
// 持久化状态：未到期按剩余时间续跑（不重新给满），已到期或停在
// applying 立即回滚，且在 bootRecover 之前裁定。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"moyeos/internal/ipc"
)

const defaultConfirmWindow = 180 * time.Second

type pendingApply struct {
	ID          string     `json:"id"`
	Phase       string     `json:"phase"` // applying | awaiting_confirm
	OldConfig   ipc.Config `json:"old_config"`
	NewConfig   ipc.Config `json:"new_config"`
	SnapshotDir string     `json:"snapshot_dir,omitempty"`
	CreatedUnix int64      `json:"created_unix"`
	DeadlineMs  int64      `json:"deadline_unix_ms"` // 毫秒：秒粒度会让边界/短窗口裁定失真
	LastError   string     `json:"last_error,omitempty"`
}

func (p *pendingApply) deadline() time.Time { return time.UnixMilli(p.DeadlineMs) }

func (s *server) confirmWindowDuration() time.Duration {
	if s.confirmWindow > 0 {
		return s.confirmWindow
	}
	return defaultConfirmWindow
}

func (s *server) pendingFile() string {
	if s.pendingPath != "" {
		return s.pendingPath
	}
	// 与 backups 同级的状态目录（/var/lib/moyeos-netd/）。
	return filepath.Join(filepath.Dir(s.store.backupDir), "pending-apply.json")
}

func (s *server) savePending(p *pendingApply) error {
	if err := os.MkdirAll(filepath.Dir(s.pendingFile()), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.pendingFile() + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.pendingFile())
}

func (s *server) loadPending() (*pendingApply, error) {
	data, err := os.ReadFile(s.pendingFile())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p pendingApply
	if err := json.Unmarshal(data, &p); err != nil {
		// 状态文件损坏不能当"没有待确认"——那会把保护悄悄关掉。
		return nil, fmt.Errorf("pending apply state corrupt (not ignoring it): %w", err)
	}
	return &p, nil
}

func (s *server) clearPending() {
	if s.pendingTimer != nil {
		s.pendingTimer.Stop()
		s.pendingTimer = nil
	}
	_ = os.Remove(s.pendingFile())
}

// pendingGuard 拦待确认期间的其他网络变更，防两份配置互相踩。
func (s *server) pendingGuard() error {
	p, err := s.loadPending()
	if err != nil {
		return err
	}
	if p != nil {
		return fmt.Errorf("a guarded apply is awaiting confirmation until %s (confirm it or let it roll back first)",
			p.deadline().Format(time.RFC3339))
	}
	return nil
}

func pendingInfo(p *pendingApply) *ipc.PendingApplyInfo {
	remain := (p.DeadlineMs - time.Now().UnixMilli()) / 1000
	if remain < 0 {
		remain = 0
	}
	return &ipc.PendingApplyInfo{
		ID: p.ID, Phase: p.Phase, DeadlineUnix: p.DeadlineMs / 1000,
		SecondsRemaining: remain,
		OldMode:          effectiveMode(p.OldConfig), NewMode: effectiveMode(p.NewConfig),
		OldManagementIP: managementIP(p.OldConfig), NewManagementIP: managementIP(p.NewConfig),
		LastError: p.LastError,
	}
}

// schedulePendingTimer 在截止时回滚。定时器只活在 netd 进程里，
// 但截止时间在磁盘上：netd 重启后 recoverPending 按剩余时间重排。
func (s *server) schedulePendingTimer(p *pendingApply) {
	if s.pendingTimer != nil {
		s.pendingTimer.Stop()
	}
	delay := time.Until(p.deadline())
	if delay < 0 {
		delay = 0
	}
	s.pendingTimer = time.AfterFunc(delay, func() {
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		cur, err := s.loadPending()
		if err != nil || cur == nil || cur.ID != p.ID {
			return // 已确认/已被处理
		}
		if time.Now().Before(cur.deadline()) {
			s.schedulePendingTimer(cur) // 时钟跳动等：按磁盘截止重排
			return
		}
		log.Printf("confirm window expired for apply %s; restoring previous network config", cur.ID)
		s.rollbackPendingLocked(cur)
	})
}

// rollbackPendingLocked 强制恢复旧配置（调用方持 applyMu）。
// 失败不丢状态：记 LastError 并排重试，绝不假装恢复了。
func (s *server) rollbackPendingLocked(p *pendingApply) bool {
	if _, err := s.applier.applyNetworkOpts(p.OldConfig, applyOptions{force: true}); err != nil {
		p.LastError = "rollback apply: " + err.Error()
		_ = s.savePending(p)
		s.schedulePendingRetry(p)
		log.Printf("pending rollback failed, will retry: %v", err)
		return false
	}
	if _, _, err := s.store.persistVerified(p.OldConfig); err != nil {
		p.LastError = "rollback persist: " + err.Error()
		_ = s.savePending(p)
		s.schedulePendingRetry(p)
		return false
	}
	s.clearPending()
	log.Printf("previous network config restored (management IP %q)", managementIP(p.OldConfig))
	return true
}

func (s *server) schedulePendingRetry(p *pendingApply) {
	if s.pendingTimer != nil {
		s.pendingTimer.Stop()
	}
	retry := 30 * time.Second
	if w := s.confirmWindowDuration(); w < retry {
		retry = w // 测试短窗口时重试也短
	}
	p.DeadlineMs = time.Now().Add(retry).UnixMilli()
	_ = s.savePending(p)
	s.schedulePendingTimer(p)
}

// applyGuarded 执行远程应用+确认窗口（调用方持 applyMu）。
func (s *server) applyGuarded(params ipc.GuardedApplyParams) ipc.Response {
	if err := s.pendingGuard(); err != nil {
		return errResp("pending_confirmation", err.Error())
	}
	if !params.SecondConfirmation {
		return errResp("second_confirmation_required",
			"guarded apply requires explicit second confirmation (UI must show old/new management IP and the 180s rollback)")
	}
	cfg := params.Config
	if err := validateConfig(cfg); err != nil {
		return errResp("validation_failed", err.Error())
	}
	old, err := s.store.load()
	if err != nil {
		return errResp("config_load_failed", "cannot guard an apply without a readable previous config: "+err.Error())
	}
	idBytes := make([]byte, 8)
	_, _ = rand.Read(idBytes)
	now := time.Now()
	p := &pendingApply{
		ID: hex.EncodeToString(idBytes), Phase: "applying",
		OldConfig: old, NewConfig: cfg, CreatedUnix: now.Unix(),
		DeadlineMs: now.Add(s.confirmWindowDuration()).UnixMilli(),
	}
	// 先落盘保护状态再动网络：应用中途 netd 死掉，重启也知道要回滚。
	if err := s.savePending(p); err != nil {
		return errResp("pending_state_failed", err.Error())
	}
	res, err := s.applier.applyNetwork(cfg)
	if err != nil {
		s.clearPending() // 管线已回滚到快照，保护状态使命完成
		return errResp("apply_failed", err.Error())
	}
	p.SnapshotDir = res.BackupPath
	backupPath, verified, perr := s.store.persistVerified(cfg)
	p.Phase = "awaiting_confirm"
	p.DeadlineMs = time.Now().Add(s.confirmWindowDuration()).UnixMilli()
	if perr != nil {
		// 网络已变、配置没落盘：保护照样生效，超时恢复旧的。
		p.LastError = "persist after apply: " + perr.Error()
		_ = s.savePending(p)
		s.schedulePendingTimer(p)
		return errResp("persist_failed_after_apply",
			"network applied but config save failed; 180s rollback protection is active: "+perr.Error())
	}
	if err := s.savePending(p); err != nil {
		return errResp("pending_state_failed", err.Error())
	}
	s.schedulePendingTimer(p)
	res.ConfigPersisted = true
	res.PersistVerified = verified
	if backupPath != "" {
		res.BackupPath = backupPath
	}
	res.Network = s.networkState()
	res.NetworkInitialized = res.Network.Initialized
	res.Pending = pendingInfo(p)
	res.Note = fmt.Sprintf("applied under %ds confirmation window: reconnect via %q and confirm, or the previous config (management IP %q) is restored automatically",
		int(s.confirmWindowDuration().Seconds()), managementIP(cfg), managementIP(old))
	return okResp(res)
}

func (s *server) confirmApply(id string) ipc.Response {
	p, err := s.loadPending()
	if err != nil {
		return errResp("pending_state_failed", err.Error())
	}
	if p == nil {
		return errResp("no_pending_apply", "no guarded apply is awaiting confirmation")
	}
	if id != p.ID {
		return errResp("pending_id_mismatch", "confirmation id does not match the pending apply")
	}
	if !time.Now().Before(p.deadline()) {
		s.rollbackPendingLocked(p)
		return errResp("confirm_window_expired", "confirmation arrived after the deadline; previous config restored")
	}
	s.clearPending()
	return okResp(map[string]any{"confirmed": true, "id": id,
		"management_ip": managementIP(p.NewConfig)})
}

func (s *server) rollbackPending(id string) ipc.Response {
	p, err := s.loadPending()
	if err != nil {
		return errResp("pending_state_failed", err.Error())
	}
	if p == nil {
		return errResp("no_pending_apply", "no guarded apply is awaiting confirmation")
	}
	if id != p.ID {
		return errResp("pending_id_mismatch", "rollback id does not match the pending apply")
	}
	if !s.rollbackPendingLocked(p) {
		return errResp("rollback_failed", "rollback failed and will be retried: "+p.LastError)
	}
	return okResp(map[string]any{"rolled_back": true,
		"management_ip": managementIP(p.OldConfig)})
}

// recoverPending 在 netd 启动时裁定持久化状态（bootRecover 之前）。
// 返回 true 表示已处理回滚（含失败待重试），调用方不得再下发
// 未确认的新配置；未到期则按剩余时间续排定时器并返回 false。
func (s *server) recoverPending() bool {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	p, err := s.loadPending()
	if err != nil {
		log.Printf("pending apply state: %v", err)
		return true // 状态读不懂时不下发任何东西，等人处理
	}
	if p == nil {
		return false
	}
	if p.Phase == "applying" || !time.Now().Before(p.deadline()) {
		log.Printf("netd restart: pending apply %s was %s/expired; restoring previous config", p.ID, p.Phase)
		s.rollbackPendingLocked(p)
		return true
	}
	log.Printf("netd restart: confirm window for apply %s resumes with %ds left",
		p.ID, (p.DeadlineMs-time.Now().UnixMilli())/1000)
	s.schedulePendingTimer(p)
	return false
}
