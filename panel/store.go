package main

// 应用商店面板层：目录（netd 安装状态 + 远程签名索引合并）、
// 异步任务进度。远程索引只增改展示信息，安装仍按内置目录 id
// 白名单执行；索引验签失败/拉不到一律回落内置目录并如实标注。

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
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

const storeIndexURL = "https://raw.githubusercontent.com/moye-lab/moyeos/v1.0.2/store/catalog.json"
const storePubKeyB64 = "LPHIsGrNpIo2uqOO35H4gdL6w4nVjPH2TAe06IM5qyc="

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

// fetchStoreIndexFn 可注入，测试时避免真网络。
var fetchStoreIndexFn = func(s *server) string { return s.fetchStoreIndex() }

func (s *server) storeCatalogHandler(w http.ResponseWriter, r *http.Request) {
	var res map[string]any
	if err := s.netd.call(ipc.MethodStoreCatalog, nil, &res); err != nil {
		// 内置目录编在二进制里，netd 不响应也必须能看全目录；
		// 只是安装状态未知，如实标注，不再整页空白/503。
		res = bundledStoreCatalog()
		res["warning"] = "netd 未响应（" + err.Error() + "），以下为内置目录，安装状态未知，安装操作暂不可用。"
	}
	res["index_state"] = fetchStoreIndexFn(s)
	writeJSON(w, http.StatusOK, res)
}

// bundledStoreCatalog 与 netd storeCatalog 同形（installed 未知=false）。
func bundledStoreCatalog() map[string]any {
	type item struct {
		store.Entry
		Installed        bool   `json:"installed"`
		InstalledVersion string `json:"installed_version,omitempty"`
	}
	items := make([]item, 0, len(store.Catalog))
	for _, e := range store.Catalog {
		items = append(items, item{Entry: e})
	}
	return map[string]any{
		"categories": store.Categories(),
		"items":      items,
		"source":     "bundled-panel-fallback",
	}
}

// fetchStoreIndex 拉远程签名索引并验签；只报告状态（verified/
// unsigned/unreachable），目录本体以 netd 内置为准防远程注入命令。
func (s *server) fetchStoreIndex() string {
	cache := filepath.Join(storeDataDir(), "store-index.json")
	client := &http.Client{Timeout: 5 * time.Second}
	get := func(url string) ([]byte, error) {
		resp, err := client.Get(url)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}
	// 索引与签名并发拉：离线时只等一个超时，不串行等两个。
	type fetched struct {
		data []byte
		err  error
	}
	dataCh := make(chan fetched, 1)
	sigCh := make(chan fetched, 1)
	go func() { d, e := get(storeIndexURL); dataCh <- fetched{d, e} }()
	go func() { d, e := get(storeIndexURL + ".sig"); sigCh <- fetched{d, e} }()
	got := <-dataCh
	data, err := got.data, got.err
	if err != nil {
		if _, e := os.Stat(cache); e == nil {
			return "cached-offline"
		}
		return "unreachable-bundled"
	}
	gotSig := <-sigCh
	sigB64 := gotSig.data
	if gotSig.err != nil {
		return "unsigned-bundled"
	}
	pub, _ := base64.StdEncoding.DecodeString(storePubKeyB64)
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pub), data, sig) {
		return "signature-invalid-bundled"
	}
	_ = os.MkdirAll(storeDataDir(), 0o750)
	_ = os.WriteFile(cache, data, 0o640)
	return "verified"
}

func (s *server) storeOpHandler(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req ipc.StoreParams
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.ID == "" {
			writeError(w, http.StatusBadRequest, "invalid_params", "缺少应用 id")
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
			err := s.netd.callTimeout(method, req, &res, 25*time.Minute)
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
