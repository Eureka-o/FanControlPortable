package coreapp

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/deviceprofiles"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

// onShowWindowRequest 显示窗口请求回调
func (a *CoreApp) onShowWindowRequest() {
	a.logInfo("收到显示窗口请求")

	// 通知所有已连接的 GUI 客户端显示窗口
	if a.ipcServer != nil && a.ipcServer.HasInteractiveClients() {
		a.ipcServer.BroadcastEvent("show-window", nil)
	} else {
		// 没有 GUI 连接，启动 GUI
		a.logInfo("没有 GUI 连接，尝试启动 GUI")
		if err := launchGUI(); err != nil {
			a.logError("启动 GUI 失败: %v", err)
		}
	}
}

// onQuitRequest 退出请求回调
func (a *CoreApp) onQuitRequest() {
	a.logInfo("收到退出请求")

	// 通知所有 GUI 客户端退出
	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent("quit", nil)
	}

	// 发送退出信号
	select {
	case a.quitChan <- true:
	default:
	}
}

func didDeviceSwitchToManualMode(previousMode, currentMode string) bool {
	if !isManualDeviceWorkMode(currentMode) {
		return false
	}
	if previousMode == "" {
		return false
	}
	return !isManualDeviceWorkMode(previousMode)
}

func isManualDeviceWorkMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "manual", "manual mode", "manual/fixed gear mode", "fixed gear mode", "fixed", "gear mode",
		"手动", "手动模式", "挡位工作模式":
		return true
	default:
		return false
	}
}

func cloneFanDataForBroadcast(data *types.FanData) *types.FanData {
	if data == nil {
		return nil
	}
	clone := *data
	if data.FlyDigiCapability != nil {
		capability := *data.FlyDigiCapability
		clone.FlyDigiCapability = &capability
	}
	return &clone
}

func fanDataEqualForBroadcast(left, right *types.FanData) bool {
	if left == right {
		return true
	}
	if left == nil || right == nil {
		return false
	}
	if left.ReportID != right.ReportID || left.MagicSync != right.MagicSync || left.Command != right.Command ||
		left.Status != right.Status || left.GearSettings != right.GearSettings || left.CurrentMode != right.CurrentMode ||
		left.Reserved1 != right.Reserved1 || left.CurrentRPM != right.CurrentRPM || left.TargetRPM != right.TargetRPM ||
		left.MaxGear != right.MaxGear || left.SetGear != right.SetGear || left.WorkMode != right.WorkMode ||
		left.Transport != right.Transport || left.SpeedUnit != right.SpeedUnit {
		return false
	}
	if left.FlyDigiCapability == nil || right.FlyDigiCapability == nil {
		return left.FlyDigiCapability == right.FlyDigiCapability
	}
	return *left.FlyDigiCapability == *right.FlyDigiCapability
}

// onFanDataUpdate 风扇数据更新回调
func (a *CoreApp) onFanDataUpdate(fanData *types.FanData) {
	if fanData != nil {
		a.connectionFlights.markSuccessfulRead()
	}
	a.mutex.Lock()
	if fanData != nil {
		a.lastSuccessfulDeviceReadAt = time.Now()
	}
	// 读路径用 revision 缓存快照，避免每条设备上报都做一次全量 AppConfig 深拷贝；
	// 只有下面真正要写配置的分支才取新的可写克隆（见 monitoringConfigSnapshot 的约束）。
	cfg := a.monitoringConfigSnapshot()
	currentWorkMode := ""
	if fanData != nil {
		currentWorkMode = fanData.WorkMode
	}
	deviceSwitchedToManual := didDeviceSwitchToManualMode(a.lastDeviceMode, currentWorkMode)

	// 检查工作模式变化
	// 如果开启了「断连保持配置模式」，则忽略设备状态变化，避免误判。
	if deviceSwitchedToManual &&
		cfg.AutoControl &&
		!a.userSetAutoControl &&
		!cfg.IgnoreDeviceOnReconnect {

		a.logInfo("检测到设备切换到挡位工作模式，自动关闭智能变频")
		// 写路径必须用新克隆：commitConfigUpdate 会原地把 NativeAutoBLEScanUnix 补进
		// 传入的 cfg 并把它广播给前端，绝不能把共享的缓存快照交给它。
		freshCfg := a.configManager.Get()
		freshCfg.AutoControl = false

		if err := a.commitConfigUpdate(freshCfg, nil); err != nil {
			a.logError("保存设备手动模式配置失败: %v", err)
		}
	} else if deviceSwitchedToManual &&
		cfg.AutoControl &&
		!a.userSetAutoControl &&
		cfg.IgnoreDeviceOnReconnect {
		a.logInfo("检测到设备模式变化，但已开启断连保持配置模式，保持APP配置不变")
	}

	a.lastDeviceMode = currentWorkMode
	broadcastFanData := !fanDataEqualForBroadcast(a.lastPublishedFanData, fanData)
	if broadcastFanData {
		a.lastPublishedFanData = cloneFanDataForBroadcast(fanData)
	}

	if a.userSetAutoControl {
		a.userSetAutoControl = false
	}

	a.mutex.Unlock()

	if a.pluginManager != nil && fanData != nil {
		a.pluginManager.PublishFanData(fanData)
	}

	// 广播风扇数据更新
	if broadcastFanData && a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventFanDataUpdate, fanData)
	}
}

// onDeviceDisconnect 设备断开回调
func (a *CoreApp) onDeviceDisconnect() {
	if a.pluginManager != nil {
		a.pluginManager.NotifyDeviceDisconnected()
	}
	a.cancelNoiseDiagnosticLease("设备断开")
	wasConnected := newDeviceConnectionFlow(a).setRuntimeDisconnected("device-disconnect")

	if wasConnected {
		a.logInfo("设备连接已断开，将在健康检查时尝试自动重连")
	}

	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventDeviceDisconnected, nil)
	}

	if a.autoReconnectSuppressed.Load() {
		a.logInfo("设备已手动断开，跳过自动重连")
		return
	}

	a.requestReconnect("device-disconnect", deviceDisconnectReconnectDelays())
}

func deviceDisconnectReconnectDelays() []time.Duration {
	return []time.Duration{
		400 * time.Millisecond,
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		30 * time.Second,
	}
}

func defaultReconnectDelays() []time.Duration {
	return []time.Duration{
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		30 * time.Second,
	}
}

func systemResumeReconnectDelays() []time.Duration {
	return []time.Duration{
		systemResumeReconnectDelay,
		8 * time.Second,
		15 * time.Second,
		20 * time.Second,
		30 * time.Second,
		30 * time.Second,
		60 * time.Second,
		60 * time.Second,
	}
}

func cloneReconnectDelays(delays []time.Duration) []time.Duration {
	if len(delays) == 0 {
		return defaultReconnectDelays()
	}
	cloned := make([]time.Duration, len(delays))
	copy(cloned, delays)
	return cloned
}

type reconnectAttemptResult struct {
	connected        bool
	alreadyConnected bool
	pluginGeneration uint64
	deviceInfo       map[string]string
	disconnect       func()
	isConnected      func() bool
}

const knownDeviceReconnectAttempts = 3

type successfulDeviceConnection struct {
	profile           types.DeviceProfile
	configuredProfile types.DeviceProfile
	profileKey        string
	pluginID          string
	pluginEndpointID  string
	failures          int
}

