package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAPISpecJSONNotSPA(t *testing.T) {
	s, _ := testServer(t)
	for _, path := range []string{"/openapi.json", "/api/v1/openapi.json"} {
		code, body, rec := doReq(t, s, "GET", path, "", "")
		if code != http.StatusOK {
			t.Fatalf("%s code=%d body=%s", path, code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("%s content-type=%q", path, ct)
		}
		if body["openapi"] != "3.0.3" {
			t.Errorf("%s openapi field=%v", path, body["openapi"])
		}
		paths, _ := body["paths"].(map[string]any)
		for _, want := range []string{"/api/v1/health", "/api/v1/setup",
			"/api/v1/network/apply", "/api/v1/netd/status"} {
			if _, ok := paths[want]; !ok {
				t.Errorf("%s spec missing path %s", path, want)
			}
		}
	}
}

func TestDocsPaths404JSONNotSPA(t *testing.T) {
	s, _ := testServer(t)
	for _, path := range []string{"/docs", "/docs/", "/swagger", "/swagger/",
		"/swagger-ui", "/swagger-ui/", "/swagger.json", "/redoc", "/redoc/",
		"/api/docs", "/api/openapi.json"} {
		code, body, rec := doReq(t, s, "GET", path, "", "")
		if code != http.StatusNotFound {
			t.Errorf("%s code=%d want 404", path, code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("%s content-type=%q body=%s", path, ct, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "<html") ||
			strings.Contains(rec.Body.String(), "<!DOCTYPE") {
			t.Errorf("%s returned SPA HTML: %s", path, rec.Body.String())
		}
		if body["error"] == nil {
			t.Errorf("%s missing JSON error: %s", path, rec.Body.String())
		}
	}
}

func TestHealthDistinguishesAccountAndNetwork(t *testing.T) {
	dir := t.TempDir()
	s := &server{
		auth: newAuthStore(filepath.Join(dir, "admin.json")),
		netd: &netdClient{socketPath: filepath.Join(dir, "no-netd.sock")},
	}
	// 未建账号 + netd 不可用：两者都未完成。
	code, body, _ := doReq(t, s, "GET", "/api/v1/health", "", "")
	if code != http.StatusOK || body["account_setup_done"] != false ||
		body["network_initialized"] != false {
		t.Fatalf("pre-setup health=%d %+v", code, body)
	}
	// 建账号后：account done，但 network 仍未初始化。
	code, body, _ = doReq(t, s, "POST", "/api/v1/setup",
		`{"password":"correct-horse-9","confirm":"correct-horse-9"}`, "")
	if code != http.StatusOK || body["account_setup_done"] != true ||
		body["network_initialized"] != false {
		t.Fatalf("setup=%d %+v", code, body)
	}
	code, body, _ = doReq(t, s, "GET", "/api/v1/setup/status", "", "")
	if code != http.StatusOK || body["account_setup_done"] != true ||
		body["network_initialized"] != false {
		t.Fatalf("setup/status=%d %+v", code, body)
	}
}
