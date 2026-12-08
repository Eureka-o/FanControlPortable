//go:build windows

package tray

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32                       = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW                 = modUser32.NewProc("FindWindowW")
	procFindWindowExW               = modUser32.NewProc("FindWindowExW")
	procEnumWindows                 = modUser32.NewProc("EnumWindows")
	procGetClassNameW               = modUser32.NewProc("GetClassNameW")
	procGetWindowThreadProcessID    = modUser32.NewProc("GetWindowThreadProcessId")
	procPostMessageW                = modUser32.NewProc("PostMessageW")
	procRegisterWindowMessage       = modUser32.NewProc("RegisterWindowMessageW")
	procChangeWindowMessageFilterEx = modUser32.NewProc("ChangeWindowMessageFilterEx")

	modKernel32        = windows.NewLazySystemDLL("kernel32.dll")
	procGetTickCount64 = modKernel32.NewProc("GetTickCount64")

	modShell32                 = windows.NewLazySystemDLL("shell32.dll")
	procShellNotifyIconGetRect = modShell32.NewProc("Shell_NotifyIconGetRect")
)

const (
	systrayWindowClass  = "SystrayClass"
	systrayNotifyIconID = 100
	wmClose             = 0x0010
	msgfltAllow         = 1
)

// postSystrayClose closes only this process's systray message window.
func postSystrayClose() bool {
	hwnd := findOwnSystrayWindow()
	if hwnd == 0 {
		return false
	}
	ret, _, _ := procPostMessageW.Call(hwnd, wmClose, 0, 0)
	return ret != 0
}

func hasOwnSystrayWindow() bool {
	return findOwnSystrayWindow() != 0
}

var (
	enumSystrayMu        sync.Mutex
	enumSystrayPID       uint32
	enumSystrayFound     uintptr
	enumSystrayOnce      sync.Once
	enumSystrayProc      uintptr
	enumSystrayClassBuf  [64]uint16
	systrayClassOnce     sync.Once
	systrayClassUTF16    []uint16
	shellTrayClassOnce   sync.Once
	shellTrayClassPtr    *uint16
	trayNotifyClassOnce  sync.Once
	trayNotifyClassPtr   *uint16
)

func cachedUTF16Ptr(once *sync.Once, target **uint16, text string) uintptr {
	once.Do(func() {
		ptr, err := windows.UTF16PtrFromString(text)
		if err == nil {
			*target = ptr
		}
	})
	if *target == nil {
		return 0
	}
	return uintptr(unsafe.Pointer(*target))
}

func systrayTargetClassUTF16() []uint16 {
	systrayClassOnce.Do(func() {
		utf16, err := windows.UTF16FromString(systrayWindowClass)
		if err == nil && len(utf16) > 0 {
			systrayClassUTF16 = utf16[:len(utf16)-1]
		}
	})
	return systrayClassUTF16
}

func isOwnSystrayClass(hwnd uintptr) bool {
	target := systrayTargetClassUTF16()
	if len(target) == 0 || len(target) >= len(enumSystrayClassBuf) {
		return false
	}
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&enumSystrayClassBuf[0])), uintptr(len(enumSystrayClassBuf)))
	if int(n) != len(target) {
		return false
	}
	for i, ch := range target {
		if enumSystrayClassBuf[i] != ch {
			return false
		}
	}
	return true
}

func enumSystrayCallback() uintptr {
	enumSystrayOnce.Do(func() {
		enumSystrayProc = windows.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			var pid uint32
			procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if pid != enumSystrayPID || !isOwnSystrayClass(hwnd) {
				return 1
			}
			enumSystrayFound = hwnd
			return 0
		})
	})
	return enumSystrayProc
}

func findOwnSystrayWindow() uintptr {
	enumSystrayMu.Lock()
	defer enumSystrayMu.Unlock()

	enumSystrayPID = windows.GetCurrentProcessId()
	enumSystrayFound = 0
	procEnumWindows.Call(enumSystrayCallback(), 0)
	return enumSystrayFound
}

