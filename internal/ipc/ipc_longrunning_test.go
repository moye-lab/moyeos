package ipc

import "testing"

// 商店/更新类长耗时方法必须在 LongRunningMethods 里：netd 连接
// deadline 与 Panel 超时都按它放宽，漏了就会执行成功却 EOF
// 误报失败（docker pull 超 180 秒 VM 实测）。
func TestLongRunningMethodsCoverStore(t *testing.T) {
	for _, m := range []string{
		MethodStoreInstall, MethodStoreUninstall, MethodStoreUpgrade,
		MethodInstallApp, MethodUninstallApp, MethodUpdateApply,
		MethodApplyConfig, MethodApplyGuarded, MethodRestoreBackup,
	} {
		if !LongRunningMethods[m] {
			t.Errorf("%s missing from LongRunningMethods", m)
		}
		if !Allowlist[m] {
			t.Errorf("%s in LongRunningMethods but not Allowlist", m)
		}
	}
	for _, m := range []string{MethodPing, MethodGetStatus, MethodStoreCatalog} {
		if LongRunningMethods[m] {
			t.Errorf("%s should not be long-running", m)
		}
	}
}
