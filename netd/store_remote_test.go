package main

// netd 执行前最后一道校验：panel 附带的远程条目必须通过
// 严格 schema 才能执行；伪造/越界条目一律拒绝，且拒绝发生在
// 任何命令执行之前（这些用例若被放行会真跑 apt/docker）。

import (
	"encoding/json"
	"strings"
	"testing"

	"moyeos/internal/store"
)

func TestResolveStoreEntryRemote(t *testing.T) {
	good := store.RemoteEntry{ID: "apt-btop", Kind: "apt", Name: "btop",
		Desc: "资源监视器", Version: "Debian 仓库", Size: "约 2 MB",
		Category: store.CatSystem, Package: "btop"}
	e, err := resolveStoreEntry("apt-btop", &good)
	if err != nil || e.Package != "btop" {
		t.Fatalf("valid remote entry: %+v err %v", e, err)
	}
	// 内置 id 无条目附带照常解析；未知 id 拒绝。
	if _, err := resolveStoreEntry("apt-htop", nil); err != nil {
		t.Fatalf("bundled id: %v", err)
	}
	if _, err := resolveStoreEntry("apt-btop", nil); err == nil {
		t.Fatal("remote-only id without entry must be rejected")
	}
	bad := []store.RemoteEntry{
		{ID: "apt-evil", Kind: "apt", Name: "x", Desc: "x", Version: "1",
			Size: "1", Category: store.CatSystem, Package: "htop;rm -rf /"},
		{ID: "docker-evil", Kind: "docker", Name: "x", Desc: "x", Version: "1",
			Size: "1", Category: store.CatDocker, Image: "--privileged",
			Volumes: []string{"/:/host"}},
		{ID: "bin-evil", Kind: "binary", Name: "x", Desc: "x", Version: "1",
			Size: "1", Category: store.CatBinary, URL: "http://example.com/x",
			SHA256:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Archive: "raw"},
		{ID: "moyeos-center", Kind: "apt", Name: "x", Desc: "x", Version: "1",
			Size: "1", Category: store.CatSystem, Package: "htop"},
	}
	for _, b := range bad {
		entry := b
		if _, err := resolveStoreEntry(b.ID, &entry); err == nil {
			t.Fatalf("malicious entry %s accepted", b.ID)
		}
		// storeOp 也必须在执行前拒绝。
		s := &server{}
		if _, err := s.storeOp("install", b.ID, &entry); err == nil {
			t.Fatalf("storeOp accepted malicious entry %s", b.ID)
		}
	}
	// id 不一致拒绝（防拿 A 的验签条目装 B）。
	if _, err := resolveStoreEntry("apt-htop", &good); err == nil {
		t.Fatal("id mismatch must be rejected")
	}
}

func TestStoreCatalogMergesRemote(t *testing.T) {
	s := &server{}
	res := s.storeCatalog([]store.RemoteEntry{
		{ID: "apt-btop", Kind: "apt", Name: "btop", Desc: "资源监视器",
			Version: "Debian 仓库", Size: "约 2 MB",
			Category: store.CatSystem, Package: "btop"},
		{ID: "apt-evil", Kind: "apt", Name: "x", Desc: "x", Version: "1",
			Size: "1", Category: store.CatSystem, Package: "a;b"},
	})
	if res["rejected_entries"] != 1 {
		t.Fatalf("rejected_entries %v, want 1", res["rejected_entries"])
	}
	// 通过 JSON 形态断言条目集合，避免耦合内部 item 类型。
	rawBytes, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(rawBytes)
	if !strings.Contains(raw, `"id":"apt-btop"`) || !strings.Contains(raw, `"origin":"remote"`) {
		t.Fatalf("remote entry missing from netd catalog: %s", raw[:400])
	}
	if strings.Contains(raw, "apt-evil") {
		t.Fatal("invalid remote entry leaked into catalog")
	}
}
