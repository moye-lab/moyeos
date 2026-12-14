package store

// 远程签名索引（store/catalog.json）的条目模型与严格校验。
//
// 信任链：panel 拉取索引后用内置 ed25519 公钥验签，验签通过的
// 条目才合并进目录展示，并经 IPC 传给 netd 执行安装。netd 不
// 信任 panel 传来的字段本身——它对每条远程条目再做本文件的
// 严格 schema 校验（kind 白名单、包名/镜像/URL+SHA256/端口/卷
// 模式、无 shell 拼接面），校验不过一律拒绝。也就是说即使
// panel 被攻破或本地调用者伪造 IPC，netd 也只会执行与签名
// 目录同类别的固定 argv 安装，变不出任意命令。
//
// bundle 类不允许远程新增/覆盖：自带包的生命周期由本地签名
// bundle 决定，远程索引只能增改 apt/docker/binary 条目。

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// RemoteCatalog 是 store/catalog.json 的顶层结构。
type RemoteCatalog struct {
	CatalogVersion int           `json:"catalog_version"`
	Categories     []string      `json:"categories"`
	Items          []RemoteEntry `json:"items"`
}

// RemoteEntry 是远程索引里的一条：展示字段 + 安装规格。
// 与 Entry 的区别是安装规格字段参与 JSON（Entry 里它们是
// json:"-"，不下发给前端）。
type RemoteEntry struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // apt|docker|binary（远程不含 bundle）
	Name     string `json:"name"`
	Desc     string `json:"desc"`
	Version  string `json:"version"`
	Size     string `json:"size"`
	Source   string `json:"source,omitempty"` // 来源标签，须与 kind 对应（旧目录可缺省）
	Category string `json:"category"`
	Icon     string `json:"icon,omitempty"`
	Warning  string `json:"warning,omitempty"`
	// apt
	Package string `json:"package,omitempty"`
	// docker
	Image   string   `json:"image,omitempty"`
	Ports   []string `json:"ports,omitempty"`
	Volumes []string `json:"volumes,omitempty"`
	Env     []string `json:"env,omitempty"`
	// binary
	URL       string `json:"url,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Archive   string `json:"archive,omitempty"`
	InnerPath string `json:"inner_path,omitempty"`
	Unit      string `json:"unit,omitempty"`
}

func (r RemoteEntry) ToEntry() Entry {
	return Entry{
		ID: r.ID, Kind: r.Kind, Name: r.Name, Desc: r.Desc,
		Version: r.Version, Size: r.Size, Source: r.Source, Category: r.Category,
		Icon: r.Icon, Warning: r.Warning,
		Package: r.Package, Image: r.Image, Ports: r.Ports,
		Volumes: r.Volumes, Env: r.Env,
		URL: r.URL, SHA256: r.SHA256, Archive: r.Archive,
		InnerPath: r.InnerPath, Unit: r.Unit,
	}
}

// EntryToRemote 把内置条目转成远程索引形态（生成/同步校验用）。
func EntryToRemote(e Entry) RemoteEntry {
	return RemoteEntry{
		ID: e.ID, Kind: e.Kind, Name: e.Name, Desc: e.Desc,
		Version: e.Version, Size: e.Size, Source: e.Source, Category: e.Category,
		Icon: e.Icon, Warning: e.Warning,
		Package: e.Package, Image: e.Image, Ports: e.Ports,
		Volumes: e.Volumes, Env: e.Env,
		URL: e.URL, SHA256: e.SHA256, Archive: e.Archive,
		InnerPath: e.InnerPath, Unit: e.Unit,
	}
}

var (
	remoteIDRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
	aptPackageRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,127}$`)
	dockerImageRe   = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9.-]*(?::[0-9]{1,5})?/)?[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[0-9a-f]{64})?$`)
	portRe          = regexp.MustCompile(`^([0-9]{1,5}):([0-9]{1,5})(?:/(tcp|udp))?$`)
	volumeNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,127}$`)
	volumeTargetRe  = regexp.MustCompile(`^/[A-Za-z0-9_./-]{1,255}$`)
	envRe           = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}=[^\s]{0,256}$`)
	sha256Re        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	iconRe          = regexp.MustCompile(`^/usr/share/icons/hicolor/[0-9]+x[0-9]+/apps/[a-z0-9-]+\.png$`)
	innerPathRe     = regexp.MustCompile(`^[A-Za-z0-9_./+-]{1,255}$`)
	kindIDPrefix    = map[string]string{"apt": "apt-", "docker": "docker-", "binary": "bin-"}
	dockerSockMount = "/var/run/docker.sock:/var/run/docker.sock"
)

func cleanText(field, s string, max int) error {
	if s == "" {
		return fmt.Errorf("%s 为空", field)
	}
	if len([]rune(s)) > max {
		return fmt.Errorf("%s 过长", field)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s 含控制字符", field)
		}
	}
	return nil
}

// ValidateRemoteEntry 严格校验一条远程条目。panel 合并前与
// netd 执行前都调用；任何一项不过整条拒绝。
func ValidateRemoteEntry(r RemoteEntry) error {
	if !remoteIDRe.MatchString(r.ID) {
		return fmt.Errorf("id %q 不合法", r.ID)
	}
	prefix, ok := kindIDPrefix[r.Kind]
	if !ok {
		return fmt.Errorf("kind %q 不在远程白名单（apt|docker|binary）", r.Kind)
	}
	if !strings.HasPrefix(r.ID, prefix) || len(r.ID) <= len(prefix) {
		return fmt.Errorf("id %q 与 kind %q 前缀不符", r.ID, r.Kind)
	}
	if b, exists := ByID(r.ID); exists && b.Kind == "bundle" {
		return fmt.Errorf("远程条目不得覆盖内置 bundle %q", r.ID)
	}
	for _, f := range []struct {
		name, val string
		max       int
	}{
		{"name", r.Name, 64}, {"desc", r.Desc, 256},
		{"version", r.Version, 64}, {"size", r.Size, 32},
	} {
		if err := cleanText(f.name, f.val, f.max); err != nil {
			return err
		}
	}
	// 来源标签诚实校验：远程条目自报的来源必须与 kind 对应，
	// 在线下载不得冒充「系统预置」。旧目录可缺省，合并时按
	// kind 补齐（见 MergeCatalog）。
	if r.Source != "" && r.Source != SourceLabel(r.Kind) {
		return fmt.Errorf("source %q 与 kind %q 不符（应为 %q）", r.Source, r.Kind, SourceLabel(r.Kind))
	}
	if r.Warning != "" {
		if err := cleanText("warning", r.Warning, 256); err != nil {
			return err
		}
	}
	catOK := false
	for _, c := range Categories() {
		if r.Category == c {
			catOK = true
		}
	}
	if !catOK {
		return fmt.Errorf("category %q 不在白名单", r.Category)
	}
	if r.Icon != "" && !iconRe.MatchString(r.Icon) {
		return fmt.Errorf("icon %q 不合法", r.Icon)
	}
	if r.Unit != "" {
		return fmt.Errorf("远程条目不允许 unit")
	}
	// 跨 kind 字段必须为空，防规格混淆。
	switch r.Kind {
	case "apt":
		if r.Image != "" || len(r.Ports) > 0 || len(r.Volumes) > 0 || len(r.Env) > 0 ||
			r.URL != "" || r.SHA256 != "" || r.Archive != "" || r.InnerPath != "" {
			return fmt.Errorf("apt 条目含非 apt 安装字段")
		}
		if !aptPackageRe.MatchString(r.Package) {
			return fmt.Errorf("apt 包名 %q 不合法", r.Package)
		}
	case "docker":
		if r.Package != "" || r.URL != "" || r.SHA256 != "" || r.Archive != "" || r.InnerPath != "" {
			return fmt.Errorf("docker 条目含非 docker 安装字段")
		}
		if !dockerImageRe.MatchString(r.Image) {
			return fmt.Errorf("docker 镜像 %q 不合法", r.Image)
		}
		if len(r.Ports) > 16 || len(r.Volumes) > 16 || len(r.Env) > 16 {
			return fmt.Errorf("docker ports/volumes/env 过多")
		}
		for _, p := range r.Ports {
			m := portRe.FindStringSubmatch(p)
			if m == nil {
				return fmt.Errorf("端口映射 %q 不合法", p)
			}
			for _, n := range m[1:3] {
				v, _ := strconv.Atoi(n)
				if v < 1 || v > 65535 {
					return fmt.Errorf("端口映射 %q 超出范围", p)
				}
			}
		}
		for _, v := range r.Volumes {
			if v == dockerSockMount {
				continue // 唯一允许的宿主机 bind，且条目须带 warning 由目录作者负责
			}
			src, dst, found := strings.Cut(v, ":")
			if !found || !volumeNameRe.MatchString(src) ||
				!volumeTargetRe.MatchString(dst) || path.Clean(dst) != dst {
				return fmt.Errorf("卷映射 %q 不合法（远程只允许命名卷）", v)
			}
		}
		for _, e := range r.Env {
			if !envRe.MatchString(e) {
				return fmt.Errorf("env %q 不合法", e)
			}
		}
	case "binary":
		if r.Package != "" || r.Image != "" || len(r.Ports) > 0 || len(r.Volumes) > 0 || len(r.Env) > 0 {
			return fmt.Errorf("binary 条目含非 binary 安装字段")
		}
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
			return fmt.Errorf("binary URL %q 必须是无凭据的 https 地址", r.URL)
		}
		if !sha256Re.MatchString(r.SHA256) {
			return fmt.Errorf("binary sha256 必须是 64 位小写 hex")
		}
		switch r.Archive {
		case "raw":
			if r.InnerPath != "" {
				return fmt.Errorf("raw 二进制不应有 inner_path")
			}
		case "tar.gz", "zip":
			if !innerPathRe.MatchString(r.InnerPath) ||
				strings.HasPrefix(r.InnerPath, "/") ||
				path.Clean(r.InnerPath) != r.InnerPath ||
				strings.HasPrefix(r.InnerPath, "../") {
				return fmt.Errorf("inner_path %q 不合法", r.InnerPath)
			}
		default:
			return fmt.Errorf("archive %q 不在白名单（tar.gz|zip|raw）", r.Archive)
		}
	}
	return nil
}

// ValidateRemoteCatalog 校验索引顶层结构（条目逐条校验在合并时做，
// 单条坏只丢该条，不拖垮整份已验签目录）。
func ValidateRemoteCatalog(c *RemoteCatalog) error {
	if c.CatalogVersion < 1 {
		return fmt.Errorf("catalog_version 缺失或不合法")
	}
	if len(c.Items) == 0 || len(c.Items) > 500 {
		return fmt.Errorf("items 数量 %d 不合法", len(c.Items))
	}
	seen := map[string]bool{}
	for _, it := range c.Items {
		if seen[it.ID] {
			return fmt.Errorf("items 含重复 id %q", it.ID)
		}
		seen[it.ID] = true
	}
	return nil
}

// MergedItem 是合并后的一条目录项，Origin 标明来自内置还是远程索引。
type MergedItem struct {
	Entry
	Origin string `json:"origin"` // bundled|remote
}

// MergeCatalog 把已验签的远程条目合并进内置目录：同 id 替换
// （展示与安装规格都以远程为准），新 id 追加，内置条目保留。
// 校验不过的远程条目跳过并计数，绝不进入可安装集合。
func MergeCatalog(remote []RemoteEntry) (items []MergedItem, rejected int) {
	pos := map[string]int{}
	for _, e := range Catalog {
		pos[e.ID] = len(items)
		if e.Source == "" {
			e.Source = SourceLabel(e.Kind)
		}
		items = append(items, MergedItem{Entry: e, Origin: "bundled"})
	}
	for _, r := range remote {
		if r.Kind == "bundle" {
			// 索引里 bundle 条目只是展示副本，内置为准，静默跳过；
			// 远程冒充不存在的 bundle 则计为拒绝。
			if b, exists := ByID(r.ID); !exists || b.Kind != "bundle" {
				rejected++
			}
			continue
		}
		if err := ValidateRemoteEntry(r); err != nil {
			rejected++
			continue
		}
		mi := MergedItem{Entry: r.ToEntry(), Origin: "remote"}
		if mi.Source == "" {
			mi.Source = SourceLabel(mi.Kind)
		}
		if i, exists := pos[r.ID]; exists {
			items[i] = mi
		} else {
			pos[r.ID] = len(items)
			items = append(items, mi)
		}
	}
	return items, rejected
}
