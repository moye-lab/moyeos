package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moyeos/internal/store"
)

// ---- apt ----

func TestAptSourcesListUSTC(t *testing.T) {
	got := aptSourcesList(aptMirrors[0], "trixie")
	for _, want := range []string{
		"deb https://mirrors.ustc.edu.cn/debian trixie main contrib non-free non-free-firmware",
		"deb https://mirrors.ustc.edu.cn/debian trixie-updates ",
		"deb https://mirrors.ustc.edu.cn/debian-security trixie-security ",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("sources missing %q:\n%s", want, got)
		}
	}
	if aptMirrors[len(aptMirrors)-1].debian != "https://deb.debian.org/debian" {
		t.Fatal("official Debian must be last fallback")
	}
}

func TestDebianSuite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "os-release")
	_ = os.WriteFile(p, []byte("ID=debian\nVERSION_CODENAME=\"trixie\"\n"), 0o644)
	if got := debianSuite(p); got != "trixie" {
		t.Fatalf("suite=%q", got)
	}
	_ = os.WriteFile(p, []byte("VERSION_CODENAME=trixie; rm -rf /\n"), 0o644)
	if got := debianSuite(p); got != "trixie" {
		t.Fatalf("injected suite not rejected: %q", got)
	}
	if got := debianSuite(filepath.Join(dir, "nope")); got != "trixie" {
		t.Fatalf("missing os-release suite=%q", got)
	}
}

type fakeCall struct {
	name string
	args []string
}

func TestAptRunUpdateBeforeInstall(t *testing.T) {
	var calls []fakeCall
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		calls = append(calls, fakeCall{name, args})
		return "ok", nil
	}
	if _, err := aptRunWith(cmd, "trixie", "install", "-y", "htop"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !strings.Contains(strings.Join(calls[0].args, " "), "update") ||
		!strings.Contains(strings.Join(calls[1].args, " "), "install -y htop") {
		t.Fatalf("want update then install, got %+v", calls)
	}
}

func TestAptRunRemoveSkipsUpdate(t *testing.T) {
	var calls []fakeCall
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		calls = append(calls, fakeCall{name, args})
		return "ok", nil
	}
	if _, err := aptRunWith(cmd, "trixie", "remove", "-y", "htop"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || strings.Contains(strings.Join(calls[0].args, " "), "update") {
		t.Fatalf("remove must not update: %+v", calls)
	}
}

func TestAptRunMirrorFallback(t *testing.T) {
	var calls []fakeCall
	var mirrorSources string
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		calls = append(calls, fakeCall{name, args})
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "sourcelist="):
			for _, a := range args {
				if strings.HasPrefix(a, "Dir::Etc::sourcelist=") {
					data, _ := os.ReadFile(strings.TrimPrefix(a, "Dir::Etc::sourcelist="))
					mirrorSources = string(data)
				}
			}
			if !strings.Contains(joined, "Dir::Etc::sourceparts=-") {
				t.Errorf("fallback must mask sources.list.d: %s", joined)
			}
			return "ok", nil
		case strings.Contains(joined, "update"):
			return "Err:1 https://deb.debian.org trixie InRelease", fmt.Errorf("exit 100")
		default:
			return "E: Failed to fetch https://deb.debian.org/... 404  Not Found",
				fmt.Errorf("exit 100")
		}
	}
	out, err := aptRunWith(cmd, "trixie", "install", "-y", "htop")
	if err != nil {
		t.Fatalf("fallback should succeed: %v (%s)", err, out)
	}
	if !strings.Contains(mirrorSources, "mirrors.ustc.edu.cn/debian trixie") {
		t.Fatalf("first fallback must be USTC temp sources, got:\n%s", mirrorSources)
	}
	if !strings.Contains(out, "USTC") {
		t.Fatalf("log should name mirror used: %s", out)
	}
}

func TestAptRunNoFallbackOnDpkgError(t *testing.T) {
	n := 0
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		n++
		if strings.Contains(strings.Join(args, " "), "update") {
			return "ok", nil
		}
		return "dpkg: error processing package htop (--configure)", fmt.Errorf("exit 1")
	}
	if _, err := aptRunWith(cmd, "trixie", "install", "-y", "htop"); err == nil {
		t.Fatal("want error")
	}
	if n != 2 {
		t.Fatalf("non-fetch failure must not retry mirrors, calls=%d", n)
	}
}

