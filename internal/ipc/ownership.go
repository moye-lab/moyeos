package ipc

import "strings"

// NIC 所有权划分（docs/network-ownership.md）：每个接口只有一个管理者。
//
//   - 已分配 WAN/WAN2/LAN（及 VLAN 父口、网桥与成员口）:
//     systemd-networkd，NetworkManager 中设为 unmanaged。
//   - Wi-Fi（wl*）与未分配/本地（local/unused）接口: NetworkManager。
//   - docker0、veth*、br-*（Docker 自定义网桥）: Docker；
//     netd 与 NetworkManager 都不得接管（NM unmanaged 模式覆盖）。
//   - lo: kernel。
//
// 划分由 netd 生成文件持久化到 /etc（networkd .network +
// NetworkManager conf.d unmanaged），重启后仍生效；netd 开机
// bootRecover 按已保存配置重新下发，不依赖桌面/panel 启动。

const (
	OwnerNetworkd       = "systemd-networkd"
	OwnerNetworkManager = "NetworkManager"
	OwnerDocker         = "Docker"
	OwnerKernel         = "kernel"
)

// IsDockerOwned 判断接口是否归 Docker 所有（不得分配为 WAN/LAN）。
func IsDockerOwned(name string) bool {
	return name == "docker0" ||
		strings.HasPrefix(name, "veth") ||
		strings.HasPrefix(name, "br-")
}

// IsWiFi 判断接口是否为无线接口（归 NetworkManager，不得分配为
// WAN/LAN 路由口；可作 local 本机上行）。
func IsWiFi(name string) bool {
	return strings.HasPrefix(name, "wl")
}

// InterfaceOwner 返回接口在给定配置角色下的管理者。
// Docker/kernel 所有权优先于角色（校验层会拒绝把它们分配为路由口，
// 这里仍按真实所有者报告，避免误报 networkd 接管）。
func InterfaceOwner(name string, role Role) string {
	switch {
	case name == "lo":
		return OwnerKernel
	case IsDockerOwned(name):
		return OwnerDocker
	case role == RoleWAN || role == RoleWAN2 || role == RoleLAN:
		return OwnerNetworkd
	default:
		// Wi-Fi、local、unused、未配置：一律 NetworkManager。
		return OwnerNetworkManager
	}
}

// DockerUnmanagedPatterns 是写入 NetworkManager unmanaged-devices
// 的 Docker 接口模式（与已分配路由口一并持久化，防 NM 与 Docker 抢口）。
var DockerUnmanagedPatterns = []string{
	"interface-name:docker0",
	"interface-name:veth*",
	"interface-name:br-*",
}