func trayNotifyWindow() uintptr {
	shellPtr := cachedUTF16Ptr(&shellTrayClassOnce, &shellTrayClassPtr, "Shell_TrayWnd")
	notifyPtr := cachedUTF16Ptr(&trayNotifyClassOnce, &trayNotifyClassPtr, "TrayNotifyWnd")
	if shellPtr == 0 || notifyPtr == 0 {
		return 0
	}
	tray, _, _ := procFindWindowW.Call(shellPtr, 0)
	if tray == 0 {
		return 0
	}
	hwnd, _, _ := procFindWindowExW.Call(tray, 0, notifyPtr, 0)
	return hwnd
}

func trayNotifyState() (uintptr, uint32) {
	hwnd := trayNotifyWindow()
	if hwnd == 0 {
		return 0, 0
	}
	var pid uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return hwnd, pid
}

// isShellReady 判断 Windows 任务栏外壳及其通知区域是否已就绪。
//
// 仅判断 Shell_TrayWnd 是不够的：开机快速启动时该窗口可能很早创建，但承载
// 通知图标的 TrayNotifyWnd 尚未就绪，此时注册托盘图标可能被静默丢弃。
func isShellReady() bool {
	hwnd, _ := trayNotifyState()
	return hwnd != 0
}

// waitForShellReady 在启动系统托盘前等待外壳就绪。
func waitForShellReady(done <-chan struct{}, timeout time.Duration) bool {
	if isShellReady() {
		return true
	}

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return false
		case <-ticker.C:
			if isShellReady() {
				return true
			}
			if time.Now().After(deadline) {
				// Registering before TrayNotifyWnd exists makes NIM_ADD fail
				// silently. Let the supervisor retry after the shell is ready.
				return false
			}
		}
	}
}

// waitForTraySettle 在自启动首次注册托盘前等待通知区域稳定。
//
// 即便 isShellReady 已返回 true，开机阶段通知区域仍可能在短时间内被重建。
// 这里要求通知区域连续稳定一小段时间后再返回；超时则交给监督循环重试。
func waitForTraySettle(done <-chan struct{}, settle, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	var stableSince time.Time
	var stableTray uintptr
	var stablePID uint32
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return false
		case <-ticker.C:
			currentTray, currentPID := trayNotifyState()
			if currentTray != 0 {
				if !sameTrayNotifyState(currentTray, currentPID, stableTray, stablePID) {
					stableTray = currentTray
					stablePID = currentPID
					stableSince = time.Now()
				}
				if time.Since(stableSince) >= settle {
					return true
				}
			} else {
				stableSince = time.Time{}
				stableTray = 0
				stablePID = 0
			}
			if time.Now().After(deadline) {
				return false
			}
		}
	}
}

func sameTrayNotifyState(currentTray uintptr, currentPID uint32, stableTray uintptr, stablePID uint32) bool {
	return currentTray != 0 && currentTray == stableTray && currentPID == stablePID
}

// systemUptime 返回系统启动至今的时长，用于区分登录初期与日常运行阶段。
// 取不到时返回 0，按登录初期保守处理（等待通知区域稳定后再注册托盘）。
func systemUptime() time.Duration {
	if procGetTickCount64.Find() != nil {
		return 0
	}
	ticks, _, _ := procGetTickCount64.Call()
	return time.Duration(ticks) * time.Millisecond
}

var (
	taskbarCreatedOnce sync.Once
	taskbarCreatedMsg  uint32
)

func taskbarCreatedMessage() uint32 {
	taskbarCreatedOnce.Do(func() {
		namePtr, err := windows.UTF16PtrFromString("TaskbarCreated")
		if err != nil {
			return
		}
		msg, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(namePtr)))
		taskbarCreatedMsg = uint32(msg)
	})
	return taskbarCreatedMsg
}