func (a *CoreApp) rememberSuccessfulConnection() {
	profile := a.deviceManager.ActiveProfile()
	if strings.TrimSpace(profile.ID) == "" {
		return
	}
	cfg := a.configManager.Get()
	types.NormalizeDeviceProfileConfig(&cfg)
	idx := deviceprofiles.FindIndex(cfg.DeviceProfiles, profile.ID)
	if idx < 0 {
		return
	}
	a.lastSuccessfulConnectionMu.Lock()
	a.lastSuccessfulConnection = &successfulDeviceConnection{
		profile:           deviceprofiles.CloneProfile(profile),
		configuredProfile: deviceprofiles.CloneProfile(cfg.DeviceProfiles[idx]),
		profileKey:        deviceProfileConnectionKeyForProfile(cfg.DeviceProfiles[idx], cfg.FanControlDeviceIp),
	}
	a.lastSuccessfulConnectionMu.Unlock()
}

func (a *CoreApp) reconnectLastSuccessfulDevice(
	ctx context.Context,
	cfg types.AppConfig,
	tryProfile func(types.DeviceProfile) (bool, map[string]string),
) (bool, map[string]string, bool) {
	if ctx.Err() != nil || a.monitorOnlyActive() || a.autoReconnectSuppressed.Load() || a.systemSuspended.Load() {
		return false, nil, true
	}
	a.lastSuccessfulConnectionMu.Lock()
	previous := a.lastSuccessfulConnection
	if previous == nil {
		a.lastSuccessfulConnectionMu.Unlock()
		return false, nil, false
	}
	idx := deviceprofiles.FindIndex(cfg.DeviceProfiles, previous.profile.ID)
	if idx < 0 || !reflect.DeepEqual(cfg.DeviceProfiles[idx], previous.configuredProfile) ||
		deviceProfileConnectionKeyForProfile(cfg.DeviceProfiles[idx], cfg.FanControlDeviceIp) != previous.profileKey {
		a.lastSuccessfulConnection = nil
		a.lastSuccessfulConnectionMu.Unlock()
		return false, nil, false
	}
	if types.IsManualCompatibilityDeviceTransport(previous.profile.Transport) {
		if !compatibilityConnectionEnabled(cfg) || types.ActiveDeviceProfile(&cfg).ID != previous.profile.ID {
			a.lastSuccessfulConnection = nil
			a.lastSuccessfulConnectionMu.Unlock()
			return false, nil, false
		}
	}
	if previous.failures >= knownDeviceReconnectAttempts {
		a.lastSuccessfulConnectionMu.Unlock()
		return false, nil, false
	}
	profile := deviceprofiles.CloneProfile(previous.profile)
	a.lastSuccessfulConnectionMu.Unlock()

	connected, info := tryProfile(profile)
	if !connected && ctx.Err() == nil && !a.autoReconnectSuppressed.Load() && !a.systemSuspended.Load() && !a.monitorOnlyActive() {
		a.lastSuccessfulConnectionMu.Lock()
		if a.lastSuccessfulConnection == previous {
			previous.failures++
		}
		a.lastSuccessfulConnectionMu.Unlock()
	}
	return connected, info, true
}

func (a *CoreApp) rememberSuccessfulPluginConnection(pluginID, endpointID string) {
	if strings.TrimSpace(pluginID) == "" || driver.NormalizeEndpointID(endpointID) == "" || a.configManager == nil {
		return
	}
	cfg := a.configManager.Get()
	if !a.isDeviceDriverEnabled(cfg, pluginID) {
		return
	}
	a.lastSuccessfulConnectionMu.Lock()
	a.lastSuccessfulConnection = &successfulDeviceConnection{
		pluginID:         pluginID,
		pluginEndpointID: driver.NormalizeEndpointID(endpointID),
	}
	a.lastSuccessfulConnectionMu.Unlock()
}

func (a *CoreApp) reconnectLastSuccessfulPluginDriver(ctx context.Context, cfg types.AppConfig) (reconnectAttemptResult, bool) {
	if ctx.Err() != nil || a.monitorOnlyActive() || a.autoReconnectSuppressed.Load() || a.systemSuspended.Load() {
		return reconnectAttemptResult{}, true
	}
	a.lastSuccessfulConnectionMu.Lock()
	previous := a.lastSuccessfulConnection
	if previous == nil || previous.pluginID == "" || previous.failures >= knownDeviceReconnectAttempts {
		a.lastSuccessfulConnectionMu.Unlock()
		return reconnectAttemptResult{}, false
	}
	pluginID, endpointID := previous.pluginID, previous.pluginEndpointID
	if !a.isDeviceDriverEnabled(cfg, pluginID) || driver.NormalizeEndpointID(endpointID) == "" {
		a.lastSuccessfulConnection = nil
		a.lastSuccessfulConnectionMu.Unlock()
		return reconnectAttemptResult{}, false
	}
	a.lastSuccessfulConnectionMu.Unlock()

	generation, _ := a.tryConnectDeviceDriver(ctx, endpointID, false)
	if generation == 0 && ctx.Err() == nil && !a.autoReconnectSuppressed.Load() && !a.systemSuspended.Load() && !a.monitorOnlyActive() {
		a.lastSuccessfulConnectionMu.Lock()
		if a.lastSuccessfulConnection == previous {
			previous.failures++
		}
		a.lastSuccessfulConnectionMu.Unlock()
	}
	if generation == 0 {
		return reconnectAttemptResult{}, true
	}
	return reconnectAttemptResult{connected: true, pluginGeneration: generation}, true
}

func (a *CoreApp) resetKnownDeviceReconnectAttempts() {
	a.lastSuccessfulConnectionMu.Lock()
	if a.lastSuccessfulConnection != nil {
		a.lastSuccessfulConnection.failures = 0
	}
	a.lastSuccessfulConnectionMu.Unlock()
}

