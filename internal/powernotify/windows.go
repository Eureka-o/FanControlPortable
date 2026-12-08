//go:build windows

package powernotify

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modPowrprof                                  = windows.NewLazySystemDLL("powrprof.dll")
	procPowerRegisterSuspendResumeNotification   = modPowrprof.NewProc("PowerRegisterSuspendResumeNotification")
	procPowerUnregisterSuspendResumeNotification = modPowrprof.NewProc("PowerUnregisterSuspendResumeNotification")
	procPowerSettingRegisterNotification         = modPowrprof.NewProc("PowerSettingRegisterNotification")
	procPowerSettingUnregisterNotification       = modPowrprof.NewProc("PowerSettingUnregisterNotification")
)

const (
	// 来自 winuser.h 的电源广播事件类型
	pbtAPMSuspend         = 0x0004
	pbtAPMResumeSuspend   = 0x0007
	pbtAPMResumeAutomatic = 0x0012
	pbtPowerSettingChange = 0x8013

	// SYSTEM_POWER_CONDITION (GUID_ACDC_POWER_SOURCE)
	powerConditionAC  = 0
	powerConditionDC  = 1
	powerConditionHot = 2

	// DEVICE_NOTIFY_CALLBACK：以回调而非窗口消息方式接收通知
	deviceNotifyCallback = 0x00000002
)

// GUID_ACDC_POWER_SOURCE ({5d3e9a59-e9d5-4b00-a6bd-ff34ff516548}) from winnt.h.
var guidACDCPowerSource = windows.GUID{
	Data1: 0x5d3e9a59,
	Data2: 0xe9d5,
	Data3: 0x4b00,
	Data4: [8]byte{0xa6, 0xbd, 0xff, 0x34, 0xff, 0x51, 0x65, 0x48},
}

// powerBroadcastSetting mirrors Win32 POWERBROADCAST_SETTING for a DWORD payload.
type powerBroadcastSetting struct {
	PowerSetting windows.GUID
	DataLength   uint32
	Data         uint32
}

// deviceNotifySubscribeParameters 对应 _DEVICE_NOTIFY_SUBSCRIBE_PARAMETERS。
type deviceNotifySubscribeParameters struct {
	callback uintptr
	context  uintptr
}

// notifier 持有注册句柄与回调，防止其被 GC 回收。
type notifier struct {
	handle    uintptr
	params    deviceNotifySubscribeParameters
	callback  uintptr
	onSuspend func()
	onResume  func()
	stopOnce  sync.Once
}

// RegisterSuspendResumeNotifications 注册系统睡眠/唤醒通知。
func RegisterSuspendResumeNotifications(onSuspend, onResume func()) (func(), error) {
	if err := procPowerRegisterSuspendResumeNotification.Find(); err != nil {
		return nil, fmt.Errorf("当前系统不支持电源通知注册: %w", err)
	}

	pn := &notifier{
		onSuspend: onSuspend,
		onResume:  onResume,
	}

	pn.callback = windows.NewCallback(func(context uintptr, eventType uint32, setting uintptr) uintptr {
		defer func() {
			// 回调运行在系统线程上，任何 panic 都不能逃逸到运行时之外。
			_ = recover()
		}()

		switch eventType {
		case pbtAPMSuspend:
			if pn.onSuspend != nil {
				pn.onSuspend()
			}
		case pbtAPMResumeSuspend, pbtAPMResumeAutomatic:
			if pn.onResume != nil {
				pn.onResume()
			}
		}
		return 0
	})
	pn.params.callback = pn.callback

	ret, _, err := procPowerRegisterSuspendResumeNotification.Call(
		uintptr(deviceNotifyCallback),
		uintptr(unsafe.Pointer(&pn.params)),
		uintptr(unsafe.Pointer(&pn.handle)),
	)
	if ret != 0 {
		return nil, fmt.Errorf("注册电源通知失败，错误码=%d: %v", ret, err)
	}

	stop := func() {
		pn.stopOnce.Do(func() {
			if pn.handle != 0 {
				_, _, _ = procPowerUnregisterSuspendResumeNotification.Call(pn.handle)
				pn.handle = 0
			}
		})
	}
	return stop, nil
}

type powerSourceNotifier struct {
	handle   uintptr
	params   deviceNotifySubscribeParameters
	callback uintptr
	onChange func(bool)
	stopOnce sync.Once
}

func parseACDCSetting(setting *powerBroadcastSetting) (onBattery bool, ok bool) {
	if setting == nil || setting.PowerSetting != guidACDCPowerSource || setting.DataLength < 4 {
		return false, false
	}
	switch setting.Data {
	case powerConditionAC:
		return false, true
	case powerConditionDC, powerConditionHot:
		return true, true
	default:
		return false, false
	}
}

// RegisterPowerSourceNotifications 注册交流/电池供电切换实时通知（GUID_ACDC_POWER_SOURCE）。
func RegisterPowerSourceNotifications(onChange func(onBattery bool)) (func(), error) {
	if err := procPowerSettingRegisterNotification.Find(); err != nil {
		return nil, fmt.Errorf("当前系统不支持电源切换通知注册: %w", err)
	}

	pn := &powerSourceNotifier{
		onChange: onChange,
	}
	pn.callback = windows.NewCallback(func(_ uintptr, eventType uint32, setting unsafe.Pointer) uintptr {
		defer func() {
			_ = recover()
		}()
		if eventType != pbtPowerSettingChange || setting == nil {
			return 0
		}
		if onBattery, ok := parseACDCSetting((*powerBroadcastSetting)(setting)); ok && pn.onChange != nil {
			go pn.onChange(onBattery)
		}
		return 0
	})
	pn.params.callback = pn.callback

	ret, _, err := procPowerSettingRegisterNotification.Call(
		uintptr(unsafe.Pointer(&guidACDCPowerSource)),
		uintptr(deviceNotifyCallback),
		uintptr(unsafe.Pointer(&pn.params)),
		uintptr(unsafe.Pointer(&pn.handle)),
	)
	if ret != 0 {
		return nil, fmt.Errorf("注册电源切换通知失败，错误码=%d: %v", ret, err)
	}

	stop := func() {
		pn.stopOnce.Do(func() {
			if pn.handle != 0 {
				_, _, _ = procPowerSettingUnregisterNotification.Call(pn.handle)
				pn.handle = 0
			}
		})
	}
	return stop, nil
}