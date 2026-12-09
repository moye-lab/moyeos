package main

// panel 侧 netd IPC 客户端：只调用白名单方法，不执行任何命令。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"time"

	"moyeos/internal/ipc"
)

type netdClient struct {
	socketPath string
}

func newNetdClient() *netdClient {
	path := os.Getenv("MOYEOS_NETD_SOCKET")
	if path == "" {
		path = ipc.DefaultSocketPath
	}
	return &netdClient{socketPath: path}
}

func (c *netdClient) call(method string, params any, out any) error {
	return c.callTimeout(method, params, out, 180*time.Second)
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
		return fmt.Errorf("read from netd: %w", err)
	}
	var resp ipc.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode netd response: %w", err)
	}
	if !resp.OK {
		if resp.Error != nil {
			return fmt.Errorf("netd %s: %s", resp.Error.Code, resp.Error.Message)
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