func (a *CoreApp) requestReconnect(reason string, retryDelays []time.Duration) {
	if a == nil || a.stopping.Load() {
		return
	}
	if reason != "health-check" {
		a.healthReconnectFailures.Store(0)
	}
	if a.monitorOnlyActive() {
		a.logDebug("仅监控模式已启用，忽略重连请求: %s", reason)
		return
	}
	if a.autoReconnectSuppressed.Load() {
		a.logInfo("自动重连已被手动断开抑制，忽略请求: %s", reason)
		return
	}
	if a.systemSuspended.Load() {
		a.logDebug("系统仍处于挂起状态，忽略重连请求: %s", reason)
		return
	}

	delays := cloneReconnectDelays(retryDelays)
	ctx, cancel := context.WithCancel(context.Background())
	a.reconnectMutex.Lock()
	if a.autoReconnectSuppressed.Load() || a.systemSuspended.Load() {
		a.reconnectMutex.Unlock()
		cancel()
		return
	}
	if a.reconnectCancel != nil {
		currentPriority := a.reconnectIntentPriority.Load()
		incomingPriority := reconnectReasonPriority(reason)
		if shouldReplaceReconnectIntent(currentPriority, incomingPriority) {
			previousCancel := a.reconnectCancel
			a.reconnectGeneration++
			generation := a.reconnectGeneration
			a.reconnectCancel = cancel
			a.reconnectIntentPriority.Store(incomingPriority)
			wake := make(chan struct{}, 1)
			a.reconnectWake = wake
			a.reconnectMutex.Unlock()
			previousCancel()
			a.startReconnectLoop(ctx, cancel, reason, delays, generation, wake)
			return
		}
		wake := a.reconnectWake
		a.reconnectMutex.Unlock()
		cancel()
		if len(retryDelays) == 1 && retryDelays[0] <= 0 && wake != nil && incomingPriority >= currentPriority {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		return
	}
	a.reconnectGeneration++
	generation := a.reconnectGeneration
	a.reconnectCancel = cancel
	a.reconnectIntentPriority.Store(reconnectReasonPriority(reason))
	wake := make(chan struct{}, 1)
	a.reconnectWake = wake
	a.reconnectInProgress.Store(true)
	a.reconnectMutex.Unlock()

	a.startReconnectLoop(ctx, cancel, reason, delays, generation, wake)
}

func shouldReplaceReconnectIntent(current, incoming int32) bool {
	return incoming > current
}

func (a *CoreApp) startReconnectLoop(ctx context.Context, cancel context.CancelFunc, reason string, delays []time.Duration, generation uint64, wake <-chan struct{}) {
	a.safeGo("reconnect@"+reason, func() {
		defer func() {
			cancel()
			a.reconnectMutex.Lock()
			if a.reconnectGeneration == generation {
				a.reconnectCancel = nil
				a.reconnectWake = nil
				a.reconnectIntentPriority.Store(0)
				a.reconnectInProgress.Store(false)
			}
			a.reconnectMutex.Unlock()
		}()
		a.runReconnectLoopWithWake(ctx, reason, delays, generation, wake, a.reconnectDevice)
	})
}

func reconnectReasonPriority(reason string) int32 {
	switch reason {
	case "monitor-only-disabled":
		return 100
	case "blackshark-usb-arrival", "blackshark-usb-takeover", "hid-interface-arrival", "ble-interface-arrival":
		return 90
	case "system-resume":
		return 80
	case "startup":
		return 70
	case "device-disconnect":
		return 30
	case "health-check":
		return 10
	default:
		return 40
	}
}

func (a *CoreApp) cancelReconnect() {
	a.reconnectMutex.Lock()
	a.cancelReconnectLocked()
	a.reconnectMutex.Unlock()
	a.resetKnownDeviceReconnectAttempts()
}

func (a *CoreApp) cancelReconnectLocked() {
	if a.reconnectCancel != nil {
		a.reconnectCancel()
	}
	a.reconnectGeneration++
	a.reconnectCancel = nil
	a.reconnectWake = nil
	a.reconnectIntentPriority.Store(0)
	a.reconnectInProgress.Store(false)
}

func (a *CoreApp) suppressReconnect() {
	a.reconnectMutex.Lock()
	a.autoReconnectSuppressed.Store(true)
	a.cancelReconnectLocked()
	a.reconnectMutex.Unlock()
	a.resetKnownDeviceReconnectAttempts()
}

// runReconnectLoop 安排设备重连
func (a *CoreApp) runReconnectLoop(
	ctx context.Context,
	reason string,
	retryDelays []time.Duration,
	generation uint64,
	attempt func(context.Context) reconnectAttemptResult,
) {
	a.runReconnectLoopWithWake(ctx, reason, retryDelays, generation, nil, attempt)
}

func (a *CoreApp) runReconnectLoopWithWake(
	ctx context.Context,
	reason string,
	retryDelays []time.Duration,
	generation uint64,
	wake <-chan struct{},
	attempt func(context.Context) reconnectAttemptResult,
) {
	if a.monitorOnlyActive() {
		return
	}
	a.logInfo("启动设备重连流程: %s", reason)
	a.connectionFlights.record(connectionFlightEvent{
		Stage:  connectionFlightStageReconnecting,
		Reason: reason,
	})

	for i, delay := range retryDelays {
		if ctx.Err() != nil {
			a.logDebug("重连流程已被更新请求取消: %s", reason)
			return
		}
		if a.autoReconnectSuppressed.Load() {
			a.logInfo("自动重连已被手动断开抑制，停止重连流程: %s", reason)
			return
		}
		if a.systemSuspended.Load() {
			a.logDebug("系统进入挂起状态，停止重连流程: %s", reason)
			return
		}
		if a.monitorOnlyActive() {
			return
		}

		// 检查是否已经连接（可能其他途径已重连）
		a.mutex.RLock()
		connected := a.isConnected
		a.mutex.RUnlock()

		if connected {
			a.logInfo("设备已重新连接，停止重连尝试")
			return
		}

		if delay > 0 {
			a.logInfo("等待 %v 后尝试第 %d 次重连...", delay, i+1)
			if !waitForReconnectDelayWithWake(ctx, delay, wake) {
				a.logDebug("重连等待已被更新请求取消: %s", reason)
				return
			}
		}

		if a.autoReconnectSuppressed.Load() {
			a.logInfo("自动重连已被手动断开抑制，停止重连流程: %s", reason)
			return
		}
		if a.systemSuspended.Load() {
			a.logDebug("系统进入挂起状态，停止重连流程: %s", reason)
			return
		}
		if a.monitorOnlyActive() {
			return
		}

		// 再次检查连接状态
		a.mutex.RLock()
		connected = a.isConnected
		a.mutex.RUnlock()

		if connected {
			a.logInfo("设备已重新连接，停止重连尝试")
			return
		}
		if ctx.Err() != nil {
			a.logDebug("重连尝试已被更新请求取消: %s", reason)
			return
		}

		a.logInfo("尝试第 %d 次重连设备...", i+1)
		a.connectionFlights.record(connectionFlightEvent{
			Stage:   connectionFlightStageConnecting,
			Reason:  reason,
			Attempt: i + 1,
		})
		attemptStarted := time.Now()
		result := attempt(ctx)
		current, connected := a.completeReconnectAttempt(ctx, generation, result, "reconnect@"+reason)
		if !current {
			return
		}
		if connected {
			a.logInfo("设备重连成功")

			// 断连保持配置模式下重连成功后要重新应用一次 APP 配置。
			cfg := a.configManager.Get()
			if cfg.IgnoreDeviceOnReconnect {
				a.logInfo("断连保持配置模式已开启，重新应用APP配置")
				a.reapplyConfigAfterReconnect()
			}

			return
		}
		a.connectionFlights.record(connectionFlightEvent{
			Stage:      connectionFlightStageError,
			Reason:     "reconnect-failed",
			Attempt:    i + 1,
			DurationMs: time.Since(attemptStarted).Milliseconds(),
		})
		a.logError("第 %d 次重连失败", i+1)
	}

	if ctx.Err() == nil {
		if reason == "health-check" {
			a.healthReconnectFailures.Add(1)
		}
		a.logError("所有重连尝试均失败，等待下次健康检查")
	}
}

func (a *CoreApp) completeReconnectAttempt(ctx context.Context, generation uint64, result reconnectAttemptResult, caller string) (bool, bool) {
	// 单独串行化提交与过时重连清理，保证旧 generation 清理完后新 generation 再提交，
	// 同时避免在 reconnectMutex 下做慢 I/O 或触发 onDeviceDisconnect → requestReconnect 锁重入。
	a.reconnectCommitMu.Lock()
	defer a.reconnectCommitMu.Unlock()

	a.reconnectMutex.Lock()
	current := ctx.Err() == nil &&
		a.reconnectGeneration == generation &&
		!a.stopping.Load() &&
		!a.autoReconnectSuppressed.Load() &&
		!a.systemSuspended.Load() &&
		!a.monitorOnlyActive()
	a.reconnectMutex.Unlock()

	if result.pluginGeneration != 0 {
		if !current {
			if !result.alreadyConnected {
				a.DisconnectPluginDriver(result.pluginGeneration, "stale-reconnect")
			}
			return false, false
		}
		st := a.activePluginSession()
		if st == nil || st.generation != result.pluginGeneration {
			return true, false
		}
		if !result.alreadyConnected {
			atomic.StoreInt64(&a.lastHealthReconnectUnix, 0)
			a.healthReconnectFailures.Store(0)
			a.connectionFlights.record(connectionFlightEvent{
				Stage:     connectionFlightStageReady,
				Transport: st.endpoint.Transport,
				ProfileID: st.endpoint.ProfileID,
			})
			a.safeGo("startTemperatureMonitoring@"+caller, a.startTemperatureMonitoring)
		}
		return true, true
	}

	if current && result.connected {
		connected := result.isConnected == nil || result.isConnected()
		if connected && !result.alreadyConnected {
			a.finishSuccessfulDeviceConnection(result.deviceInfo, caller)
		}
		return true, connected
	}

	if result.connected && !result.alreadyConnected {
		if result.disconnect != nil {
			result.disconnect()
		}
		stillConnected := (result.isConnected != nil && result.isConnected()) ||
			(a.deviceManager != nil && a.deviceManager.IsConnected()) || a.hasActivePluginDriver()
		if !stillConnected {
			newDeviceConnectionFlow(a).setRuntimeDisconnected("stale-reconnect")
		}
	}
	return current, false
}

func waitForReconnectDelay(ctx context.Context, delay time.Duration) bool {
	return waitForReconnectDelayWithWake(ctx, delay, nil)
}

func waitForReconnectDelayWithWake(ctx context.Context, delay time.Duration, wake <-chan struct{}) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	}
}

