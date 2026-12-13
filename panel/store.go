package main

// 应用商店面板层：远程签名索引（双源）+ 内置目录合并、异步
// 任务进度。
//
// 索引来源顺序：Gitea 主源 → GitHub 备源。任一源拉到
// catalog.json + catalog.json.sig 且 ed25519 验签通过，该目录
// 就真正成为展示与可安装目录（同 id 替换内置、新条目追加、
// 内置条目保留），并缓存到磁盘。两源都连不上时用上次验签
// 通过的缓存并如实标注；签名无效/无签名则整份拒绝、回落
// 内置目录，绝不使用未验签内容。?refresh=1 绕过缓存 TTL
// 强制重新拉取。
//
// 安装安全：前端只能提交 id。panel 按 id 从已验签目录（或
// 缓存）解析条目经 IPC 传给 netd，netd 再做严格 schema 校验
// 后才按固定 argv 执行（见 internal/store/remote.go）。

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"moyeos/internal/ipc"
	"moyeos/internal/store"
)

type storeIndexSource struct {
	Name string // gitea|github
	URL  string
}

// 双源顺序即优先级；var 以便测试注入假服务器。
var storeIndexSources = []storeIndexSource{
	{Name: "gitea", URL: "https://git.edge97.dpdns.org/sg/moyeos/raw/branch/v1.0.2/store/catalog.json"},
	{Name: "github", URL: "https://raw.githubusercontent.com/moye-lab/moyeos/v1.0.2/store/catalog.json"},
}

// storePubKeyB64 是索引签名公钥；var 以便测试注入测试密钥对。
var storePubKeyB64 = "LPHIsGrNpIo2uqOO35H4gdL6w4nVjPH2TAe06IM5qyc="

// 缓存 TTL：TTL 内目录请求直接用已验签缓存，不等网络；
// ?refresh=1 或 TTL 过期才重新拉取。
const storeIndexCacheTTL = time.Hour

var storeIndexFetchTimeout = 5 * time.Second

type storeJob struct {
	ID      string `json:"id"`
	Op      string `json:"op"`
	AppID   string `json:"app_id"`
	State   string `json:"state"` // running|done|failed
	Log     string `json:"log,omitempty"`
	Error   string `json:"error,omitempty"`
	Started string `json:"started"`
}

var storeJobs sync.Map

// storeIndexResult 是一次索引解析的结果。Catalog 非 nil 表示
// 有一份已验签目录可用（刚拉的或缓存的）。
type storeIndexResult struct {
	State          string // verified|cached|cached-offline|unreachable-bundled|signature-invalid-bundled|unsigned-bundled
	Source         string // gitea|github|cache|bundled
	Origin         string // 缓存的原始来源（gitea|github），非缓存时同 Source
	SyncedAt       string // RFC3339，目录验签通过的时间
	CatalogVersion int
	Catalog        *store.RemoteCatalog
}

// storeIndexCacheFile 是落盘缓存：原始目录字节 + 签名，读回时
// 重新验签，缓存被篡改即弃用。
type storeIndexCacheFile struct {
	Source   string `json:"source"`
	SyncedAt string `json:"synced_at"`
	Catalog  string `json:"catalog"` // 原始 catalog.json 文本
	Sig      string `json:"sig"`     // base64 ed25519 签名
}

func storeIndexCachePath() string {
	return filepath.Join(storeDataDir(), "store-index-cache.json")
}

func verifyStoreCatalog(data []byte, sigB64 string) (*store.RemoteCatalog, error) {
	pub, err := base64.StdEncoding.DecodeString(storePubKeyB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("内置公钥不合法")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pub), data, sig) {
		return nil, fmt.Errorf("签名无效")
	}
	var cat store.RemoteCatalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return nil, fmt.Errorf("目录解析失败: %w", err)
	}
	if err := store.ValidateRemoteCatalog(&cat); err != nil {
		return nil, err
	}
	return &cat, nil
}

