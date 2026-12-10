package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Phase 7 新路由全部必须鉴权。
func TestPhase7RoutesRequireAuth(t *testing.T) {
	s, _ := testServer(t)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/system/update"},
		{"POST", "/api/v1/system/update/check"},
		{"POST", "/api/v1/system/update/apply"},
		{"GET", "/api/v1/system/logs?unit=moyeos-netd"},
		{"GET", "/api/v1/system/backup"},
		{"POST", "/api/v1/system/backup/restore"},
	} {
		if code, _, _ := doReq(t, s, tc.method, tc.path, "{}", ""); code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated code = %d, want 401", tc.method, tc.path, code)
		}
	}
}

func TestPhase7Validation(t *testing.T) {
	s, token := testServer(t)
	// 非法备份格式在 panel 层即拒绝（不依赖 netd）。
	if code, _, _ := doReq(t, s, "POST", "/api/v1/system/backup/restore",
		`{"format":"evil","format_version":1}`, token); code != http.StatusBadRequest {
		t.Errorf("bad backup code = %d, want 400", code)
	}
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/logs?lines=abc", "", token); code != http.StatusBadRequest {
		t.Errorf("bad lines code = %d, want 400", code)
	}
	// netd 不可用时如实 503，不伪造数据。
	if code, _, _ := doReq(t, s, "GET", "/api/v1/system/update", "", token); code != http.StatusServiceUnavailable {
		t.Errorf("update without netd code = %d, want 503", code)
	}
}

func TestValidateListenAddr(t *testing.T) {
	t.Setenv("MOYEOS_ALLOW_REMOTE", "")
	for _, ok := range []string{"127.0.0.1:8090", "[::1]:8090", "localhost:8090", "0.0.0.0:8090", "[::]:8090"} {
		if err := validateListenAddr(ok); err != nil {
			t.Errorf("loopback %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{":8090", "192.168.1.1:8090", "203.0.113.5:8090"} {
		if err := validateListenAddr(bad); err == nil {
			t.Errorf("non-loopback %q accepted without MOYEOS_ALLOW_REMOTE", bad)
		}
	}
	t.Setenv("MOYEOS_ALLOW_REMOTE", "1")
	if err := validateListenAddr("0.0.0.0:8090"); err != nil {
		t.Errorf("explicit remote opt-in rejected: %v", err)
	}
}

func TestOriginCheck(t *testing.T) {
	s, _ := testServer(t)
	req := httptest.NewRequest("POST", "/api/v1/login", strings.NewReader(`{"password":"x"}`))
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	s.newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin POST code = %d, want 403", rec.Code)
	}
	req = httptest.NewRequest("POST", "/api/v1/login", strings.NewReader(`{"password":"x"}`))
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Origin", "http://"+req.Host)
	rec = httptest.NewRecorder()
	s.newMux().ServeHTTP(rec, req)
	if rec.Code == http.StatusForbidden {
		t.Error("same-origin POST rejected")
	}
}
