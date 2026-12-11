package main

import (
	"fmt"
	"moyeos/internal/ipc"
	"net"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ---- 数据结构（JSON 字段名即前端契约） ----

type SystemInfo struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Hostname      string `json:"hostname"`
	OSName        string `json:"os_name"`
	OSVersion     string `json:"os_version"`
	Kernel        string `json:"kernel"`
	Arch          string `json:"arch"`
	UptimeSeconds int64  `json:"uptime_seconds"`
}

type MemoryInfo struct {
	TotalBytes     uint64  `json:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

type DiskInfo struct {
	Mount          string  `json:"mount"`
	TotalBytes     uint64  `json:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

type Resources struct {
	CPUPercent float64    `json:"cpu_percent"`
	Memory     MemoryInfo `json:"memory"`
	Disk       DiskInfo   `json:"disk"`
}

type InterfaceInfo struct {
	Name    string   `json:"name"`
	Up      bool     `json:"up"`
	MAC     string   `json:"mac"`
	IPs     []string `json:"ips"`
	RxBytes uint64   `json:"rx_bytes"`
	TxBytes uint64   `json:"tx_bytes"`
	// Role/Owner 见 docs/network-ownership.md：已分配 WAN/LAN
	// 归 systemd-networkd，Wi-Fi/未分配归 NetworkManager，
	// docker0/veth*/br-* 归 Docker，lo 归 kernel。
	Role  string `json:"role"`
	Owner string `json:"owner"`
}

// ---- 纯解析函数（可单元测试，不读文件） ----

// parseOSRelease 解析 /etc/os-release 内容，返回键值表（去掉引号）。
func parseOSRelease(content string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

// parseMeminfo 解析 /proc/meminfo，返回各字段字节数（源单位 kB）。
func parseMeminfo(content string) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		if len(fields) >= 3 && fields[2] == "kB" {
			val *= 1024
		}
		out[key] = val
	}
	return out
}

// parseUptime 解析 /proc/uptime 第一列（秒）。
func parseUptime(content string) (int64, error) {
	fields := strings.Fields(content)
	if len(fields) < 1 {
		return 0, fmt.Errorf("uptime 内容为空")
	}
	secs, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, fmt.Errorf("解析 uptime 失败: %w", err)
	}
	return int64(secs), nil
}

type cpuTimes struct {
	idle  uint64
	total uint64
}

// parseCPUStat 解析 /proc/stat 的汇总 cpu 行。
func parseCPUStat(content string) (cpuTimes, error) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var vals []uint64
		for _, f := range fields[1:] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return cpuTimes{}, fmt.Errorf("解析 cpu 时间失败: %w", err)
			}
			vals = append(vals, v)
		}
		// user nice system idle iowait irq softirq steal ...
		idle := vals[3]
		if len(vals) > 4 {
			idle += vals[4] // iowait 计入空闲
		}
		var total uint64
		for _, v := range vals {
			total += v
		}
		return cpuTimes{idle: idle, total: total}, nil
	}
	return cpuTimes{}, fmt.Errorf("/proc/stat 中未找到 cpu 行")
}

// cpuPercent 由两次采样计算 CPU 使用率（0-100）。
func cpuPercent(prev, cur cpuTimes) float64 {
	totalDelta := cur.total - prev.total
	idleDelta := cur.idle - prev.idle
	if totalDelta == 0 || idleDelta > totalDelta {
		return 0
	}
	return float64(totalDelta-idleDelta) / float64(totalDelta) * 100
}

type netDevStats struct {
	rxBytes uint64
	txBytes uint64
}

// parseNetDev 解析 /proc/net/dev，返回网卡名 -> 收发字节。
func parseNetDev(content string) map[string]netDevStats {
	out := map[string]netDevStats{}
	for _, line := range strings.Split(content, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		fields := strings.Fields(rest)
		// 接收: bytes packets errs drop fifo frame compressed multicast
		// 发送: bytes packets errs drop fifo colls carrier compressed
		if name == "" || len(fields) < 16 {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[name] = netDevStats{rxBytes: rx, txBytes: tx}
	}
	return out
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

// ---- 实际采集（读 /proc、/etc 与系统调用） ----

func readFileTrim(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func collectSystemInfo() (SystemInfo, error) {
	hostname, _ := os.Hostname()
	osRelease := parseOSRelease(readFileTrim("/etc/os-release"))
	osName := osRelease["PRETTY_NAME"]
	if osName == "" {
		osName = osRelease["NAME"]
	}
	if osName == "" {
		osName = "Linux"
	}
	uptime, err := parseUptime(readFileTrim("/proc/uptime"))
	if err != nil {
		return SystemInfo{}, err
	}
	return SystemInfo{
		Name:          appName,
		Version:       appVersion,
		Hostname:      hostname,
		OSName:        osName,
		OSVersion:     osRelease["VERSION_ID"],
		Kernel:        readFileTrim("/proc/sys/kernel/osrelease"),
		Arch:          runtime.GOARCH,
		UptimeSeconds: uptime,
	}, nil
}

func collectResources() (Resources, error) {
	// CPU：间隔采样两次 /proc/stat
	first, err := parseCPUStat(readFileTrim("/proc/stat"))
	if err != nil {
		return Resources{}, err
	}
	time.Sleep(200 * time.Millisecond)
	second, err := parseCPUStat(readFileTrim("/proc/stat"))
	if err != nil {
		return Resources{}, err
	}

	mem := parseMeminfo(readFileTrim("/proc/meminfo"))
	memTotal := mem["MemTotal"]
	memAvail := mem["MemAvailable"]
	if memTotal == 0 {
		return Resources{}, fmt.Errorf("无法读取内存信息")
	}
	var memUsed uint64
	if memAvail <= memTotal {
		memUsed = memTotal - memAvail
	}

	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil {
		return Resources{}, fmt.Errorf("读取根分区失败: %w", err)
	}
	blockSize := uint64(stat.Bsize)
	diskTotal := stat.Blocks * blockSize
	diskAvail := stat.Bavail * blockSize
	var diskUsed uint64
	if free := stat.Bfree * blockSize; free <= diskTotal {
		diskUsed = diskTotal - free
	}

	return Resources{
		CPUPercent: cpuPercent(first, second),
		Memory: MemoryInfo{
			TotalBytes:     memTotal,
			UsedBytes:      memUsed,
			AvailableBytes: memAvail,
			UsedPercent:    percent(memUsed, memTotal),
		},
		Disk: DiskInfo{
			Mount:          "/",
			TotalBytes:     diskTotal,
			UsedBytes:      diskUsed,
			AvailableBytes: diskAvail,
			UsedPercent:    percent(diskUsed, diskTotal),
		},
	}, nil
}

func collectInterfaces() ([]InterfaceInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("读取网卡列表失败: %w", err)
	}
	stats := parseNetDev(readFileTrim("/proc/net/dev"))
	out := make([]InterfaceInfo, 0, len(ifaces))
	for _, iface := range ifaces {
		info := InterfaceInfo{
			Name:  iface.Name,
			Up:    iface.Flags&net.FlagUp != 0,
			MAC:   iface.HardwareAddr.String(),
			IPs:   []string{},
			Role:  string(ipc.RoleUnused),
			Owner: ipc.InterfaceOwner(iface.Name, ipc.RoleUnused),
		}
		if addrs, err := iface.Addrs(); err == nil {
			for _, addr := range addrs {
				info.IPs = append(info.IPs, addr.String())
			}
		}
		sort.Strings(info.IPs)
		if s, ok := stats[iface.Name]; ok {
			info.RxBytes = s.rxBytes
			info.TxBytes = s.txBytes
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