func loadStoreIndexCache() (storeIndexResult, bool) {
	raw, err := os.ReadFile(storeIndexCachePath())
	if err != nil {
		return storeIndexResult{}, false
	}
	var cf storeIndexCacheFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		return storeIndexResult{}, false
	}
	cat, err := verifyStoreCatalog([]byte(cf.Catalog), cf.Sig)
	if err != nil {
		return storeIndexResult{}, false
	}
	return storeIndexResult{
		State: "cached", Source: "cache", Origin: cf.Source,
		SyncedAt: cf.SyncedAt, CatalogVersion: cat.CatalogVersion,
		Catalog: cat,
	}, true
}

func saveStoreIndexCache(source, syncedAt string, data []byte, sigB64 string) {
	cf := storeIndexCacheFile{Source: source, SyncedAt: syncedAt,
		Catalog: string(data), Sig: strings.TrimSpace(sigB64)}
	raw, err := json.Marshal(cf)
	if err != nil {
		return
	}
	if err := os.MkdirAll(storeDataDir(), 0o750); err != nil {
		return
	}
	tmp := storeIndexCachePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o640); err != nil {
		return
	}
	_ = os.Rename(tmp, storeIndexCachePath())
}

// fetchStoreSource 拉一个源的目录+签名并验签。失败分类：
// unreachable（网络/HTTP 错误）、unsigned（签名拉不到）、
// signature-invalid（签名或目录结构校验失败）。
func fetchStoreSource(src storeIndexSource) (storeIndexResult, string) {
	client := &http.Client{Timeout: storeIndexFetchTimeout}
	get := func(url string) ([]byte, error) {
		resp, err := client.Get(url)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}
	// 目录与签名并发拉：离线时只等一个超时，不串行等两个。
	type fetched struct {
		data []byte
		err  error
	}
	dataCh := make(chan fetched, 1)
	sigCh := make(chan fetched, 1)
	go func() { d, e := get(src.URL); dataCh <- fetched{d, e} }()
	go func() { d, e := get(src.URL + ".sig"); sigCh <- fetched{d, e} }()
	got := <-dataCh
	if got.err != nil {
		<-sigCh
		return storeIndexResult{}, "unreachable"
	}
	gotSig := <-sigCh
	if gotSig.err != nil {
		return storeIndexResult{}, "unsigned"
	}
	cat, err := verifyStoreCatalog(got.data, string(gotSig.data))
	if err != nil {
		return storeIndexResult{}, "signature-invalid"
	}
	now := time.Now().Format(time.RFC3339)
	saveStoreIndexCache(src.Name, now, got.data, string(gotSig.data))
	return storeIndexResult{
		State: "verified", Source: src.Name, Origin: src.Name,
		SyncedAt: now, CatalogVersion: cat.CatalogVersion, Catalog: cat,
	}, ""
}

// resolveStoreIndex 解析当前可用索引：TTL 内用已验签缓存，
// 否则按源顺序拉取；全连不上用缓存（标注 cached-offline），
// 签名类失败回落内置。refresh=true 绕过 TTL 强制拉取。
func resolveStoreIndex(refresh bool) storeIndexResult {
	cached, hasCache := loadStoreIndexCache()
	if hasCache && !refresh {
		if t, err := time.Parse(time.RFC3339, cached.SyncedAt); err == nil &&
			time.Since(t) < storeIndexCacheTTL {
			return cached
		}
	}
	failKind := "unreachable"
	for _, src := range storeIndexSources {
		res, kind := fetchStoreSource(src)
		if kind == "" {
			return res
		}
		// 签名类失败比连不上更严重，优先如实报告。
		if kind == "signature-invalid" || (kind == "unsigned" && failKind == "unreachable") {
			failKind = kind
		}
	}
	if failKind == "unreachable" && hasCache {
		cached.State = "cached-offline"
		return cached
	}
	return storeIndexResult{
		State: failKind + "-bundled", Source: "bundled", Origin: "bundled",
	}
}