func TestAptRunUpdateFailCacheInstallOK(t *testing.T) {
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "update") {
			return "Temporary failure resolving", fmt.Errorf("exit 100")
		}
		return "ok", nil
	}
	if _, err := aptRunWith(cmd, "trixie", "install", "-y", "htop"); err != nil {
		t.Fatal(err)
	}
}

// ---- docker ----

func TestEnsureDockerRegistryMirrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "docker", "daemon.json")

	changed, err := ensureDockerRegistryMirrors(p)
	if err != nil || !changed {
		t.Fatalf("absent file: changed=%v err=%v", changed, err)
	}
	var cfg map[string]any
	data, _ := os.ReadFile(p)
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	mirrors, _ := cfg["registry-mirrors"].([]any)
	if len(mirrors) != len(dockerRegistryMirrors) || mirrors[0] != "https://docker.m.daocloud.io" {
		t.Fatalf("mirrors=%v", cfg["registry-mirrors"])
	}

	// 已有 registry-mirrors：字节级不碰
	before := []byte("{\"registry-mirrors\":[\"https://example.com\"],\"debug\":true}\n")
	_ = os.WriteFile(p, before, 0o644)
	changed, err = ensureDockerRegistryMirrors(p)
	after, _ := os.ReadFile(p)
	if err != nil || changed || string(after) != string(before) {
		t.Fatalf("existing mirrors touched: changed=%v err=%v %s", changed, err, after)
	}

	// 显式空列表 = 用户明确配置，不碰
	_ = os.WriteFile(p, []byte(`{"registry-mirrors":[]}`), 0o644)
	if changed, err = ensureDockerRegistryMirrors(p); err != nil || changed {
		t.Fatalf("explicit empty touched: %v %v", changed, err)
	}

	// 无该键但有其他键：保留其他键并补镜像
	_ = os.WriteFile(p, []byte(`{"log-driver":"json-file","live-restore":true}`), 0o644)
	changed, err = ensureDockerRegistryMirrors(p)
	data, _ = os.ReadFile(p)
	if err != nil || !changed || !strings.Contains(string(data), `"log-driver": "json-file"`) ||
		!strings.Contains(string(data), "docker.m.daocloud.io") {
		t.Fatalf("merge failed: changed=%v err=%v %s", changed, err, data)
	}

	// 坏 JSON：不碰、报错
	_ = os.WriteFile(p, []byte("{oops"), 0o644)
	if changed, err = ensureDockerRegistryMirrors(p); err == nil || changed {
		t.Fatalf("invalid JSON: changed=%v err=%v", changed, err)
	}
	data, _ = os.ReadFile(p)
	if string(data) != "{oops" {
		t.Fatalf("invalid JSON rewritten: %s", data)
	}
}

func TestDockerMirrorRefs(t *testing.T) {
	cases := map[string][]string{
		"nginx:stable-alpine": {
			"docker.m.daocloud.io/library/nginx:stable-alpine",
			"dockerproxy.net/library/nginx:stable-alpine",
			"docker.1ms.run/library/nginx:stable-alpine",
		},
		"gitea/gitea:latest": {
			"docker.m.daocloud.io/gitea/gitea:latest",
			"dockerproxy.net/gitea/gitea:latest",
			"docker.1ms.run/gitea/gitea:latest",
		},
		"ghcr.io/home-assistant/home-assistant:stable": {
			"ghcr.m.daocloud.io/home-assistant/home-assistant:stable",
			"dockerproxy.net/ghcr.io/home-assistant/home-assistant:stable",
		},
		"lscr.io/linuxserver/qbittorrent:latest": {
			"dockerproxy.net/lscr.io/linuxserver/qbittorrent:latest",
		},
	}
	for image, want := range cases {
		got := dockerMirrorRefs(image)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s:\n got %v\nwant %v", image, got, want)
		}
	}
}

