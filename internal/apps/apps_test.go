package apps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeBundle(t *testing.T, bundleDir string, man Manifest) {
	t.Helper()
	dir := filepath.Join(bundleDir, man.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(man)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, man.Exec), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if man.Icon != "" {
		if err := os.WriteFile(filepath.Join(dir, man.Icon), []byte("PNG"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInstallUninstallLifecycle(t *testing.T) {
	prefix := t.TempDir()
	m := NewManager(prefix)
	var calls []string
	m.Systemctl = func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	if err := os.MkdirAll(m.DesktopHome, 0o755); err != nil {
		t.Fatal(err)
	}
	hello := Manifest{ID: "moyeos-hello", Name: "MoyeOS Hello", Version: "0.1.0",
		Description: "sample", Icon: "icon.png", Exec: "moyeos-hello",
		Service:     &Service{Exec: "moyeos-hello", Args: []string{"--daemon"}},
		Permissions: []string{"desktop", "service"}}
	other := Manifest{ID: "other-app", Name: "Other", Version: "1.0.0", Exec: "other-app"}
	writeBundle(t, m.BundleDir, hello)
	writeBundle(t, m.BundleDir, other)

	e, err := m.Install("moyeos-hello")
	if err != nil {
		t.Fatal(err)
	}
	if e.ProgramPath != "/usr/local/lib/moyeos/apps/moyeos-hello/moyeos-hello" {
		t.Errorf("program path %s", e.ProgramPath)
	}
	for _, p := range []string{
		filepath.Join(prefix, "usr/local/lib/moyeos/apps/moyeos-hello/moyeos-hello"),
		filepath.Join(prefix, "usr/share/applications/moyeos-hello.desktop"),
		filepath.Join(prefix, "etc/skel/Desktop/moyeos-hello.desktop"),
		filepath.Join(prefix, "home/moye/Desktop/moyeos-hello.desktop"),
		filepath.Join(prefix, "usr/share/icons/hicolor/512x512/apps/moyeos-hello.png"),
		filepath.Join(prefix, "etc/systemd/system/moyeos-app-moyeos-hello.service"),
		filepath.Join(prefix, "etc/moyeos/apps/moyeos-hello"),
		filepath.Join(prefix, "var/lib/moyeos/apps/moyeos-hello"),
		filepath.Join(prefix, "var/log/moyeos/apps/moyeos-hello"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	joined := strings.Join(calls, ";")
	if !strings.Contains(joined, "enable --now moyeos-app-moyeos-hello.service") {
		t.Errorf("systemctl calls %v", calls)
	}
	if _, err := m.Install("other-app"); err != nil {
		t.Fatal(err)
	}
	// 用户数据写入 hello 数据目录，卸载默认保留
	dataFile := filepath.Join(prefix, "var/lib/moyeos/apps/moyeos-hello/user.txt")
	_ = os.WriteFile(dataFile, []byte("keep"), 0o644)

	if err := m.Uninstall("moyeos-hello", false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(prefix, "usr/local/lib/moyeos/apps/moyeos-hello"),
		filepath.Join(prefix, "usr/share/applications/moyeos-hello.desktop"),
		filepath.Join(prefix, "home/moye/Desktop/moyeos-hello.desktop"),
		filepath.Join(prefix, "etc/systemd/system/moyeos-app-moyeos-hello.service"),
	} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("should be removed: %s", p)
		}
	}
	if _, err := os.Stat(dataFile); err != nil {
		t.Error("user data must be kept on uninstall without purge")
	}
	if _, err := os.Stat(filepath.Join(prefix, "usr/local/lib/moyeos/apps/other-app/other-app")); err != nil {
		t.Error("other app must be untouched")
	}
	list, err := m.List()
	if err != nil || len(list) != 1 || list[0].Manifest.ID != "other-app" {
		t.Errorf("list after uninstall: %+v %v", list, err)
	}
	// 重装后 purge 卸载清数据
	if _, err := m.Install("moyeos-hello"); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall("moyeos-hello", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dataFile); !os.IsNotExist(err) {
		t.Error("purge must remove data")
	}
}

func TestRejectsTraversalAndBadManifest(t *testing.T) {
	m := NewManager(t.TempDir())
	m.Systemctl = func(args ...string) error { return nil }
	for _, id := range []string{"../etc", "a/b", "UPPER", "", "-x"} {
		if _, err := m.Install(id); err == nil {
			t.Errorf("install %q should fail", id)
		}
		if err := m.Uninstall(id, false); err == nil {
			t.Errorf("uninstall %q should fail", id)
		}
	}
	bad := Manifest{ID: "bad-app", Name: "Bad", Version: "1", Exec: "../evil"}
	writeBundle(t, m.BundleDir, Manifest{ID: "bad-app", Name: "Bad", Version: "1", Exec: "bad-app"})
	raw, _ := json.Marshal(bad)
	_ = os.WriteFile(filepath.Join(m.BundleDir, "bad-app", "manifest.json"), raw, 0o644)
	if _, err := m.Install("bad-app"); err == nil {
		t.Error("path traversal exec should fail")
	}
}

func TestPreinstalledCannotUninstall(t *testing.T) {
	m := NewManager(t.TempDir())
	m.Systemctl = func(args ...string) error { return nil }
	man := Manifest{ID: "moyeos-center", Name: "MoyeOS Center", Version: "0.4.0", Exec: "moyeos-center"}
	if _, err := m.RegisterExisting(man, "/usr/local/bin/moyeos-center"); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall("moyeos-center", false); err == nil {
		t.Error("preinstalled app uninstall should fail")
	}
	list, _ := m.List()
	if len(list) != 1 || !list[0].Preinstalled {
		t.Errorf("registry %+v", list)
	}
}

// 桌面同步按 app id 幂等：Manager 只写编号正本一个图标；
// 存量重复（旧版 <id>.desktop、编号正本副本）在安装/升级时
// 当场清掉，升级/重装不产生第二个图标，卸载不留残图标。
func TestManagerDesktopIdempotent(t *testing.T) {
	prefix := t.TempDir()
	m := NewManager(prefix)
	m.Systemctl = func(args ...string) error { return nil }
	desk := filepath.Join(m.DesktopHome, "Desktop")
	if err := os.MkdirAll(desk, 0o755); err != nil {
		t.Fatal(err)
	}
	man := Manifest{ID: "moyeos-mihomo-manager", Name: "Mihomo Manager",
		Version: "1.0.0", Description: "mihomo", Icon: "icon.png",
		Exec: "moyeos-mihomo-manager"}
	writeBundle(t, m.BundleDir, man)
	// 存量重复：旧版 Install 写的 <id>.desktop + 编号正本副本，
	// 以及一个无关的桌面文件（不得误删）。
	legacy := "[Desktop Entry]\nType=Application\nName=Mihomo\nExec=/usr/local/lib/moyeos/apps/moyeos-mihomo-manager/moyeos-mihomo-manager\nX-MoyeOS-App-ID=moyeos-mihomo-manager\n"
	if err := os.WriteFile(filepath.Join(desk, "moyeos-mihomo-manager.desktop"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	dup := "[Desktop Entry]\nType=Application\nName=Mihomo\nExec=moyeos-launch moyeos-mihomo-manager\n"
	if err := os.WriteFile(filepath.Join(desk, "moyeos-03-mihomo-manager (1).desktop"), []byte(dup), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := "[Desktop Entry]\nType=Application\nName=Keep\nExec=true\n"
	if err := os.WriteFile(filepath.Join(desk, "keep.desktop"), []byte(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	countMihomo := func() []string {
		entries, _ := os.ReadDir(desk)
		var names []string
		for _, e := range entries {
			if strings.Contains(e.Name(), "mihomo") {
				names = append(names, e.Name())
			}
		}
		return names
	}
	if _, err := m.Install(man.ID); err != nil {
		t.Fatal(err)
	}
	if got := countMihomo(); len(got) != 1 || got[0] != "moyeos-03-mihomo-manager.desktop" {
		t.Fatalf("after install desktop mihomo entries = %v, want exactly canonical", got)
	}
	if _, err := os.Stat(filepath.Join(desk, "keep.desktop")); err != nil {
		t.Errorf("unrelated desktop file removed: %v", err)
	}
	// 升级（版本号变化）/重装：仍恰好一个，内容为编号正本格式。
	man.Version = "1.0.1"
	writeBundle(t, m.BundleDir, man)
	if _, err := m.Install(man.ID); err != nil {
		t.Fatal(err)
	}
	if got := countMihomo(); len(got) != 1 || got[0] != "moyeos-03-mihomo-manager.desktop" {
		t.Fatalf("after upgrade desktop mihomo entries = %v, want exactly canonical", got)
	}
	body, err := os.ReadFile(filepath.Join(desk, "moyeos-03-mihomo-manager.desktop"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Exec=moyeos-launch moyeos-mihomo-manager\n") {
		t.Errorf("canonical entry content:\n%s", body)
	}
	// Manager 不进 skel 桌面（未装不预置）。
	if _, err := os.Stat(filepath.Join(prefix, "etc/skel/Desktop/moyeos-mihomo-manager.desktop")); !os.IsNotExist(err) {
		t.Errorf("manager skel desktop entry should not exist, err=%v", err)
	}
	if err := m.Uninstall(man.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := countMihomo(); len(got) != 0 {
		t.Fatalf("after uninstall desktop mihomo entries = %v, want none", got)
	}
}
