package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// DNS rebinding 模拟：恶意域名解析到 127.0.0.1，浏览器请求 Host 为恶意域名。
func TestHostOriginRebinding(t *testing.T) {
	dir := t.TempDir()
	s := &server{auth: newAuthStore(dir + "/admin.json"), netd: &netdClient{socketPath: dir + "/no.sock"}}
	h := s.newMux()
	cases := []struct {
		name, method, path, host, origin string
		want                             int
	}{
		{"evil host health", "GET", "/api/v1/health", "evil.example.com", "", 403},
		{"evil host setup", "POST", "/api/v1/setup", "evil.example.com:8090", "", 403},
		{"evil origin", "POST", "/api/v1/login", "127.0.0.1:8090", "http://evil.example.com", 403},
		{"loopback host ok", "GET", "/api/v1/health", "127.0.0.1:8090", "", 200},
		{"localhost ok", "GET", "/api/v1/health", "localhost:8090", "http://localhost:8090", 200},
		{"curl no origin ok", "GET", "/api/v1/health", "127.0.0.1:8090", "", 200},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(`{"password":"x"}`))
		req.Host = c.host
		req.RemoteAddr = "127.0.0.1:12345"
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: got %d want %d", c.name, rec.Code, c.want)
		}
	}
}

func TestLANWebAccess(t *testing.T) {
	dir := t.TempDir()
	s := &server{auth: newAuthStore(dir + "/admin.json"), netd: &netdClient{socketPath: dir + "/no.sock"}}
	h := s.newMux()
	cases := []struct {
		name, method, path, host, remote string
		want                             int
	}{
		{"LAN ip health", "GET", "/api/v1/health", "192.168.1.10:8090", "192.168.1.50:1234", 200},
		{"moyeos.local", "GET", "/api/v1/health", "moyeos.local:8090", "192.168.1.50:1234", 200},
		{"WAN public src blocked", "GET", "/api/v1/health", "203.0.113.5:8090", "203.0.113.9:1234", 403},
		{"rebinding from LAN", "GET", "/api/v1/health", "evil.example.com", "192.168.1.50:1234", 403},
		{"unauth API LAN", "GET", "/api/v1/system/info", "192.168.1.10:8090", "192.168.1.50:1234", 409},
		{"setup via LAN pre-init", "POST", "/api/v1/setup", "192.168.1.10:8090", "192.168.1.50:1234", 200},
		{"setup closed after init", "POST", "/api/v1/setup", "192.168.1.10:8090", "192.168.1.50:1234", 409},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(`{"password":"correct-horse-9"}`))
		req.Host = c.host
		req.RemoteAddr = c.remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: got %d want %d body=%s", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
}