func (s *server) storeCatalogHandler(w http.ResponseWriter, r *http.Request) {
	idx := resolveStoreIndex(r.URL.Query().Get("refresh") == "1")
	var remote []store.RemoteEntry
	if idx.Catalog != nil {
		remote = idx.Catalog.Items
	}
	var res map[string]any
	if err := s.netd.call(ipc.MethodStoreCatalog,
		ipc.StoreCatalogParams{Entries: remote}, &res); err != nil {
		// 内置目录编在二进制里，netd 不响应也必须能看全目录
		// （含已验签远程条目）；只是安装状态未知，如实标注，
		// 不再整页空白/503。
		res = localStoreCatalog(remote)
		res["warning"] = "netd 未响应（" + err.Error() + "），以下目录安装状态未知，安装操作暂不可用。"
	}
	res["index_state"] = idx.State
	res["index_source"] = idx.Source
	res["index_origin"] = idx.Origin
	res["index_synced_at"] = idx.SyncedAt
	res["synced_at"] = idx.SyncedAt
	res["catalog_version"] = idx.CatalogVersion
	res["source"] = idx.Source
	writeJSON(w, http.StatusOK, res)
}

// localStoreCatalog 在 panel 本地合并内置+远程（netd 不响应时
// 用，installed 未知=false）。
func localStoreCatalog(remote []store.RemoteEntry) map[string]any {
	type item struct {
		store.Entry
		Origin           string `json:"origin"`
		Installed        bool   `json:"installed"`
		InstalledVersion string `json:"installed_version,omitempty"`
	}
	merged, rejected := store.MergeCatalog(remote)
	items := make([]item, 0, len(merged))
	for _, m := range merged {
		items = append(items, item{Entry: m.Entry, Origin: m.Origin})
	}
	return map[string]any{
		"categories":       store.Categories(),
		"items":            items,
		"rejected_entries": rejected,
	}
}

// resolveStoreEntryForOp 按 id 解析安装条目：远程目录里有就
// 附带已验签条目给 netd；只有内置就只传 id；都没有返回
// false。先用缓存/TTL 解析，找不到再强制刷新一次（用户可能
// 刚在别处看到新条目）。
func resolveStoreEntryForOp(id string) (ipc.StoreParams, bool) {
	for _, refresh := range []bool{false, true} {
		idx := resolveStoreIndex(refresh)
		if idx.Catalog != nil {
			for _, e := range idx.Catalog.Items {
				if e.ID == id && e.Kind != "bundle" &&
					store.ValidateRemoteEntry(e) == nil {
					entry := e
					return ipc.StoreParams{ID: id, Entry: &entry}, true
				}
			}
		}
		if _, ok := store.ByID(id); ok {
			return ipc.StoreParams{ID: id}, true
		}
		if refresh {
			break
		}
		// 缓存里没有且非内置：强制刷新再找一次。
		if idx.Catalog != nil && idx.State == "verified" {
			break // 刚拉的目录里都没有，刷新也没用
		}
	}
	return ipc.StoreParams{}, false
}

func (s *server) storeOpHandler(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 前端只能提交 id；条目规格一律由 panel 从已验签目录
		// 解析，请求体里伪造的 entry 字段直接忽略。
		var req struct {
			ID string `json:"id"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.ID == "" {
			writeError(w, http.StatusBadRequest, "invalid_params", "缺少应用 id")
			return
		}
		params, ok := resolveStoreEntryForOp(req.ID)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found",
				"商店目录里没有 "+req.ID+"（远程索引未同步到该条目）")
			return
		}
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		job := &storeJob{ID: hex.EncodeToString(b), Op: op, AppID: req.ID,
			State: "running", Started: time.Now().Format(time.RFC3339)}
		storeJobs.Store(job.ID, job)
		method := map[string]string{"install": ipc.MethodStoreInstall,
			"uninstall": ipc.MethodStoreUninstall, "upgrade": ipc.MethodStoreUpgrade}[op]
		go func() {
			var res map[string]any
			err := s.netd.callTimeout(method, params, &res, 25*time.Minute)
			if err != nil {
				job.State = "failed"
				job.Error = err.Error()
				return
			}
			job.State = "done"
			if log, ok := res["log"].(string); ok {
				job.Log = log
			}
		}()
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *server) storeJobHandler(w http.ResponseWriter, r *http.Request) {
	v, ok := storeJobs.Load(r.URL.Query().Get("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func storeDataDir() string {
	if d := os.Getenv("MOYEOS_DATA_DIR"); d != "" {
		return d
	}
	return "/var/lib/moyeos"
}
