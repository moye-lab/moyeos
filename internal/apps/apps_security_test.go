package apps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 审计：manifest 字段进入 .desktop/systemd unit，换行即注入。
func TestManifestInjectionRejected(t *testing.T) {
	base := Manifest{ID: "evil-app", Name: "Evil", Version: "1.0.0", Exec: "evil-app"}
	for _, mutate := range []func(*Manifest){
		func(m *Manifest) { m.Name = "Evil\nExec=/bin/sh" },
		func(m *Manifest) { m.Description = "x\n[Service]\nExecStart=/bin/sh" },
		func(m *Manifest) { m.Version = "1.0\nExecStart=/bin/sh" },
		func(m *Manifest) {
			m.Service = &Service{Exec: "evil-app", Args: []string{"--daemon\nExecStart=/bin/sh"}}
		},
		func(m *Manifest) {
			m.Service = &Service{Exec: "evil-app", Args: []string{"a b"}}
		},
	} {
		m := base
		mutate(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("injection manifest accepted: %+v", m)
		}
	}
	ok := base
	ok.Service = &Service{Exec: "evil-app", Args: []string{"--daemon"}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid manifest rejected: %v", err)
	}
}

// bundle 内符号链接不允许被复制安装。
func TestInstallRejectsSymlinkProgram(t *testing.T) {
	prefix := t.TempDir()
	m := NewManager(prefix)
	m.Systemctl = func(args ...string) error { return nil }
	man := Manifest{ID: "link-app", Name: "Link", Version: "1.0.0", Exec: "link-app"}
	writeBundle(t, m.BundleDir, man)
	prog := filepath.Join(m.BundleDir, man.ID, man.Exec)
	if err := os.Remove(prog); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", prog); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(man.ID); err == nil {
		t.Error("symlink program installed")
	}
}

// stage5 bundle 校验：哈希不符、夹带未声明文件、超大文件都拒。
func TestVerifyBundleRejectsTamperAndExtras(t *testing.T) {
	prefix := t.TempDir()
	m := NewManager(prefix)
	m.Systemctl = func(args ...string) error { return nil }
	man := Manifest{ID: "hash-app", Name: "Hash", Version: "1.0.0", Exec: "hash-app",
		Files: map[string]string{"hash-app": "0000000000000000000000000000000000000000000000000000000000000000"}}
	writeBundle(t, m.BundleDir, man)
	if _, err := m.Install(man.ID); err == nil {
		t.Error("sha256 mismatch bundle installed")
	}
	// 夹带未声明文件
	man2 := Manifest{ID: "extra-app", Name: "Extra", Version: "1.0.0", Exec: "extra-app"}
	writeBundle(t, m.BundleDir, man2)
	if err := os.WriteFile(filepath.Join(m.BundleDir, man2.ID, "evil.sh"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(man2.ID); err == nil {
		t.Error("bundle with undeclared extra file installed")
	}
	// 官方 bundle 清单哈希必须与仓库文件一致（防改脚本忘刷哈希）
	for _, app := range []string{"moyeos-hello", "moyeos-mihomo-manager",
		"moyeos-docker-manager", "moyeos-adguard-manager", "moyeos-wireguard-manager"} {
		dir := filepath.Join("..", "..", "apps", app)
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Skipf("repo bundle not present: %v", err)
		}
		var rm Manifest
		if err := json.Unmarshal(raw, &rm); err != nil {
			t.Fatal(err)
		}
		if len(rm.Files) == 0 {
			t.Errorf("%s: manifest files empty; run image/gen-bundle-hashes.py", app)
		}
		if err := verifyBundle(dir, rm); err != nil {
			t.Errorf("%s: shipped bundle fails verify: %v", app, err)
		}
	}
}
