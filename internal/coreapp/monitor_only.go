package coreapp

import (
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/powernotify"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const monitorOnlyRestartDelay = 180 * time.Millisecond

func (a *CoreApp) monitorOnlyActive() bool {
	return a != nil && a.monitorOnly.Load()
}

// SetSkipBatteryAutoMonitorOnly suppresses automatic battery monitor-only on
// startup for the current launch (used when explicitly exiting monitor-only).
func (a *CoreApp) SetSkipBatteryAutoMonitorOnly(skip bool) {
	if a != nil {
		a.skipBatteryAutoMonitorOnly.Store(skip)
	}
}

// monitorOnlySessionActive reports whether monitor-only mode is active only for
// the current session (not persisted in config.json), so restarting restores normal mode.
func (a *CoreApp) monitorOnlySessionActive() bool {
	if a == nil || !a.sessionMonitorOnly.Load() {
		return false
	}
	if a.configManager != nil && a.monitoringConfigSnapshot().MonitorOnly {
		return false
	}
	return true
}

func (a *CoreApp) applyCoreEcoQoS(onBattery bool) {
	if a == nil {
		return
	}
	if a.ecoQoSApplied.Swap(onBattery) != onBattery {
		_ = powernotify.SetProcessEcoQoS(onBattery)
	}
}

func (a *CoreApp) applyStartupBatteryMonitorOnly(persisted bool, mode string, onBattery bool) bool {
	if a == nil {
		return false
	}
	a.onBatteryPower.Store(onBattery)
	a.applyCoreEcoQoS(onBattery)
	normalizedMode := types.NormalizeBatteryMonitorOnlyMode(mode)
	if !onBattery || persisted || a.sessionMonitorOnly.Load() || a.skipBatteryAutoMonitorOnly.Load() || normalizedMode == types.BatteryMonitorOnlyOff {
		return false
	}
	if normalizedMode == types.BatteryMonitorOnlyAutoStart && !a.isAutoStartLaunch {
		return false
	}
	a.sessionMonitorOnly.Store(true)
	a.batteryAutoMonitorOnly.Store(true)
	if normalizedMode == types.BatteryMonitorOnlyStartup && !a.isAutoStartLaunch {
		a.logInfo("检测到启动时正在使用电池，按离电节能方案自动启用单次仅监控模式（在首页退出即可恢复正常模式）")
	} else {
		a.logInfo("检测到开机时正在使用电池，自动启用单次仅监控模式（重启软件即可恢复正常模式）")
	}
	return true
}

func (a *CoreApp) syncPowerEconomyState(onBattery bool) {
	if a == nil {
		return
	}
	prevBattery := a.onBatteryPower.Swap(onBattery)
	a.applyCoreEcoQoS(onBattery)
	if prevBattery != onBattery && a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventPowerStatusUpdate, ipc.PowerStatusPayload{
			OnBattery: onBattery,
		})
	}
}

// SetSessionMonitorOnly carries the temporary homepage choice across the core
// restart without changing the persisted configuration.
func (a *CoreApp) SetSessionMonitorOnly(enabled bool) {
	if a == nil {
		return
	}
	a.sessionMonitorOnly.Store(enabled)
	if a.configManager != nil {
		a.refreshMonitorOnlyRuntime(a.configManager.Get().MonitorOnly)
	}
}

func (a *CoreApp) refreshMonitorOnlyRuntime(persisted bool) {
	if a == nil {
		return
	}
	active := persisted || a.sessionMonitorOnly.Load()
	previous := a.monitorOnly.Swap(active)
	a.applyCoreEcoQoS(a.onBatteryPower.Load())
	if previous == active {
		if active && a.deviceManager != nil {
			a.deviceManager.BlockWrites()
		}
		return
	}

	if active {
		a.logInfo("仅监控模式已启用：停止设备搜索、连接和硬件写入")
		a.cancelReconnect()
		if a.wifiScanControl != nil {
			a.wifiScanControl.Cancel()
		}
		if a.deviceManager != nil {
			a.deviceManager.BlockWrites()
		}
		if a.deviceManager != nil && a.deviceManager.IsConnected() {
			a.deviceManager.DisconnectSilently()
			newDeviceConnectionFlow(a).setRuntimeDisconnected("monitor-only")
			if a.ipcServer != nil {
				a.ipcServer.BroadcastEvent(ipc.EventDeviceDisconnected, nil)
			}
		}
		return
	}

	a.logInfo("仅监控模式已关闭：恢复设备搜索和连接")
	if a.deviceManager != nil {
		a.deviceManager.UnblockWrites()
	}
	if !a.systemSuspended.Load() {
		a.requestReconnect("monitor-only-disabled", []time.Duration{0})
	}
}

func (a *CoreApp) scheduleCoreRestart() {
	if a == nil {
		return
	}
	a.safeGo("restart-core", func() {
		time.Sleep(monitorOnlyRestartDelay)
		select {
		case a.quitChan <- true:
		default:
		}
	})
}

func (a *CoreApp) restartCore(params ipc.RestartCoreParams) bool {
	if params.MonitorOnlySession {
		a.SetSessionMonitorOnly(true)
	}
	a.scheduleCoreRestart()
	return true
}
