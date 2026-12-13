package main

// 远程签名索引双源测试：主源挂→备源、签名无效→内置、
// refresh 绕缓存、离线用缓存、远程新条目真正进目录且可解析
// 为可安装条目。全部用假服务器 + 测试密钥对，不碰真网络。

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moyeos/internal/store"
)

type fakeIndex struct {
	priv ed25519.PrivateKey
	// 可变目录内容（refresh 测试中途换版）
	catalog []byte
	sig     string
	hits    int
}

func makeCatalog(t *testing.T, version int, extra ...store.RemoteEntry) []byte {
	t.Helper()
	items := []store.RemoteEntry{}
	for _, e := range store.Catalog {
		items = append(items, store.EntryToRemote(e))
	}
	items = append(items, extra...)
	data, err := json.Marshal(store.RemoteCatalog{
		CatalogVersion: version, Categories: store.Categories(), Items: items})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func btopEntry() store.RemoteEntry {
	return store.RemoteEntry{ID: "apt-btop", Kind: "apt", Name: "btop",
		Desc: "资源监视器", Version: "Debian 仓库", Size: "约 2 MB",
		Category: store.CatSystem, Package: "btop"}
}

func (f *fakeIndex) setCatalog(data []byte) {
	f.catalog = data
	f.sig = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, data))
}

func (f *fakeIndex) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits++
		if strings.HasSuffix(r.URL.Path, ".sig") {
			_, _ = w.Write([]byte(f.sig))
			return
		}
		_, _ = w.Write(f.catalog)
	}))
}

// setupFakeIndex 注入测试密钥、数据目录与双源，返回恢复函数。
func setupFakeIndex(t *testing.T, sources []storeIndexSource) *fakeIndex {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	oldSources, oldPub := storeIndexSources, storePubKeyB64
	storeIndexSources = sources
	storePubKeyB64 = base64.StdEncoding.EncodeToString(pub)
	t.Setenv("MOYEOS_DATA_DIR", t.TempDir())
	t.Cleanup(func() { storeIndexSources, storePubKeyB64 = oldSources, oldPub })
	return &fakeIndex{priv: priv}
}

func deadSource(name string) storeIndexSource {
	// 127.0.0.1:1 立即拒绝连接，模拟主源不可达。
	return storeIndexSource{Name: name, URL: "http://127.0.0.1:1/store/catalog.json"}
}

func catalogResponse(t *testing.T, s *server, path string) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.storeCatalogHandler(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("parse: %v", err)
	}
	return res
}

func itemIDs(res map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, raw := range res["items"].([]any) {
		it := raw.(map[string]any)
		out[it["id"].(string)] = it
	}
	return out
}

func deadNetdServer(t *testing.T) *server {
	return &server{netd: &netdClient{socketPath: filepath.Join(t.TempDir(), "no-netd.sock")}}
}

func TestStoreIndexPrimaryDownFallsBackToGithub(t *testing.T) {
	f := setupFakeIndex(t, nil)
	f.setCatalog(makeCatalog(t, 2, btopEntry()))
	srv := f.server()
	defer srv.Close()
	storeIndexSources = []storeIndexSource{
		deadSource("gitea"),
		{Name: "github", URL: srv.URL + "/store/catalog.json"},
	}
	res := catalogResponse(t, deadNetdServer(t), "/api/v1/store/catalog")
	if res["index_state"] != "verified" || res["index_source"] != "github" {
		t.Fatalf("index state/source: %v %v", res["index_state"], res["index_source"])
	}
	if res["index_synced_at"] == "" || res["catalog_version"] != float64(2) {
		t.Fatalf("synced_at/version missing: %v %v", res["index_synced_at"], res["catalog_version"])
	}
	items := itemIDs(res)
	btop, ok := items["apt-btop"]
	if !ok || btop["origin"] != "remote" {
		t.Fatalf("remote-only apt-btop must appear: %v", btop)
	}
	if len(items) != len(store.Catalog)+1 {
		t.Fatalf("items %d want %d", len(items), len(store.Catalog)+1)
	}
	// 远程条目可解析为可安装参数（附带已验签条目给 netd）。
	params, ok := resolveStoreEntryForOp("apt-btop")
	if !ok || params.Entry == nil || params.Entry.Package != "btop" {
		t.Fatalf("apt-btop not installable: %+v ok=%v", params, ok)
	}
	// 缓存已落盘。
	if _, err := os.Stat(storeIndexCachePath()); err != nil {
		t.Fatalf("cache not saved: %v", err)
	}
}

func TestStoreIndexBadSignatureFallsBackToBundled(t *testing.T) {
	f := setupFakeIndex(t, nil)
	f.setCatalog(makeCatalog(t, 2, btopEntry()))
	f.sig = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	srv := f.server()
	defer srv.Close()
	storeIndexSources = []storeIndexSource{
		{Name: "gitea", URL: srv.URL + "/store/catalog.json"},
		{Name: "github", URL: srv.URL + "/store/catalog.json"},
	}
	res := catalogResponse(t, deadNetdServer(t), "/api/v1/store/catalog")
	if res["index_state"] != "signature-invalid-bundled" || res["index_source"] != "bundled" {
		t.Fatalf("index state/source: %v %v", res["index_state"], res["index_source"])
	}
	items := itemIDs(res)
	if _, ok := items["apt-btop"]; ok {
		t.Fatal("unverified remote entry leaked into catalog")
	}
	if len(items) != len(store.Catalog) {
		t.Fatalf("items %d want bundled %d", len(items), len(store.Catalog))
	}
	if _, ok := resolveStoreEntryForOp("apt-btop"); ok {
		t.Fatal("unverified entry must not be installable")
	}
}