func (a *CoreApp) reconnectDevice(ctx context.Context) reconnectAttemptResult {
	if ctx.Err() != nil || a.stopping.Load() || a.autoReconnectSuppressed.Load() || a.systemSuspended.Load() || a.monitorOnlyActive() {
		return reconnectAttemptResult{}
	}
	cfg, configRevision := a.configManager.GetWithRevision()
	types.NormalizeDeviceProfileConfig(&cfg)
	result, handled := a.connectLastSuccessfulForReconnect(ctx, cfg, configRevision)
	if handled {
		return result
	}
	prioritizeWiFi := shouldPrioritizeWiFiConnection(cfg)
	if prioritizeWiFi {
		priorityResult, handled := a.connectWiFiPriorityForReconnect(ctx, cfg, configRevision)
		if handled {
			return priorityResult
		}
	}
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	if result := a.existingReconnectConnection(); result.connected {
		return result
	}
	if ctx.Err() != nil {
		return reconnectAttemptResult{}
	}
	leavePhase := newDeviceConnectionFlow(a).enterPhase(deviceConnectionPhaseConnecting)
	defer leavePhase()

	// Probe HID drivers before entering the legacy native manager's BLE scans.
	if generation, _ := a.tryConnectDeviceDriver(ctx, "", false); generation != 0 {
		return reconnectAttemptResult{connected: true, pluginGeneration: generation}
	}
	if ctx.Err() != nil || a.stopping.Load() || a.autoReconnectSuppressed.Load() || a.systemSuspended.Load() || a.monitorOnlyActive() {
		return reconnectAttemptResult{}
	}
	connected, deviceInfo := reconnectTransportWithPriority(
		prioritizeWiFi,
		false,
		false,
		func() (bool, map[string]string) {
			return a.autoConnectNativeWithBLECooldown(ctx, cfg.DeviceProfiles)
		},
		func() (bool, map[string]string) {
			if !compatibilityConnectionEnabled(cfg) {
				return false, nil
			}
			a.configureDeviceManager(cfg)
			return connectCompatibilityWithRecovery(
				a.deviceManager.Connect,
				func() bool {
					return shouldTryDynamicWiFiCompatibility(cfg) && a.recoverDynamicWiFiEndpoint(&cfg)
				},
			)
		},
	)
	connectionGeneration := a.deviceManager.ConnectionGeneration()
	return reconnectAttemptResult{
		connected:  connected,
		deviceInfo: deviceInfo,
		disconnect: func() {
			a.deviceManager.DisconnectIfConnectionGeneration(connectionGeneration)
		},
		isConnected: a.deviceManager.IsConnected,
	}
}

func (a *CoreApp) existingReconnectConnection() reconnectAttemptResult {
	if st := a.activePluginSession(); st != nil {
		return reconnectAttemptResult{connected: true, alreadyConnected: true, pluginGeneration: st.generation}
	}
	if a.deviceManager.IsConnected() {
		return reconnectAttemptResult{connected: true, alreadyConnected: true, isConnected: a.deviceManager.IsConnected}
	}
	return reconnectAttemptResult{}
}

func (a *CoreApp) connectLastSuccessfulForReconnect(ctx context.Context, cfg types.AppConfig, configRevision uint64) (reconnectAttemptResult, bool) {
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	if result := a.existingReconnectConnection(); result.connected {
		return result, true
	}
	if ctx.Err() != nil || a.configManager.Revision() != configRevision {
		return reconnectAttemptResult{}, true
	}
	if result, handled := a.reconnectLastSuccessfulPluginDriver(ctx, cfg); handled {
		return result, true
	}
	if !a.hasRetryableKnownDevice(cfg) {
		return reconnectAttemptResult{}, false
	}
	leavePhase := newDeviceConnectionFlow(a).enterPhase(deviceConnectionPhaseConnecting)
	defer leavePhase()
	connected, info, handled := a.reconnectLastSuccessfulDevice(ctx, cfg, func(profile types.DeviceProfile) (bool, map[string]string) {
		if types.IsNativeDeviceTransport(profile.Transport) {
			if types.IsBlackSharkFamilyProfileID(profile.ID) {
				return a.deviceManager.ConnectKnownBlackSharkNative(ctx, profile)
			}
			return a.deviceManager.ConnectNativeProfileContext(ctx, profile)
		}
		a.deviceManager.ConfigureProfile(profile, cfg.FanControlDeviceIp)
		return a.deviceManager.Connect()
	})
	generation := a.deviceManager.ConnectionGeneration()
	disconnect := func() { a.deviceManager.DisconnectIfConnectionGeneration(generation) }
	if connected && (ctx.Err() != nil || a.configManager.Revision() != configRevision ||
		a.autoReconnectSuppressed.Load() || a.systemSuspended.Load() || a.monitorOnlyActive()) {
		disconnect()
		return reconnectAttemptResult{}, true
	}
	return reconnectAttemptResult{
		connected: connected, deviceInfo: info,
		disconnect: disconnect, isConnected: a.deviceManager.IsConnected,
	}, handled
}

func (a *CoreApp) hasRetryableKnownDevice(cfg types.AppConfig) bool {
	a.lastSuccessfulConnectionMu.Lock()
	defer a.lastSuccessfulConnectionMu.Unlock()
	if a.lastSuccessfulConnection == nil || a.lastSuccessfulConnection.failures >= knownDeviceReconnectAttempts {
		return false
	}
	idx := deviceprofiles.FindIndex(cfg.DeviceProfiles, a.lastSuccessfulConnection.profile.ID)
	if idx < 0 || !reflect.DeepEqual(cfg.DeviceProfiles[idx], a.lastSuccessfulConnection.configuredProfile) ||
		deviceProfileConnectionKeyForProfile(cfg.DeviceProfiles[idx], cfg.FanControlDeviceIp) != a.lastSuccessfulConnection.profileKey {
		return false
	}
	return !types.IsManualCompatibilityDeviceTransport(a.lastSuccessfulConnection.profile.Transport) ||
		(compatibilityConnectionEnabled(cfg) && types.ActiveDeviceProfile(&cfg).ID == a.lastSuccessfulConnection.profile.ID)
}

