package store

// store/catalog.json 是远程签名索引的源文件，必须与内置 Go 目录
// 逐条一致且验签通过；漂移会让远程索引状态撒谎或目录对不上。
// 改目录后须同步 catalog.json 并用签名私钥重签（见 panel/store.go
// 的 storePubKeyB64 对应私钥，仓库外保管）。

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
	var doc struct {
		Categories []string `json:"categories"`
		Items      []Entry  `json:"items"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse catalog.json: %v", err)
	}
	if len(doc.Items) != len(Catalog) {
		t.Fatalf("catalog.json %d items, Go catalog %d", len(doc.Items), len(Catalog))
	}
	for i, e := range Catalog {
		want, _ := json.Marshal(e)
		got, _ := json.Marshal(doc.Items[i])
		if !bytes.Equal(want, got) {
			t.Fatalf("item %d drift:\n json %s\n go   %s", i, got, want)
		}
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
