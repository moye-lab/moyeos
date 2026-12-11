package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseOSRelease(t *testing.T) {
	got := parseOSRelease("PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"13\"\n# comment\nEMPTY=\n")
	if got["PRETTY_NAME"] != "Debian GNU/Linux 13 (trixie)" {
		t.Errorf("PRETTY_NAME = %q", got["PRETTY_NAME"])
	}
	if got["VERSION_ID"] != "13" {
		t.Errorf("VERSION_ID = %q", got["VERSION_ID"])
	}
}

func TestParseMeminfo(t *testing.T) {
	got := parseMeminfo("MemTotal:       16384000 kB\nMemAvailable:    8192000 kB\nHugePages_Total:       0\n")
	if got["MemTotal"] != 16384000*1024 {
		t.Errorf("MemTotal = %d", got["MemTotal"])
	}
	if got["MemAvailable"] != 8192000*1024 {
		t.Errorf("MemAvailable = %d", got["MemAvailable"])
	}
}

func TestParseUptime(t *testing.T) {
	got, err := parseUptime("12345.67 23456.78\n")
	if err != nil || got != 12345 {
		t.Errorf("uptime = %d, err = %v", got, err)
	}
	if _, err := parseUptime(""); err == nil {
		t.Error("空内容应报错")
	}
}

func TestCPUPercent(t *testing.T) {
	prev, err := parseCPUStat("cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 50 0 50 400 0 0 0 0 0 0\n")
	if err != nil {
		t.Fatal(err)
	}
	cur, err := parseCPUStat("cpu  150 0 150 900 0 0 0 0 0 0\n")
	if err != nil {
		t.Fatal(err)
	}
	// total 增量 200，idle 增量 100 => 50%
	if got := cpuPercent(prev, cur); got != 50 {
		t.Errorf("cpuPercent = %v, want 50", got)
	}
	if got := cpuPercent(prev, prev); got != 0 {
		t.Errorf("无增量应为 0，得到 %v", got)
	}
}

func TestParseNetDev(t *testing.T) {
	content := "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n" +
		"  eth0: 1000000    1000    0    0    0     0          0         0   500000     500    0    0    0     0       0          0\n" +
		"    lo:   12345     100    0    0    0     0          0         0    12345     100    0    0    0     0       0          0\n"
	got := parseNetDev(content)
	if got["eth0"].rxBytes != 1000000 || got["eth0"].txBytes != 500000 {
		t.Errorf("eth0 = %+v", got["eth0"])
	}
	if got["lo"].rxBytes != 12345 {
		t.Errorf("lo = %+v", got["lo"])
	}
}

func doGet(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	srv, token := testServer(t)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	rec := httptest.NewRecorder()
	srv.newMux().ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s 返回非 JSON: %v, body=%s", path, err, rec.Body.String())
	}
	return rec.Code, body
}

func TestHealthAPI(t *testing.T) {
	code, body := doGet(t, "/api/v1/health")
	if code != http.StatusOK || body["status"] != "ok" || body["name"] != "MoyeOS" || body["version"] != appVersion {
		t.Errorf("health = %d %+v", code, body)
	}
}

func TestSystemInfoAPI(t *testing.T) {
	code, body := doGet(t, "/api/v1/system/info")
	if code != http.StatusOK {
		t.Fatalf("info code = %d, body=%+v", code, body)
	}
	for _, key := range []string{"hostname", "os_name", "os_version", "kernel", "arch", "uptime_seconds"} {
		if _, ok := body[key]; !ok {
			t.Errorf("info 缺少字段 %s", key)
		}
	}
}

func TestResourcesAPI(t *testing.T) {
	code, body := doGet(t, "/api/v1/system/resources")
	if code != http.StatusOK {
		t.Fatalf("resources code = %d, body=%+v", code, body)
	}
	if _, ok := body["cpu_percent"]; !ok {
		t.Error("resources 缺少 cpu_percent")
	}
	mem, ok := body["memory"].(map[string]any)
	if !ok || mem["total_bytes"].(float64) <= 0 {
		t.Errorf("memory 异常: %+v", body["memory"])
	}
	disk, ok := body["disk"].(map[string]any)
	if !ok || disk["total_bytes"].(float64) <= 0 {
		t.Errorf("disk 异常: %+v", body["disk"])
	}
}

func TestInterfacesAPI(t *testing.T) {
	code, body := doGet(t, "/api/v1/network/interfaces")
	if code != http.StatusOK {
		t.Fatalf("interfaces code = %d, body=%+v", code, body)
	}
	ifaces, ok := body["interfaces"].([]any)
	if !ok || len(ifaces) == 0 {
		t.Fatalf("interfaces 应为非空数组: %+v", body["interfaces"])
	}
	first := ifaces[0].(map[string]any)
	for _, key := range []string{"name", "up", "mac", "ips", "rx_bytes", "tx_bytes"} {
		if _, ok := first[key]; !ok {
			t.Errorf("interface 缺少字段 %s", key)
		}
	}
}

func TestAPIErrorShape(t *testing.T) {
	// 未知接口 -> 404 + 统一错误结构
	code, body := doGet(t, "/api/v1/nope")
	if code != http.StatusNotFound {
		t.Errorf("未知接口 code = %d", code)
	}
	errObj, ok := body["error"].(map[string]any)
	if !ok || errObj["code"] == "" || errObj["message"] == "" {
		t.Errorf("错误结构异常: %+v", body)
	}

	// 非 GET -> 405 + 统一错误结构
	srv, _ := testServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/health", strings.NewReader("{}"))
	req.Host = "127.0.0.1:8090"
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	srv.newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST health code = %d", rec.Code)
	}
}
