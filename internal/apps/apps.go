// Package apps 实现 MoyeOS Phase 2 应用框架：应用清单（manifest）、
// 注册表与安装/卸载生命周期。
//
// 应用包形态（初期）：本地 bundle 目录
// <BundleDir>/<bundle-id>/manifest.json + 主程序 + 图标。
// 安装后生成桌面与菜单入口、独立配置/数据/日志目录，可选注册
// systemd 后台服务；卸载只移除该应用自身文件，默认保留配置与数据，
// 绝不触碰其他应用。特权调用方为 moyeos-netd（root），经白名单 IPC。
package apps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var idRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,63}$`)

func ValidID(id string) bool { return idRe.MatchString(id) }

type Service struct {
	Exec string   `json:"exec"`
	Args []string `json:"args,omitempty"`
}

// Manifest 是应用包规范的机器可读声明。
type Manifest struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Description  string   `json:"description,omitempty"`
	Icon         string   `json:"icon,omitempty"` // bundle 内文件名
	Exec         string   `json:"exec"`           // bundle 内主程序文件名
	Service      *Service `json:"service,omitempty"`
	Permissions  []string `json:"permissions,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
	// Files: bundle 内文件清单与 SHA256（1.0.2 stage5，04 §4）。
	// 安装时逐文件校验；exec/icon/service.exec 必须在清单内。
	// 这是完整性校验位，不是签名：签名设计见
	// docs/1.0.2/signing-design.md，第三方应用开放前必须先落地。
	Files map[string]string `json:"files,omitempty"`
}

func (m Manifest) Validate() error {
	if !ValidID(m.ID) {
		return fmt.Errorf("invalid app id %q", m.ID)
	}
	if m.Name == "" || m.Version == "" {
		return fmt.Errorf("app %s: name and version required", m.ID)
	}
	// Name/Description/Version 会原样进入 .desktop 与 systemd unit
	// 文件，Service.Args 以空格拼进 ExecStart：禁止控制字符/换行
	// （unit/desktop 注入）与含空白的参数（审计发现）。
	for _, f := range []string{m.Name, m.Description, m.Version} {
		if strings.ContainsAny(f, "\n\r\x00") {
			return fmt.Errorf("app %s: name/description/version must not contain control characters", m.ID)
		}
	}
	if m.Service != nil {
		for _, a := range m.Service.Args {
			if a == "" || strings.ContainsAny(a, " \t\n\r\x00\"") {
				return fmt.Errorf("app %s: invalid service arg %q", m.ID, a)
			}
		}
	}
	if m.Exec == "" || filepath.Base(m.Exec) != m.Exec {
		return fmt.Errorf("app %s: exec must be a plain filename", m.ID)
	}
	if m.Icon != "" && filepath.Base(m.Icon) != m.Icon {
		return fmt.Errorf("app %s: icon must be a plain filename", m.ID)
	}
	if m.Service != nil && (m.Service.Exec == "" || filepath.Base(m.Service.Exec) != m.Service.Exec) {
		return fmt.Errorf("app %s: service.exec must be a plain filename", m.ID)
	}
	for name, sum := range m.Files {
		if name == "" || filepath.Base(name) != name || name == "manifest.json" {
			return fmt.Errorf("app %s: files entry %q must be a plain filename", m.ID, name)
		}
		if len(sum) != 64 {
			return fmt.Errorf("app %s: files[%q] sha256 must be 64 hex chars", m.ID, name)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return fmt.Errorf("app %s: files[%q] sha256 not hex", m.ID, name)
		}
	}
	return nil
}

// Bundle 大小上限（04 §4）：防异常/恶意 bundle 撑爆磁盘或内存
// （copyFile 全量读入内存）。官方 Manager 是小脚本，64MiB 绰绰有余。
const (
	maxBundleFileBytes  = 32 << 20
	maxBundleTotalBytes = 64 << 20
	maxBundleFiles      = 64
)

