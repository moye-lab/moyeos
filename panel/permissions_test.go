package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDeployPermissionModes 钉死逐目录权限（security-audit 权限表）：
// unit 声明与镜像/安装脚本 chmod 必须对齐，且无 777。
func TestDeployPermissionModes(t *testing.T) {
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join("..", rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	netd := read("deploy/moyeos-netd.service")
	for _, want := range []string{
		"RuntimeDirectoryMode=0750",
		"StateDirectoryMode=0700",
		"ConfigurationDirectoryMode=0750",
		"User=root", "Group=moyeos",
	} {
		if !strings.Contains(netd, want) {
			t.Errorf("moyeos-netd.service missing %q", want)
		}
	}
	panel := read("deploy/moyeos-panel.service")
	for _, want := range []string{
		"StateDirectoryMode=0710", "User=moyeos-panel", "Group=moyeos",
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("moyeos-panel.service missing %q", want)
		}
	}
	build := read("image/build-disk-image.sh")
	for _, want := range []string{
		"chmod 750 /etc/moyeos", "chmod 710 /etc/moyeos/apps",
		"chmod 710 /var/lib/moyeos", "chmod 700 /var/lib/moyeos-netd",
		"10-moyeos-unmanaged.conf",
	} {
		if !strings.Contains(build, want) {
			t.Errorf("build-disk-image.sh missing %q", want)
		}
	}
	install := read("panel/install.sh")
	for _, want := range []string{
		"install -d -m 0750 -o root -g moyeos /etc/moyeos",
		"10-moyeos-unmanaged.conf",
	} {
		if !strings.Contains(install, want) {
			t.Errorf("install.sh missing %q", want)
		}
	}
	for _, rel := range []string{
		"deploy/moyeos-netd.service", "deploy/moyeos-panel.service",
		"deploy/moyeos-dnsmasq.service", "deploy/moyeos-nftables.service",
		"panel/install.sh", "image/build-disk-image.sh",
	} {
		if strings.Contains(read(rel), "777") {
			t.Errorf("%s must not contain 777 permissions", rel)
		}
	}
}
