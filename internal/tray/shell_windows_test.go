//go:build windows

package tray

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"
)

func TestSameTrayNotifyStateRequiresStableWindowAndProcess(t *testing.T) {
	if !sameTrayNotifyState(10, 20, 10, 20) {
		t.Fatal("matching notification area state should be stable")
	}
	if sameTrayNotifyState(11, 20, 10, 20) || sameTrayNotifyState(10, 21, 10, 20) || sameTrayNotifyState(0, 0, 0, 0) {
		t.Fatal("changed or missing notification area state should reset settling")
	}
}

func TestEnumSystrayCallbackReusesSingleSlot(t *testing.T) {
	first := enumSystrayCallback()
	if first == 0 {
		t.Fatal("枚举回调创建失败")
	}

	for i := range 32 {
		if got := enumSystrayCallback(); got != first {
			t.Fatalf("第 %d 次取回调 = %#x, want %#x（回调被重复创建）", i+1, got, first)
		}
	}
}

func TestFindOwnSystrayWindowIgnoresOtherProcesses(t *testing.T) {
	if hwnd := findOwnSystrayWindow(); hwnd != 0 {
		t.Fatalf("测试进程没有托盘窗口，却找到句柄 %#x", hwnd)
	}
	if hasOwnSystrayWindow() {
		t.Fatal("没有托盘窗口时 hasOwnSystrayWindow 应返回 false")
	}
	if postSystrayClose() {
		t.Fatal("没有托盘窗口时 postSystrayClose 应返回 false")
	}
	if allowTaskbarCreatedMessage() {
		t.Fatal("没有托盘窗口时 allowTaskbarCreatedMessage 应返回 false")
	}
	if checked, present := trayIconPresent(); checked || present {
		t.Fatalf("没有托盘窗口时 trayIconPresent = (%v, %v), want (false, false)", checked, present)
	}
	if target := systrayTargetClassUTF16(); len(target) != len(systrayWindowClass) {
		t.Fatalf("systrayTargetClassUTF16 len = %d, want %d", len(target), len(systrayWindowClass))
	}
	if isOwnSystrayClass(0) {
		t.Fatal("isOwnSystrayClass(0) should be false")
	}
	_ = trayNotifyWindow()
}

func TestNotifyIconIdentifierStructLayout(t *testing.T) {
	wantSize := uintptr(40)
	wantHWndOffset := uintptr(8)
	wantUIDOffset := uintptr(16)
	wantGUIDOffset := uintptr(20)
	if runtime.GOARCH == "386" {
		wantSize = 28
		wantHWndOffset = 4
		wantUIDOffset = 8
		wantGUIDOffset = 12
	}

	var id notifyIconIdentifier
	if got := unsafe.Sizeof(id); got != wantSize {
		t.Fatalf("sizeof(notifyIconIdentifier) = %d, want %d", got, wantSize)
	}
	if got := unsafe.Offsetof(id.hWnd); got != wantHWndOffset {
		t.Fatalf("offsetof(hWnd) = %d, want %d", got, wantHWndOffset)
	}
	if got := unsafe.Offsetof(id.uID); got != wantUIDOffset {
		t.Fatalf("offsetof(uID) = %d, want %d", got, wantUIDOffset)
	}
	if got := unsafe.Offsetof(id.guidItem); got != wantGUIDOffset {
		t.Fatalf("offsetof(guidItem) = %d, want %d", got, wantGUIDOffset)
	}
}

func TestEnsureSystrayTempIconFileRepairsCorruptedCache(t *testing.T) {
	payload := []byte("fancontrol-test-tray-ico-payload-v3.0.1")
	sum := md5.Sum(payload)
	target := filepath.Join(os.TempDir(), "systray_temp_icon_"+hex.EncodeToString(sum[:]))
	defer os.Remove(target)

	if err := os.WriteFile(target, []byte{}, 0o644); err != nil {
		t.Fatalf("seed empty temp icon file: %v", err)
	}
	if err := ensureSystrayTempIconFile(payload); err != nil {
		t.Fatalf("ensureSystrayTempIconFile() error = %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read repaired temp icon file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("repaired temp icon content mismatch: got %d bytes, want %d", len(got), len(payload))
	}

	corruptedSameLen := bytes.Repeat([]byte("X"), len(payload))
	if err := os.WriteFile(target, corruptedSameLen, 0o644); err != nil {
		t.Fatalf("seed corrupted same-length file: %v", err)
	}
	if err := ensureSystrayTempIconFile(payload); err != nil {
		t.Fatalf("ensureSystrayTempIconFile() same-len repair error = %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil {
		t.Fatalf("read repaired same-length file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("same-length corrupted icon cache was not repaired")
	}
}