// verifyBundle 安装前整包校验：目录内只能是 manifest.json + 清单
// 声明的文件（多一个就拒，防夹带），无符号链接/子目录，逐文件
// 大小上限 + SHA256 与 manifest.files 一致（声明了才查哈希；
// 官方 bundle 必须声明，见 apps/*/manifest.json 与
// image/gen-bundle-hashes.py）。
func verifyBundle(bundle string, man Manifest) error {
	entries, err := os.ReadDir(bundle)
	if err != nil {
		return err
	}
	if len(entries) > maxBundleFiles {
		return fmt.Errorf("bundle %s: too many files (%d > %d)", man.ID, len(entries), maxBundleFiles)
	}
	declared := map[string]bool{"manifest.json": true, man.Exec: true}
	if man.Icon != "" {
		declared[man.Icon] = true
	}
	if man.Service != nil {
		declared[man.Service.Exec] = true
	}
	for name := range man.Files {
		declared[name] = true
	}
	var total int64
	for _, e := range entries {
		if !declared[e.Name()] {
			return fmt.Errorf("bundle %s: undeclared file %q (not in manifest)", man.ID, e.Name())
		}
		fi, err := os.Lstat(filepath.Join(bundle, e.Name()))
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return fmt.Errorf("bundle %s: %q is not a regular file", man.ID, e.Name())
		}
		if fi.Size() > maxBundleFileBytes {
			return fmt.Errorf("bundle %s: %q too large (%d > %d)", man.ID, e.Name(), fi.Size(), maxBundleFileBytes)
		}
		total += fi.Size()
		if total > maxBundleTotalBytes {
			return fmt.Errorf("bundle %s: total size over %d bytes", man.ID, maxBundleTotalBytes)
		}
		if want, ok := man.Files[e.Name()]; ok {
			data, err := os.ReadFile(filepath.Join(bundle, e.Name()))
			if err != nil {
				return err
			}
			got := sha256.Sum256(data)
			if hex.EncodeToString(got[:]) != strings.ToLower(want) {
				return fmt.Errorf("bundle %s: %q sha256 mismatch (corrupt or tampered bundle)", man.ID, e.Name())
			}
		}
	}
	for name := range declared {
		if _, err := os.Lstat(filepath.Join(bundle, name)); err != nil {
			return fmt.Errorf("bundle %s: declared file %q missing", man.ID, name)
		}
	}
	return nil
}

// Entry 是注册表中的一条已安装应用记录。
type Entry struct {
	Manifest     Manifest `json:"manifest"`
	ProgramPath  string   `json:"program_path"` // 系统内绝对路径（不含 Prefix）
	InstalledAt  string   `json:"installed_at"`
	Preinstalled bool     `json:"preinstalled,omitempty"`
}

type registry struct {
	Apps []Entry `json:"apps"`
}

// Manager 管理应用生命周期。Prefix 为文件系统根前缀（生产为 ""，
// 测试为临时目录）；Systemctl 可注入以便测试。
type Manager struct {
	Prefix      string
	BundleDir   string // 默认 <Prefix>/usr/share/moyeos/bundles
	DesktopHome string // 默认 <Prefix>/home/moye
	Systemctl   func(args ...string) error
	mu          sync.Mutex
}

