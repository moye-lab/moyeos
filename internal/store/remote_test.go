package store

import "testing"

func validApt() RemoteEntry {
	return RemoteEntry{ID: "apt-btop", Kind: "apt", Name: "btop",
		Desc: "资源监视器", Version: "Debian 仓库", Size: "约 2 MB",
		Category: CatSystem, Package: "btop"}
}

func TestValidateRemoteEntry(t *testing.T) {
	docker := RemoteEntry{ID: "docker-demo", Kind: "docker", Name: "Demo",
		Desc: "演示", Version: "官方镜像", Size: "约 10 MB", Category: CatDocker,
		Image: "ghcr.io/example/demo:1.2", Ports: []string{"8085:80", "5353:53/udp"},
		Volumes: []string{"moyeos-demo:/data"}, Env: []string{"TZ=Asia/Shanghai"}}
	binary := RemoteEntry{ID: "bin-duf", Kind: "binary", Name: "duf",
		Desc: "磁盘用量", Version: "v0.8.1", Size: "约 5 MB", Category: CatBinary,
		URL:     "https://github.com/muesli/duf/releases/download/v0.8.1/duf_0.8.1_linux_amd64.tar.gz",
		SHA256:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Archive: "tar.gz", InnerPath: "duf"}
	for _, e := range []RemoteEntry{validApt(), docker, binary} {
		if err := ValidateRemoteEntry(e); err != nil {
			t.Fatalf("valid %s rejected: %v", e.ID, err)
		}
	}
	// 内置目录的非 bundle 条目转远程形态后也必须全部合法
	// （远程索引替换它们时不能被自己的校验挡下）。
	for _, e := range Catalog {
		if e.Kind == "bundle" {
			continue
		}
		if err := ValidateRemoteEntry(EntryToRemote(e)); err != nil {
			t.Fatalf("bundled %s as remote rejected: %v", e.ID, err)
		}
	}

	bad := []struct {
		name   string
		mutate func(*RemoteEntry)
		base   RemoteEntry
	}{
		{"apt shell injection", func(e *RemoteEntry) { e.Package = "btop;rm -rf /" }, validApt()},
		{"apt option injection", func(e *RemoteEntry) { e.Package = "-y" }, validApt()},
		{"apt empty package", func(e *RemoteEntry) { e.Package = "" }, validApt()},
		{"apt with image field", func(e *RemoteEntry) { e.Image = "evil:latest" }, validApt()},
		{"bundle kind", func(e *RemoteEntry) { e.Kind = "bundle" }, validApt()},
		{"override bundled bundle", func(e *RemoteEntry) { e.ID = "moyeos-center" }, validApt()},
		{"unknown category", func(e *RemoteEntry) { e.Category = "游戏" }, validApt()},
		{"id prefix mismatch", func(e *RemoteEntry) { e.ID = "docker-btop" }, validApt()},
		{"control char name", func(e *RemoteEntry) { e.Name = "btop\nrm" }, validApt()},
		{"docker option image", func(e *RemoteEntry) { e.Image = "--privileged" }, docker},
		{"docker image with space", func(e *RemoteEntry) { e.Image = "demo:latest --privileged" }, docker},
		{"docker host bind volume", func(e *RemoteEntry) { e.Volumes = []string{"/:/host"} }, docker},
		{"docker volume traversal", func(e *RemoteEntry) { e.Volumes = []string{"moyeos-demo:/data/../etc"} }, docker},
		{"docker bad port", func(e *RemoteEntry) { e.Ports = []string{"99999:80"} }, docker},
		{"docker port zero", func(e *RemoteEntry) { e.Ports = []string{"0:80"} }, docker},
		{"docker env newline", func(e *RemoteEntry) { e.Env = []string{"A=1\nB=2"} }, docker},
		{"binary http url", func(e *RemoteEntry) { e.URL = "http://example.com/duf.tar.gz" }, binary},
		{"binary url credentials", func(e *RemoteEntry) { e.URL = "https://user:pass@example.com/duf.tar.gz" }, binary},
		{"binary bad sha", func(e *RemoteEntry) { e.SHA256 = "xyz" }, binary},
		{"binary inner traversal", func(e *RemoteEntry) { e.InnerPath = "../duf" }, binary},
		{"binary bad archive", func(e *RemoteEntry) { e.Archive = "sh" }, binary},
		{"apt claims bundled source", func(e *RemoteEntry) { e.Source = SourceBundle }, validApt()},
		{"docker claims apt source", func(e *RemoteEntry) { e.Source = SourceApt }, docker},
	}
	for _, tc := range bad {
		e := tc.base
		// 深拷贝切片避免 mutate 污染 base
		e.Ports = append([]string(nil), tc.base.Ports...)
		e.Volumes = append([]string(nil), tc.base.Volumes...)
		e.Env = append([]string(nil), tc.base.Env...)
		tc.mutate(&e)
		if err := ValidateRemoteEntry(e); err == nil {
			t.Fatalf("%s: accepted, want rejection (%+v)", tc.name, e)
		}
	}
}

func TestMergeCatalogRemoteReplacesAndAdds(t *testing.T) {
	replacement := RemoteEntry{ID: "apt-htop", Kind: "apt", Name: "htop",
		Desc: "远程更新的描述", Version: "Debian 仓库", Size: "约 1 MB",
		Category: CatSystem, Package: "htop"}
	invalid := validApt()
	invalid.Package = "btop;id"
	items, rejected := MergeCatalog([]RemoteEntry{replacement, validApt(), invalid,
		{ID: "moyeos-center", Kind: "bundle", Name: "冒充", Desc: "x",
			Version: "9", Size: "1", Category: CatSystem}})
	if rejected != 1 {
		t.Fatalf("rejected %d, want 1 (only invalid apt)", rejected)
	}
	if len(items) != len(Catalog)+1 {
		t.Fatalf("merged %d, want bundled+1=%d", len(items), len(Catalog)+1)
	}
	byID := map[string]MergedItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if byID["apt-htop"].Origin != "remote" || byID["apt-htop"].Desc != "远程更新的描述" {
		t.Fatalf("replacement not applied: %+v", byID["apt-htop"])
	}
	if byID["apt-btop"].Origin != "remote" || byID["apt-btop"].Package != "btop" {
		t.Fatalf("remote-only entry missing: %+v", byID["apt-btop"])
	}
	if byID["moyeos-center"].Origin != "bundled" || byID["moyeos-center"].Kind != "bundle" {
		t.Fatalf("bundled bundle must survive remote: %+v", byID["moyeos-center"])
	}
	// 来源标签：旧远程条目缺省 source 时合并按 kind 补齐，
	// 内置条目同样带标签，前端每张卡都能显示来源。
	if byID["apt-htop"].Source != SourceApt || byID["apt-btop"].Source != SourceApt {
		t.Fatalf("remote source not filled: %q %q", byID["apt-htop"].Source, byID["apt-btop"].Source)
	}
	if byID["moyeos-center"].Source != SourceBundle {
		t.Fatalf("bundled source wrong: %q", byID["moyeos-center"].Source)
	}
	if byID["apt-git"].Origin != "bundled" {
		t.Fatalf("untouched bundled entry origin wrong: %+v", byID["apt-git"])
	}
}