func (a *CoreApp) connectWiFiPriorityForReconnect(ctx context.Context, cfg types.AppConfig, configRevision uint64) (reconnectAttemptResult, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || a.monitorOnlyActive() {
		return reconnectAttemptResult{}, true
	}
	if result := a.existingReconnectConnection(); result.connected {
		return result, true
	}
	leavePhase := newDeviceConnectionFlow(a).enterPhase(deviceConnectionPhaseDiscovering)
	result := a.scanWiFiDevicesForConfigContext(ctx, cfg, types.WiFiDiscoveryModeNormal)
	leavePhase()
	if len(result.Devices) == 0 {
		if result.Error != "" {
			a.logDebug("WiFi priority scan did not produce a candidate: %s", result.Error)
			return reconnectAttemptResult{}, true
		}
		return reconnectAttemptResult{}, false
	}
	if len(result.Devices) > 1 {
		a.logInfo("WiFi 优先重连发现多个设备（%d 个），本轮等待选择，不尝试其他传输", len(result.Devices))
		return reconnectAttemptResult{}, true
	}
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	if ctx.Err() != nil || a.monitorOnlyActive() {
		return reconnectAttemptResult{}, true
	}
	if result := a.existingReconnectConnection(); result.connected {
		return result, true
	}
	if a.configManager.Revision() != configRevision {
		return reconnectAttemptResult{}, true
	}
	leavePhase = newDeviceConnectionFlow(a).enterPhase(deviceConnectionPhaseConnecting)
	connected, alreadyConnected, info := a.connectWiFiPriorityCandidate(ctx, cfg, configRevision, result.Devices[0])
	leavePhase()
	var disconnect func()
	if connected && !alreadyConnected {
		generation := a.deviceManager.ConnectionGeneration()
		disconnect = func() { a.deviceManager.DisconnectIfConnectionGeneration(generation) }
	}
	return reconnectAttemptResult{
		connected:        connected,
		alreadyConnected: alreadyConnected,
		deviceInfo:       info,
		disconnect:       disconnect,
		isConnected:      a.deviceManager.IsConnected,
	}, true
}

// shouldTryBlackSharkFirst 决定"候选扫描之前是否先试黑鲨（USB 直连 → BLE 直连）"。
//
// 判据必须弱：只有"已经明确知道当前设备是别的档案"时才跳过。首版写成正向判据
// （IsBlackSharkDeviceProfileID(activeProfile.ID)）会永远不跑 —— 冷启动时 activeProfile.ID 是空串
// （原生设备下配置里的 activeDeviceProfileId 本就会被清空），于是回落候选表、两个 BLE 各扫 10s
// ⇒ 21s。现在反过来：档案为空 = 还不知道是谁 ⇒ 先试黑鲨；拿到明确的非黑鲨档案才不插队。
func shouldTryBlackSharkFirst(activeProfileID string) bool {
	if strings.TrimSpace(activeProfileID) == "" {
		return true
	}
	return types.IsBlackSharkFamilyProfileID(activeProfileID)
}

func reconnectTransport(
	hasSuccessfulConnection bool,
	lastConnectionWasNative bool,
	tryNative func() (bool, map[string]string),
	tryCompatibility func() (bool, map[string]string),
) (bool, map[string]string) {
	return reconnectTransportWithPriority(false, hasSuccessfulConnection, lastConnectionWasNative, tryNative, tryCompatibility)
}

func reconnectTransportWithPriority(
	wifiPriorityEnabled bool,
	hasSuccessfulConnection bool,
	lastConnectionWasNative bool,
	tryNative func() (bool, map[string]string),
	tryCompatibility func() (bool, map[string]string),
) (bool, map[string]string) {
	if wifiPriorityEnabled {
		if connected, info := tryNative(); connected {
			return true, info
		}
		return tryCompatibility()
	}
	if !hasSuccessfulConnection || lastConnectionWasNative {
		connected, info := tryNative()
		if connected || lastConnectionWasNative {
			return connected, info
		}
	}
	return tryCompatibility()
}

func connectCompatibilityWithRecovery(
	connect func() (bool, map[string]string),
	recoverEndpoint func() bool,
) (bool, map[string]string) {
	connected, info := connect()
	if connected || recoverEndpoint == nil || !recoverEndpoint() {
		return connected, info
	}
	return connect()
}

func compatibilityConnectionEnabled(cfg types.AppConfig) bool {
	types.NormalizeDeviceProfileConfig(&cfg)
	profile := types.ActiveDeviceProfile(&cfg)
	switch types.NormalizeDeviceTransport(profile.Transport) {
	case types.DeviceTransportWiFi:
		return cfg.WiFiCompatibilityEnabled
	case types.DeviceTransportSerial:
		return cfg.SerialCompatibilityEnabled
	default:
		return false
	}
}

func shouldTryDynamicWiFiCompatibility(cfg types.AppConfig) bool {
	if !cfg.WiFiCompatibilityEnabled {
		return false
	}
	if !cfg.WiFiDynamicIPCompatibilityEnabled {
		return false
	}
	types.NormalizeDeviceProfileConfig(&cfg)
	return types.NormalizeDeviceTransport(types.ActiveDeviceProfile(&cfg).Transport) == types.DeviceTransportWiFi
}

func (a *CoreApp) maybeRecoverFromSystemResume(source string, gap, expectedInterval time.Duration) bool {
	if !shouldRecoverFromSystemResumeGap(gap, expectedInterval) {
		return false
	}
	// 本机自己持设备写锁造成的停摆不是系统唤醒 —— 见 selfInflictedMonitorStall。
	// 这条守卫也覆盖 health-monitor 这个来源（它同样可能撞上屏保上传）。
	if a.selfInflictedMonitorStall(gap, expectedInterval) {
		a.logInfo("停摆 %s 由本机设备独占操作（屏保上传/读图）造成，跳过唤醒自愈（来源=%s）",
			gap.Round(time.Second), source)
		return false
	}
	a.triggerResumeRecovery(source, gap, false)
	return true
}

// onSystemSuspend 收到系统挂起（睡眠/休眠）通知时调用。
func (a *CoreApp) onSystemSuspend() {
	if !a.systemSuspended.CompareAndSwap(false, true) {
		return
	}
	generation := a.suspendGeneration.Add(1)
	// 入口即刻进入 PowerSealing（600ms 统一绝对截止时间），先封锁 P1/P2/P3 与噪声诊断自动恢复，
	// 仅放行本次电源事务帧，避免 BlockWrites 误伤电源帧或噪声诊断恢复覆盖挂起命令。
	a.sealAndDispatchPowerEvent(driver.PowerEventSuspend)
	a.cancelNoiseDiagnosticLease("系统挂起")
	a.connectionFlights.record(connectionFlightEvent{
		Stage:  connectionFlightStageSuspended,
		Reason: "system-suspend",
	})
	pluginGeneration := uint64(0)
	if st := a.activePluginSession(); st != nil {
		pluginGeneration = st.generation
	}
	deviceGeneration := a.deviceManager.ConnectionGeneration()
	a.deviceManager.BlockWrites()
	start := time.Now()
	a.logInfo("收到系统挂起通知：提前停止监控并断开设备/桥接，避免唤醒后失效句柄导致崩溃")

	a.mutex.RLock()
	coreConnected := a.isConnected
	a.mutex.RUnlock()
	a.resumeReconnectWanted.Store(resumeReconnectWantedOnSuspend(
		coreConnected,
		a.deviceManager.IsConnected(),
		a.reconnectInProgress.Load(),
		a.autoReconnectSuppressed.Load(),
	))
	a.cancelReconnect()
	newDeviceConnectionFlow(a).setRuntimeDisconnected("system-suspend")
	a.stopTemperatureMonitoring()

	done := make(chan struct{})
	a.safeGo("suspend-cleanup", func() {
		defer close(done)
		if !a.isCurrentSuspendGeneration(generation) {
			return
		}

		a.safeRun("suspend-plugins", func() {
			if a.pluginManager != nil {
				a.pluginManager.SuspendAll(2 * time.Second)
			}
		})
		if !a.isCurrentSuspendGeneration(generation) {
			return
		}

		a.safeRun("suspend-device-disconnect", func() {
			if pluginGeneration != 0 {
				a.DisconnectPluginDriver(pluginGeneration, "system-suspend")
			}
			if deviceGeneration != 0 {
				a.deviceManager.DisconnectIfConnectionGeneration(deviceGeneration)
			}
		})
		if !a.isCurrentSuspendGeneration(generation) {
			return
		}

		a.safeRun("suspend-bridge-stop", func() {
			a.bridgeManager.Stop()
		})
		if !a.isCurrentSuspendGeneration(generation) {
			return
		}

		if a.ipcServer != nil {
			a.ipcServer.BroadcastEvent(ipc.EventDeviceDisconnected, nil)
		}
		a.logInfo("挂起前清理完成，耗时 %s", time.Since(start).Round(time.Millisecond))
	})

	select {
	case <-done:
	case <-time.After(suspendCleanupGrace):
		a.logError("挂起前清理超过 %s 仍未完成，转入后台继续执行，避免阻塞系统电源回调", suspendCleanupGrace)
	}
}