func NewManager(prefix string) *Manager {
	return &Manager{
		Prefix:      prefix,
		BundleDir:   filepath.Join(prefix, "usr/share/moyeos/bundles"),
		DesktopHome: filepath.Join(prefix, "home/moye"),
		Systemctl: func(args ...string) error {
			out, err := exec.Command("systemctl", args...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
			return nil
		},
	}
}

func (m *Manager) registryPath() string {
	return filepath.Join(m.Prefix, "var/lib/moyeos/apps/registry.json")
}
func (m *Manager) programDir(id string) string {
	return filepath.Join(m.Prefix, "usr/local/lib/moyeos/apps", id)
}
func (m *Manager) configDir(id string) string {
	return filepath.Join(m.Prefix, "etc/moyeos/apps", id)
}
func (m *Manager) dataDir(id string) string {
	return filepath.Join(m.Prefix, "var/lib/moyeos/apps", id)
}
func (m *Manager) logDir(id string) string {
	return filepath.Join(m.Prefix, "var/log/moyeos/apps", id)
}

// canonicalDesktopFile：四个 Manager 在桌面上的编号正本文件名
// （与 desktop/moyeos-launch refresh_icons、install-desktop.py
// DESKTOP_APPS 同步）。桌面同步按 app id 幂等：Manager 只写这个
// 文件，绝不再另写 ~/Desktop/<id>.desktop——此前 Install 写
// <id>.desktop、refresh_icons 写编号正本，首次安装靠状态组件
// 发现签名变化触发 refresh 去重；升级/重装签名不变、refresh
// 不跑，桌面就剩两个同名图标（真测）。
var canonicalDesktopFile = map[string]string{
	"moyeos-mihomo-manager":    "moyeos-03-mihomo-manager.desktop",
	"moyeos-docker-manager":    "moyeos-04-docker-manager.desktop",
	"moyeos-adguard-manager":   "moyeos-05-adguard-manager.desktop",
	"moyeos-wireguard-manager": "moyeos-06-wireguard-manager.desktop",
}

// homeDesktopPath 是该应用在桌面用户 ~/Desktop 里的唯一入口路径。
func (m *Manager) homeDesktopPath(id string) string {
	if fn, ok := canonicalDesktopFile[id]; ok {
		return filepath.Join(m.DesktopHome, "Desktop", fn)
	}
	return filepath.Join(m.DesktopHome, "Desktop", id+".desktop")
}

func (m *Manager) desktopPaths(id string) []string {
	paths := []string{
		filepath.Join(m.Prefix, "usr/share/applications", id+".desktop"),
	}
	if _, isManager := canonicalDesktopFile[id]; !isManager {
		// Manager 的桌面入口按安装状态由 refresh_icons 生成，
		// 不进 skel（新用户桌面不预置未装 Manager 的图标）。
		paths = append(paths,
			filepath.Join(m.Prefix, "etc/skel/Desktop", id+".desktop"))
	}
	paths = append(paths, m.homeDesktopPath(id))
	// 旧版 Install 写过的 ~/Desktop/<id>.desktop：卸载时一并清掉。
	if legacy := filepath.Join(m.DesktopHome, "Desktop", id+".desktop"); legacy != m.homeDesktopPath(id) {
		paths = append(paths, legacy)
	}
	return paths
}

// dedupeHomeDesktop 按 app id 清理 ~/Desktop 里的重复入口：
// keep 之外，凡 X-MoyeOS-App-ID=<id>（旧版 Install 写的）或
// Exec=moyeos-launch <id>（编号正本的副本）的 .desktop 一律删，
// 保证每个应用桌面上恰好一个图标。keep 为空表示全删（卸载）。
func (m *Manager) dedupeHomeDesktop(id, keep string) {
	desk := filepath.Join(m.DesktopHome, "Desktop")
	entries, err := os.ReadDir(desk)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".desktop") {
			continue
		}
		p := filepath.Join(desk, e.Name())
		if p == keep {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text := string(data)
		if strings.Contains(text, "X-MoyeOS-App-ID="+id+"\n") ||
			strings.Contains(text, "Exec=moyeos-launch "+id+"\n") {
			_ = os.Remove(p)
		}
	}
}
func (m *Manager) iconPath(id string) string {
	return filepath.Join(m.Prefix, "usr/share/icons/hicolor/512x512/apps", id+".png")
}
func (m *Manager) unitPath(id string) string {
	return filepath.Join(m.Prefix, "etc/systemd/system", "moyeos-app-"+id+".service")
}

func (m *Manager) loadRegistry() (registry, error) {
	data, err := os.ReadFile(m.registryPath())
	if os.IsNotExist(err) {
		return registry{Apps: []Entry{}}, nil
	}
	if err != nil {
		return registry{}, err
	}
	var r registry
	if err := json.Unmarshal(data, &r); err != nil {
		return registry{}, fmt.Errorf("parse app registry: %w", err)
	}
	if r.Apps == nil {
		r.Apps = []Entry{}
	}
	return r, nil
}

func (m *Manager) saveRegistry(r registry) error {
	sort.Slice(r.Apps, func(i, j int) bool { return r.Apps[i].Manifest.ID < r.Apps[j].Manifest.ID })
	// /var/lib/moyeos/apps 为 0710 root:moyeos（仅穿越，见
	// security-audit 权限表）；MkdirAll 不改已存在目录。
	if err := os.MkdirAll(filepath.Dir(m.registryPath()), 0o710); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.registryPath() + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.registryPath())
}

func (m *Manager) List() ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.loadRegistry()
	if err != nil {
		return nil, err
	}
	sort.Slice(r.Apps, func(i, j int) bool { return r.Apps[i].Manifest.ID < r.Apps[j].Manifest.ID })
	return r.Apps, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	// bundle 内文件不允许是符号链接（防指向 bundle 外文件被以
	// 0755 复制安装，审计收紧）。
	if fi, err := os.Lstat(src); err != nil {
		return err
	} else if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", src)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

