package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDesktopIntent(t *testing.T) {
	s, token := testServer(t)
	// 回环启动器留便签（无 Cookie），已登录前端取走一次
	if code, _, _ := doReq(t, s, "POST", "/api/v1/desktop/intent", `{"page":"apps"}`, ""); code != 200 {
		t.Fatalf("loopback post = %d", code)
	}
	if code, body, _ := doReq(t, s, "GET", "/api/v1/desktop/intent", "", token); code != 200 || body["page"] != "apps" {
		t.Fatalf("take = %d %v", code, body)
	}
	if _, body, _ := doReq(t, s, "GET", "/api/v1/desktop/intent", "", token); body["page"] != "" {
		t.Fatalf("intent not cleared: %v", body)
	}
	// 白名单外页面/夹带数据一律拒
	for _, bad := range []string{`{"page":"wanlan"}`, `{"page":"https://evil"}`, `{}`, `not json`} {
		if code, _, _ := doReq(t, s, "POST", "/api/v1/desktop/intent", bad, ""); code != 400 {
			t.Errorf("bad %s = %d, want 400", bad, code)
		}
	}
	// 未登录取不到
	if code, _, _ := doReq(t, s, "GET", "/api/v1/desktop/intent", "", ""); code != http.StatusUnauthorized {
		t.Errorf("unauth get = %d", code)
	}
	// LAN 来源不能留便签（只有本机桌面进程）
	req := httptest.NewRequest("POST", "/api/v1/desktop/intent", strings.NewReader(`{"page":"apps"}`))
	req.Host = "192.168.1.10:8090"
	req.RemoteAddr = "192.168.1.50:1234"
	rec := httptest.NewRecorder()
	s.newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("LAN post = %d, want 403", rec.Code)
	}
	// 过期便签不跳转
	s.intent.set("apps")
	s.intent.at = time.Now().Add(-3 * time.Minute)
	if got := s.intent.take(); got != "" {
		t.Errorf("expired intent = %q", got)
	}
}