func resumeReconnectWantedOnSuspend(coreConnected, deviceConnected, reconnectInProgress, autoReconnectSuppressed bool) bool {
	if autoReconnectSuppressed {
		return false
	}
	return coreConnected || deviceConnected || reconnectInProgress
}

func shouldReconnectAfterResume(proactivelySuspended, resumeReconnectWanted, autoReconnectSuppressed, forceReconnect bool) bool {
	if autoReconnectSuppressed {
		return false
	}
	if proactivelySuspended {
		return resumeReconnectWanted
	}
	return forceReconnect
}

func (a *CoreApp) isCurrentSuspendGeneration(generation uint64) bool {
	return a.systemSuspended.Load() && a.suspendGeneration.Load() == generation && !a.stopping.Load()
}

// onSystemResume 收到系统唤醒通知时调用，触发设备与监控的恢复。
func (a *CoreApp) onSystemResume() {
	a.logInfo("收到系统唤醒通知")
	a.triggerResumeRecovery("power-event", 0, true)
}

func shouldReconnectOnNativeArrival(stopping, suspended, suppressed, coreConnected, managerConnected bool) bool {
	return !stopping && !suspended && !suppressed && !coreConnected && !managerConnected
}

func (a *CoreApp) onSupportedHIDArrival(devicePath string) {
	a.mutex.RLock()
	coreConnected := a.isConnected
	a.mutex.RUnlock()
	if !shouldReconnectOnNativeArrival(
		a.stopping.Load(),
		a.systemSuspended.Load(),
		a.autoReconnectSuppressed.Load(),
		coreConnected,
		a.deviceManager.IsConnected(),
	) {
		return
	}

	a.logInfo("检测到飞智 HID 接口已就绪，立即触发重连: %s", devicePath)
	a.requestReconnect("hid-interface-arrival", []time.Duration{0})
}

func (a *CoreApp) onSupportedBLEArrival(devicePath string) {
	a.mutex.RLock()
	coreConnected := a.isConnected
	a.mutex.RUnlock()
	if !shouldReconnectOnNativeArrival(
		a.stopping.Load(),
		a.systemSuspended.Load(),
		a.autoReconnectSuppressed.Load(),
		coreConnected,
		a.deviceManager.IsConnected(),
	) {
		return
	}

	a.logInfo("Bluetooth LE interface is ready; waking reconnect: %s", devicePath)
	a.requestReconnect("ble-interface-arrival", []time.Duration{0})
}

// WinUSB arrivals do not generate HID notifications.
func (a *CoreApp) onBlackSharkUSBArrival(_ string) {
	if !a.blackSharkUSBTakeoverAllowed() {
		return
	}
	generation := a.deviceManager.BlackSharkBLEConnectionGeneration()
	if generation == 0 {
		if !a.deviceManager.IsConnected() {
			a.requestReconnect("blackshark-usb-arrival", []time.Duration{0})
		}
		return
	}
	a.takeOverBlackSharkUSB(generation, "blackshark-usb-arrival")
}

func (a *CoreApp) takeOverBlackSharkUSB(generation uint64, reason string) {
	a.safeGo("blackshark-usb-takeover@"+reason, func() {
		a.connectMutex.Lock()
		defer a.connectMutex.Unlock()
		if !a.blackSharkUSBTakeoverAllowed() {
			return
		}
		replacement, info := a.deviceManager.TakeOverBlackSharkUSB(generation, a.blackSharkConnectionAllowed)
		if replacement == 0 || a.deviceManager.ConnectionGeneration() != replacement {
			return
		}
		if !a.blackSharkConnectionAllowed() {
			a.deviceManager.DisconnectIfConnectionGeneration(replacement)
			return
		}
		if info == nil || !a.deviceManager.IsConnected() {
			a.onDeviceDisconnect()
			return
		}
		a.finishSuccessfulDeviceConnection(info, reason)
		if a.configManager.Get().IgnoreDeviceOnReconnect {
			a.reapplyConfigAfterReconnect()
		}
	})
}

// triggerResumeRecovery 以节流方式触发唤醒恢复，避免电源事件与基于时间间隔的检测重复执行。
func (a *CoreApp) triggerResumeRecovery(source string, gap time.Duration, forceReconnect bool) {
	generation := a.suspendGeneration.Load()

	a.safeGo("systemResumeRecovery@"+source, func() {
		a.resumeRecoveryMu.Lock()
		defer a.resumeRecoveryMu.Unlock()
		defer a.wakeSceneLoop()
		if a.stopping.Load() || a.suspendGeneration.Load() != generation {
			return
		}
		nowUnix := time.Now().UnixNano()
		lastUnix := atomic.LoadInt64(&a.lastResumeRecoveryUnix)
		newSuspendWake := generation > a.lastResumeRecoveryGeneration
		if lastUnix > 0 && time.Duration(nowUnix-lastUnix) < systemResumeRecoveryCooldown &&
			!(forceReconnect && (a.systemSuspended.Load() || newSuspendWake)) {
			a.refreshTrayAfterResume()
			return
		}
		a.resumeRecoveryRunning.Store(true)
		defer a.resumeRecoveryRunning.Store(false)
		atomic.StoreInt64(&a.lastResumeRecoveryUnix, nowUnix)
		a.handleSystemResumeForGeneration(source, gap, forceReconnect, generation)
		if a.suspendGeneration.Load() == generation {
			a.lastResumeRecoveryGeneration = generation
		}
	})
}

func (a *CoreApp) handleSystemResume(source string, gap time.Duration, forceReconnect bool) {
	a.handleSystemResumeForGeneration(source, gap, forceReconnect, 0)
}

