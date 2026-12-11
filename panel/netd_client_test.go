package main

import (
	"testing"
	"time"

	"moyeos/internal/ipc"
)

// 阶段 3 Part B VM 实证：apply 在慢机器上超过 180 秒时 Panel 先报
// netd_unavailable、netd 随后成功下发——UI 结论与机器状态相反，
// guarded 时确认窗口还会背着用户走表。网络变更类必须长超时。
func TestIPCTimeoutNetworkMutations(t *testing.T) {
	for _, m := range []string{ipc.MethodApplyConfig, ipc.MethodApplyGuarded,
		ipc.MethodRollbackConfig, ipc.MethodRollbackPending,
		ipc.MethodRestoreBackup, ipc.MethodPrepareDowngrade} {
		if ipcTimeout(m) != 600*time.Second {
			t.Errorf("%s 超时 %v，应 600s", m, ipcTimeout(m))
		}
	}
	for _, m := range []string{ipc.MethodGetStatus, ipc.MethodPreflightConfig,
		ipc.MethodConfirmApply} {
		if ipcTimeout(m) != 180*time.Second {
			t.Errorf("%s 超时 %v，应 180s", m, ipcTimeout(m))
		}
	}
}
