package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// stage5 Host 白名单设置：保存后域名放行、非法输入拒、未登录拒。
func TestAllowedHostsSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MOYEOS_ALLOWED_HOSTS_FILE", filepath.Join(dir, "allowed-hosts.json"))
	t.Setenv("MOYEOS_ALLOWED_HOSTS", "")
	if allowedHost("moyeos.example.com:8090") {
		t.Fatal("unlisted host allowed before setting")
	}
	s := &server{auth: newAuthStore(dir + "/admin.json"), netd: &netdClient{socketPath: dir + "/no.sock"}}
	h := s.newMux()
	// 未初始化时 requireAuth 应拒绝（409 setup_required 或 401）
	req := httptest.NewRequest("PUT", "/api/v1/settings/allowed-hosts", strings.NewReader(`{"hosts":["moyeos.example.com"]}`))
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Fatal("unauthenticated PUT accepted")
	}
	// 直接调 handler（已登录路径的校验逻辑）
	for _, bad := range []string{`{"hosts":["http://evil.com"]}`, `{"hosts":["1.2.3.4"]}`,
		`{"hosts":["*.example.com"]}`, `{"hosts":["a b.com"]}`, `{"hosts":["nodot"]}`} {
		req = httptest.NewRequest("PUT", "/api/v1/settings/allowed-hosts", strings.NewReader(bad))
		rec = httptest.NewRecorder()
		s.allowedHostsPutHandler(rec, req)
		if rec.Code != 400 {
			t.Errorf("bad host %s accepted: %d", bad, rec.Code)
		}
	}
	req = httptest.NewRequest("PUT", "/api/v1/settings/allowed-hosts",
		strings.NewReader(`{"hosts":["MoyeOS.Example.com","moyeos.example.com"]}`))
	rec = httptest.NewRecorder()
	s.allowedHostsPutHandler(rec, req)
	if rec.Code != 200 {
		t.Fatalf("valid PUT rejected: %d %s", rec.Code, rec.Body)
	}
	if !allowedHost("moyeos.example.com:8090") {
		t.Fatal("saved host not allowed")
	}
	if allowedHost("evil.example.com") {
		t.Fatal("other host allowed")
	}
}