var shortNames = map[string]string{
	"moyeos-center":            "Center",
	"moyeos-mihomo-manager":    "Mihomo",
	"moyeos-docker-manager":    "Docker",
	"moyeos-adguard-manager":   "AdGuard",
	"moyeos-wireguard-manager": "WireGuard",
	"moyeos-hello":             "Hello",
}

// desktopEntry: short=true 时桌面图标用短名防截断，菜单保留全名。
func desktopEntry(man Manifest, programPath string, short bool) string {
	name := man.Name
	if short {
		if n, ok := shortNames[man.ID]; ok {
			name = n
		}
	}
	return fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nComment=%s\nExec=%s\nIcon=%s\nTerminal=false\nCategories=Network;\nX-MoyeOS-App-ID=%s\nX-MoyeOS-App-Version=%s\n",
		name, man.Description, programPath, "/usr/share/icons/hicolor/512x512/apps/"+man.ID+".png", man.ID, man.Version)
}

// managerDesktopEntry 是 Manager 编号正本入口的内容，与
// desktop/moyeos-launch refresh_icons 生成的逐字节一致（Exec 走
// moyeos-launch 统一启动器），两边谁写都不会让对方重写/另起一个。
func managerDesktopEntry(id string) string {
	name := shortNames[id]
	return fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nComment=%s Manager（已安装，点开管理）\nExec=moyeos-launch %s\nIcon=/usr/share/icons/hicolor/512x512/apps/%s.png\nTerminal=false\nCategories=Network;\n",
		name, name, id, id)
}

func (m *Manager) unitContent(man Manifest) string {
	args := ""
	if len(man.Service.Args) > 0 {
		args = " " + strings.Join(man.Service.Args, " ")
	}
	return fmt.Sprintf(`[Unit]
Description=%s (MoyeOS app %s)
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/lib/moyeos/apps/%s/%s%s
Environment=MOYEOS_APP_CONFIG=/etc/moyeos/apps/%s
Environment=MOYEOS_APP_DATA=/var/lib/moyeos/apps/%s
Environment=MOYEOS_APP_LOG=/var/log/moyeos/apps/%s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
`, man.Name, man.ID, man.ID, man.Service.Exec, args, man.ID, man.ID, man.ID)
}

// chownDesktopUser 把应用目录属主改为桌面用户 moye（存在时），
// 使独立窗口 GUI 能写自己的配置/数据；root 服务不受影响。
func chownDesktopUser(dir string) {
	u, err := user.Lookup("moye")
	if err != nil {
		return
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 == nil && err2 == nil {
		_ = os.Chown(dir, uid, gid)
	}
}

// chownMoyeosGroup 把目录属组改为 moyeos（存在时），使组内
// 桌面用户/panel 能按目录权限穿越；不存在时静默（测试环境）。
func chownMoyeosGroup(dir string) {
	g, err := user.LookupGroup("moyeos")
	if err != nil {
		return
	}
	if gid, err := strconv.Atoi(g.Gid); err == nil {
		_ = os.Chown(dir, -1, gid)
	}
}

// ensureAppDirs 按目录定权限创建应用配置/数据/日志目录
// （docs/security-audit.md 权限表，不一刀切 0755）：
//   - /etc/moyeos 0750 root:moyeos，/etc/moyeos/apps 0710
//   - /var/lib/moyeos 0710、/var/lib/moyeos/apps 0710
//     （0710 = 仅穿越不列目录，admin.json/registry 仍 0600）
//   - /var/log/moyeos/apps 0710
//   - 应用叶子目录 0750 属桌面用户 moye（GUI 需写自己的数据）
//
// 此前 /var/lib/moyeos 为 0700 panel 属主，moye 根本穿越不进
// 自己的应用数据目录；0710+moyeos 组修复且不放宽文件本身。
func (m *Manager) ensureAppDirs(id string) error {
	parents := []struct {
		path string
		mode os.FileMode
	}{
		{filepath.Join(m.Prefix, "etc/moyeos"), 0o750},
		{filepath.Join(m.Prefix, "etc/moyeos/apps"), 0o710},
		{filepath.Join(m.Prefix, "var/lib/moyeos"), 0o710},
		{filepath.Join(m.Prefix, "var/lib/moyeos/apps"), 0o710},
		{filepath.Join(m.Prefix, "var/log/moyeos"), 0o750},
		{filepath.Join(m.Prefix, "var/log/moyeos/apps"), 0o710},
	}
	for _, p := range parents {
		if err := os.MkdirAll(p.path, p.mode); err != nil {
			return err
		}
		// MkdirAll 不修正已存在目录（如镜像 umask 建出的 0770），
		// 显式 chmod/chgrp 对齐权限表。
		if err := os.Chmod(p.path, p.mode); err != nil {
			return err
		}
		chownMoyeosGroup(p.path)
	}
	for _, d := range []string{m.configDir(id), m.dataDir(id), m.logDir(id)} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o750); err != nil {
			return err
		}
		chownDesktopUser(d) // GUI（桌面用户）需写配置/数据
	}
	return nil
}

