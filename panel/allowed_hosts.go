package main

// Host 白名单设置（1.0.2 stage5，04 §2）：隧道/反代域名（如
// moyeos.example.com）以前只能手写 systemd drop-in 设
// MOYEOS_ALLOWED_HOSTS，用户实测踩过。改为 Center 系统页可编辑、
// 持久化到 /var/lib/moyeos/allowed-hosts.json，panel 每请求读
// （小文件），保存即生效不用重启。与 env 取并集，env 仍可作
// 兜底。只放行 Host/Origin 头，不改变来源校验：WAN 来源仍拒、
// 不信任 X-Forwarded-For（隧道场景 RemoteAddr 是本机 cloudflared，
// 真实来源分辨不了，须靠 Cloudflare Access，文档明说）。

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

func allowedHostsFile() string {
	if v := os.Getenv("MOYEOS_ALLOWED_HOSTS_FILE"); v != "" {
		return v
	}
	return "/var/lib/moyeos/allowed-hosts.json"
}

// persistedAllowedHosts 读设置文件；缺失/损坏返回空（不放宽默认）。
func persistedAllowedHosts() []string {
	raw, err := os.ReadFile(allowedHostsFile())
	if err != nil {
		return nil
	}
	var doc struct {
		Hosts []string `json:"hosts"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return doc.Hosts
}

func validateAllowedHost(h string) (string, error) {
	h = strings.ToLower(strings.TrimSpace(h))
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return "", fmt.Errorf("域名为空或过长")
	}
	if ip := net.ParseIP(h); ip != nil {
		return "", fmt.Errorf("%q 是 IP 地址：局域网 IP 本来就放行，不用加", h)
	}
	if strings.ContainsAny(h, "/:@* \t") || !hostnameRe.MatchString(h) {
		return "", fmt.Errorf("%q 不是合法域名（例：moyeos.example.com，不要带 http:// 和端口）", h)
	}
	return h, nil
}

func (s *server) allowedHostsGetHandler(w http.ResponseWriter, r *http.Request) {
	hosts := persistedAllowedHosts()
	if hosts == nil {
		hosts = []string{}
	}
	env := []string{}
	for _, e := range strings.Split(os.Getenv("MOYEOS_ALLOWED_HOSTS"), ",") {
		if e = strings.TrimSpace(e); e != "" {
			env = append(env, e)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts, "env_hosts": env})
}

func (s *server) allowedHostsPutHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hosts []string `json:"hosts"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Hosts) > 20 {
		writeError(w, http.StatusBadRequest, "too_many_hosts", "最多 20 个域名")
		return
	}
	seen := map[string]bool{}
	hosts := []string{}
	for _, h := range req.Hosts {
		v, err := validateAllowedHost(h)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_host", err.Error())
			return
		}
		if !seen[v] {
			seen[v] = true
			hosts = append(hosts, v)
		}
	}
	sort.Strings(hosts)
	raw, _ := json.MarshalIndent(map[string]any{"hosts": hosts}, "", "  ")
	path := allowedHostsFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o710); err != nil {
		writeError(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		writeError(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}
