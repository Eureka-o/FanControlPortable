//go:build windows

package powernotify

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32Power         = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemPowerStatus = modKernel32Power.NewProc("GetSystemPowerStatus")
	procSetProcessInfo       = modKernel32Power.NewProc("SetProcessInformation")
)

const (
	acLineStatusOffline = 0
	batteryFlagNoSystem = 128

	processPowerThrottlingClass       = 4
	processPowerThrottlingVersion     = 1
	processPowerThrottlingExecSpeed   = 0x1
	processPowerThrottlingIgnoreTimer = 0x4
)

// systemPowerStatus mirrors Win32 SYSTEM_POWER_STATUS (12 bytes).
type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// processPowerThrottlingState mirrors Win32 PROCESS_POWER_THROTTLING_STATE (12 bytes).
type processPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

func isBatteryPowerStatus(status systemPowerStatus) bool {
	return status.ACLineStatus == acLineStatusOffline && status.BatteryFlag != batteryFlagNoSystem
}

// IsOnBatteryPower reports whether Windows is currently running on battery power.
func IsOnBatteryPower() bool {
	if err := procGetSystemPowerStatus.Find(); err != nil {
		return false
	}
	var status systemPowerStatus
	ret, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&status)))
	if ret == 0 {
		return false
	}
	return isBatteryPowerStatus(status)
}

func buildProcessEcoQoSStates(enabled bool) (full, fallback processPowerThrottlingState) {
	full = processPowerThrottlingState{
		Version:     processPowerThrottlingVersion,
		ControlMask: processPowerThrottlingExecSpeed | processPowerThrottlingIgnoreTimer,
	}
	fallback = processPowerThrottlingState{
		Version:     processPowerThrottlingVersion,
		ControlMask: processPowerThrottlingExecSpeed,
	}
	if enabled {
		full.StateMask = full.ControlMask
		fallback.StateMask = fallback.ControlMask
	}
	return full, fallback
}

// SetProcessEcoQoS hints Windows to schedule this process on efficiency cores at
// reduced power (EcoQoS) and ignore high-resolution timer requests (Win11 22H2+)
// when enabled, or restore normal scheduling when false.
func SetProcessEcoQoS(enabled bool) bool {
	if err := procSetProcessInfo.Find(); err != nil {
		return false
	}
	full, fallback := buildProcessEcoQoSStates(enabled)
	ret, _, _ := procSetProcessInfo.Call(
		uintptr(windows.CurrentProcess()),
		uintptr(processPowerThrottlingClass),
		uintptr(unsafe.Pointer(&full)),
		uintptr(unsafe.Sizeof(full)),
	)
	if ret != 0 {
		return true
	}
	ret, _, _ = procSetProcessInfo.Call(
		uintptr(windows.CurrentProcess()),
		uintptr(processPowerThrottlingClass),
		uintptr(unsafe.Pointer(&fallback)),
		uintptr(unsafe.Sizeof(fallback)),
	)
	return ret != 0
}
