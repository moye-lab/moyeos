package main

// 商店安装的国内网络路径（1.0.2）：
//   - apt：镜像内 sources.list 已是 USTC（image/build-disk-image.sh）；
//     安装前 apt-get update，系统源拉取失败时依次用临时 sources
//     文件切 USTC/TUNA/Aliyun/官方源重试，不改用户 sources.list。
//   - docker：/etc/docker/daemon.json 无 registry-mirrors 时补国内
//     镜像（已有配置一律不碰）；pull 失败再按镜像前缀逐个重试并
//     tag 回原名。Docker 是 socket 激活，写配置在首次 pull 前，
//     daemon 拉起时即生效；已在运行时不重启（会杀容器），靠前缀
//     重试覆盖本次安装。
//   - binary：GitHub release 先走 gh-proxy 镜像、最后直连；
//     每条路径都做同样的 SHA256 钉版校验，校验不过换下一条。
// bundle 本地包不走网络，不在此列。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"moyeos/internal/store"
)

// cmdFunc 与 runCmd 同形，可注入测试。
type cmdFunc func(timeout time.Duration, env []string, name string, args ...string) (string, error)

// ---- apt ----

type aptMirror struct {
	name     string
	debian   string
	security string
}

// 顺序即回退顺序：USTC（镜像默认源，用户改过 sources 时靠它兜底）
// -> TUNA -> Aliyun -> Debian 官方。2026-12-13 实测四家 trixie /
// trixie-security InRelease 均 200。
var aptMirrors = []aptMirror{
	{"USTC", "https://mirrors.ustc.edu.cn/debian", "https://mirrors.ustc.edu.cn/debian-security"},
	{"TUNA", "https://mirrors.tuna.tsinghua.edu.cn/debian", "https://mirrors.tuna.tsinghua.edu.cn/debian-security"},
	{"Aliyun", "https://mirrors.aliyun.com/debian", "https://mirrors.aliyun.com/debian-security"},
	{"Debian 官方", "https://deb.debian.org/debian", "https://security.debian.org/debian-security"},
}

func aptSourcesList(m aptMirror, suite string) string {
	return fmt.Sprintf("deb %s %s main contrib non-free non-free-firmware\n"+
		"deb %s %s-updates main contrib non-free non-free-firmware\n"+
		"deb %s %s-security main contrib non-free non-free-firmware\n",
		m.debian, suite, m.debian, suite, m.security, suite)
}

var suiteRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// debianSuite 读 os-release 的 VERSION_CODENAME（镜像为 trixie），
// 读不到/不合法回落 trixie。suite 会写进临时 sources 文件，必须
// 过白名单正则，防 os-release 被改出注入行。
func debianSuite(osReleasePath string) string {
	data, err := os.ReadFile(osReleasePath)
	if err != nil {
		return "trixie"
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "VERSION_CODENAME="); ok {
			v = strings.Trim(strings.TrimSpace(v), `"`)
			if suiteRe.MatchString(v) {
				return v
			}
		}
	}
	return "trixie"
}

// aptFetchFailure 判断 apt 输出是不是"拉不到包/索引"类失败——
// 只有这类失败换镜像才有意义；dpkg 配置错误、包不存在等直接返回，
// 不在四家镜像上重复撞同一堵墙。
func aptFetchFailure(out string) bool {
	for _, marker := range []string{
		"Failed to fetch", "Temporary failure resolving",
		"Could not resolve", "Connection failed", "Connection timed out",
		"Network is unreachable", "Hash Sum mismatch",
		"404  Not Found", "404 Not Found",
		"Some index files failed to download",
		"Unable to fetch some archives",
	} {
		if strings.Contains(out, marker) {
			return true
		}
	}
	return false
}

// apt 网络参数：死镜像快速失败，别让一次回退拖满超时。
var aptNetOpts = []string{
	"-o", "Acquire::Retries=2",
	"-o", "Acquire::http::Timeout=20",
	"-o", "Acquire::https::Timeout=20",
}

func aptRun(args ...string) (string, error) {
	return aptRunWith(runCmd, debianSuite("/etc/os-release"), args...)
}

