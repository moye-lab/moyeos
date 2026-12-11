package main

// 步骤 7 netns 拓扑的配置来源：把 netd 真生成的文件导出到目录，
// 拓扑脚本解析这些文件下发（不手写一份"差不多的"配置冒充）。
// 平时跳过：MOYEOS_EXPORT_CONFIGS=<dir> go test ./netd/ -run TestExportConfigsForNetns

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"moyeos/internal/ipc"
)

func TestExportConfigsForNetns(t *testing.T) {
	dir := os.Getenv("MOYEOS_EXPORT_CONFIGS")
	if dir == "" {
		t.Skip("MOYEOS_EXPORT_CONFIGS not set")
	}
	bypass := func(dnsMode string) ipc.Config {
		c := ipc.DefaultConfig()
		c.Mode = ipc.ModeBypass
		c.Bypass = &ipc.BypassConfig{
			Interface: "enp1s0", Address: "203.0.113.2/24",
			Gateway: "203.0.113.1", DNSMode: dnsMode,
		}
		// 局域网用 TEST-NET-3 203.0.113.0/24：沙箱 seccomp 拦私网
		// connect（EPERM）、非回环 TCP 重写去代理、UDP sendto 全拦
		// （均实测），拓扑流量走 ICMP + 裸帧 UDP，内核转发/ARP/
		// sysctl 是真的，TCP/HTTP 未测，阶段 3 VM 用真私网。
		// 拓扑"互联网"侧 DNS（tests/netns_bypass_test.py 的测试网）
		c.DNS.Upstreams = []string{"198.51.100.10"}
		return c
	}
	desktop := ipc.DefaultConfig()
	desktop.Mode = ipc.ModeDesktop
	manifest := map[string]any{}
	for name, cfg := range map[string]ipc.Config{
		"bypass-moyeos":   bypass(ipc.DNSModeMoyeOS),
		"bypass-upstream": bypass(ipc.DNSModeUpstream),
		"desktop":         desktop,
	} {
		if err := validateConfig(cfg); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		files := generateFiles(cfg)
		for rel, content := range files {
			path := filepath.Join(dir, name, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		dns, managed := dnsServerForHost(cfg)
		manifest[name] = map[string]any{
			"config": cfg, "host_dns": dns, "host_dns_managed": managed,
			"files": keysOf(files),
		}
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
