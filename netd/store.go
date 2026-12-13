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
		if s.apps == nil {
			return false, ""
		}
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

// storeCatalog 合并内置目录与 panel 已验签的远程条目（逐条
// 严格校验，坏条目跳过计数），并计算每条安装状态。
func (s *server) storeCatalog(remote []store.RemoteEntry) map[string]any {
	type item struct {
		store.Entry
		Origin           string `json:"origin"`
		Installed        bool   `json:"installed"`
		InstalledVersion string `json:"installed_version,omitempty"`
	}
	merged, rejected := store.MergeCatalog(remote)
	items := make([]item, 0, len(merged))
	for _, m := range merged {
		inst, ver := s.storeInstalled(m.Entry)
		items = append(items, item{m.Entry, m.Origin, inst, ver})
	}
	return map[string]any{"categories": store.Categories(), "items": items,
		"rejected_entries": rejected}
}

// resolveStoreEntry 决定一次商店操作实际执行的条目：附带远程
// 条目时必须 id 一致且通过严格 schema 校验（panel 验签是
// 第一道，这里是执行前最后一道，不信任 IPC 调用方）；
// 未附带时只认内置目录 id。
func resolveStoreEntry(id string, remote *store.RemoteEntry) (store.Entry, error) {
	if remote != nil {
		if remote.ID != id {
			return store.Entry{}, fmt.Errorf("条目 id %q 与请求 id %q 不一致", remote.ID, id)
		}
		if err := store.ValidateRemoteEntry(*remote); err != nil {
			return store.Entry{}, fmt.Errorf("远程条目校验失败: %w", err)
		}
		return remote.ToEntry(), nil
	}
	e, ok := store.ByID(id)
	if !ok {
		return store.Entry{}, fmt.Errorf("商店目录里没有 %q", id)
	}
	return e, nil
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
	return installBinaryTo(e, &http.Client{}, binaryDownloadAttempts(e.URL),
		storeBinDir, "/usr/local/bin")
}

// installBinaryTo 可注入 client/下载路径/落盘目录做测试；生产
// 路径与校验标准不变（gh-proxy 镜像优先、直连兜底，见
// store_mirrors.go）。
func installBinaryTo(e store.Entry, client *http.Client, attempts []downloadAttempt, binDir, linkDir string) (string, error) {
	data, err := downloadBinary(e, client, attempts)
	if err != nil {
		return "", err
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
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(binDir, binName(e))
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil { // 原子替换，失败旧版还在
		return "", err
	}
	// 桌面用户 PATH 可达的链接
	_ = os.Symlink(dst, filepath.Join(linkDir, binName(e)))
	return fmt.Sprintf("%s %s 已安装到 %s（SHA256 校验通过）", e.Name, e.Version, dst), nil
}

func (s *server) storeOp(op, id string, remote *store.RemoteEntry) (map[string]any, error) {
	e, err := resolveStoreEntry(id, remote)
	if err != nil {
		return nil, err
	}
	var out string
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
			out, err = aptRun("install", "-y", "--no-install-recommends", "--", e.Package)
		case "upgrade":
			out, err = aptRun("install", "-y", "--only-upgrade", "--", e.Package)
		case "uninstall":
			out, err = aptRun("remove", "-y", "--", e.Package)
		}
	case "docker":
		name := "moyeos-store-" + strings.TrimPrefix(e.ID, "docker-")
		switch op {
		case "install":
			out, err = dockerPull(e.Image)
			if err == nil {
				var o2 string
				o2, err = dockerRunContainer(e)
				out += o2
			}
		case "upgrade":
			out, err = dockerPull(e.Image)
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