func aptRunWith(cmd cmdFunc, suite string, args ...string) (string, error) {
	env := []string{"DEBIAN_FRONTEND=noninteractive"}
	// 卸载不联网：不 update、不回退（旧实现卸载也先 update，
	// 断网时白等超时）。
	if len(args) > 0 && args[0] == "remove" {
		return cmd(20*time.Minute, env, "apt-get", args...)
	}
	var log strings.Builder
	// 安装/升级前先 update（镜像源为 USTC，见 build-disk-image.sh）。
	updOut, updErr := cmd(3*time.Minute, env, "apt-get",
		append(append([]string{}, aptNetOpts...), "update", "-qq")...)
	if updErr != nil {
		// update 失败不直接判死：缓存索引可能仍可装，继续尝试
		log.WriteString("[apt] 系统源 update 失败，先用缓存索引尝试安装\n")
		_ = updOut
	}
	out, err := cmd(20*time.Minute, env, "apt-get",
		append(append([]string{}, aptNetOpts...), args...)...)
	if err == nil {
		return tailString(log.String()+out, 8000), nil
	}
	if updErr == nil && !aptFetchFailure(out) {
		return tailString(log.String()+out, 8000), err
	}
	// 镜像回退：临时 sources 文件 + sourceparts=- 屏蔽
	// sources.list.d，系统 sources.list 原样不动。临时文件须
	// _apt 可读（0644）。
	for _, m := range aptMirrors {
		tmp, terr := os.CreateTemp("", "moyeos-apt-sources-*.list")
		if terr != nil {
			break
		}
		_, _ = tmp.WriteString(aptSourcesList(m, suite))
		_ = tmp.Close()
		_ = os.Chmod(tmp.Name(), 0o644)
		opts := append(append([]string{}, aptNetOpts...),
			"-o", "Dir::Etc::sourcelist="+tmp.Name(),
			"-o", "Dir::Etc::sourceparts=-")
		log.WriteString(fmt.Sprintf("[apt] 改用 %s 镜像源重试\n", m.name))
		if _, uerr := cmd(2*time.Minute, env, "apt-get",
			append(append([]string{}, opts...), "update", "-qq")...); uerr != nil {
			log.WriteString(fmt.Sprintf("[apt] %s update 失败，换下一家\n", m.name))
			_ = os.Remove(tmp.Name())
			continue
		}
		out, err = cmd(20*time.Minute, env, "apt-get",
			append(append([]string{}, opts...), args...)...)
		_ = os.Remove(tmp.Name())
		if err == nil {
			return tailString(log.String()+out, 8000), nil
		}
		if !aptFetchFailure(out) {
			return tailString(log.String()+out, 8000), err
		}
	}
	return tailString(log.String()+out, 8000), err
}

// ---- docker ----

// 2026-12-13 实测 /v2/ 可达：daocloud 401、dockerproxy.net 200
// （manifest 直接 200）、docker.1ms.run 401。腾讯云 mirror.ccs
// 从沙箱不可达，未收录。
var dockerRegistryMirrors = []string{
	"https://docker.m.daocloud.io",
	"https://dockerproxy.net",
	"https://docker.1ms.run",
}

const dockerDaemonJSONPath = "/etc/docker/daemon.json"

// ensureDockerRegistryMirrors 在 daemon.json 缺失、或存在但没有
// registry-mirrors 键时补上国内镜像；已有该键（哪怕是空列表，
// 视为用户明确配置）一律不碰；JSON 解析失败也不碰。其他键原样
// 保留（RawMessage 透传）。返回是否改动了文件。
func ensureDockerRegistryMirrors(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	cfg := map[string]json.RawMessage{}
	mode := os.FileMode(0o644)
	if err == nil {
		if jerr := json.Unmarshal(data, &cfg); jerr != nil {
			return false, fmt.Errorf("%s 不是合法 JSON，未改动: %w", path, jerr)
		}
		if _, ok := cfg["registry-mirrors"]; ok {
			return false, nil
		}
		if st, serr := os.Stat(path); serr == nil {
			mode = st.Mode().Perm()
		}
	}
	mirrors, _ := json.Marshal(dockerRegistryMirrors)
	cfg["registry-mirrors"] = mirrors
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return false, err
	}
	out = append(out, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".moyeos-tmp"
	if err := os.WriteFile(tmp, out, mode); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// dockerMirrorRefs 给镜像生成镜像前缀引用（pull 后 tag 回原名）。
// docker.io 镜像走三家 registry mirror 前缀；ghcr.io 走 daocloud
// 的 ghcr 专用域 + dockerproxy 通用前缀；其他 registry 只试
// dockerproxy 通用前缀（registry-mirrors 本身只对 docker.io 生效）。
func dockerMirrorRefs(image string) []string {
	first, rest, hasSlash := strings.Cut(image, "/")
	isRegistry := hasSlash && (strings.ContainsAny(first, ".:") || first == "localhost")
	if !isRegistry {
		// docker.io 官方镜像：nginx:tag -> library/nginx:tag
		norm := image
		if !hasSlash {
			norm = "library/" + image
		}
		return []string{
			"docker.m.daocloud.io/" + norm,
			"dockerproxy.net/" + norm,
			"docker.1ms.run/" + norm,
		}
	}
	switch first {
	case "docker.io", "index.docker.io", "registry-1.docker.io":
		norm := rest
		if !strings.Contains(norm, "/") {
			norm = "library/" + norm
		}
		return []string{
			"docker.m.daocloud.io/" + norm,
			"dockerproxy.net/" + norm,
			"docker.1ms.run/" + norm,
		}
	case "ghcr.io":
		return []string{
			"ghcr.m.daocloud.io/" + rest,
			"dockerproxy.net/" + image,
		}
	default:
		return []string{"dockerproxy.net/" + image}
	}
}

// dockerTagTarget 是 tag 回去的目标名：带 digest 的引用不能作
// tag 目标，去掉 digest（无 tag 时 docker 自动补 latest）。
func dockerTagTarget(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		return image[:i]
	}
	return image
}