func TestDockerPullMirrorRetryTagsBack(t *testing.T) {
	dir := t.TempDir()
	var calls []string
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		joined := name + " " + strings.Join(args, " ")
		calls = append(calls, joined)
		if joined == "docker pull nginx:stable-alpine" {
			return "Error response from daemon: Get https://registry-1.docker.io: timeout",
				fmt.Errorf("exit 1")
		}
		return "ok", nil
	}
	out, err := dockerPullWith(cmd, filepath.Join(dir, "daemon.json"), "nginx:stable-alpine")
	if err != nil {
		t.Fatalf("%v (%s)", err, out)
	}
	want := []string{
		"docker pull nginx:stable-alpine",
		"docker pull docker.m.daocloud.io/library/nginx:stable-alpine",
		"docker tag docker.m.daocloud.io/library/nginx:stable-alpine nginx:stable-alpine",
		"docker rmi docker.m.daocloud.io/library/nginx:stable-alpine",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Stat(filepath.Join(dir, "daemon.json")); err != nil {
		t.Fatal("daemon.json should be written before pull")
	}
}

func TestDockerPullDaemonDownNoRetry(t *testing.T) {
	n := 0
	cmd := func(_ time.Duration, _ []string, name string, args ...string) (string, error) {
		n++
		return "Cannot connect to the Docker daemon at unix:///var/run/docker.sock",
			fmt.Errorf("exit 1")
	}
	_, err := dockerPullWith(cmd, filepath.Join(t.TempDir(), "daemon.json"), "nginx:latest")
	if err == nil || n != 1 {
		t.Fatalf("daemon down must not retry mirrors: err=%v calls=%d", err, n)
	}
}

// ---- binary ----

func TestBinaryDownloadAttemptsOrder(t *testing.T) {
	u := "https://github.com/fatedier/frp/releases/download/v0.61.1/frp_0.61.1_linux_amd64.tar.gz"
	attempts := binaryDownloadAttempts(u)
	want := []string{"https://gh-proxy.com/" + u, "https://githubproxy.cc/" + u, u}
	if len(attempts) != len(want) {
		t.Fatalf("attempts=%+v", attempts)
	}
	for i := range want {
		if attempts[i].url != want[i] {
			t.Errorf("attempt %d = %s, want %s", i, attempts[i].url, want[i])
		}
	}
	other := binaryDownloadAttempts("https://example.com/tool.tar.gz")
	if len(other) != 1 || other[0].url != "https://example.com/tool.tar.gz" {
		t.Fatalf("non-github must be direct only: %+v", other)
	}
}

func TestDownloadBinaryFallsThroughBadSHA(t *testing.T) {
	good := []byte("real-binary")
	sum := sha256.Sum256(good)
	e := store.Entry{ID: "bin-x", Kind: "binary", SHA256: hex.EncodeToString(sum[:])}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("tampered"))
	}))
	defer bad.Close()
	gone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer gone.Close()
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(good)
	}))
	defer okSrv.Close()
	attempts := []downloadAttempt{
		{gone.URL, time.Minute}, {bad.URL, time.Minute}, {okSrv.URL, time.Minute},
	}
	data, err := downloadBinary(e, &http.Client{}, attempts)
	if err != nil || string(data) != string(good) {
		t.Fatalf("data=%q err=%v", data, err)
	}
	// 全部校验不过：拒绝，不返回数据
	if data, err := downloadBinary(e, &http.Client{},
		[]downloadAttempt{{bad.URL, time.Minute}}); err == nil || data != nil {
		t.Fatalf("bad SHA must be refused: data=%q err=%v", data, err)
	}
}

func TestInstallBinaryToRaw(t *testing.T) {
	good := []byte("#!/bin/sh\necho hi\n")
	sum := sha256.Sum256(good)
	e := store.Entry{ID: "bin-hello", Kind: "binary", Name: "hello", Version: "v1",
		SHA256: hex.EncodeToString(sum[:]), Archive: "raw"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(good)
	}))
	defer srv.Close()
	dir := t.TempDir()
	binDir, linkDir := filepath.Join(dir, "bin"), filepath.Join(dir, "links")
	_ = os.MkdirAll(linkDir, 0o755)
	out, err := installBinaryTo(e, &http.Client{},
		[]downloadAttempt{{srv.URL, time.Minute}}, binDir, linkDir)
	if err != nil {
		t.Fatalf("%v (%s)", err, out)
	}
	got, err := os.ReadFile(filepath.Join(binDir, "hello"))
	if err != nil || string(got) != string(good) {
		t.Fatalf("installed=%q err=%v", got, err)
	}
	if target, err := os.Readlink(filepath.Join(linkDir, "hello")); err != nil ||
		target != filepath.Join(binDir, "hello") {
		t.Fatalf("symlink=%q err=%v", target, err)
	}
}
