package main

// netd 不响应时商店目录必须仍返回全部内置条目（离线可见），
// 并如实带 warning 与 index_state，而不是 503 整页空白。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"moyeos/internal/store"
)

func TestStoreCatalogFallsBackToBundledWhenNetdDown(t *testing.T) {
	old := fetchStoreIndexFn
	fetchStoreIndexFn = func(*server) string { return "unreachable-bundled" }
	defer func() { fetchStoreIndexFn = old }()

	s := &server{netd: &netdClient{socketPath: filepath.Join(t.TempDir(), "no-netd.sock")}}
	rec := httptest.NewRecorder()
	s.storeCatalogHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/store/catalog", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Categories []string `json:"categories"`
		Items      []struct {
			ID        string `json:"id"`
			Category  string `json:"category"`
			Installed bool   `json:"installed"`
		} `json:"items"`
		IndexState string `json:"index_state"`
		Warning    string `json:"warning"`
		Source     string `json:"source"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Items) != len(store.Catalog) || len(res.Items) == 0 {
		t.Fatalf("items %d, want %d", len(res.Items), len(store.Catalog))
	}
	if len(res.Categories) != len(store.Categories()) {
		t.Fatalf("categories %v", res.Categories)
	}
	seen := map[string]bool{}
	for _, it := range res.Items {
		seen[it.Category] = true
		if it.Installed {
			t.Fatalf("fallback must not claim %s installed", it.ID)
		}
	}
	for _, c := range store.Categories() {
		if !seen[c] {
			t.Fatalf("category %q has no items in fallback", c)
		}
	}
	if res.IndexState != "unreachable-bundled" || res.Warning == "" || res.Source != "bundled-panel-fallback" {
		t.Fatalf("honest status missing: %+v", res)
	}
}
