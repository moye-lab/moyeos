package main

// 应用商店执行层：只认 internal/store 目录 id，固定 argv。
// bundle 走既有应用生命周期（SHA256 校验+失败回滚）；apt 走
// Debian 仓库；docker 走模板容器（数据卷保留）；binary 官方
// 单二进制钉版本下载+SHA256 校验后装到受管路径。

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"moyeos/internal/store"
)

const storeBinDir = "/usr/local/lib/moyeos/bin"

func runCmd(timeout time.Duration, env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	done := make(chan error, 1)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		out := buf.String()
		if len(out) > 8000 {
			out = out[len(out)-8000:]
		}
		return out, err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		return buf.String(), fmt.Errorf("%s 超时（%s）", name, timeout)
	}
}

func (s *server) storeInstalled(e store.Entry) (bool, string) {
	switch e.Kind {
	case "bundle":
		list, err := s.apps.List()
		if err != nil {
			return false, ""
		}
		for _, a := range list {
			if a.Manifest.ID == e.ID {
				return true, a.Manifest.Version
			}
		}
	case "apt":
		out, err := runCmd(15*time.Second, nil, "dpkg-query", "-W", "-f=${Version}", e.Package)
		if err == nil && strings.TrimSpace(out) != "" {
			return true, strings.TrimSpace(out)
		}
	case "docker":
		out, err := runCmd(15*time.Second, nil, "docker", "ps", "-a", "--filter", "label=moyeos.store="+e.ID, "--format", "{{.Names}} {{.Status}}")
		if err == nil && strings.TrimSpace(out) != "" {
			return true, strings.TrimSpace(out)
		}
	case "binary":
		if _, err := os.Stat(filepath.Join(storeBinDir, binName(e))); err == nil {
			return true, e.Version
		}
	}
	return false, ""
}

func binName(e store.Entry) string {
	return strings.TrimPrefix(e.ID, "bin-")
}

func (s *server) storeCatalog() map[string]any {
	type item struct {
		store.Entry
		Installed        bool   `json:"installed"`
		InstalledVersion string `json:"installed_version,omitempty"`
	}
	items := []item{}
	for _, e := range store.Catalog {
		inst, ver := s.storeInstalled(e)
		items = append(items, item{e, inst, ver})
	}
	return map[string]any{"categories": store.Categories(), "items": items, "source": "bundled"}
}

func aptRun(args ...string) (string, error) {
	env := []string{"DEBIAN_FRONTEND=noninteractive"}
	if _, err := runCmd(5*time.Minute, env, "apt-get", "update", "-qq"); err != nil {
		// update 失败不直接判死：缓存索引可能仍可装，继续尝试
	}
	return runCmd(20*time.Minute, env, "apt-get", args...)
}

func dockerRunContainer(e store.Entry) (string, error) {
	name := "moyeos-store-" + strings.TrimPrefix(e.ID, "docker-")
	_, _ = runCmd(time.Minute, nil, "docker", "rm", "-f", name)
	args := []string{"run", "-d", "--name", name, "--label", "moyeos.store=" + e.ID,
		"--restart", "unless-stopped"}
	for _, p := range e.Ports {
		args = append(args, "-p", p)
	}
	for _, v := range e.Volumes {
		args = append(args, "-v", v)
	}
	for _, env := range e.Env {
		args = append(args, "-e", env)
	}
	args = append(args, e.Image)
	out, err := runCmd(5*time.Minute, nil, "docker", args...)
	if err != nil {
		_, _ = runCmd(time.Minute, nil, "docker", "rm", "-f", name) // 失败回滚容器
	}
	return out, err
}

func installBinary(e store.Entry) (string, error) {
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Get(e.URL)
	if err != nil {
		return "", fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != e.SHA256 {
		return "", fmt.Errorf("SHA256 校验失败，已拒绝安装（期望 %s）", e.SHA256)
	}
	var bin []byte
	switch e.Archive {
	case "raw":
		bin = data
	case "tar.gz":
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return "", err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			if h.Name == e.InnerPath {
				bin, err = io.ReadAll(io.LimitReader(tr, 512<<20))
				if err != nil {
					return "", err
				}
				break
			}
		}
	case "zip":
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", err
		}
		for _, f := range zr.File {
			if f.Name == e.InnerPath {
				rc, err := f.Open()
				if err != nil {
					return "", err
				}
				bin, err = io.ReadAll(io.LimitReader(rc, 512<<20))
				rc.Close()
				if err != nil {
					return "", err
				}
				break
			}
		}
	}
	if len(bin) == 0 {
		return "", fmt.Errorf("压缩包内未找到 %s", e.InnerPath)
	}
	if err := os.MkdirAll(storeBinDir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(storeBinDir, binName(e))
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil { // 原子替换，失败旧版还在
		return "", err
	}
	// 桌面用户 PATH 可达的链接
	_ = os.Symlink(dst, "/usr/local/bin/"+binName(e))
	return fmt.Sprintf("%s %s 已安装到 %s（SHA256 校验通过）", e.Name, e.Version, dst), nil
}

func (s *server) storeOp(op, id string) (map[string]any, error) {
	e, ok := store.ByID(id)
	if !ok {
		return nil, fmt.Errorf("商店目录里没有 %q", id)
	}
	var out string
	var err error
	switch e.Kind {
	case "bundle":
		switch op {
		case "install", "upgrade":
			_, err = s.apps.Install(e.ID)
			out = e.Name + " 已安装"
		case "uninstall":
			if e.ID == "moyeos-center" {
				return nil, fmt.Errorf("MoyeOS Center 是系统组件，不能卸载")
			}
			err = s.apps.Uninstall(e.ID, false)
			out = e.Name + " 已卸载（数据保留）"
		}
	case "apt":
		switch op {
		case "install":
			out, err = aptRun("install", "-y", "--no-install-recommends", e.Package)
		case "upgrade":
			out, err = aptRun("install", "-y", "--only-upgrade", e.Package)
		case "uninstall":
			out, err = aptRun("remove", "-y", e.Package)
		}
	case "docker":
		name := "moyeos-store-" + strings.TrimPrefix(e.ID, "docker-")
		switch op {
		case "install":
			out, err = runCmd(15*time.Minute, nil, "docker", "pull", e.Image)
			if err == nil {
				var o2 string
				o2, err = dockerRunContainer(e)
				out += o2
			}
		case "upgrade":
			out, err = runCmd(15*time.Minute, nil, "docker", "pull", e.Image)
			if err == nil {
				var o2 string
				o2, err = dockerRunContainer(e)
				out += o2
			}
		case "uninstall":
			out, err = runCmd(2*time.Minute, nil, "docker", "rm", "-f", name)
			out += "（数据卷保留，重装可恢复）"
		}
	case "binary":
		switch op {
		case "install", "upgrade":
			out, err = installBinary(e)
		case "uninstall":
			err = os.Remove(filepath.Join(storeBinDir, binName(e)))
			_ = os.Remove("/usr/local/bin/" + binName(e))
			out = e.Name + " 已卸载"
		}
	}
	if err != nil {
		return map[string]any{"id": id, "op": op, "log": out}, fmt.Errorf("%s %s 失败: %v", e.Name, op, err)
	}
	return map[string]any{"id": id, "op": op, "log": out, "note": "桌面图标状态将自动刷新"}, nil
}