func TestStoreIndexRefreshBypassesCache(t *testing.T) {
	f := setupFakeIndex(t, nil)
	f.setCatalog(makeCatalog(t, 2))
	srv := f.server()
	defer srv.Close()
	storeIndexSources = []storeIndexSource{
		{Name: "gitea", URL: srv.URL + "/store/catalog.json"},
		deadSource("github"),
	}
	s := deadNetdServer(t)
	res := catalogResponse(t, s, "/api/v1/store/catalog")
	if res["index_source"] != "gitea" {
		t.Fatalf("first fetch source %v", res["index_source"])
	}
	// 服务器换上带新条目的 v3；TTL 内普通请求仍用缓存。
	f.setCatalog(makeCatalog(t, 3, btopEntry()))
	res = catalogResponse(t, s, "/api/v1/store/catalog")
	if res["index_source"] != "cache" || res["index_origin"] != "gitea" {
		t.Fatalf("cache hit expected: %v/%v", res["index_source"], res["index_origin"])
	}
	if _, ok := itemIDs(res)["apt-btop"]; ok {
		t.Fatal("cache should not contain new entry yet")
	}
	// ?refresh=1 强制重拉，新条目出现。
	res = catalogResponse(t, s, "/api/v1/store/catalog?refresh=1")
	if res["index_source"] != "gitea" || res["catalog_version"] != float64(3) {
		t.Fatalf("refresh: %v v%v", res["index_source"], res["catalog_version"])
	}
	if _, ok := itemIDs(res)["apt-btop"]; !ok {
		t.Fatal("refreshed catalog must contain apt-btop")
	}
}

func TestStoreIndexOfflineUsesCache(t *testing.T) {
	f := setupFakeIndex(t, nil)
	f.setCatalog(makeCatalog(t, 2, btopEntry()))
	srv := f.server()
	storeIndexSources = []storeIndexSource{
		{Name: "gitea", URL: srv.URL + "/store/catalog.json"},
		deadSource("github"),
	}
	s := deadNetdServer(t)
	catalogResponse(t, s, "/api/v1/store/catalog")
	srv.Close()
	// 把缓存同步时间改老，绕过 TTL 触发真拉取（此时双源皆死）。
	raw, err := os.ReadFile(storeIndexCachePath())
	if err != nil {
		t.Fatal(err)
	}
	var cf storeIndexCacheFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		t.Fatal(err)
	}
	cf.SyncedAt = time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	raw, _ = json.Marshal(cf)
	if err := os.WriteFile(storeIndexCachePath(), raw, 0o640); err != nil {
		t.Fatal(err)
	}
	storeIndexSources = []storeIndexSource{deadSource("gitea"), deadSource("github")}
	res := catalogResponse(t, s, "/api/v1/store/catalog")
	if res["index_state"] != "cached-offline" || res["index_source"] != "cache" {
		t.Fatalf("offline cache: %v %v", res["index_state"], res["index_source"])
	}
	if _, ok := itemIDs(res)["apt-btop"]; !ok {
		t.Fatal("cached catalog must keep remote entry offline")
	}
	// 篡改缓存内容后验签失败，缓存弃用回落内置。
	cf.Catalog = strings.Replace(cf.Catalog, "btop", "evil", 1)
	raw, _ = json.Marshal(cf)
	if err := os.WriteFile(storeIndexCachePath(), raw, 0o640); err != nil {
		t.Fatal(err)
	}
	res = catalogResponse(t, s, "/api/v1/store/catalog")
	if res["index_source"] != "bundled" {
		t.Fatalf("tampered cache must be discarded: %v", res["index_source"])
	}
}

func TestStoreCatalogNetdDownStillListsBundled(t *testing.T) {
	setupFakeIndex(t, []storeIndexSource{deadSource("gitea"), deadSource("github")})
	res := catalogResponse(t, deadNetdServer(t), "/api/v1/store/catalog")
	if res["index_state"] != "unreachable-bundled" || res["index_source"] != "bundled" {
		t.Fatalf("index: %v %v", res["index_state"], res["index_source"])
	}
	if res["warning"] == "" || res["warning"] == nil {
		t.Fatal("netd-down warning missing")
	}
	items := itemIDs(res)
	if len(items) != len(store.Catalog) {
		t.Fatalf("items %d want %d", len(items), len(store.Catalog))
	}
	for id, it := range items {
		if it["installed"] != false {
			t.Fatalf("fallback must not claim %s installed", id)
		}
	}
}

func TestStoreOpRejectsForgedEntryFromClient(t *testing.T) {
	setupFakeIndex(t, []storeIndexSource{deadSource("gitea"), deadSource("github")})
	s := deadNetdServer(t)
	// 前端伪造 entry 想装任意包：panel 只认 id，目录里没有
	// apt-evil 即 404，伪造字段不生效。
	body := `{"id":"apt-evil","entry":{"id":"apt-evil","kind":"apt","name":"x","desc":"x","version":"1","size":"1","category":"系统与管理","package":"htop"}}`
	rec := httptest.NewRecorder()
	s.storeOpHandler("install")(rec,
		httptest.NewRequest(http.MethodPost, "/api/v1/store/install", strings.NewReader(body)))
	// decodeJSON 禁未知字段，伪造 entry 直接 400。
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("forged entry: status %d body %s", rec.Code, rec.Body.String())
	}
	// 只给未知 id 则是 404。
	rec = httptest.NewRecorder()
	s.storeOpHandler("install")(rec,
		httptest.NewRequest(http.MethodPost, "/api/v1/store/install",
			strings.NewReader(`{"id":"apt-evil"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown id: status %d body %s", rec.Code, rec.Body.String())
	}
}
