package apps

import (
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
