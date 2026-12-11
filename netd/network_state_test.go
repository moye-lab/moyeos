package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moyeos/internal/ipc"
)

func TestNetworkStateEmptyConfigNotInitialized(t *testing.T) {
	s := testNetdServer(t)
	// 账号 setup 完成也不得让网络状态变已初始化。
	if resp := call(t, s, ipc.MethodCompleteSetup,
		ipc.CompleteSetupParams{Password: "correct-horse-9"}); !resp.OK {
		t.Fatal(resp.Error)
	}
	resp := call(t, s, ipc.MethodGetStatus, nil)
	var st ipc.Status
	if err := json.Unmarshal(resp.Result, &st); err != nil {
		t.Fatal(err)
	}
	if !st.AccountSetupDone || !st.SetupDone {
		t.Error("account setup should be done")
	}
	if st.NetworkInitialized || st.Network.Initialized {
		t.Fatalf("empty config must not be network-initialized: %+v", st.Network)
	}
	for _, want := range []string{"interfaces_empty", "wan_unassigned",
		"lan_unassigned", "dhcp_disabled", "dnsmasq_not_generated",
		"nftables_not_generated"} {
		found := false
		for _, r := range st.Network.Reasons {
			if r == want {
				found = true
			}
		}
		if !found {
			t.Errorf("reasons %v missing %q", st.Network.Reasons, want)
		}
	}
}

func TestNetworkStateAfterApplyInitializedAndPersistVerified(t *testing.T) {
	s := testNetdServer(t)
	// 应用前：配置合法但生成文件未落盘，不得报已初始化。
	if st := computeNetworkState(validConfig(), s.applier.prefix); st.Initialized {
		t.Fatalf("before apply must not be initialized: %+v", st)
	}
	resp := call(t, s, ipc.MethodApplyConfig, validConfig())
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	var res ipc.ApplyResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatal(err)
	}
	if !res.AppliedToNetwork || !res.ConfigPersisted || !res.PersistVerified {
		t.Errorf("apply result must report applied+persisted+verified: %+v", res)
	}
	if !res.NetworkInitialized || !res.Network.DNSMasqGenerated ||
		!res.Network.NFTablesGenerated || !res.Network.GeneratedFilesVerified {
		t.Errorf("after apply network must be initialized: %+v", res.Network)
	}
	// 篡改生成文件后状态必须回落未初始化（回读比对）。
	lanFile := filepath.Join(s.applier.prefix,
		"etc/systemd/network/10-moyeos-lan.network")
	if err := os.WriteFile(lanFile, []byte("# tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := s.networkState(); st.Initialized {
		t.Errorf("tampered generated file must not be initialized: %+v", st)
	}
}

func TestNetworkStateDHCPDisabledNotInitialized(t *testing.T) {
	s := testNetdServer(t)
	cfg := validConfig()
	cfg.DHCP.Enabled = false
	resp := call(t, s, ipc.MethodApplyConfig, cfg)
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	var res ipc.ApplyResult
	_ = json.Unmarshal(resp.Result, &res)
	if res.NetworkInitialized {
		t.Fatalf("DHCP off must not be initialized: %+v", res.Network)
	}
	if !strings.Contains(res.Note, "NOT initialized") {
		t.Errorf("note must not claim initialization: %q", res.Note)
	}
}

func TestOwnershipValidationAndUnmanaged(t *testing.T) {
	for _, name := range []string{"docker0", "veth1234", "br-abc123", "wlan0", "lo"} {
		cfg := validConfig()
		cfg.Interfaces[0].Name = name
		if err := validateConfig(cfg); err == nil {
			t.Errorf("%s as WAN must be rejected (not networkd-owned)", name)
		}
	}
	files := generateFiles(validConfig())
	unmanaged := files["etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf"]
	for _, want := range []string{"interface-name:eth0", "interface-name:eth1",
		"interface-name:docker0", "interface-name:veth*", "interface-name:br-*"} {
		if !strings.Contains(unmanaged, want) {
			t.Errorf("unmanaged missing %q:\n%s", want, unmanaged)
		}
	}
	if strings.Contains(unmanaged, "wlan0") {
		t.Errorf("Wi-Fi local interface must stay NetworkManager-managed:\n%s", unmanaged)
	}
	// 空配置也恒生成 NM unmanaged（仅 Docker 模式），防 NM 抢 Docker 口。
	empty := generateFiles(ipc.DefaultConfig())
	if !strings.Contains(empty["etc/NetworkManager/conf.d/10-moyeos-unmanaged.conf"],
		"interface-name:docker0") {
		t.Error("empty config must still generate docker unmanaged patterns")
	}
}

func TestGeneratedFileModesAndSocketFailClosed(t *testing.T) {
	if generatedFileMode("etc/moyeos/dnsmasq.conf") != 0o640 ||
		generatedFileMode("etc/moyeos/nftables.conf") != 0o640 {
		t.Error("etc/moyeos generated files must be 0640")
	}
	if generatedFileMode("etc/systemd/network/10-moyeos-lan.network") != 0o644 {
		t.Error("networkd generated files must be 0644 (systemd-network user reads)")
	}
	sock := filepath.Join(t.TempDir(), "netd.sock")
	if err := os.WriteFile(sock, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := setupSocketPerms(sock, "moyeos-nonexistent-group-xyz"); err == nil {
		t.Error("missing group must return error")
	}
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("socket perm = %o, want 600 fail-closed", info.Mode().Perm())
	}
}
