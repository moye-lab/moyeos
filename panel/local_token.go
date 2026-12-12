package main

// 本地桌面免登录：Center（Tauri）在本机桌面打开时不应再要密码
// （桌面用户已通过系统登录鉴权）。Panel 启动时生成随机令牌写
// /var/lib/moyeos/local-token（0640，属组 moyeos，桌面用户 moye 在组
// 内可读，LAN 其他人读不到）；Center 读令牌经 X-MoyeOS-Local-Token
// 头带上。校验三重：来源回环 + 无转发头（隧道/LAN 不算本地）+
// 令牌常数时间相等。浏览器/LAN/隧道仍走密码登录。

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var localToken struct {
	sync.Once
	value string
}

func initLocalToken() {
	localToken.Once.Do(func() {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return
		}
		localToken.value = hex.EncodeToString(b)
		path := os.Getenv("MOYEOS_LOCAL_TOKEN_FILE")
		if path == "" {
			path = "/var/lib/moyeos/local-token"
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			log.Printf("local token dir: %v", err)
			return
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(localToken.value), 0o640); err != nil {
			log.Printf("local token write: %v", err)
			return
		}
		if err := os.Rename(tmp, path); err != nil {
			log.Printf("local token rename: %v", err)
		}
	})
}

func validLocalToken(r *http.Request) bool {
	initLocalToken()
	if localToken.value == "" || isRemoteRequest(r) {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-MoyeOS-Local-Token"))
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(localToken.value)) == 1
}
