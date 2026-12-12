package coreapp

import (
	"context"
	"math"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/bridge"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/powernotify"
	"github.com/Eureka-o/FanControlPortable/internal/smartcontrol"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const (
	temperatureSafetyFallbackThreshold = 3
	idleGpuBridgeRecycleDelay          = 2 * time.Minute
	idleGpuBridgeRecycleCooldown       = 5 * time.Minute
)

func (a *CoreApp) buildMonitoringTemperatureSelection(base types.TemperatureSelection, hasClients bool) (types.TemperatureSelection, bool) {
	wantSensorLists := hasClients && a.isSensorCatalogActive()
	selection := base
	selection.OmitSensorLists = !wantSensorLists
	selection.ForcePollGpu = wantSensorLists && a.isGpuSensorProbeActive()
	onBattery := a.onBatteryPower.Load()
	selection.LowPowerMode = onBattery
	if onBattery && selection.GpuReadMode != types.GPUReadModeAlways {
		selection.GpuLowPowerProtection = true
	}
	return selection, wantSensorLists
}

func shouldRecycleIdleGpuBridge(
	temp types.TemperatureData,
	selection types.TemperatureSelection,
	sensorCatalogActive, gpuProbeActive, recoveryRunning bool,
	idleSince, lastRecycle, now time.Time,
) (time.Time, bool) {
	selection = types.NormalizeTemperatureSelection(selection)
	eligible := temp.BridgeOk &&
		temp.TelemetryFresh &&
		temp.BridgeGpuMonitoringActive &&
		temp.GPUReadState == types.GPUReadStateNotPolled &&
		selection.GpuReadMode == types.GPUReadModeAuto &&
		selection.TempSource != types.TempSourceGPU &&
		!sensorCatalogActive &&
		!gpuProbeActive
	if !eligible {
		return time.Time{}, false
	}
	if idleSince.IsZero() {
		idleSince = now
	}
	if !recoveryRunning &&
		now.Sub(idleSince) >= idleGpuBridgeRecycleDelay &&
		(lastRecycle.IsZero() || now.Sub(lastRecycle) >= idleGpuBridgeRecycleCooldown) {
		return time.Time{}, true
	}
	return idleSince, false
}

type temperatureSafetyFallback struct {
	invalidSamples int
	active         bool
}

func (s *temperatureSafetyFallback) observe(autoControl, inputReady bool) (apply, recovered bool) {
	if !autoControl {
		*s = temperatureSafetyFallback{}
		return false, false
	}
	if inputReady {
		recovered = s.active
		*s = temperatureSafetyFallback{}
		return false, recovered
	}
	s.invalidSamples++
	// Keep applying the fallback while telemetry is unavailable so the target
	// can ramp toward the safe ceiling instead of jumping there in one write.
	return s.invalidSamples >= temperatureSafetyFallbackThreshold, false
}

func advanceTemperatureEMA(prev float64, ready bool, sampleTemp int, sampleCount int) (float64, int) {
	if !ready || sampleCount <= 1 {
		return float64(sampleTemp), sampleTemp
	}
	alpha := 2.0 / float64(sampleCount+1)
	next := alpha*float64(sampleTemp) + (1.0-alpha)*prev
	return next, int(math.Round(next))
}

func (s *temperatureSafetyFallback) markApplied() {
	s.active = true
}

func temperatureSafetyFallbackTarget(curve []types.FanCurvePoint, unit string, fanData *types.FanData) int {
	if len(curve) == 0 {
		return 0
	}
	_, target := smartcontrol.GetCurveRPMBounds(smartcontrol.CurveForUnit(curve, unit))
	target, _ = applyFlyDigiRuntimeCapabilityToTarget(target, fanData, unit)
	return target
}

func rampTemperatureSafetyFallbackTarget(target, previousTarget, rampUpLimit, rampDownLimit int) int {
	if target <= 0 || previousTarget < 0 {
		return target
	}
	return smartcontrol.ApplyRampLimit(target, previousTarget, rampUpLimit, rampDownLimit)
}

func isCrossUnitTelemetry(fanData *types.FanData) bool {
	return fanData != nil &&
		fanData.ControlUnit != "" &&
		fanData.TelemetryUnit != "" &&
		types.NormalizeFanSpeedUnit(fanData.ControlUnit) != types.NormalizeFanSpeedUnit(fanData.TelemetryUnit)
}

func fanDataTargetForControlUnit(fanData *types.FanData, unit string) int {
	if fanData == nil || types.NormalizeFanSpeedUnit(fanData.SpeedUnit) != types.NormalizeFanSpeedUnit(unit) {
		return -1
	}
	if types.IsPercentSpeedUnit(unit) && fanData.TargetPercentTicks > 0 {
		return types.ClampPercentTicks(fanData.TargetPercentTicks)
	}
	if fanData.TargetRPM > 0 {
		return fanDataSpeedForControlUnit(int(fanData.TargetRPM), unit)
	}
	if !isCrossUnitTelemetry(fanData) && fanData.CurrentRPM > 0 {
		return fanDataSpeedForControlUnit(int(fanData.CurrentRPM), unit)
	}
	return -1
}

const staleBridgeUpdateThreshold = 3

// curveFollowingWorkModeLabel 是曲线跟随形态下写给界面的工作模式文案。
//
// 取值必须落在前端 translateWorkModeLabel 的"自动档"别名表里（frontend/src/app/lib/work-mode.ts），
// 否则界面会把这一串原文直接显示出来，而不是显示「自动」。
const curveFollowingWorkModeLabel = "自动模式(实时转速)"

const smartControlLearningSaveInterval = 2 * time.Minute

// idleTemperatureMonitorInterval 是后台空闲（无 GUI 连接且未开启智能控温）时的温度采样间隔下限。
// 控制在 3s 以内以保证后台历史数据记录精度，同时避免 1s 高频唤醒。
const idleTemperatureMonitorInterval = 3 * time.Second

const monitorOnlyTemperatureInterval = 2 * time.Second

// batteryAutostartTempDefer 电池开机自启动仅监控时延迟启动温度桥接，避开登录期 CPU/磁盘尖峰；
// 若用户提前打开前台窗口，会立即结束等待并读取温度，启动后仍保持 ≤3s 后台采样记录。
const batteryAutostartTempDefer = 8 * time.Second

const (
	// idleMemoryReleaseCooldown 限制 GUI 断开后与启动稳态归还内存的最小间隔，避免频繁开关 GUI 时反复触发 GC。
	idleMemoryReleaseCooldown = 30 * time.Second
	// periodicMemoryReleaseInterval 与 GUI(170s)、TempBridge(165s) 错开，且避开 60s 历史落盘节拍。
	periodicMemoryReleaseInterval        = 155 * time.Second
	periodicMemoryReleaseIntervalBattery = 5 * time.Minute
	memoryReleaseBusyDefer               = 20 * time.Second
	recentBulkDeviceOpGuard              = 15 * time.Second
)

func (a *CoreApp) isMemoryReleaseBusy(now time.Time) bool {
	if a == nil {
		return false
	}
	if a.stopping.Load() ||
		a.memReleaseRunning.Load() ||
		a.blackSharkImageTransferActive() ||
		a.wifiScanRunning.Load() ||
		a.reconnectInProgress.Load() ||
		a.resumeRecoveryRunning.Load() ||
		a.temperatureBridgeRecoveryRunning.Load() ||
		a.systemSuspended.Load() ||
		a.noiseDiagnosticLeaseActive() ||
		a.isSensorCatalogActive() ||
		a.isGpuSensorProbeActive() ||
		a.blackSharkStateRefreshing.Load() {
		return true
	}
	if end := a.bulkDeviceOpEndUnix.Load(); end > 0 && now.Sub(time.Unix(0, end)) < recentBulkDeviceOpGuard {
		return true
	}
	return false
}

func corePeriodicMemoryReleaseInterval(onBattery, hasClients bool) time.Duration {
	if onBattery && !hasClients {
		return periodicMemoryReleaseIntervalBattery
	}
	return periodicMemoryReleaseInterval
}

func evaluateCoreMemoryRelease(
	now, startedAt, lastRelease, deferUntil time.Time,
	startupReleased, prevHasClients, hasClients, busy bool,
) (run bool, trimWorkingSet bool, nextDeferUntil time.Time) {
	return evaluateCoreMemoryReleaseWithInterval(
		now,
		startedAt,
		lastRelease,
		deferUntil,
		startupReleased,
		prevHasClients,
		hasClients,
		busy,
		periodicMemoryReleaseInterval,
	)
}

func evaluateCoreMemoryReleaseWithInterval(
	now, startedAt, lastRelease, deferUntil time.Time,
	startupReleased, prevHasClients, hasClients, busy bool,
	periodicInterval time.Duration,
) (run bool, trimWorkingSet bool, nextDeferUntil time.Time) {
	startupDue := !startupReleased && !hasClients && now.Sub(startedAt) >= idleMemoryReleaseCooldown
	disconnectDue := prevHasClients && !hasClients && (lastRelease.IsZero() || now.Sub(lastRelease) >= idleMemoryReleaseCooldown)
	ref := lastRelease
	if ref.IsZero() {
		ref = startedAt
	}
	periodicDue := !ref.IsZero() && now.Sub(ref) >= periodicInterval

	if !startupDue && !disconnectDue && !periodicDue {
		return false, false, time.Time{}
	}
	if !deferUntil.IsZero() && now.Before(deferUntil) {
		return false, false, deferUntil
	}
	if busy {
		return false, false, now.Add(memoryReleaseBusyDefer)
	}
	return true, !hasClients, time.Time{}
}

const (
	consecutiveBridgeFailureRestartThreshold = 2
	temperatureBridgeRestartCooldown         = 10 * time.Second
	maxTemperatureBridgeRestartCooldown      = 60 * time.Second
)

func bridgeRestartCooldown(attempts int) time.Duration {
	if attempts <= 0 {
		return temperatureBridgeRestartCooldown
	}
	cooldown := temperatureBridgeRestartCooldown
	for i := 0; i < attempts && cooldown < maxTemperatureBridgeRestartCooldown; i++ {
		cooldown *= 2
	}
	if cooldown > maxTemperatureBridgeRestartCooldown {
		return maxTemperatureBridgeRestartCooldown
	}
	return cooldown
}

// smartControlSampleContext identifies telemetry that may safely share
// transient prediction and learning state.
type smartControlSampleContext struct {
	selection types.TemperatureSelection
	speedUnit string
}

func newSmartControlSampleContext(selection types.TemperatureSelection, speedUnit string) smartControlSampleContext {
	return smartControlSampleContext{
		selection: types.NormalizeTemperatureSelection(selection),
		speedUnit: types.NormalizeFanSpeedUnit(speedUnit),
	}
}

func (a *CoreApp) recoverTemperatureBridge(reason string) {
	if !a.temperatureBridgeRecoveryRunning.CompareAndSwap(false, true) {
		return
	}
	a.safeGo("temperature-bridge-recover@"+reason, func() {
		defer a.temperatureBridgeRecoveryRunning.Store(false)
		a.bridgeManager.Stop()
		if err := a.bridgeManager.EnsureRunning(); err != nil {
			if bridge.IsStarting(err.Error()) {
				a.logInfo("温度桥接已开始后台自愈重启: %s", reason)
				return
			}
			a.logError("温度桥接自愈重启失败[%s]: %v", reason, err)
			return
		}
		a.logInfo("温度桥接已完成自愈重启: %s", reason)
	})
}

func (a *CoreApp) stopTemperatureMonitoring() {
	a.monitoringMutex.Lock()
	if a.monitoringDone != nil {
		a.monitoringStopping = true
		if a.monitoringCancel != nil {
			a.monitoringCancel()
		}
	}
	a.monitoringMutex.Unlock()
}

func (a *CoreApp) deviceControlReady() bool {
	return a.deviceRuntimeStatus().CanControl
}

// startTemperatureMonitoring 开始温度监控
func (a *CoreApp) startTemperatureMonitoring() {
	ctx, done, started := a.beginTemperatureMonitoring()
	if !started {
		return
	}
	defer a.finishTemperatureMonitoring(done)

	// 注意：不在此处立即调用 EnterAutoMode，因为在启动时温度数据（桥接程序）可能尚未就绪。
	// 如果在温度读取成功之前切换到软件控制模式，设备将不会收到转速指令，导致风扇停转。
	// EnterAutoMode 和转速设置会在首次成功读取温度后，由 SetFanSpeed 内部统一完成。

	cfg, cfgRevision := a.configManager.GetWithRevision()
	initialHasClients := a.ipcServer != nil && a.ipcServer.HasInteractiveClients()
	if a.isAutoStartLaunch && a.onBatteryPower.Load() && a.monitorOnlyActive() && !initialHasClients {
		a.logInfo("电池开机仅监控模式：延迟 %v 启动温度桥接以降低开机功耗（打开界面将立即唤醒）", batteryAutostartTempDefer)
		deferTimer := time.NewTimer(batteryAutostartTempDefer)
		var wakeCh <-chan struct{}
		if a.ipcServer != nil {
			wakeCh = a.ipcServer.InteractiveClientWake()
		}
		for !a.ipcServerHasInteractiveClients() {
			select {
			case <-ctx.Done():
				deferTimer.Stop()
				return
			case <-deferTimer.C:
				goto deferDone
			case <-wakeCh:
				if a.ipcServerHasInteractiveClients() {
					initialHasClients = true
					goto deferDone
				}
			}
		}
		initialHasClients = true
	deferDone:
		deferTimer.Stop()
	}

	updateInterval := monitorOnlySamplingInterval(temperatureMonitorInterval(cfg.TempUpdateRate), a.monitorOnlyActive())

	// 0x07 主机信息推送：节拍归 device 侧的推送循环（官方挂点也在"启动监控"这里）。
	// 设 1 Hz 并立刻推一帧，免得 LCD 参数页要等到第一个 tick；同值会短路，重复启动安全。
	if a.deviceManager != nil && (a.deviceManager.IsBlackSharkProfileActive() || a.deviceManager.IsBRB03Active()) {
		if err := a.deviceManager.SetBlackSharkHostInfoRefreshInterval(
			blackSharkSysInfoInterval, a.blackSharkHostInfoPushEntries); err != nil {
			a.logError("启动 0x07 主机信息推送失败: %v", err)
		} else if entries := a.blackSharkHostInfoPushEntries(); len(entries) > 0 {
			a.deviceManager.SendBlackSharkHostInfoFrame(entries)
		}
	}

	// 温度采样使用 EMA 平滑。
	sampleCount := max(cfg.TempSampleCount, 1)
	tempEMA := 0.0
	tempEMAReady := false

	rawTempHistory := make([]int, 0, 6)
	recentAvgTemps := make([]int, 0, 24)
	recentControlTemps := make([]int, 0, 24)
	risePredictionSamples := make([]smartcontrol.RisePredictionSample, 0, 12)
	// lastGateReason 记录上一次的闸门判定，用于"判定变化时才记一条日志"（避免刷屏）。
	lastGateReason := ""
	// selectionRevision 跟踪上次构建 TemperatureSelection 时的 cfg 版本，
	// revision 未变时复用 cachedSelection，避免每 tick 重建结构体。
	cachedSelection := types.TemperatureSelection{
		TempSource:            cfg.TempSource,
		GpuDevice:             cfg.GpuDevice,
		CpuSensor:             cfg.CpuSensor,
		GpuSensor:             cfg.GpuSensor,
		CpuPowerSensor:        cfg.CpuPowerSensor,
		GpuPowerSensor:        cfg.GpuPowerSensor,
		GpuReadMode:           cfg.GpuReadMode,
		GpuLowPowerProtection: cfg.GpuLowPowerProtection,
	}
	selectionRevision := cfgRevision
	initialHasClients = a.ipcServer != nil && a.ipcServer.HasInteractiveClients()
	if !initialHasClients && (a.isSensorCatalogActive() || a.isGpuSensorProbeActive()) {
		a.clearSensorCatalogLeases()
	}
	initialReadSelection, _ := a.buildMonitoringTemperatureSelection(cachedSelection, initialHasClients)
	initialTemp := a.tempReader.Read(initialReadSelection)
	if initialTemp.ControlTemp > 0 {
		rawTempHistory = append(rawTempHistory, initialTemp.ControlTemp)
	}
	lastTargetRPM := -1
	// 黑鲨主机侧调速的去抖状态：目标与设备已收值的偏差方向（+1/-1，0 = 无待决偏差）
	// 及连续同向的拍数。控温目标流带温度噪声，会在运行点附近来回摆，摆幅能越过设备层
	// 死区，把设备拖进"向上渐变/向下渐变"的反复横跳（0x24 每次提交都重启设备渐变）。
	// 只有偏差方向连续多拍稳定才放行提交，方向一翻转就重计。
	blackSharkHostDebounceSign := 0
	blackSharkHostDebounceStreak := 0
	var safetyFallback temperatureSafetyFallback
	learningDirty := false
	defer func() {
		if !learningDirty {
			return
		}
		_, _, applied, err := a.commitConfigMutationIfRevision(cfgRevision, func(current *types.AppConfig) {
			current.SmartControl = cfg.SmartControl
		}, nil)
		if err != nil {
			a.logError("退出监控时保存学习曲线失败: %v", err)
		} else if !applied {
			a.logDebug("退出监控时配置已变化，放弃未提交的学习曲线")
		}
	}()
	lastLearningSave := time.Now()
	lastMonitorTick := time.Now()
	lastBridgeUpdateTime := initialTemp.UpdateTime
	staleBridgeUpdateCount := 0
	bridgeFailureCount := 0
	bridgeRestartAttempts := 0
	lastBridgeRestart := time.Time{}
	lastWiFiOverviewRefresh := time.Time{}
	var lastAsyncWiFiWriteUnixNano atomic.Int64
	var wifiOverviewRefreshRunning atomic.Bool
	var smartCfg types.SmartControlConfig
	smartCfgRevision := cfgRevision - 1

	// 每个曲线点对应一个稳态采样桶。
	speedUnit := a.activeDeviceSpeedUnit(&cfg)
	steadyObserver := newStableObserverForActiveUnit(smartControlCurveLen(&cfg), speedUnit)
	lastSmartSampleContext := newSmartControlSampleContext(cachedSelection, speedUnit)
	lastAutoControl := cfg.AutoControl
	lastSmartTelemetryUsable := false
	resetSmartControlSampling := func() {
		risePredictionSamples = risePredictionSamples[:0]
		steadyObserver = newStableObserverForActiveUnit(smartControlCurveLen(&cfg), speedUnit)
		lastSmartTelemetryUsable = false
	}
	timer := time.NewTimer(updateInterval)
	wifiOverviewInterval := wifiOverviewRefreshInterval(false, cfg.AutoControl)
	wifiOverviewTimer := time.NewTimer(wifiOverviewInterval)
	wifiOverviewTimerArmed := false
	if a.monitorOnlyActive() || a.deviceManager == nil || a.deviceManager.GetDeviceType() != types.DeviceTransportWiFi {
		wifiOverviewTimer.Stop()
	} else {
		wifiOverviewTimerArmed = true
	}
	defer timer.Stop()
	defer wifiOverviewTimer.Stop()

	prevHasClients := a.ipcServer != nil && a.ipcServer.HasInteractiveClients()
	var lastMemRelease time.Time
	var memReleaseDeferUntil time.Time
	startedAt := time.Now()
	startupMemReleased := false
	var gpuIdleRecycleSince time.Time
	var lastGpuBridgeRecycle time.Time

	for {
		select {
		case <-ctx.Done():
			return
		case <-wifiOverviewTimer.C:
			wifiOverviewTimerArmed = false
			now := time.Now()
			// revision 门控：与主 tick 保持一致，未变时复用已缓存的 cfg。
			// selection 重建由主 tick 的独立检查统一处理，此处只更新 cfg。
			if newRev := a.configManager.Revision(); newRev != cfgRevision {
				learningDirty = false
				cfg, cfgRevision = a.configManager.GetWithRevision()
			}
			hasClientsForOverview := a.ipcServer != nil && a.ipcServer.HasInteractiveClients()
			deviceType := ""
			if a.deviceManager != nil {
				deviceType = a.deviceManager.GetDeviceType()
			}
			wifiOverviewInterval = wifiOverviewRefreshInterval(hasClientsForOverview, cfg.AutoControl)
			if a.monitorOnlyActive() || deviceType != types.DeviceTransportWiFi {
				continue
			}
			if ts := lastAsyncWiFiWriteUnixNano.Swap(0); ts > 0 {
				if asyncAt := time.Unix(0, ts); asyncAt.After(lastWiFiOverviewRefresh) {
					lastWiFiOverviewRefresh = asyncAt
				}
			}
			if shouldRefreshWiFiOverviewState(deviceType, now, lastWiFiOverviewRefresh, false, wifiOverviewInterval) {
				lastWiFiOverviewRefresh = now
				a.refreshWiFiOverviewState(&wifiOverviewRefreshRunning)
			}
			wifiOverviewTimer.Reset(wifiOverviewInterval)
			wifiOverviewTimerArmed = true
		case <-timer.C:
			now := time.Now()
			gap := now.Sub(lastMonitorTick)
			lastMonitorTick = now
			// 先排掉"本机自己持设备写锁"造成的超长停摆（屏保上传/读图全程持 m.mutex）。
			// 这一支的处理与唤醒自愈的重启部分一致，但不拆连接；若不先排掉，
			// maybeRecoverFromSystemResume 会把上传进行中的这段停摆当成系统睡眠。
			if a.selfInflictedMonitorStall(gap, updateInterval) {
				a.logInfo("监控循环停摆 %s 由本机设备独占操作（屏保上传/读图）造成，跳过唤醒自愈并重宣示承载",
					gap.Round(time.Second))
				resetSmartControlSampling()
				lastTargetRPM = -1
				timer.Reset(updateInterval)
				continue
			}
			if a.maybeRecoverFromSystemResume("temperature-monitor", gap, updateInterval) {
				resetSmartControlSampling()
				lastTargetRPM = -1
				timer.Reset(updateInterval)
				continue
			}

			// revision 未变时跳过全量 AppConfig 拷贝（含 DeviceProfiles/FanCurveProfilesByDevice 等大字段），
			// 减少每 tick 产生的短命对象，降低 GC 压力。
			if newRev := a.configManager.Revision(); newRev != cfgRevision {
				learningDirty = false
				cfg, cfgRevision = a.configManager.GetWithRevision()
			}
			// TemperatureSelection 与 cfg 同步，独立于 cfg 读取检查。
			// wifiOverviewTimer 分支可能已更新 cfgRevision，此处统一重建，
			// 避免因分支顺序不同导致 selection 滞后一个 tick。
			if cfgRevision != selectionRevision {
				cachedSelection = types.TemperatureSelection{
					TempSource:            cfg.TempSource,
					GpuDevice:             cfg.GpuDevice,
					CpuSensor:             cfg.CpuSensor,
					GpuSensor:             cfg.GpuSensor,
					CpuPowerSensor:        cfg.CpuPowerSensor,
					GpuPowerSensor:        cfg.GpuPowerSensor,
					GpuReadMode:           cfg.GpuReadMode,
					GpuLowPowerProtection: cfg.GpuLowPowerProtection,
				}
				selectionRevision = cfgRevision
			}

			// 后台空闲（无 GUI 连接且未开启可用智能控温，或设备未连上）时放慢采样；智能控温可下发或前台打开时保持原频率。
			hasClients := a.ipcServer != nil && a.ipcServer.HasInteractiveClients()
			if !hasClients && (a.isSensorCatalogActive() || a.isGpuSensorProbeActive()) {
				a.clearSensorCatalogLeases()
			}
			onBattery := powernotify.IsOnBatteryPower()
			a.syncPowerEconomyState(onBattery)
			autoControlActive := cfg.AutoControl && a.deviceControlReady()
			updateInterval = monitorOnlySamplingInterval(activeTemperatureMonitorInterval(cfg.TempUpdateRate, hasClients, autoControlActive), a.monitorOnlyActive())
			wasConnected := prevHasClients
			wifiDeviceActive := !a.monitorOnlyActive() && a.deviceManager != nil && a.deviceManager.GetDeviceType() == types.DeviceTransportWiFi
			if wifiDeviceActive && !wifiOverviewTimerArmed {
				wifiOverviewTimer.Reset(wifiOverviewRefreshInterval(hasClients, cfg.AutoControl))
				wifiOverviewTimerArmed = true
			} else if !wifiDeviceActive && wifiOverviewTimerArmed {
				wifiOverviewTimer.Stop()
				wifiOverviewTimerArmed = false
			}

			readSelection, wantSensorLists := a.buildMonitoringTemperatureSelection(cachedSelection, hasClients)
			temp := a.tempReader.Read(readSelection)
			staleBridgeTelemetry := false
			if temp.BridgeOk {
				bridgeFailureCount = 0
				hadBridgeUpdate := lastBridgeUpdateTime > 0
				lastBridgeUpdateTime, staleBridgeUpdateCount, staleBridgeTelemetry = trackBridgeTemperatureStaleness(temp, lastBridgeUpdateTime, staleBridgeUpdateCount)
				if staleBridgeTelemetry {
					if lastBridgeRestart.IsZero() || time.Since(lastBridgeRestart) >= bridgeRestartCooldown(bridgeRestartAttempts) {
						a.logError("温度桥接返回的 updateTime 连续 %d 次未变化，触发桥接重连自愈", staleBridgeUpdateCount+1)
						a.recoverTemperatureBridge("stale-update")
						lastBridgeRestart = time.Now()
						bridgeRestartAttempts++
						lastBridgeUpdateTime = 0
						staleBridgeUpdateCount = 0
					}
				} else if hadBridgeUpdate && staleBridgeUpdateCount == 0 {
					bridgeRestartAttempts = 0
				}
			} else {
				lastBridgeUpdateTime = 0
				staleBridgeUpdateCount = 0
				if shouldRestartTemperatureBridge(temp) {
					bridgeFailureCount++
					if bridgeFailureCount >= consecutiveBridgeFailureRestartThreshold &&
						(lastBridgeRestart.IsZero() || time.Since(lastBridgeRestart) >= bridgeRestartCooldown(bridgeRestartAttempts)) {
						a.logError("温度桥接连续 %d 次读取失败，触发桥接重连自愈: %s", bridgeFailureCount, temp.BridgeMsg)
						a.recoverTemperatureBridge("read-failure")
						lastBridgeRestart = time.Now()
						bridgeRestartAttempts++
						bridgeFailureCount = 0
					}
				} else {
					bridgeFailureCount = 0
				}
			}

			a.mutex.Lock()
			previousTemp := a.currentTemp
			temp = mergeTemperatureHardwareMetadata(previousTemp, temp)
			if !wantSensorLists {
				stripSensorLists(&temp)
			}
			a.currentTemp = temp
			a.mutex.Unlock()

			var recycleIdleGpuBridge bool
			gpuIdleRecycleSince, recycleIdleGpuBridge = shouldRecycleIdleGpuBridge(
				temp,
				readSelection,
				a.isSensorCatalogActive(),
				a.isGpuSensorProbeActive(),
				a.temperatureBridgeRecoveryRunning.Load(),
				gpuIdleRecycleSince,
				lastGpuBridgeRecycle,
				now,
			)
			if recycleIdleGpuBridge {
				lastGpuBridgeRecycle = now
				a.logInfo("独显已持续休眠，静默回收温度桥接中的显卡监控资源")
				a.recoverTemperatureBridge("idle-gpu-recycle")
			}

			// 黑鲨参照源：cpu/gpu 固定，max 动态取更高项（带迟滞 + 最小间隔）。
			// 与上面那条推送同频挂在这里，理由相同：主机采样只应有一个来源。
			a.syncBlackSharkCoolingSourceForMax(cfg, temp.CPUTemp, temp.GPUTemp)

			fanData := a.deviceManager.GetCurrentFanData()
			if pluginSt := a.activePluginSession(); pluginSt != nil && pluginSt.lastFanData != nil {
				fanData = pluginSt.lastFanData
			}
			historyPoint, recorded := a.tempHistory.Add(temp, fanData)
			if a.pluginManager != nil {
				a.pluginManager.PublishSystemTelemetry(&temp)
			}

			// 广播温度更新（无 GUI 客户端时跳过差分与序列化，降低后台每 tick 开销）
			if hasClients {
				eventTemp := compactTemperatureEventPayload(temp, previousTemp)
				a.ipcServer.BroadcastEvent(ipc.EventTemperatureUpdate, eventTemp)
				if recorded {
					a.ipcServer.BroadcastEvent(ipc.EventTemperatureHistoryUpdate, historyPoint)
				}
			}

			if cfgRevision != smartCfgRevision {
				smartChanged := false
				speedUnit = a.activeDeviceSpeedUnit(&cfg)
				smartCfg, smartChanged = smartcontrol.NormalizeConfigForUnit(cfg.SmartControl, a.smartControlCurveInterp(&cfg), cfg.DebugMode, speedUnit)
				smartCfgRevision = cfgRevision
				if smartChanged {
					updatedCfg, updatedRevision, applied, persistErr := a.commitConfigMutationIfRevision(cfgRevision, func(current *types.AppConfig) {
						current.SmartControl = smartCfg
					}, nil)
					if persistErr != nil {
						a.logError("保存智能控温配置失败: %v", persistErr)
						cfg, cfgRevision = a.configManager.GetWithRevision()
						smartCfgRevision = cfgRevision - 1
						timer.Reset(updateInterval)
						continue
					}
					if !applied {
						cfg, cfgRevision = a.configManager.GetWithRevision()
						smartCfgRevision = cfgRevision - 1
						timer.Reset(updateInterval)
						continue
					}
					cfg = updatedCfg
					cfgRevision = updatedRevision
					smartCfg = cfg.SmartControl
					smartCfgRevision = updatedRevision
				}
			}
			advancedTelemetryUsable := !cfg.PowerSpoofEnabled && !staleBridgeTelemetry && hasUsableSmartControlTelemetry(temp)
			if !advancedTelemetryUsable && lastSmartTelemetryUsable {
				resetSmartControlSampling()
			}
			lastSmartTelemetryUsable = advancedTelemetryUsable

			inputReady := automaticControlInputReady(temp)
			controlReady := a.deviceControlReady()
			if controlReady && lastTargetRPM < 0 {
				speedUnit = a.activeDeviceSpeedUnit(&cfg)
				lastTargetRPM = fanDataTargetForControlUnit(fanData, speedUnit)
			}
			applySafetyFallback, safetyFallbackRecovered := false, false
			switch {
			case !cfg.AutoControl:
				applySafetyFallback, safetyFallbackRecovered = safetyFallback.observe(cfg.AutoControl, inputReady)
			case controlReady && !bridge.IsStarting(temp.BridgeMsg) && !staleBridgeTelemetry && temp.TelemetrySource != types.TelemetrySourceBridgeCache:
				applySafetyFallback, safetyFallbackRecovered = safetyFallback.observe(true, inputReady)
			}
			if safetyFallbackRecovered {
				a.forceNextAutoTarget.Store(true)
				// 变频下"强制下一拍"已经不下发任何东西（曲线已写进设备），
				// 遥测恢复后必须显式把该档曲线写回设备，否则设备可能还停在安全回退/固定形态。
				a.reassertBlackSharkInverterGear("温度遥测恢复")
				a.logInfo("温度遥测已恢复，退出安全转速并恢复正常自动控制")
			}
			if cfg.AutoControl && inputReady && !lastAutoControl {
				a.forceNextAutoTarget.Store(true)
				a.reassertBlackSharkInverterGear("自动控制刚生效")
			}
			safetyFallbackDecisionRecorded := false
			if applySafetyFallback && controlReady {
				if a.noiseDiagnosticLeaseActive() {
					a.cancelNoiseDiagnosticLease("温度遥测安全回退")
				}
				speedUnit = a.activeDeviceSpeedUnit(&cfg)
				target := temperatureSafetyFallbackTarget(a.smartControlCurveInterp(&cfg), speedUnit, fanData)
				// 安全回退也套上升/降温限速：回退本身可能就是一大跳，限速能避免转速突变。
				target = rampTemperatureSafetyFallbackTarget(target, lastTargetRPM, smartCfg.RampUpLimit, smartCfg.RampDownLimit)
				if target > 0 {
					// 安全回退是"重要写入"：先作废还排着队的例行目标，否则那条旧目标随后会把安全值盖掉。
					a.arbiterWrite().BumpControlEpoch()
					a.deviceManager.CancelPendingSpeedPush()
					// 必须按固定形态下发（`false`）：变频形态下主机不下发转速，回退会被静默吞掉并假报成功。
					writeSucceeded := a.setTargetSpeedWithMode(target, speedUnit, false)
					gateReason := "write-failed"
					if writeSucceeded {
						gateReason = "temperature-safety-fallback"
					}
					a.setSmartControlDecision(smartcontrol.Decision{
						Active:         true,
						ControlTemp:    temp.ControlTemp,
						ControlSource:  types.NormalizeTempSource(temp.ControlSource),
						SpeedUnit:      speedUnit,
						SafetyFallback: true,
						FinalTarget:    target,
						WriteAttempted: true,
						WriteSucceeded: writeSucceeded,
						GateReason:     gateReason,
						Confidence:     "safety",
					})
					safetyFallbackDecisionRecorded = true
					if writeSucceeded {
						safetyFallback.markApplied()
						lastTargetRPM = target
						a.logError("连续 %d 次未获得可信温度，已切换到安全转速: %d%s", safetyFallback.invalidSamples, displaySpeedForLog(target, speedUnit), types.FanSpeedDisplaySuffix(speedUnit))
					} else {
						a.logError("温度失效安全转速下发失败，将在下个周期重试: %d%s", displaySpeedForLog(target, speedUnit), types.FanSpeedDisplaySuffix(speedUnit))
					}
				}
			}
			if cfg.AutoControl && inputReady && controlReady {
				speedUnit = a.activeDeviceSpeedUnit(&cfg)
				sampleContext := newSmartControlSampleContext(cachedSelection, speedUnit)
				contextChanged := !lastAutoControl || sampleContext != lastSmartSampleContext
				if contextChanged {
					unitChanged := sampleContext.speedUnit != lastSmartSampleContext.speedUnit
					resetSmartControlSampling()
					if unitChanged {
						lastTargetRPM = -1
					}
				}
				lastAutoControl = true
				lastSmartSampleContext = sampleContext
				interpCurve := a.smartControlCurveInterp(&cfg)
				controlCurve := smartcontrol.CurveForUnit(interpCurve, speedUnit)
				// 采样窗口变化时重置 EMA，避免阶跃。
				newSampleCount := max(cfg.TempSampleCount, 1)
				if newSampleCount != sampleCount {
					sampleCount = newSampleCount
					tempEMAReady = false
				}
				// 设备独占任务（屏保图传）刚结束：窗口里循环被饿住十几秒，旧 EMA 不能当"上一个采样"
				// 接着平滑（那等于把空洞折成一个采样步长）—— 与上面"窗口变化"同一处置：丢旧、重新起。
				if a.reseedTempEMA.Swap(false) {
					tempEMAReady = false
				}

				if steadyObserver == nil || len(controlCurve) != steadyObserver.CurveLen() {
					steadyObserver = newStableObserverForActiveUnit(len(controlCurve), speedUnit)
				} else if steadyObserver.SetUnit(speedUnit) {
					lastTargetRPM = -1
				}

				sampleTemp := temp.ControlTemp
				sampleSpikeSuppressed := false
				if smartCfg.FilterTransientSpike {
					sampleTemp, sampleSpikeSuppressed = smartcontrol.FilterTransientSample(temp.ControlTemp, rawTempHistory, smartCfg.Hysteresis)
				}
				if len(rawTempHistory) >= 6 {
					copy(rawTempHistory, rawTempHistory[len(rawTempHistory)-5:])
					rawTempHistory = append(rawTempHistory[:5], temp.ControlTemp)
				} else {
					rawTempHistory = append(rawTempHistory, temp.ControlTemp)
				}

				var avgTemp int
				tempEMA, avgTemp = advanceTemperatureEMA(tempEMA, tempEMAReady, sampleTemp, sampleCount)
				tempEMAReady = true

				if len(recentAvgTemps) >= 24 {
					copy(recentAvgTemps, recentAvgTemps[len(recentAvgTemps)-23:])
					recentAvgTemps = append(recentAvgTemps[:23], avgTemp)
				} else {
					recentAvgTemps = append(recentAvgTemps, avgTemp)
				}

				controlTemp := avgTemp
				controlSpikeSuppressed := false
				if smartCfg.FilterTransientSpike {
					controlTemp, controlSpikeSuppressed = smartcontrol.FilterTransientSpike(avgTemp, recentAvgTemps, smartCfg.TargetTemp, smartCfg.Hysteresis)
				}
				// 发布给 0x07 推送：设备跟随模式下设备按这条温度跑自己的曲线，
				// 与主机决策共用同一份平滑/过滤后的输入。
				a.publishBlackSharkControlTemp(controlTemp, temp.ControlSource)
				spikeSuppressed := sampleSpikeSuppressed || controlSpikeSuppressed
				advancedSampleUsable := advancedTelemetryUsable && validSmartControlTemperature(controlTemp)
				if !advancedSampleUsable {
					if lastSmartTelemetryUsable {
						resetSmartControlSampling()
					}
					lastSmartTelemetryUsable = false
				} else if spikeSuppressed {
					risePredictionSamples = risePredictionSamples[:0]
					advancedSampleUsable = false
				} else {
					lastSmartTelemetryUsable = true
				}
				if len(recentControlTemps) >= 24 {
					copy(recentControlTemps, recentControlTemps[len(recentControlTemps)-23:])
					recentControlTemps = append(recentControlTemps[:23], controlTemp)
				} else {
					recentControlTemps = append(recentControlTemps, controlTemp)
				}

				prevTargetRPM := lastTargetRPM
				if a.autoPushFailed.Swap(false) && prevTargetRPM > 0 {
					// 上一拍的异步下发失败了 ⇒ 把去重状态放回"未确认"，逼这一拍重试。
					lastTargetRPM = -1
					prevTargetRPM = -1
					a.logDebug("检测到上一拍异步速度下发失败，重置去重状态以重试")
				}

				actualSpeed := 0
				actualSpeedValid := false
				crossUnitTelemetry := isCrossUnitTelemetry(fanData)
				if !crossUnitTelemetry && fanData != nil && fanData.CurrentRPM > 0 {
					actualSpeed = fanDataSpeedForControlUnit(int(fanData.CurrentRPM), speedUnit)
					actualSpeedValid = true
				}

				effectivePower := smartcontrol.EffectivePower{}
				if advancedSampleUsable {
					if !cfg.PowerSpoofEnabled {
						effectivePower = effectiveTemperaturePower(temp)
					}
					nextSample := newSmartControlRisePredictionSample(now, temp, controlTemp, effectivePower, prevTargetRPM, actualSpeed, actualSpeedValid)
					if len(risePredictionSamples) >= 12 {
						copy(risePredictionSamples, risePredictionSamples[len(risePredictionSamples)-11:])
						risePredictionSamples = append(risePredictionSamples[:11], nextSample)
					} else {
						risePredictionSamples = append(risePredictionSamples, nextSample)
					}
				}
				// 黑鲨两条路径都吃不到升温预测的价值：跟随形态主机不下发转速（设备按自己的
				// 四点曲线渐变跟随温度），host-speed 形态设备内置渐变闭环远快于主机的
				// RampUpLimit 爬升，预测的提前量无法兑现，其 Boost 骤撤反而制造
				// "目标冲高→回落"的摆动（摆动证据与数字见 docs/blackshark-design-notes.md）。
				// 这里只关预测，学习、曲线插值与 RampLimit 保持原样。
				blackSharkPredictionDisabled := a.deviceManager.IsBlackSharkActive() || a.deviceManager.IsBRB03Active()
				decision := smartcontrol.EvaluateDecision(smartcontrol.DecisionInput{
					ControlTemp:           controlTemp,
					ControlSource:         temp.ControlSource,
					Curve:                 interpCurve,
					Config:                smartCfg,
					SpeedUnit:             speedUnit,
					PreviousTarget:        prevTargetRPM,
					AdvancedTelemetry:     advancedSampleUsable && !blackSharkPredictionDisabled,
					PowerAvailable:        effectivePower.CPUValid || effectivePower.GPUValid,
					RisePredictionSamples: risePredictionSamples,
				})
				targetRPM := decision.FinalTarget
				predictionActive := decision.PredictionRampMultiplier > 1 || decision.TemperatureRiseBoost > 0

				rawAxisNoiseTarget := targetRPM
				axisNoiseAdjusted := false
				if adjustedTarget, adjusted := axisNoiseTargetForDevice(cfg, a.activeDeviceCurveScopeKey(cfg), targetRPM, prevTargetRPM, speedUnit); adjusted {
					targetRPM = min(adjustedTarget, decision.CurveMax)
					axisNoiseAdjusted = targetRPM != rawAxisNoiseTarget
				}

				targetLimited := false
				requestedTargetRPM := targetRPM
				targetRPM, targetLimited = applyFlyDigiRuntimeCapabilityToTarget(targetRPM, fanData, speedUnit)
				if targetLimited {
					a.logInfo("智能控温目标受飞智当前供电/挡位上限限制: %dRPM -> %dRPM", requestedTargetRPM, targetRPM)
				}
				// Enforce hardware startup floor for active drivers (e.g. HKC F50 Pro: 0=stop, 200=20% min spin).
				if minActive := a.activeDriverMinActiveTarget(); minActive > 0 && targetRPM > 0 && targetRPM < minActive {
					targetRPM = minActive
				}
				decision.NoiseAdjustment = requestedTargetRPM - rawAxisNoiseTarget
				decision.HardwareAdjustment = targetRPM - requestedTargetRPM
				decision.FinalTarget = targetRPM
				observedRPM := targetRPM
				if actualSpeedValid {
					observedRPM = actualSpeed
				}
				// 深停/零转检测：物理 RPM 与目标控制域分离；预期运转却读到新鲜 0 RPM 时 0ms 立即冻结学习。
				physicalRPM := 0
				physicalRPMValid := false
				if fanData != nil {
					if fanData.PhysicalRPMValid {
						physicalRPM = fanData.PhysicalRPM
						physicalRPMValid = true
					} else if types.IsRPMSpeedUnit(speedUnit) {
						physicalRPM = int(fanData.CurrentRPM)
						physicalRPMValid = true
					}
				}
				stallStatus := a.stallDetector.Evaluate(driver.StallInput{
					Now:                 now,
					Generation:          a.activeConnectionGeneration(),
					HasTarget:           targetRPM >= 0,
					TargetValue:         targetRPM,
					MinActiveTarget:     a.activeDriverMinActiveTarget(),
					PhysicalRPM:         physicalRPM,
					TelemetryFresh:      physicalRPMValid,
					TelemetryValid:      physicalRPMValid,
					HostControlled:      a.activeDriverHostControlsSpeed(),
					StallDetectDuration: a.activeDriverStallDetectDuration(),
				})
				if stallStatus.ResetLearningWindow && steadyObserver != nil {
					steadyObserver.Reset()
				}
				if pluginSt := a.activePluginSession(); pluginSt != nil {
					a.handleStallAlertTransition(stallStatus, pluginSt.displayName)
				} else {
					a.handleStallAlertTransition(stallStatus, "")
				}

				supportsZeroTarget := a.activeDriverSupportsZeroTarget()
				targetValid := targetRPM > 0 || (supportsZeroTarget && targetRPM == 0)
				forceSend := false
				if targetValid {
					forceSend = a.forceNextAutoTarget.Swap(false)
				}
				// 黑鲨主机侧调速：方向去抖（状态声明见 blackSharkHostDebounceSign）。
				// 强制下发、受控态首写（设备还没收过值）、设备侧跟随（主机不下发转速）
				// 都不走去抖，同时把状态清零，避免旧方向残留到下一段受控态。
				blackSharkHostDebounce := false
				brb03DeviceCurve := a.deviceManager.IsBRB03Active() && a.autoControlActive()
				switch {
				case brb03DeviceCurve, !a.deviceManager.IsBlackSharkActive() || !a.blackSharkHostControlsSpeed() || forceSend:
					blackSharkHostDebounceSign, blackSharkHostDebounceStreak = 0, 0
				default:
					pushed := a.deviceManager.BlackSharkLastPushedTargetRPM()
					if pushed <= 0 {
						blackSharkHostDebounceSign, blackSharkHostDebounceStreak = 0, 0
					} else {
						blackSharkHostDebounce = blackSharkHostDebounceAdvance(&blackSharkHostDebounceSign, &blackSharkHostDebounceStreak, targetRPM-pushed)
					}
				}
				noiseLeaseActive := a.noiseDiagnosticLeaseActive()
				shouldWrite := targetValid && !noiseLeaseActive && !brb03DeviceCurve && !blackSharkHostDebounce && (forceSend || shouldSendTargetSpeedWithZero(targetRPM, prevTargetRPM, smartCfg.MinRPMChange, fanData, speedUnit, supportsZeroTarget))
				gateReason := "minimum-change"
				switch {
				case !targetValid:
					gateReason = "no-target"
				case noiseLeaseActive:
					gateReason = "noise-diagnostic-active"
				case brb03DeviceCurve:
					gateReason = "device-curve-following"
				case forceSend:
					gateReason = "forced"
				case blackSharkHostDebounce:
					gateReason = "blackshark-speed-debounce"
				case shouldWrite:
					gateReason = "target-change"
				}

				confidence := "basic"
				if advancedSampleUsable {
					confidence = "medium"
					if actualSpeedValid {
						confidence = "high"
					}
				}
				decision.Timestamp = now.UTC().Format(time.RFC3339Nano)
				decision.WriteAttempted = shouldWrite
				decision.WriteSucceeded = false
				decision.GateReason = gateReason
				decision.Confidence = confidence
				a.setSmartControlDecision(decision)

				if shouldWrite {
					writeTarget := targetRPM
					writeUnit := speedUnit
					writeDeviceType := a.deviceManager.GetDeviceType()
					writeDecisionTS := decision.Timestamp
					writeAt := now
					writeGen := a.syncWriteArbiterGenerationIfOpen()
					writeEpoch := a.arbiterWrite().ControlEpoch()
					pluginSession := a.activePluginSession()
					task := driver.WriteTask{
						Generation:  writeGen,
						HasTarget:   true,
						TargetValue: writeTarget,
						TargetUnit:  writeUnit,
						Execute: func(context.Context) (driver.WriteOutcome, error) {
							return a.executeLegacyTargetSpeedWrite(writeTarget, writeUnit, true)
						},
					}
					if pluginSession != nil {
						task = pluginTargetWriteTask(pluginSession, writeTarget, writeUnit)
					}
					task.Priority = driver.PrioritySmartControl
					task.ControlEpoch = writeEpoch
					task.Intent = "smart-control"
					task.CoalesceKey = "smart-control"
					task.OnDone = func(res driver.WriteResult) {
						if pluginSession != nil {
							a.reportPluginControlWrite(res, "智能控温下发")
						}
						switch res.Outcome {
						case driver.OutcomeWritten, driver.OutcomeSkipped:
							a.updateSmartControlDecisionWriteResult(writeDecisionTS, true)
							if res.Outcome == driver.OutcomeWritten && writeDeviceType == types.DeviceTransportWiFi {
								lastAsyncWiFiWriteUnixNano.Store(writeAt.UnixNano())
							}
						case driver.OutcomeFailed:
							a.updateSmartControlDecisionWriteResult(writeDecisionTS, false)
							a.autoPushFailed.Store(true)
							if pluginSession == nil {
								a.logError("智能控温速度下发失败，将在下个周期重试: %d%s: %v", displaySpeedForLog(writeTarget, writeUnit), types.FanSpeedDisplaySuffix(writeUnit), res.Err)
							}
						}
					}
					a.arbiterWrite().Submit(task)
					lastTargetRPM = targetRPM
				}

				// 曲线跟随形态下主机不下发转速（见上面 PushSpeedAsync 的注释）⇒ TargetRPM 会一直停在
				// 最后一次固定转速写入上。界面"目标"改由本机每拍算出的这个值提供：只写显示字段，
				// 不参与上面的节流判断，所以不会改变控制行为。
				// 判据用 a.autoControlActive() —— "变频/固定"只有这一个所有者（它还含 !CustomSpeedEnabled
				// 那一半），与设备层选形态时用的是同一个，别在这里另写一遍。
				// 主机侧调速下每拍都真的写了转速、TargetRPM 就是新的 ⇒ 不需要这个显示补丁，给了反而与
				// 设备层写的 TargetRPM 打架（"目标"一帧一个值）。
				if a.autoControlActive() && targetRPM > 0 && types.IsRPMSpeedUnit(speedUnit) &&
					(a.deviceManager.IsBlackSharkActive() && !a.blackSharkHostControlsSpeed() || a.deviceManager.IsBRB03Active()) {
					a.deviceManager.SetBlackSharkCurveTargetDisplay(targetRPM, curveFollowingWorkModeLabel)
				}

				// 诊断（低频）：判定变化时记一条，用于排查黑鲨"目标在动却一直不写"。
				// 只对黑鲨打，避免给其它设备增加日志噪声。
				if gateReason != lastGateReason && (a.deviceManager.IsBlackSharkActive() || a.deviceManager.IsBRB03Active()) {
					deviceTargetRPM := 0
					deviceCurrentRPM := 0
					if fanData != nil {
						deviceTargetRPM = int(fanData.TargetRPM)
						deviceCurrentRPM = int(fanData.CurrentRPM)
					}
					a.logInfo("智能控温闸门: %s（目标=%d%s 实测=%d 上次=%d 设备目标=%d 最小变化=%d unit=%s）",
						gateReason, displaySpeedForLog(targetRPM, speedUnit), types.FanSpeedDisplaySuffix(speedUnit),
						deviceCurrentRPM, prevTargetRPM, deviceTargetRPM, smartCfg.MinRPMChange, speedUnit)
				}
				lastGateReason = gateReason

				if smartCfg.Learning && advancedSampleUsable && !predictionActive && !targetLimited && !axisNoiseAdjusted && !a.noiseDiagnosticLeaseActive() && !stallStatus.FreezeLearning {
					steady := steadyObserver.ObserveWithEffectivePowerAt(now, controlTemp, observedRPM, effectivePower, controlCurve, smartCfg)
					if steady.BucketIdx >= 0 && smartcontrol.AllowsLongTermOffsetLearning(steady, smartCfg) {
						scopeKey := a.activeDeviceCurveScopeKey(cfg)
						noiseGain := noiseLearningGainForDevice(cfg, scopeKey, steady.MeanRPM, speedUnit)
						newOffsets, changed := learnSteadyOffsetForActiveUnit(steady.BucketIdx, steady.MeanTemp, steady.MeanPower, steady.HavePower, steady.LocalEff, steady.HaveEff, interpCurve, smartCfg.LearnedOffsets, smartCfg, speedUnit, noiseGain)
						if changed {
							nextSmartCfg := smartCfg
							nextSmartCfg.LearnedOffsets = newOffsets
							cfg.SmartControl = nextSmartCfg
							storeSmartControlOffsetsForDeviceKey(&cfg, scopeKey)
							smartCfg = cfg.SmartControl
							smartCfgRevision = cfgRevision
							learningDirty = true
						}
					}

					if learningDirty && time.Since(lastLearningSave) >= smartControlLearningSaveInterval {
						updatedCfg, updatedRevision, applied, err := a.commitConfigMutationIfRevision(cfgRevision, func(current *types.AppConfig) {
							current.SmartControl = cfg.SmartControl
						}, nil)
						if err != nil {
							a.logError("保存学习偏移失败: %v", err)
						} else if !applied {
							cfg, cfgRevision = a.configManager.GetWithRevision()
							smartCfgRevision = cfgRevision - 1
							learningDirty = false
							resetSmartControlSampling()
							timer.Reset(updateInterval)
							continue
						} else {
							cfg = updatedCfg
							cfgRevision = updatedRevision
							smartCfg = cfg.SmartControl
							smartCfgRevision = updatedRevision
							lastLearningSave = time.Now()
							learningDirty = false
						}
					}
				} else if !smartCfg.Learning || !advancedSampleUsable || predictionActive || targetLimited {
					steadyObserver.Reset()
				}

				if decision.BaseTarget > 0 {
					a.logDebug("智能控温: 最高=%d°C 基准=%s 当前=%d°C 平均=%d°C 控制温度=%d°C 基础=%d%s 学习=%+d 温升=%+d 坡度=%+d 噪声=%+d 硬件=%+d 目标=%d%s 原因=%s", temp.MaxTemp, temp.ControlSource, temp.ControlTemp, avgTemp, controlTemp, displaySpeedForLog(decision.BaseTarget, speedUnit), types.FanSpeedDisplaySuffix(speedUnit), decision.LearningOffset, decision.TemperatureRiseBoost, decision.RampAdjustment, decision.NoiseAdjustment, decision.HardwareAdjustment, displaySpeedForLog(decision.FinalTarget, speedUnit), types.FanSpeedDisplaySuffix(speedUnit), decision.GateReason)
				}
			}

			gateReason := smartcontrol.GateReason(cfg.AutoControl, inputReady, controlReady)
			if gateReason != "" {
				if !safetyFallbackDecisionRecorded {
					a.setSmartControlDecision(smartcontrol.Decision{
						ControlTemp:   temp.ControlTemp,
						ControlSource: types.NormalizeTempSource(temp.ControlSource),
						SpeedUnit:     speedUnit,
						GateReason:    gateReason,
					})
				}
				if lastAutoControl {
					resetSmartControlSampling()
				}
				lastAutoControl = false
				lastTargetRPM = -1
			}

			memBusy := a.isMemoryReleaseBusy(now) || recycleIdleGpuBridge || staleBridgeTelemetry
			if runMemRelease, trimWS, nextDefer := evaluateCoreMemoryReleaseWithInterval(
				now,
				startedAt,
				lastMemRelease,
				memReleaseDeferUntil,
				startupMemReleased,
				wasConnected,
				hasClients,
				memBusy,
				corePeriodicMemoryReleaseInterval(onBattery, hasClients),
			); runMemRelease {
				startupMemReleased = true
				lastMemRelease = now
				memReleaseDeferUntil = time.Time{}
				if a.memReleaseRunning.CompareAndSwap(false, true) {
					a.safeGo("release-memory", func() {
						defer a.memReleaseRunning.Store(false)
						debug.FreeOSMemory()
						if trimWS {
							trimProcessWorkingSet()
						}
					})
				}
			} else {
				memReleaseDeferUntil = nextDefer
			}
			prevHasClients = hasClients

			timer.Reset(updateInterval)
		}
	}

}

func (a *CoreApp) ipcServerHasInteractiveClients() bool {
	return a != nil && a.ipcServer != nil && a.ipcServer.HasInteractiveClients()
}

func (a *CoreApp) beginTemperatureMonitoring() (context.Context, chan struct{}, bool) {
	for {
		a.monitoringMutex.Lock()
		if a.monitoringDone == nil {
			parent := a.ctx
			if parent == nil {
				parent = context.Background()
			}
			ctx, cancel := context.WithCancel(parent)
			done := make(chan struct{})
			a.monitoringCancel = cancel
			a.monitoringDone = done
			a.monitoringStopping = false
			a.monitoringTemp.Store(true)
			a.monitoringMutex.Unlock()
			return ctx, done, true
		}
		if !a.monitoringStopping {
			a.monitoringMutex.Unlock()
			return nil, nil, false
		}
		previousDone := a.monitoringDone
		a.monitoringMutex.Unlock()
		<-previousDone
	}
}

func (a *CoreApp) finishTemperatureMonitoring(done chan struct{}) {
	a.monitoringMutex.Lock()
	if a.monitoringDone == done {
		a.monitoringCancel = nil
		a.monitoringDone = nil
		a.monitoringStopping = false
		a.monitoringTemp.Store(false)
		close(done)
	}
	a.monitoringMutex.Unlock()

	// 监控停了就别再空推 0x07（设 0 = 停；不是黑鲨时是空操作）。
	if a.deviceManager != nil {
		if err := a.deviceManager.SetBlackSharkHostInfoRefreshInterval(0, nil); err != nil {
			a.logDebug("停止 0x07 主机信息推送失败: %v", err)
		}
	}
}

func temperatureMonitorInterval(updateRateSeconds int) time.Duration {
	if updateRateSeconds < 1 {
		updateRateSeconds = 1
	}
	return time.Duration(updateRateSeconds) * time.Second
}

func monitorOnlySamplingInterval(interval time.Duration, monitorOnly bool) time.Duration {
	if monitorOnly && interval < monitorOnlyTemperatureInterval {
		return monitorOnlyTemperatureInterval
	}
	return interval
}

func activeTemperatureMonitorInterval(updateRateSeconds int, hasClients, autoControl bool) time.Duration {
	interval := temperatureMonitorInterval(updateRateSeconds)
	if !hasClients && !autoControl && idleTemperatureMonitorInterval > interval {
		return idleTemperatureMonitorInterval
	}
	return interval
}

func fanDataSpeedForControlUnit(speed int, unit string) int {
	if types.IsPercentSpeedUnit(unit) {
		return types.PercentToTicks(speed)
	}
	return speed
}

func displaySpeedForLog(speed int, unit string) int {
	if types.IsPercentSpeedUnit(unit) {
		return types.PercentTicksToIntegerPercent(speed)
	}
	return speed
}

func validSmartControlTemperature(temp int) bool {
	return temp > 0 && temp <= types.FanCurveMaxTemperature+15
}

// hasUsableSmartControlTelemetry gates only prediction and learning. Baseline
// automatic fan control intentionally continues to use its existing path.
func hasUsableSmartControlTelemetry(temp types.TemperatureData) bool {
	if !temp.TelemetryFresh || !validSmartControlTemperature(temp.ControlTemp) {
		return false
	}
	cpuTempValid := validSmartControlTemperature(temp.CPUTemp)
	gpuTempValid := validSmartControlTemperature(temp.GPUTemp) && temp.GPUReadState != types.GPUReadStateNotPolled
	switch types.NormalizeTempSource(temp.ControlSource) {
	case types.TempSourceCPU:
		return cpuTempValid
	case types.TempSourceGPU:
		return gpuTempValid
	default:
		return cpuTempValid || gpuTempValid
	}
}

// effectiveTemperaturePower keeps unknown power unknown. It is intentionally
// stricter than the display/control path: stale or implausible telemetry may
// still drive the existing safety controls, but must not train or predict.
func effectiveTemperaturePower(temp types.TemperatureData) smartcontrol.EffectivePower {
	if !hasUsableSmartControlTelemetry(temp) {
		return smartcontrol.EffectivePower{}
	}

	cpuTempValid := validSmartControlTemperature(temp.CPUTemp)
	gpuTempValid := validSmartControlTemperature(temp.GPUTemp) && temp.GPUReadState != types.GPUReadStateNotPolled
	cpuValid := cpuTempValid && smartcontrol.IsValidPowerWatts(temp.CPUPowerWatts)
	gpuValid := gpuTempValid && smartcontrol.IsValidPowerWatts(temp.GPUPowerWatts)
	cpuWatts := 0.0
	if cpuValid {
		cpuWatts = temp.CPUPowerWatts
	}
	gpuWatts := 0.0
	if gpuValid {
		gpuWatts = temp.GPUPowerWatts
	}

	switch types.NormalizeTempSource(temp.ControlSource) {
	case types.TempSourceCPU:
		if !cpuTempValid {
			return smartcontrol.EffectivePower{}
		}
		return smartcontrol.EffectivePower{
			CPUWatts: cpuWatts,
			CPUValid: cpuValid,
		}
	case types.TempSourceGPU:
		if !gpuTempValid {
			return smartcontrol.EffectivePower{}
		}
		return smartcontrol.EffectivePower{
			GPUWatts: gpuWatts,
			GPUValid: gpuValid,
		}
	default:
		if !cpuTempValid && !gpuTempValid {
			return smartcontrol.EffectivePower{}
		}
		return smartcontrol.EffectivePower{
			CPUWatts: cpuWatts,
			GPUWatts: gpuWatts,
			CPUValid: cpuValid,
			GPUValid: gpuValid,
		}
	}
}

func newSmartControlRisePredictionSample(now time.Time, temp types.TemperatureData, controlTemp int, power smartcontrol.EffectivePower, previousTarget, actualSpeed int, actualSpeedValid bool) smartcontrol.RisePredictionSample {
	cpuTemp := temp.CPUTemp
	if !validSmartControlTemperature(cpuTemp) {
		cpuTemp = 0
	}
	gpuTemp := temp.GPUTemp
	if !validSmartControlTemperature(gpuTemp) || temp.GPUReadState == types.GPUReadStateNotPolled {
		gpuTemp = 0
	}
	return smartcontrol.RisePredictionSample{
		SampledAt:        now,
		ControlTemp:      controlTemp,
		CPUTemp:          cpuTemp,
		GPUTemp:          gpuTemp,
		CPUPowerWatts:    power.CPUWatts,
		GPUPowerWatts:    power.GPUWatts,
		CPUPowerValid:    power.CPUValid,
		GPUPowerValid:    power.GPUValid,
		ControlSource:    types.NormalizeTempSource(temp.ControlSource),
		PreviousTarget:   previousTarget,
		ActualSpeed:      actualSpeed,
		ActualSpeedValid: actualSpeedValid,
	}
}

func newStableObserverForActiveUnit(curveLen int, unit string) *smartcontrol.StableObserver {
	if types.IsPercentSpeedUnit(unit) {
		return smartcontrol.NewPercentStableObserver(curveLen)
	}
	return smartcontrol.NewLegacyRPMStableObserver(curveLen)
}

func learnSteadyOffsetForActiveUnit(bucketIdx int, meanTemp int, meanPower float64, havePower bool, localEff float64, haveEff bool, curve []types.FanCurvePoint, prevOffsets []int, cfg types.SmartControlConfig, unit string, noiseGain float64) ([]int, bool) {
	return smartcontrol.LearnSteadyOffsetForUnitWithPowerAndNoiseGain(bucketIdx, meanTemp, meanPower, havePower, localEff, haveEff, smartcontrol.CurveForUnit(curve, unit), prevOffsets, cfg, unit, noiseGain)
}

func applyFlyDigiRuntimeCapabilityToTarget(targetRPM int, fanData *types.FanData, unit string) (int, bool) {
	if targetRPM <= 0 || !types.IsRPMSpeedUnit(unit) || fanData == nil || fanData.Transport != types.DeviceTransportHID {
		return targetRPM, false
	}
	capability := types.DecodeFlyDigiRuntimeCapability(fanData, nil)
	if fanData.FlyDigiCapability != nil {
		capability = *fanData.FlyDigiCapability
	}
	return types.FlyDigiClampRPMForCapability(targetRPM, capability)
}

func shouldSendTargetSpeed(targetRPM, prevTargetRPM, minRPMChange int, fanData *types.FanData, unit string) bool {
	return shouldSendTargetSpeedWithZero(targetRPM, prevTargetRPM, minRPMChange, fanData, unit, false)
}

func shouldSendTargetSpeedWithZero(targetRPM, prevTargetRPM, minRPMChange int, fanData *types.FanData, unit string, supportsZeroTarget bool) bool {
	if targetRPM < 0 {
		return false
	}
	if targetRPM == 0 {
		if !supportsZeroTarget {
			return false
		}
		if prevTargetRPM != 0 {
			return true
		}
		if fanData != nil {
			if isCrossUnitTelemetry(fanData) {
				return fanData.TargetPercentTicks > 0 || (fanData.PhysicalRPMValid && fanData.PhysicalRPM > 0)
			}
			return fanData.TargetRPM > 0 || fanData.CurrentRPM > 0
		}
		return false
	}
	if prevTargetRPM <= 0 {
		return true
	}
	if absRPMDelta(targetRPM, prevTargetRPM) >= minRPMChange {
		return true
	}
	if fanData == nil {
		return false
	}
	if isCrossUnitTelemetry(fanData) {
		if fanData.PhysicalRPMValid && fanData.PhysicalRPM == 0 {
			return true
		}
		deviceTarget := fanData.TargetPercentTicks
		if deviceTarget == 0 && fanData.TargetRPM > 0 {
			deviceTarget = fanDataSpeedForControlUnit(int(fanData.TargetRPM), unit)
		}
		return deviceTarget == 0 || absRPMDelta(targetRPM, deviceTarget) >= minRPMChange
	}
	deviceTargetRPM := fanDataSpeedForControlUnit(int(fanData.TargetRPM), unit)
	deviceCurrentRPM := fanDataSpeedForControlUnit(int(fanData.CurrentRPM), unit)
	if deviceCurrentRPM == 0 {
		return true
	}
	return deviceTargetRPM == 0 || absRPMDelta(targetRPM, deviceTargetRPM) >= minRPMChange
}

func shouldSendTargetRPM(targetRPM, prevTargetRPM, minRPMChange int, fanData *types.FanData) bool {
	return shouldSendTargetSpeed(targetRPM, prevTargetRPM, minRPMChange, fanData, types.FanSpeedUnitRPM)
}

func absRPMDelta(a, b int) int {
	delta := a - b
	if delta < 0 {
		return -delta
	}
	return delta
}

const (
	// blackSharkHostDebounceRPM 去抖判定的最小偏差，与设备层写死区同值：主机侧放行的
	// 偏差必须至少达到设备层不会跳过的量，两层判据才不自相矛盾。
	blackSharkHostDebounceRPM = 100
	// blackSharkHostDebounceStreakMin 偏差方向需连续成立的拍数（监控周期 1s）。
	// 摆动型目标通常一两拍就翻转方向；持续增减满两拍才放行，真实负载变化最多多等一拍。
	blackSharkHostDebounceStreakMin = 2
)

// blackSharkHostDebounceAdvance 用本拍偏差推进去抖状态，返回本拍是否仍被闸住。
// dev = 本拍目标 − 设备已收目标；偏差回到死区内即清零重计，方向翻转也清零重计。
func blackSharkHostDebounceAdvance(sign, streak *int, dev int) bool {
	if dev == 0 {
		*sign, *streak = 0, 0
		return false
	}
	magnitude, direction := dev, 1
	if dev < 0 {
		magnitude, direction = -dev, -1
	}
	if magnitude < blackSharkHostDebounceRPM {
		*sign, *streak = 0, 0
		return false
	}
	if direction == *sign {
		*streak++
	} else {
		*sign, *streak = direction, 1
	}
	return *streak < blackSharkHostDebounceStreakMin
}
