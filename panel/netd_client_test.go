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

// 商店安装（apt/docker pull/二进制下载）慢网络下远超 180 秒：
// Panel 超时必须与 storeOpHandler 显式 25 分钟同口径，netd 侧
// deadline 按 ipc.LongRunningMethods 放宽到 30 分钟（VM 实测
// docker pull 成功、容器已起，任务却 EOF 误报失败）。
func TestIPCTimeoutStoreLongRunning(t *testing.T) {
	for _, m := range []string{ipc.MethodStoreInstall,
		ipc.MethodStoreUninstall, ipc.MethodStoreUpgrade,
		ipc.MethodUpdateApply} {
		if ipcTimeout(m) != 25*time.Minute {
			t.Errorf("%s 超时 %v，应 25m", m, ipcTimeout(m))
		}
	}
	if ipcTimeout(ipc.MethodStoreCatalog) != 180*time.Second {
		t.Errorf("store_catalog 超时 %v，应 180s", ipcTimeout(ipc.MethodStoreCatalog))
	}
}