func (a *CoreApp) handleSystemResumeForGeneration(source string, gap time.Duration, forceReconnect bool, generation uint64) {
	start := time.Now()
	defer func() {
		a.logInfo("系统唤醒恢复流程结束（来源=%s，耗时=%s）", source, time.Since(start).Round(time.Millisecond))
	}()
	if generation != 0 && a.suspendGeneration.Load() != generation {
		return
	}

	// 先让仍在后台阻塞的旧休眠清理失效，避免其覆盖唤醒后的新连接。
	proactivelySuspended := a.systemSuspended.Swap(false)
	resumeReconnectWanted := a.resumeReconnectWanted.Swap(false)
	a.cancelReconnect()
	forceReconnect = shouldReconnectAfterResume(proactivelySuspended, resumeReconnectWanted, a.autoReconnectSuppressed.Load(), forceReconnect)

	a.logInfo("检测到系统从睡眠/休眠恢复，来源=%s，挂起时长约=%s，主动挂起=%v，开始执行连接自愈",
		source, gap.Round(time.Second), proactivelySuspended)
	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventSystemResume, map[string]any{
			"timestamp": time.Now().UnixMilli(),
			"source":    source,
		})
	}

	// 唤醒后 Explorer 可能重启或通知区域被重建，主动刷新托盘图标避免图标丢失/无响应。
	a.refreshTrayAfterResume()

	wasConnected := a.deviceManager.IsConnected()
	a.mutex.RLock()
	if !wasConnected {
		wasConnected = a.isConnected
	}
	a.mutex.RUnlock()
	if (proactivelySuspended && !resumeReconnectWanted) || a.autoReconnectSuppressed.Load() {
		wasConnected = false
	}

	// 桥接停止与设备断开都涉及外部进程/cgo 调用，唤醒后句柄可能失效，统一兜底防止崩溃。
	a.safeRun("resume-bridge-stop", func() {
		a.bridgeManager.Stop()
	})
	if generation != 0 && a.suspendGeneration.Load() != generation {
		return
	}

	// 主动挂起时温度监控已停止，唤醒后需重新启动（与设备连接解耦）。
	if proactivelySuspended {
		a.safeGo("resume-temp-monitor", func() {
			a.startTemperatureMonitoring()
		})
	}
	if !a.monitorOnlyActive() && a.pluginManager != nil {
		a.safeGo("resume-plugins", func() {
			a.pluginManager.ResumeAll()
		})
	}

	if !wasConnected && !forceReconnect {
		a.arbiterWrite().ClearPowerSeal()
		if !a.monitorOnlyActive() && a.deviceManager != nil {
			a.deviceManager.UnblockWrites()
		}
		a.logInfo("系统恢复时设备原本未连接，仅重置桥接状态")
		return
	}

	if generation != 0 && a.suspendGeneration.Load() != generation {
		return
	}
	pluginGeneration := uint64(0)
	if st := a.activePluginSession(); st != nil {
		pluginGeneration = st.generation
	}
	deviceGeneration := a.deviceManager.ConnectionGeneration()
	a.safeRun("resume-device-disconnect", func() {
		if pluginGeneration != 0 {
			a.DisconnectPluginDriver(pluginGeneration, "system-resume")
		}
		if deviceGeneration != 0 {
			a.deviceManager.DisconnectIfConnectionGeneration(deviceGeneration)
		}
	})
	newDeviceConnectionFlow(a).setRuntimeDisconnected("system-resume")
	a.arbiterWrite().ClearPowerSeal()
	if !a.monitorOnlyActive() && a.deviceManager != nil {
		a.deviceManager.UnblockWrites()
	}

	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventDeviceDisconnected, nil)
	}

	a.requestReconnect("system-resume", systemResumeReconnectDelays())
}

// refreshTrayAfterResume 在系统唤醒后刷新托盘图标。
//
// 由于唤醒后 Explorer/通知区域可能尚未完全恢复，这里立即刷新一次，并在数秒后再刷新一次，
// 以提高托盘图标恢复成功率。
func (a *CoreApp) refreshTrayAfterResume() {
	if a.trayManager == nil {
		return
	}
	a.trayManager.RefreshIcon()
	cleanupCh := a.cleanupChan
	a.safeGo("resume-tray-refresh-delayed", func() {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			if a.stopping.Load() || a.trayManager == nil {
				return
			}
			a.trayManager.RefreshIcon()
		case <-cleanupCh:
			return
		}
	})
}

// safeRun 在当前协程内执行 fn，并捕获其 panic，避免影响调用方的后续清理流程。
func (a *CoreApp) safeRun(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			a.logError("[%s] 执行时发生panic，已恢复: %v", name, r)
		}
	}()
	fn()
}

// ConnectDevice 连接设备
func (a *CoreApp) ConnectDevice() bool {
	return a.ConnectBestScannedDevice()
}

func (a *CoreApp) AutoScanDevices() map[string]any {
	if a.monitorOnlyActive() {
		return map[string]any{"connected": false, "devices": []any{}, "matched": false, "error": "仅监控模式已启用"}
	}
	leavePhase := newDeviceConnectionFlow(a).enterPhase(deviceConnectionPhaseDiscovering)
	defer leavePhase()
	cfg := a.configManager.Get()
	types.NormalizeDeviceProfileConfig(&cfg)
	devices := a.deviceManager.ScanNativeDevicesProfiles(cfg.DeviceProfiles)
	result := map[string]any{
		"connected": a.deviceRuntimeSnapshot().Connected,
		"devices":   devices,
		"matched":   len(devices) > 0,
	}
	if len(devices) == 1 {
		result["deviceInfo"] = devices[0]
		result["profileId"] = devices[0]["profileId"]
		result["transport"] = devices[0]["transport"]
	}
	return result
}

func (a *CoreApp) ConnectNativeDevice(profileID string) bool {
	if a.monitorOnlyActive() {
		return false
	}
	a.cancelReconnect()
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	return newDeviceConnectionFlow(a).connectNativeDevice(profileID)
}

func (a *CoreApp) finishSuccessfulDeviceConnection(deviceInfo map[string]string, caller string) *types.DeviceSettings {
	if a.monitorOnlyActive() {
		a.deviceManager.DisconnectSilently()
		newDeviceConnectionFlow(a).setRuntimeDisconnected("monitor-only")
		return nil
	}
	a.deviceManager.UnblockWrites()
	a.syncConnectedBuiltInDeviceProfile(deviceInfo)
	a.rememberSuccessfulConnection()

	newDeviceConnectionFlow(a).setRuntimeConnected()
	atomic.StoreInt64(&a.lastHealthReconnectUnix, 0)
	a.healthReconnectFailures.Store(0)
	a.recordHealthTransportSuccess(a.deviceManager.GetDeviceType(), time.Now())
	a.hasSuccessfulConnection.Store(true)
	a.lastConnectionWasNative.Store(types.IsNativeDeviceTransport(a.deviceManager.GetDeviceType()))

	if _, _, err := a.applyConnectedRuntimeCurveState(); err != nil {
		a.logError("sync runtime device curve failed: %v", err)
	}
	if a.deviceManager.IsBRB03Active() {
		if err := a.deviceManager.SetBlackSharkHostInfoRefreshInterval(blackSharkSysInfoInterval, a.blackSharkHostInfoPushEntries); err != nil {
			a.logError("启动风神温度同步失败: %v", err)
		}
	}

	// 连上后延后一拍再记档案并同步设备温控参照源：这两件事必须放在连接流程之外，
	// 否则 1500ms 的等待会拖住连接响应。
	rememberID := strings.TrimSpace(deviceInfo["profileId"])
	rememberTransport := strings.TrimSpace(deviceInfo["transport"])
	generation := a.deviceManager.ConnectionGeneration()
	a.safeGo("postConnectSync@"+caller, func() {
		// 1500ms：连接刚建立时设备侧还在初始化（回读通道也可能刚开），太早发会打空；
		// 这个节奏与下面 startTemperatureMonitoring 一致。
		time.Sleep(1500 * time.Millisecond)
		if a.deviceManager.ConnectionGeneration() != generation {
			return
		}
		if rememberID != "" {
			a.rememberConnectedDeviceProfile(rememberID, rememberTransport)
		}
		if a.configManager != nil {
			a.syncBlackSharkTempSource(a.configManager.Get())
		}
		// 接上黑鲨后把"当前档位"施加一次：变频要写曲线（设备侧跟随的唯一输入），
		// 固定要写 form=0。不做这一步，连接后设备会一直沿用上一次的曲线配置。
		a.reassertBlackSharkInverterGear("连接后")
		// 屏保联动是持久设置：开关开着 ⇒ 设备可能又跑起屏保（重连 / 设备断电后自己恢复），
		// 这里补一次；开关关着且还有待恢复记录 ⇒ 把上次没能还的屏保还回去。两者都幂等。
		if err := a.applyBlackSharkLcdScreensaverForHostSpeed(a.blackSharkHostControlsSpeed()); err != nil {
			a.logError("连接后同步 LCD 屏保失败: %v", err)
		}
		// 再把"设备侧现状"取一遍落缓存（灯效 + 固件检查，见该函数注释）：
		// 这样面板一打开就是设备真值，重开软件也能直接读缓存。
		a.refreshBlackSharkConnectedSnapshot()
	})

	settings, settingsErr := a.RefreshDeviceSettings()
	if settingsErr != nil {
		a.logError("读取设备设置失败: %v", settingsErr)
	}
	snapshot := a.deviceRuntimeSnapshot()
	if deviceInfo != nil && snapshot.Connected && a.ipcServer != nil {
		eventPayload := map[string]any{}
		for key, value := range deviceInfo {
			eventPayload[key] = value
		}
		eventPayload["deviceName"] = connectedDeviceDisplayName(snapshot.Profile, eventPayloadString(eventPayload, "model"), snapshot.Settings, "")
		eventPayload["deviceProfile"] = snapshot.Profile
		eventPayload["deviceCapabilities"] = snapshot.Capabilities
		eventPayload["currentData"] = snapshot.CurrentData
		if snapshot.Settings != nil {
			eventPayload["deviceSettings"] = snapshot.Settings
		}
		a.ipcServer.BroadcastEvent(ipc.EventDeviceConnected, eventPayload)
	}

	if err := a.applyConfiguredLightStrip(); err != nil {
		a.logError("应用灯带配置失败: %v", err)
	}
	a.safeGo("startTemperatureMonitoring@"+caller, func() {
		a.startTemperatureMonitoring()
	})
	return settings
}

