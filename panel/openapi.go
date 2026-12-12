package main

// OpenAPI 说明（1.0.1）：panel 提供真实 OpenAPI 3 JSON 规格
// （GET /openapi.json 与 /api/v1/openapi.json），但不提供
// Swagger UI / Redoc 页面：/docs、/swagger、/swagger-ui、
// /redoc 等路径一律返回显式 404 JSON，绝不回落 SPA HTML。
// 规格本身不含密钥；访问仍受 loopback/LAN 来源与 Host 白名单
// 约束（hostOriginCheck），管理 API 本身仍须登录鉴权。

import "net/http"

func openAPIHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, openAPISpec())
}

// noDocsUIHandler 对文档 UI 路径返回显式 404 JSON。
func noDocsUIHandler(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found",
		"no Swagger UI/Redoc is served; OpenAPI JSON spec is at /openapi.json")
}

func op(summary string, auth bool) map[string]any {
	o := map[string]any{
		"summary": summary,
		"responses": map[string]any{
			"200": map[string]any{"description": "OK (JSON)"},
			"400": map[string]any{"description": "Bad request (JSON error)"},
			"403": map[string]any{"description": "Forbidden: WAN source, LAN web disabled, or Host/Origin not allowlisted"},
		},
	}
	if auth {
		o["security"] = []map[string]any{{"sessionCookie": []string{}}}
		o["responses"].(map[string]any)["401"] =
			map[string]any{"description": "Login required"}
		o["responses"].(map[string]any)["409"] =
			map[string]any{"description": "Account setup not completed yet"}
	}
	return o
}

func openAPISpec() map[string]any {
	paths := map[string]any{}
	add := func(path, method, summary string, auth bool) {
		p, _ := paths[path].(map[string]any)
		if p == nil {
			p = map[string]any{}
			paths[path] = p
		}
		p[method] = op(summary, auth)
	}
	add("/openapi.json", "get", "OpenAPI 3 JSON spec (this document)", false)
	add("/api/v1/openapi.json", "get", "OpenAPI 3 JSON spec (alias)", false)
	add("/api/v1/health", "get", "Health + account_setup_done + network_initialized", false)
	add("/api/v1/setup/status", "get", "Account setup and network initialization state", false)
	add("/api/v1/setup", "post", "First-run account setup (loopback/LAN, only before setup)", false)
	add("/api/v1/login", "post", "Login (session cookie)", false)
	add("/api/v1/logout", "post", "Logout", false)
	add("/api/v1/system/info", "get", "System information", true)
	add("/api/v1/system/resources", "get", "CPU/memory/disk resources", true)
	add("/api/v1/network/interfaces", "get", "Interfaces with role and owner", true)
	add("/api/v1/netd/status", "get", "netd status incl. network_initialized and reasons", true)
	add("/api/v1/network/status", "get", "Alias of /api/v1/netd/status", true)
	add("/api/v1/network/config", "get", "Saved network config", true)
	add("/api/v1/network/validate", "post", "Validate network config", true)
	add("/api/v1/network/apply", "post", "Apply network config (local, or remote changes that cannot affect reachability; remote reachability changes are refused with guarded_apply_required)", true)
	add("/api/v1/network/rollback", "post", "Roll back to previous network config", true)
	add("/api/v1/network/detected", "get", "Read-only detection for the mode wizard (wired/Wi-Fi, current IPv4, default gateway, DNS, recommended mode)", true)
	add("/api/v1/network/preflight", "post", "Preflight a config (interface/ARP conflict/gateway, honest unknown/warning) + remote/guarded_required decision", true)
	add("/api/v1/network/apply-guarded", "post", "Remote apply with second confirmation and 180s confirm window (auto-restore on timeout)", true)
	add("/api/v1/network/pending/confirm", "post", "Confirm a pending guarded apply by id (after reconnecting via the new address)", true)
	add("/api/v1/network/pending/rollback", "post", "Roll back a pending guarded apply immediately by id", true)
	add("/api/v1/network/prepare-downgrade", "post", "Downgrade guard: check/restore a config 1.0.1 can understand", true)
	add("/api/v1/network/devices", "get", "Online devices (DHCP leases + ARP)", true)
	add("/api/v1/network/firewall", "get", "Current nftables rules", true)
	add("/api/v1/network/diagnose", "post", "Ping/DNS/traceroute diagnosis", true)
	add("/api/v1/apps", "get", "Installed apps", true)
	add("/api/v1/desktop/intent", "post", "Desktop launcher page intent (loopback only, whitelisted page)", false)
	add("/api/v1/desktop/intent", "get", "Take pending desktop page intent", true)
	add("/api/v1/apps/install", "post", "Install app bundle", true)
	add("/api/v1/apps/uninstall", "post", "Uninstall app", true)
	add("/api/v1/system/update", "get", "Update status (cached apt data)", true)
	add("/api/v1/system/update/check", "post", "Check for updates (apt-get update)", true)
	add("/api/v1/system/update/apply", "post", "Apply updates (apt-get upgrade)", true)
	add("/api/v1/system/remote", "get", "SSH/xrdp/LAN-web remote access state", true)
	add("/api/v1/system/remote/toggle", "post", "Toggle SSH/xrdp/LAN-web (default off)", true)
	add("/api/v1/settings/allowed-hosts", "get", "Persisted Host allowlist domains (tunnel/reverse-proxy) + env hosts", true)
	add("/api/v1/settings/allowed-hosts", "put", "Replace persisted Host allowlist domains (validated hostnames, effective immediately)", true)
	add("/api/v1/system/logs", "get", "Service logs (allowlisted units)", true)
	add("/api/v1/system/backup", "get", "Download backup JSON (no secrets)", true)
	add("/api/v1/system/backup/restore", "post", "Restore backup JSON", true)
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   "MoyeOS Center Panel API",
			"version": appVersion,
			"description": "Local/LAN management API. No Swagger UI is served; " +
				"this JSON spec is the API description. Account setup " +
				"(account_setup_done) and network initialization " +
				"(network_initialized) are distinct states.",
		},
		"servers": []map[string]any{{"url": "/"}},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"sessionCookie": map[string]any{
					"type": "apiKey", "in": "cookie", "name": sessionCookie,
				},
			},
		},
		"paths": paths,
	}
}