// allowTaskbarCreatedMessage 放行 Explorer(中完整性) 向本进程托盘窗口(高完整性)发送 TaskbarCreated。
//
// FanControl Core 默认以管理员权限运行，UIPI 会拦截低完整性 Explorer 发来的 TaskbarCreated
// 广播，导致任务栏完成初始化或重启时 fyne/systray 无法通过原生消息重新添加图标。
func allowTaskbarCreatedMessage() bool {
	if procChangeWindowMessageFilterEx.Find() != nil {
		return false
	}
	msg := taskbarCreatedMessage()
	if msg == 0 {
		return false
	}
	hwnd := findOwnSystrayWindow()
	if hwnd == 0 {
		return false
	}
	ret, _, _ := procChangeWindowMessageFilterEx.Call(hwnd, uintptr(msg), msgfltAllow, 0)
	return ret != 0
}

type notifyIconIdentifier struct {
	cbSize   uint32
	hWnd     windows.Handle
	uID      uint32
	guidItem windows.GUID
}

type winRect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

func canVerifyTrayIconPresence() bool {
	return procShellNotifyIconGetRect.Find() == nil
}

// trayIconPresent 通过 Shell_NotifyIconGetRect 查询本进程托盘图标是否真实存在于通知区域
// （含折叠溢出区 ^）。若 API 不可用、托盘窗口尚未建立或任务栏未就绪则返回 checked=false。
func trayIconPresent() (checked bool, present bool) {
	if !canVerifyTrayIconPresence() || !isShellReady() {
		return false, false
	}
	hwnd := findOwnSystrayWindow()
	if hwnd == 0 {
		return false, false
	}

	id := notifyIconIdentifier{
		cbSize: uint32(unsafe.Sizeof(notifyIconIdentifier{})),
		hWnd:   windows.Handle(hwnd),
		uID:    systrayNotifyIconID,
	}
	var rect winRect
	hr, _, _ := procShellNotifyIconGetRect.Call(
		uintptr(unsafe.Pointer(&id)),
		uintptr(unsafe.Pointer(&rect)),
	)
	return true, int32(hr) >= 0
}

// ensureSystrayTempIconFile 校验并修复 fyne/systray 在临时目录缓存的图标文件。
//
// 异常关机或掉电后，%TEMP%\systray_temp_icon_<md5> 可能留下 0 字节或截断文件；
// fyne/systray 仅用 os.Stat 判断存在性，命中损坏缓存会导致 LoadImageW 持久失败、图标隐身。
func ensureSystrayTempIconFile(iconBytes []byte) error {
	if len(iconBytes) == 0 {
		return fmt.Errorf("托盘图标数据为空")
	}
	sum := md5.Sum(iconBytes)
	iconFilePath := filepath.Join(os.TempDir(), "systray_temp_icon_"+hex.EncodeToString(sum[:]))

	if info, err := os.Stat(iconFilePath); err == nil && info.Size() == int64(len(iconBytes)) {
		if existing, readErr := os.ReadFile(iconFilePath); readErr == nil && bytes.Equal(existing, iconBytes) {
			return nil
		}
	}

	tmpFile, err := os.CreateTemp(os.TempDir(), "systray_temp_icon_*.tmp")
	if err != nil {
		return os.WriteFile(iconFilePath, iconBytes, 0o644)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := func() { _ = os.Remove(tmpPath) }
	if _, err := tmpFile.Write(iconBytes); err != nil {
		_ = tmpFile.Close()
		cleanupTmp()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		cleanupTmp()
		return err
	}
	if err := os.Rename(tmpPath, iconFilePath); err != nil {
		cleanupTmp()
		return os.WriteFile(iconFilePath, iconBytes, 0o644)
	}
	return nil
}

// postTaskbarCreated 向本进程托盘窗口补发 Windows 的 TaskbarCreated 消息。
//
// fyne/systray 内部已监听该消息并会执行 Shell_NotifyIcon(NIM_ADD)。Explorer 重启时
// 系统广播可能早于 TrayNotifyWnd 稳定完成，导致首次 NIM_ADD 被静默丢弃；稳定后补发一次
// 能让托盘库按原生路径重新注册图标，而不需要重启核心服务。
func postTaskbarCreated() bool {
	msg := taskbarCreatedMessage()
	if msg == 0 {
		return false
	}
	hwnd := findOwnSystrayWindow()
	if hwnd == 0 {
		return false
	}
	ret, _, _ := procPostMessageW.Call(hwnd, uintptr(msg), 0, 0)
	return ret != 0
}