// DisconnectDevice 断开设备连接
func (a *CoreApp) DisconnectDevice() {
	// 正在传输的图传注定失败，先取消掉：调用方不必干等十几秒（登记表的 done 负责善后）。
	a.cancelAllBlackSharkImageTransfers()
	a.suppressReconnect()
	a.lastConnectionWasNative.Store(false)

	newDeviceConnectionFlow(a).setRuntimeDisconnected("manual")

	a.DisconnectPluginDriver(0, "manual")
	a.deviceManager.DisconnectSilently()

	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventDeviceDisconnected, nil)
	}
}

func reconnectRuntimeReady(snapshot deviceRuntimeSnapshotData) bool {
	return snapshot.Runtime.State == deviceRuntimeStateReady && snapshot.Runtime.CanControl
}

// reapplyConfigAfterReconnect 重连后重新应用APP配置
func (a *CoreApp) reapplyConfigAfterReconnect() {
	cfg := a.configManager.Get()
	runtimeReady := reconnectRuntimeReady(a.deviceRuntimeSnapshot())

	// 重新应用智能变频配置
	if !runtimeReady {
		a.logInfo("设备状态读取未就绪，跳过重连后的速度/挡位恢复")
	} else if cfg.AutoControl {
		a.logInfo("重新启动智能变频")
	} else if cfg.CustomSpeedEnabled {
		// 重新应用自定义转速
		unit := a.activeDeviceSpeedUnit(&cfg)
		speed := types.ClampSpeedForUnit(cfg.CustomSpeedRPM, unit)
		a.logInfo("重新应用自定义速度: %d%s", speed, types.FanSpeedDisplaySuffix(unit))
		// 「自定义速度」= 固定转速意图 ⇒ 黑鲨走 form=0，blackSharkInverter=false。
		if !a.setTargetSpeedWithMode(configSpeedToTargetUnit(speed, unit), unit, false) {
			a.logError("重新应用自定义转速失败")
		}
	} else {
		if err := a.applyCurrentGearSetting(); err != nil {
			a.logError("重新应用当前挡位设置失败: %v", err)
		}
	}

	// 设备能力决定是否恢复灯效；HID 与黑鲨 BLE 共享同一前端配置入口。
	if cfg.GearLight && a.activeDeviceCapabilities().AllowsGearLight() {
		a.logInfo("重新开启挡位灯")
		if !a.deviceManager.SetGearLight(true) {
			a.logError("重新开启挡位灯失败")
		}
	}
	if err := a.applyConfiguredLightStrip(); err != nil {
		a.logError("重连后重新应用灯带配置失败: %v", err)
	}

	// 重新应用通电自启动配置（BS1 和 BS2/BS2PRO 都支持）
	if cfg.PowerOnStart && a.activeDeviceCapabilities().SupportsPowerOnStart {
		a.logInfo("重新开启通电自启动")
		if !a.deviceManager.SetPowerOnStart(true) {
			a.logError("重新开启通电自启动失败")
		}
	}
	if cfg.SmartStartStop != "" && cfg.SmartStartStop != "off" && a.activeDeviceCapabilities().SupportsSmartStartStop {
		a.logInfo("重新应用智能启停: %s", cfg.SmartStartStop)
		if !a.deviceManager.SetSmartStartStop(cfg.SmartStartStop) {
			a.logError("重新应用智能启停失败")
		}
	}
}

// GetDeviceStatus 获取设备状态
func (a *CoreApp) GetDeviceStatus() map[string]any {
	a.mutex.RLock()
	currentTemp := a.currentTemp
	monitoring := a.monitoringTemp.Load()
	a.mutex.RUnlock()

	snapshot := a.deviceRuntimeSnapshot()
	connectionFlight := a.connectionFlightSnapshot(snapshot.Runtime)
	smartControlDecision := a.getSmartControlDecision()
	if !snapshot.Connected {
		return map[string]any{
			"connected":              false,
			"monitorOnly":            a.monitorOnlyActive(),
			"monitorOnlySession":     a.monitorOnlySessionActive(),
			"monitorOnlyBatteryAuto": a.batteryAutoMonitorOnly.Load(),
			"onBattery":              a.onBatteryPower.Load(),
			"monitoring":             monitoring,
			"currentData":            nil,
			"temperature":            currentTemp,
			"runtime":                snapshot.Runtime,
			"connectionFlight":       connectionFlight,
			"smartControlDecision":   smartControlDecision,
		}
	}

	productIDHex := ""
	if snapshot.ProductID != 0 {
		productIDHex = fmt.Sprintf("0x%04X", snapshot.ProductID)
	}

	return map[string]any{
		"connected":              true,
		"monitorOnly":            a.monitorOnlyActive(),
		"monitorOnlySession":     a.monitorOnlySessionActive(),
		"monitorOnlyBatteryAuto": a.batteryAutoMonitorOnly.Load(),
		"onBattery":              a.onBatteryPower.Load(),
		"monitoring":             monitoring,
		"currentData":            snapshot.CurrentData,
		"temperature":            currentTemp,
		"productId":              productIDHex,
		"model":                  snapshot.Model,
		"deviceName":             connectedDeviceDisplayName(snapshot.Profile, snapshot.Model, snapshot.Settings, ""),
		"deviceProfile":          snapshot.Profile,
		"deviceCapabilities":     snapshot.Capabilities,
		"deviceSettings":         snapshot.Settings,
		"runtime":                snapshot.Runtime,
		"connectionFlight":       connectionFlight,
		"smartControlDecision":   smartControlDecision,
	}
}

func (a *CoreApp) RefreshDeviceSettings() (*types.DeviceSettings, error) {
	settings, err := a.deviceManager.QueryDeviceSettings()
	if err != nil && !settings.Available {
		return nil, err
	}

	if err == nil && settings.Available {
		newDeviceConnectionFlow(a).setRuntimeReady(&settings)
	}

	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventDeviceSettingsUpdate, settings)
	}
	return &settings, err
}
