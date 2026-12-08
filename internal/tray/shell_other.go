//go:build !windows

package tray

import "time"

// waitForShellReady 在非 Windows 平台无需等待外壳，直接返回。
func waitForShellReady(_ <-chan struct{}, _ time.Duration) bool {
	return true
}

func isShellReady() bool {
	return true
}

// waitForTraySettle 在非 Windows 平台无需等待通知区域稳定，直接返回成功。
func waitForTraySettle(_ <-chan struct{}, _, _ time.Duration) bool { return true }

func trayNotifyWindow() uintptr {
	return 1
}

func trayNotifyState() (uintptr, uint32) {
	return 1, 1
}

func postTaskbarCreated() bool {
	return true
}

func postSystrayClose() bool {
	return false
}

func hasOwnSystrayWindow() bool {
	return false
}

func systemUptime() time.Duration {
	return 24 * time.Hour
}

func allowTaskbarCreatedMessage() bool {
	return true
}

func canVerifyTrayIconPresence() bool {
	return false
}

func trayIconPresent() (checked bool, present bool) {
	return false, false
}

func ensureSystrayTempIconFile(_ []byte) error {
	return nil
}
