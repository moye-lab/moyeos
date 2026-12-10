package main

// 鉴权与首次初始化（Phase 1 安全基础）。
//
// 设计：
//   - 镜像不带任何公开默认密码：系统账号 moye 密码锁定，root 锁定。
//   - 首次开机桌面自动登录（无 sudo/docker 权限），用户在本地打开
//     MoyeOS Center 完成初始化：设置管理员密码。
//   - 管理员密码以 PBKDF2-HMAC-SHA256（随机盐）存于
//     /var/lib/moyeos/admin.json（0600）。
//   - 初始化同时经 netd 受控 IPC 设置系统账号 moye 的密码
//     （与管理员密码相同）、加入 docker 组、关闭桌面自动登录。
//   - 初始化接口仅在未初始化且请求来自回环地址时可用。
//   - 登录会话：随机令牌 + HttpOnly Cookie；登录失败限速锁定。

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pbkdf2Iterations = 210000
	sessionCookie    = "moyeos_session"
	sessionTTL       = 12 * time.Hour
	maxLoginFailures = 5
	loginLockout     = 5 * time.Minute
	minPasswordLen   = 8
)

type adminRecord struct {
	Username   string `json:"username"`
	Salt       string `json:"salt"` // base64
	Hash       string `json:"hash"` // base64 PBKDF2-HMAC-SHA256
	Iterations int    `json:"iterations"`
	CreatedAt  string `json:"created_at"`
}

// pbkdf2SHA256 是标准 PBKDF2-HMAC-SHA256（仅用标准库实现）。
func pbkdf2SHA256(password, salt []byte, iterations, keyLen int) []byte {
	hLen := sha256.Size
	blocks := (keyLen + hLen - 1) / hLen
	var dk []byte
	for block := 1; block <= blocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], uint32(block))
		mac.Write(buf[:])
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iterations; i++ {
			mac = hmac.New(sha256.New, password)
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func hashPassword(password string) (adminRecord, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return adminRecord{}, err
	}
	hash := pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, 32)
	return adminRecord{
		Username:   "admin",
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Hash:       base64.StdEncoding.EncodeToString(hash),
		Iterations: pbkdf2Iterations,
		CreatedAt:  time.Now().Format(time.RFC3339),
	}, nil
}

func (r adminRecord) verify(password string) bool {
	salt, err1 := base64.StdEncoding.DecodeString(r.Salt)
	want, err2 := base64.StdEncoding.DecodeString(r.Hash)
	if err1 != nil || err2 != nil || r.Iterations <= 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, r.Iterations, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

type authStore struct {
	mu        sync.Mutex
	path      string
	record    *adminRecord
	sessions  map[string]time.Time
	failures  map[string][]time.Time
	lockedTil map[string]time.Time
	now       func() time.Time
}

func newAuthStore(path string) *authStore {
	s := &authStore{
		path:      path,
		sessions:  map[string]time.Time{},
		failures:  map[string][]time.Time{},
		lockedTil: map[string]time.Time{},
		now:       time.Now,
	}
	if data, err := os.ReadFile(path); err == nil {
		var rec adminRecord
		if json.Unmarshal(data, &rec) == nil && rec.Hash != "" {
			s.record = &rec
		}
	}
	return s
}

func (s *authStore) setupRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record == nil
}

var errAlreadySetup = errors.New("already setup")

func (s *authStore) createAdmin(password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record != nil {
		return errAlreadySetup
	}
	rec, err := hashPassword(password)
	if err != nil {
		return err
	}
	// /var/lib/moyeos 为 0710（StateDirectoryMode，见权限表）。
	if err := os.MkdirAll(filepath.Dir(s.path), 0o710); err != nil {
		return err
	}
	if filepath.Base(filepath.Dir(s.path)) == "moyeos" {
		_ = os.Chmod(filepath.Dir(s.path), 0o710)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	_ = os.Chmod(s.path, 0o600)
	s.record = &rec
	return nil
}

func (s *authStore) newSession() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[token] = s.now().Add(sessionTTL)
	return token, nil
}

func (s *authStore) validSession(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.sessions[token]
	if !ok {
		return false
	}
	if s.now().After(exp) {
		delete(s.sessions, token)
		return false
	}
	return true
}

func (s *authStore) dropSession(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
}

// login 校验密码并执行失败锁定。返回 (成功, 是否被锁定)。
func (s *authStore) login(clientKey, password string) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if until, ok := s.lockedTil[clientKey]; ok && now.Before(until) {
		return false, true
	}
	if s.record != nil && s.record.verify(password) {
		delete(s.failures, clientKey)
		delete(s.lockedTil, clientKey)
		return true, false
	}
	// 记录失败（只保留锁定窗口内的）
	cutoff := now.Add(-loginLockout)
	kept := s.failures[clientKey][:0]
	for _, t := range s.failures[clientKey] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	s.failures[clientKey] = kept
	if len(kept) >= maxLoginFailures {
		s.lockedTil[clientKey] = now.Add(loginLockout)
		s.failures[clientKey] = nil
		return false, true
	}
	return false, false
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: -1,
	})
}

func validateNewPassword(pw string) error {
	if len(pw) < minPasswordLen {
		return fmt.Errorf("密码至少 %d 位", minPasswordLen)
	}
	if strings.ContainsAny(pw, "\n\r:") {
		return errors.New("密码不能包含换行或冒号")
	}
	return nil
}
