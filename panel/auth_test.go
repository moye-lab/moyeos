package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testServer 构造已初始化、带登录会话的测试服务器。
func testServer(t *testing.T) (*server, string) {
	t.Helper()
	dir := t.TempDir()
	s := &server{
		auth: newAuthStore(filepath.Join(dir, "admin.json")),
		netd: &netdClient{socketPath: filepath.Join(dir, "no-netd.sock")},
	}
	if err := s.auth.createAdmin("test-password-123"); err != nil {
		t.Fatal(err)
	}
	token, err := s.auth.newSession()
	if err != nil {
		t.Fatal(err)
	}
	return s, token
}

func doReq(t *testing.T, s *server, method, path, body, cookie string) (int, map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	req.RemoteAddr = "127.0.0.1:12345"
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	rec := httptest.NewRecorder()
	s.newMux().ServeHTTP(rec, req)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec.Code, parsed, rec
}

func TestSetupFlow(t *testing.T) {
	dir := t.TempDir()
	s := &server{
		auth: newAuthStore(filepath.Join(dir, "admin.json")),
		netd: &netdClient{socketPath: filepath.Join(dir, "no-netd.sock")},
	}
	// 未初始化：受保护 API 返回 409
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/info", "", ""); code != http.StatusConflict {
		t.Errorf("pre-setup info code = %d, want 409", code)
	}
	// 弱密码拒绝
	if code, _, _ := doReq(t, s, "POST", "/api/v1/setup", `{"password":"short"}`, ""); code != http.StatusBadRequest {
		t.Errorf("weak password code = %d, want 400", code)
	}
	// 正常初始化（netd 不可用应如实报告 system_password_set=false）
	code, body, rec := doReq(t, s, "POST", "/api/v1/setup",
		`{"password":"correct-horse-9","confirm":"correct-horse-9"}`, "")
	if code != http.StatusOK || body["setup_done"] != true {
		t.Fatalf("setup = %d %+v", code, body)
	}
	if body["system_password_set"] != false {
		t.Errorf("netd 不可用时 system_password_set 应为 false: %+v", body)
	}
	// 管理员文件权限 0600
	info, err := os.Stat(filepath.Join(dir, "admin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("admin.json perm = %o, want 600", info.Mode().Perm())
	}
	// 重复初始化拒绝
	if code, _, _ := doReq(t, s, "POST", "/api/v1/setup", `{"password":"another-pass-9"}`, ""); code != http.StatusConflict {
		t.Errorf("repeat setup code = %d, want 409", code)
	}
	// setup 响应带 HttpOnly 会话 Cookie，且可访问受保护 API
	var session string
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			session = c.Value
			if !c.HttpOnly {
				t.Error("session cookie 应为 HttpOnly")
			}
		}
	}
	if session == "" {
		t.Fatal("setup 未下发会话 Cookie")
	}
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/info", "", session); code != http.StatusOK {
		t.Errorf("authed info code = %d, want 200", code)
	}
}

func TestSetupWANBlockedLANAllowed(t *testing.T) {
	dir := t.TempDir()
	s := &server{
		auth: newAuthStore(filepath.Join(dir, "admin.json")),
		netd: &netdClient{socketPath: filepath.Join(dir, "x.sock")},
	}
	req := httptest.NewRequest("POST", "/api/v1/setup", strings.NewReader(`{"password":"correct-horse-9"}`))
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	req.RemoteAddr = "203.0.113.9:12345"
	rec := httptest.NewRecorder()
	s.newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("WAN setup code = %d, want 403", rec.Code)
	}
}

func TestAuthRequiredAndLoginLockout(t *testing.T) {
	s, _ := testServer(t)
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/info", "", ""); code != http.StatusUnauthorized {
		t.Errorf("unauth info code = %d, want 401", code)
	}
	if code, _, _ := doReq(t, s, "GET", "/api/v1/health", "", ""); code != http.StatusOK {
		t.Errorf("health code = %d, want 200", code)
	}
	// 连续失败触发锁定
	for i := 0; i < maxLoginFailures; i++ {
		doReq(t, s, "POST", "/api/v1/login", `{"password":"wrong-password"}`, "")
	}
	code, body, _ := doReq(t, s, "POST", "/api/v1/login", `{"password":"test-password-123"}`, "")
	if code != http.StatusTooManyRequests {
		t.Errorf("locked login code = %d body=%+v, want 429", code, body)
	}
}

func TestLoginLogout(t *testing.T) {
	s, _ := testServer(t)
	code, _, rec := doReq(t, s, "POST", "/api/v1/login", `{"password":"test-password-123"}`, "")
	if code != http.StatusOK {
		t.Fatalf("login code = %d", code)
	}
	var session string
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			session = c.Value
		}
	}
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/info", "", session); code != http.StatusOK {
		t.Errorf("after login info code = %d", code)
	}
	doReq(t, s, "POST", "/api/v1/logout", "", session)
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/info", "", session); code != http.StatusUnauthorized {
		t.Errorf("after logout info code = %d, want 401", code)
	}
}

func TestPasswordHashing(t *testing.T) {
	rec, err := hashPassword("correct-horse-9")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.verify("correct-horse-9") {
		t.Error("正确密码验证失败")
	}
	if rec.verify("wrong") {
		t.Error("错误密码不应通过")
	}
	if strings.Contains(rec.Hash, "correct") {
		t.Error("哈希不应包含明文")
	}
}