// Install 从 BundleDir/<bundleID> 安装（或升级）应用。
func (m *Manager) Install(bundleID string) (Entry, error) {
	if !ValidID(bundleID) {
		return Entry{}, fmt.Errorf("invalid bundle id %q", bundleID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bundle := filepath.Join(m.BundleDir, bundleID)
	raw, err := os.ReadFile(filepath.Join(bundle, "manifest.json"))
	if err != nil {
		return Entry{}, fmt.Errorf("read bundle manifest: %w", err)
	}
	var man Manifest
	if err := json.Unmarshal(raw, &man); err != nil {
		return Entry{}, fmt.Errorf("parse bundle manifest: %w", err)
	}
	if err := man.Validate(); err != nil {
		return Entry{}, err
	}
	if man.ID != bundleID {
		return Entry{}, fmt.Errorf("bundle id %q != manifest id %q", bundleID, man.ID)
	}
	if err := verifyBundle(bundle, man); err != nil {
		return Entry{}, err
	}
	programPath := "/usr/local/lib/moyeos/apps/" + man.ID + "/" + man.Exec
	if err := copyFile(filepath.Join(bundle, man.Exec), filepath.Join(m.programDir(man.ID), man.Exec), 0o755); err != nil {
		return Entry{}, fmt.Errorf("install program: %w", err)
	}
	if man.Service != nil && man.Service.Exec != man.Exec {
		if err := copyFile(filepath.Join(bundle, man.Service.Exec), filepath.Join(m.programDir(man.ID), man.Service.Exec), 0o755); err != nil {
			return Entry{}, fmt.Errorf("install service program: %w", err)
		}
	}
	if man.Icon != "" {
		if err := copyFile(filepath.Join(bundle, man.Icon), m.iconPath(man.ID), 0o644); err != nil {
			return Entry{}, fmt.Errorf("install icon: %w", err)
		}
	}
	if err := m.ensureAppDirs(man.ID); err != nil {
		return Entry{}, err
	}
	// 桌面/菜单入口按 app id 幂等：同一路径覆盖写（升级即替换），
	// Manager 的桌面入口只写编号正本且内容与 refresh_icons 逐字节
	// 一致，两个同步方不再互相制造第二个图标。
	type desktopFile struct {
		path  string
		entry string
		home  bool
	}
	files := []desktopFile{
		{filepath.Join(m.Prefix, "usr/share/applications", man.ID+".desktop"),
			desktopEntry(man, programPath, false), false}, // 菜单全名
	}
	if _, isManager := canonicalDesktopFile[man.ID]; isManager {
		files = append(files, desktopFile{m.homeDesktopPath(man.ID),
			managerDesktopEntry(man.ID), true})
	} else {
		files = append(files,
			desktopFile{filepath.Join(m.Prefix, "etc/skel/Desktop", man.ID+".desktop"),
				desktopEntry(man, programPath, true), false},
			desktopFile{m.homeDesktopPath(man.ID),
				desktopEntry(man, programPath, true), true})
	}
	for _, f := range files {
		if f.home {
			if _, err := os.Stat(m.DesktopHome); err != nil {
				continue // 桌面用户 home 不存在则跳过
			}
		}
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			return Entry{}, err
		}
		if err := os.WriteFile(f.path, []byte(f.entry), 0o755); err != nil {
			return Entry{}, err
		}
		if f.home {
			chownDesktopUser(f.path) // XFCE 桌面入口须属桌面用户才显示图标/可信
			// 存量重复入口（旧版 <id>.desktop、编号正本副本）当场清掉，
			// 升级/重装后桌面恰好一个图标，不等 refresh_icons 触发。
			m.dedupeHomeDesktop(man.ID, f.path)
			if m.Prefix == "" {
				// 预信任启动器，避免 XFCE「未信任的程序启动器」弹窗
				// gio metadata 需 session bus（gvfs-metadata），无 bus 时静默失败、
				// XFCE 仍弹「未信任的程序启动器」；经 dbus-run-session 写入。
				_ = exec.Command("runuser", "-u", "moye", "--", "dbus-run-session", "--", "gio", "set", f.path, "metadata::trusted", "true").Run()
			}
		}
	}
	if m.Prefix == "" {
		_ = exec.Command("gtk-update-icon-cache", "-f", "/usr/share/icons/hicolor").Run()
	}
	if man.Service != nil {
		if err := os.MkdirAll(filepath.Dir(m.unitPath(man.ID)), 0o755); err != nil {
			return Entry{}, err
		}
		if err := os.WriteFile(m.unitPath(man.ID), []byte(m.unitContent(man)), 0o644); err != nil {
			return Entry{}, err
		}
		if err := m.Systemctl("daemon-reload"); err != nil {
			return Entry{}, err
		}
		if err := m.Systemctl("enable", "--now", "moyeos-app-"+man.ID+".service"); err != nil {
			return Entry{}, err
		}
	}
	r, err := m.loadRegistry()
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Manifest: man, ProgramPath: programPath, InstalledAt: time.Now().Format(time.RFC3339)}
	found := false
	for i := range r.Apps {
		if r.Apps[i].Manifest.ID == man.ID {
			r.Apps[i] = e
			found = true
		}
	}
	if !found {
		r.Apps = append(r.Apps, e)
	}
	if err := m.saveRegistry(r); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// RegisterExisting 登记预装应用（如 Center）：不复制程序，只建目录与注册表项。
func (m *Manager) RegisterExisting(man Manifest, programPath string) (Entry, error) {
	if err := man.Validate(); err != nil {
		return Entry{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureAppDirs(man.ID); err != nil {
		return Entry{}, err
	}
	r, err := m.loadRegistry()
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Manifest: man, ProgramPath: programPath, InstalledAt: time.Now().Format(time.RFC3339), Preinstalled: true}
	found := false
	for i := range r.Apps {
		if r.Apps[i].Manifest.ID == man.ID {
			r.Apps[i] = e
			found = true
		}
	}
	if !found {
		r.Apps = append(r.Apps, e)
	}
	return e, m.saveRegistry(r)
}

// Uninstall 卸载应用。默认保留配置/数据/日志；purge=true 时一并删除。
// 预装应用拒绝卸载（系统组件）。
func (m *Manager) Uninstall(id string, purge bool) error {
	if !ValidID(id) {
		return fmt.Errorf("invalid app id %q", id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.loadRegistry()
	if err != nil {
		return err
	}
	idx := -1
	for i := range r.Apps {
		if r.Apps[i].Manifest.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("app %s not installed", id)
	}
	if r.Apps[idx].Preinstalled {
		return fmt.Errorf("app %s is preinstalled and cannot be uninstalled", id)
	}
	man := r.Apps[idx].Manifest
	if man.Service != nil {
		_ = m.Systemctl("disable", "--now", "moyeos-app-"+id+".service")
		_ = os.Remove(m.unitPath(id))
		_ = m.Systemctl("daemon-reload")
	}
	_ = os.RemoveAll(m.programDir(id))
	for _, p := range m.desktopPaths(id) {
		_ = os.Remove(p)
	}
	// 编号正本副本等存量重复入口一并清掉，卸载后桌面不留残图标。
	m.dedupeHomeDesktop(id, "")
	_ = os.Remove(m.iconPath(id))
	if purge {
		_ = os.RemoveAll(m.configDir(id))
		_ = os.RemoveAll(m.dataDir(id))
		_ = os.RemoveAll(m.logDir(id))
	}
	r.Apps = append(r.Apps[:idx], r.Apps[idx+1:]...)
	return m.saveRegistry(r)
}
