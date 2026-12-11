package ipc

import "testing"

func TestInterfaceOwner(t *testing.T) {
	cases := []struct {
		name string
		role Role
		want string
	}{
		{"eth0", RoleWAN, OwnerNetworkd},
		{"eth1", RoleLAN, OwnerNetworkd},
		{"eth2", RoleWAN2, OwnerNetworkd},
		{"wlan0", RoleLocal, OwnerNetworkManager},
		{"wlan0", RoleUnused, OwnerNetworkManager},
		{"eth3", RoleUnused, OwnerNetworkManager},
		{"eth3", RoleLocal, OwnerNetworkManager},
		{"docker0", RoleUnused, OwnerDocker},
		{"veth1a2b", RoleUnused, OwnerDocker},
		{"br-0123abcd", RoleUnused, OwnerDocker},
		{"lo", RoleUnused, OwnerKernel},
		// Docker/kernel 所有权优先于误分配角色。
		{"docker0", RoleWAN, OwnerDocker},
		{"lo", RoleLAN, OwnerKernel},
	}
	for _, c := range cases {
		if got := InterfaceOwner(c.name, c.role); got != c.want {
			t.Errorf("InterfaceOwner(%q,%q)=%q want %q", c.name, c.role, got, c.want)
		}
	}
}
