package main

// panel 侧 netd IPC 客户端：只调用白名单方法，不执行任何命令。

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"moyeos/internal/ipc"
)

type netdClient struct {
	socketPath string
}

// netdError 保留 netd 的稳定错误码（pending_confirmation 等），
// Panel 按码映射 HTTP 状态、前端按码给人话；Error() 保持旧格式。
type netdError struct{ code, message string }

func (e *netdError) Error() string { return fmt.Sprintf("netd %s: %s", e.code, e.message) }

func newNetdClient() *netdClient {
	path := os.Getenv("MOYEOS_NETD_SOCKET")
	if path == "" {
		path = ipc.DefaultSocketPath
	}
	return &netdClient{socketPath: path}
}

// 长耗时方法放宽、其余 180 秒（名单与理由见
// ipc.LongRunningMethods；guarded 时超时误报尤其危险：
// 180 秒确认窗口已在走表而 UI 以为没应用。商店类与
// storeOpHandler 的显式 25 分钟同口径）。
func ipcTimeout(method string) time.Duration {
	switch method {
	case ipc.MethodStoreInstall, ipc.MethodStoreUninstall,
		ipc.MethodStoreUpgrade, ipc.MethodUpdateApply:
		return 25 * time.Minute
	}
	if ipc.LongRunningMethods[method] {
		return 600 * time.Second
	}
	return 180 * time.Second
}

func (c *netdClient) call(method string, params any, out any) error {
	return c.callTimeout(method, params, out, ipcTimeout(method))
}

func (c *netdClient) callTimeout(method string, params any, out any, timeout time.Duration) error {
	if !ipc.Allowlist[method] {
		return fmt.Errorf("method %q not in allowlist", method)
	}
	conn, err := net.DialTimeout("unix", c.socketPath, 3*time.Second)
	if err != nil {
		return fmt.Errorf("connect netd: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	req := ipc.Request{Method: method}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = raw
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return fmt.Errorf("send to netd: %w", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		// 阶段 3 Part C 实测：极端慢机器上 apply 超过 Panel 的 600 秒
		// 等待，netd 那边其实还在做并最终成功，UI 却报"失败"——结论
		// 与机器状态相反。读超时单独给码：请求已送达、结果未知，前端
		// 必须轮询真实状态再下结论，不许报失败、更不许自动重试 apply。
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return &netdError{code: "still_running", message: fmt.Sprintf(
				"%s 已送达 netd，等待 %s 仍无响应（机器太慢）；netd 可能还在处理，结果以当前状态为准", method, timeout)}
		}
		return fmt.Errorf("read from netd: %w", err)
	}
	var resp ipc.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode netd response: %w", err)
	}
	if !resp.OK {
		if resp.Error != nil {
			return &netdError{code: resp.Error.Code, message: resp.Error.Message}
		}
		return fmt.Errorf("netd returned error")
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("decode netd result: %w", err)
		}
	}
	return nil
}