func dockerPull(image string) (string, error) {
	return dockerPullWith(runCmd, dockerDaemonJSONPath, image)
}

func dockerPullWith(cmd cmdFunc, daemonPath, image string) (string, error) {
	var log strings.Builder
	// pull 前补 daemon 镜像配置：socket 激活的 daemon 拉起时读到；
	// 补不上（用户配置/权限）不拦 pull，前缀重试仍在。
	if changed, err := ensureDockerRegistryMirrors(daemonPath); err != nil {
		log.WriteString(fmt.Sprintf("[docker] registry-mirrors 未写入: %v\n", err))
	} else if changed {
		log.WriteString("[docker] 已写入 registry-mirrors 国内镜像配置\n")
	}
	out, err := cmd(15*time.Minute, nil, "docker", "pull", image)
	if err == nil {
		return tailString(log.String()+out, 8000), nil
	}
	log.WriteString(out)
	// daemon 没起来换镜像没用，直接报。
	if strings.Contains(out, "Cannot connect to the Docker daemon") {
		return tailString(log.String(), 8000), err
	}
	for _, ref := range dockerMirrorRefs(image) {
		log.WriteString(fmt.Sprintf("[docker] 改用镜像 %s 重试\n", ref))
		mout, merr := cmd(10*time.Minute, nil, "docker", "pull", ref)
		log.WriteString(mout)
		if merr != nil {
			err = merr
			continue
		}
		tout, terr := cmd(time.Minute, nil, "docker", "tag", ref, dockerTagTarget(image))
		log.WriteString(tout)
		if terr != nil {
			err = terr
			continue
		}
		// 去掉镜像前缀 tag，镜像列表只留原名（层不删）。
		_, _ = cmd(time.Minute, nil, "docker", "rmi", ref)
		return tailString(log.String(), 8000), nil
	}
	return tailString(log.String(), 8000), err
}

// ---- binary ----

// gh-proxy 前缀镜像（2026-12-13 实测 frp release 资产经两家
// 前缀均 206 可达）。顺序即尝试顺序，直连最后兜底。
var ghProxyPrefixes = []string{
	"https://gh-proxy.com/",
	"https://githubproxy.cc/",
}

type downloadAttempt struct {
	url     string
	timeout time.Duration
}

// binaryDownloadAttempts：GitHub 资产先镜像后直连（镜像各 4 分钟，
// 死镜像不拖满；直连保留原 10 分钟）；非 GitHub 只直连。
func binaryDownloadAttempts(rawURL string) []downloadAttempt {
	if !strings.HasPrefix(rawURL, "https://github.com/") {
		return []downloadAttempt{{rawURL, 10 * time.Minute}}
	}
	attempts := make([]downloadAttempt, 0, len(ghProxyPrefixes)+1)
	for _, p := range ghProxyPrefixes {
		attempts = append(attempts, downloadAttempt{p + rawURL, 4 * time.Minute})
	}
	return append(attempts, downloadAttempt{rawURL, 10 * time.Minute})
}

// downloadBinary 逐条尝试下载并做 SHA256 钉版校验：网络失败、
// 非 200、校验不过都换下一条；全部失败才报错。校验标准与
// 直连时代完全一致，镜像只是传输路径，不放宽信任。
func downloadBinary(e store.Entry, client *http.Client, attempts []downloadAttempt) ([]byte, error) {
	var lastErr error
	for _, a := range attempts {
		ctx, cancel := context.WithTimeout(context.Background(), a.timeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			lastErr = fmt.Errorf("下载失败（%s）: %w", a.url, err)
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("下载失败（%s）: HTTP %d", a.url, resp.StatusCode)
			continue
		}
		if rerr != nil {
			lastErr = rerr
			continue
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != e.SHA256 {
			lastErr = fmt.Errorf("SHA256 校验失败（%s），已拒绝安装（期望 %s）", a.url, e.SHA256)
			continue
		}
		return data, nil
	}
	return nil, lastErr
}
