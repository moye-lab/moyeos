package store

// store/catalog.json 是远程签名索引的源文件：验签必须通过；
// 内置 Go 目录的每条都必须在索引里逐字段一致（展示+安装
// 规格）；索引可以多出远程独有条目（在线更新的新应用，
// 内置目录没有、靠验签索引下发），但每条都必须通过
// ValidateRemoteEntry。改目录后须同步 catalog.json 并用签名
// 私钥重签（见 panel/store.go 的 storePubKeyB64 对应私钥，
// 仓库外保管）。

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const storePubKeyB64 = "LPHIsGrNpIo2uqOO35H4gdL6w4nVjPH2TAe06IM5qyc="

func TestCatalogJSONSyncAndSignature(t *testing.T) {
	data, err := os.ReadFile("../../store/catalog.json")
	if err != nil {
		t.Fatalf("read catalog.json: %v", err)
	}
	sigB64, err := os.ReadFile("../../store/catalog.json.sig")
	if err != nil {
		t.Fatalf("read catalog.json.sig: %v", err)
	}
	pub, err := base64.StdEncoding.DecodeString(storePubKeyB64)
	if err != nil {
		t.Fatalf("pubkey: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil {
		t.Fatalf("sig b64: %v", err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), data, sig) {
		t.Fatal("catalog.json signature invalid; re-sign after catalog changes")
	}
	var doc RemoteCatalog
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse catalog.json: %v", err)
	}
	if err := ValidateRemoteCatalog(&doc); err != nil {
		t.Fatalf("catalog.json structure: %v", err)
	}
	if doc.CatalogVersion < 2 {
		t.Fatalf("catalog_version %d, want >= 2", doc.CatalogVersion)
	}
	byID := map[string]RemoteEntry{}
	for _, it := range doc.Items {
		byID[it.ID] = it
		if it.Kind != "bundle" {
			if err := ValidateRemoteEntry(it); err != nil {
				t.Fatalf("remote entry %s invalid: %v", it.ID, err)
			}
		}
	}
	for _, e := range Catalog {
		got, ok := byID[e.ID]
		if !ok {
			t.Fatalf("bundled %s missing from catalog.json", e.ID)
		}
		want, _ := json.Marshal(EntryToRemote(e))
		gotJSON, _ := json.Marshal(got)
		if !bytes.Equal(want, gotJSON) {
			t.Fatalf("item %s drift:\n json %s\n go   %s", e.ID, gotJSON, want)
		}
	}
	// apt-btop 是远程独有条目：证明在线索引能下发内置目录没有
	// 的新应用。若将来把它收进内置目录，同步改这里。
	if _, ok := ByID("apt-btop"); ok {
		t.Fatal("apt-btop 已进内置目录，请更新本测试的远程独有断言")
	}
	btop, ok := byID["apt-btop"]
	if !ok || btop.Kind != "apt" || btop.Package != "btop" {
		t.Fatalf("apt-btop remote-only entry missing/wrong: %+v", btop)
	}
	cats := Categories()
	if len(doc.Categories) != len(cats) {
		t.Fatalf("categories drift: %v vs %v", doc.Categories, cats)
	}
	for i := range cats {
		if doc.Categories[i] != cats[i] {
			t.Fatalf("categories drift: %v vs %v", doc.Categories, cats)
		}
	}
}
