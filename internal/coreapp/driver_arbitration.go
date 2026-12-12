package coreapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/powernotify"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const (
	pluginDriverDisconnectTimeout = 1500 * time.Millisecond
	pluginDriverDefaultPoll       = 300 * time.Millisecond
	pluginDriverMaxReadFailures   = 5
	pluginDriverReadLossTimeout   = 5 * time.Second
	pluginDriverPollTimeout       = 2 * time.Second
	pluginDriverKeepaliveMargin   = 100 * time.Millisecond
)

func pluginTelemetryPollTimeout(now time.Time, confirmed driver.ConfirmedTargetSnapshot, generation uint64, keepaliveBlocked bool) time.Duration {
	timeout := pluginDriverPollTimeout
	if keepaliveBlocked {
		return timeout
	}
	if !confirmed.Valid || confirmed.Generation != generation || confirmed.NextKeepaliveAt.IsZero() {
		return timeout
	}

	untilKeepalive := confirmed.NextKeepaliveAt.Sub(now) - pluginDriverKeepaliveMargin
	if untilKeepalive <= 0 {
		return 0
	}
	return min(timeout, untilKeepalive)
}

type activePluginSessionState struct {
	driver             driver.DeviceDriver
	meta               driver.DriverMetadata
	pluginID           string
	instanceVersion    uint64
	endpoint           driver.DiscoveredEndpoint
	generation         uint64
	displayName        string
	firmwareVersion    string
	controlUnit        string
	telemetryUnit      string
	minActiveTarget    int
	maxTarget          int
	supportsZero       bool
	hostControls       bool
	connectedAt        time.Time
	lastTelemetry      *driver.TelemetryFrame
	lastFanData        *types.FanData
	settings           *types.DeviceSettings
	controlWriteFailed bool
	cancel             context.CancelFunc
	done               chan struct{}
}

func (a *CoreApp) ensureArbiters() {
	a.arbiterInitOnce.Do(func() {
		if a.writeArbiter == nil {
			a.writeArbiter = driver.NewControlWriteArbiter()
		}
		if a.ownershipArbiter == nil {
			a.ownershipArbiter = driver.NewDeviceOwnershipArbiter()
		}
		a.ownershipArbiter.SetHooks(a.monitorOnlyActive, a.writeArbiter.HasLeaseBlockingPreemption)
		if a.hardwareIndex == nil {
			a.hardwareIndex = driver.NewHardwareFingerprintIndex(driver.BuiltinHardwareFingerprints())
		}
	})
}

func (a *CoreApp) arbiterWrite() *driver.ControlWriteArbiter {
	a.ensureArbiters()
	return a.writeArbiter
}

func (a *CoreApp) arbiterOwnership() *driver.DeviceOwnershipArbiter {
	a.ensureArbiters()
	return a.ownershipArbiter
}

func (a *CoreApp) fingerprintIndex() *driver.HardwareFingerprintIndex {
	a.ensureArbiters()
	return a.hardwareIndex
}

func (a *CoreApp) activePluginSession() *activePluginSessionState {
	if a == nil {
		return nil
	}
	a.activePluginDriverMu.RLock()
	defer a.activePluginDriverMu.RUnlock()
	if a.activePluginState == nil {
		return nil
	}
	cp := *a.activePluginState
	return &cp
}

func (a *CoreApp) hasActivePluginDriver() bool {
	if a == nil {
		return false
	}
	a.activePluginDriverMu.RLock()
	active := a.activePluginState != nil && a.activePluginState.driver != nil
	a.activePluginDriverMu.RUnlock()
	return active
}

func (a *CoreApp) activeConnectionGeneration() uint64 {
	if a == nil {
		return 0
	}
	if st := a.activePluginSession(); st != nil {
		return st.generation
	}
	if a.deviceManager != nil {
		return a.deviceManager.ConnectionGeneration()
	}
	return 0
}

func (a *CoreApp) syncWriteArbiterGenerationIfOpen() uint64 {
	gen := a.activeConnectionGeneration()
	arb := a.arbiterWrite()
	if gen != 0 && !arb.IsPowerSealed() && arb.Generation() != gen {
		arb.SetGeneration(gen)
	}
	return gen
}

func (a *CoreApp) activeDriverSupportsZeroTarget() bool {
	if st := a.activePluginSession(); st != nil {
		return st.supportsZero
	}
	return false
}

func (a *CoreApp) activeDriverMinActiveTarget() int {
	if st := a.activePluginSession(); st != nil {
		return st.minActiveTarget
	}
	return 0
}

func (a *CoreApp) activeDriverStallDetectDuration() time.Duration {
	if st := a.activePluginSession(); st != nil && st.meta.StallDetectDuration > 0 {
		return st.meta.StallDetectDuration
	}
	return driver.DefaultStallDetectDuration
}

func (a *CoreApp) activeDriverHostControlsSpeed() bool {
	if st := a.activePluginSession(); st != nil {
		return st.hostControls
	}
	if a.deviceManager != nil && a.deviceManager.IsBlackSharkActive() {
		return a.blackSharkHostControlsSpeed()
	}
	if a.deviceManager != nil && a.deviceManager.IsBRB03Active() {
		return false
	}
	return true
}

// buildPluginDriverProfile synthesizes a runtime DeviceProfile for an active plugin driver.
func buildPluginDriverProfile(st *activePluginSessionState) types.DeviceProfile {
	if st == nil {
		return types.DeviceProfile{}
	}
	speedUnit := types.NormalizeFanSpeedUnit(st.controlUnit)
	transport := types.NormalizeDeviceTransport(st.meta.Transport)
	displayName := strings.TrimSpace(st.displayName)
	if displayName == "" {
		displayName = strings.TrimSpace(st.meta.DisplayName)
	}
	if displayName == "" {
		displayName = st.meta.ID
	}
	speedRange := types.DeviceSpeedRange{Min: 0, Max: 100, Step: 1, TickScale: types.PercentSpeedTicksPerPercent}
	if speedUnit == types.FanSpeedUnitRPM {
		maxRPM := st.maxTarget
		if maxRPM <= 0 {
			maxRPM = types.DefaultMaxFanRPM
		}
		speedRange = types.DeviceSpeedRange{Min: 0, Max: maxRPM, Step: 50, TickScale: 1}
	}
	caps := types.DeviceCapabilities{
		ProfileID:           "driver." + st.meta.ID,
		DisplayName:         displayName,
		Transport:           transport,
		SpeedUnit:           speedUnit,
		SpeedRange:          speedRange,
		SupportsReadState:   st.telemetryUnit != driver.TelemetryUnitNone,
		SupportsSetSpeed:    true,
		SupportsManualGears: true,
		SupportsCustomSpeed: true,
	}
	return types.DeviceProfile{
		ID:          "driver." + st.meta.ID,
		DisplayName: displayName,
		Model:       displayName,
		Transport:   transport,
		SpeedUnit:   speedUnit,
		SpeedRange:  speedRange,
		Connection: types.DeviceConnectionSettings{
			Endpoint: st.endpoint.Address,
		},
		Capabilities: types.NormalizeDeviceCapabilities(caps),
	}
}

// normalizePluginDriverTarget converts Core's speed unit into the driver's native control unit
// and enforces driver hardware constraints (preserving 0 when SupportsZeroTarget is true,
// raising sub-startup non-zero targets to MinActiveTarget, and clamping to MaxTarget).
func normalizePluginDriverTarget(st *activePluginSessionState, rawValue int, rawUnit string) int {
	if st == nil {
		return rawValue
	}
	val := rawValue
	switch st.controlUnit {
	case driver.ControlUnitPercent1000:
		if types.IsPercentSpeedUnit(rawUnit) {
			val = types.ClampPercentTicks(rawValue)
		}
	case driver.ControlUnitPercent:
		if types.IsPercentSpeedUnit(rawUnit) {
			val = types.PercentTicksToIntegerPercent(rawValue)
		}
	}
	if val <= 0 {
		if st.supportsZero {
			return 0
		}
		if st.minActiveTarget > 0 {
			return st.minActiveTarget
		}
		return 0
	}
	if st.minActiveTarget > 0 && val < st.minActiveTarget {
		val = st.minActiveTarget
	}
	if st.maxTarget > 0 && val > st.maxTarget {
		val = st.maxTarget
	}
	return val
}

func pluginTargetWriteTask(st *activePluginSessionState, value int, unit string) driver.WriteTask {
	target := normalizePluginDriverTarget(st, value, unit)
	return driver.WriteTask{
		Generation:        st.generation,
		HasTarget:         true,
		TargetValue:       target,
		TargetUnit:        st.controlUnit,
		KeepaliveInterval: st.meta.KeepaliveInterval,
		Execute: func(ctx context.Context) (driver.WriteOutcome, error) {
			if err := st.driver.SetTargetSpeed(ctx, target, st.controlUnit); err != nil {
				return driver.OutcomeFailed, err
			}
			return driver.OutcomeWritten, nil
		},
	}
}

func (a *CoreApp) reportPluginControlWrite(res driver.WriteResult, operation string) {
	if res.Outcome != driver.OutcomeWritten && res.Outcome != driver.OutcomeFailed {
		return
	}
	a.activePluginDriverMu.Lock()
	st := a.activePluginState
	if st == nil || st.generation != res.Generation {
		a.activePluginDriverMu.Unlock()
		return
	}
	failed := res.Outcome == driver.OutcomeFailed
	changed := st.controlWriteFailed != failed
	st.controlWriteFailed = failed
	a.activePluginDriverMu.Unlock()

	if !failed {
		a.connectionFlights.markSuccessfulWrite()
	} else if changed {
		a.logError("设备驱动 %s %s失败 (%d %s): %v", st.meta.ID, operation, res.TargetValue, res.TargetUnit, res.Err)
		if a.ipcServer != nil {
			a.ipcServer.BroadcastEvent(ipc.EventDeviceError, fmt.Sprintf("%s 控制指令发送失败，仍可读取设备状态", st.displayName))
		}
	}
}

func buildPluginFanData(st *activePluginSessionState, frame *driver.TelemetryFrame, confirmed driver.ConfirmedTargetSnapshot, stall driver.StallStatus) *types.FanData {
	if st == nil {
		return nil
	}
	speedUnit := types.NormalizeFanSpeedUnit(st.controlUnit)
	fd := &types.FanData{
		Transport:          types.NormalizeDeviceTransport(st.meta.Transport),
		SpeedUnit:          speedUnit,
		ControlUnit:        st.controlUnit,
		TelemetryUnit:      st.telemetryUnit,
		MinActiveTarget:    st.minActiveTarget,
		SupportsZeroTarget: st.supportsZero,
		OperationalState:   string(stall.State),
		StallAlert:         stall.AlertActive,
		WorkMode:           "plugin",
	}
	if confirmed.Valid && confirmed.Value >= 0 {
		if st.controlUnit == driver.ControlUnitPercent1000 {
			ticks := types.ClampPercentTicks(confirmed.Value)
			fd.TargetPercentTicks = ticks
			fd.TargetRPM = uint16(types.PercentTicksToIntegerPercent(ticks))
		} else {
			fd.TargetRPM = uint16(max(0, confirmed.Value))
		}
	}
	if frame != nil {
		if frame.PhysicalRPMValid {
			fd.PhysicalRPM = max(0, frame.CurrentRPM)
			fd.PhysicalRPMValid = true
			fd.CurrentRPM = uint16(max(0, frame.CurrentRPM))
		}
		if frame.TargetValue > 0 && !confirmed.Valid {
			if st.controlUnit == driver.ControlUnitPercent1000 {
				ticks := types.ClampPercentTicks(frame.TargetValue)
				fd.TargetPercentTicks = ticks
				fd.TargetRPM = uint16(types.PercentTicksToIntegerPercent(ticks))
			} else {
				fd.TargetRPM = uint16(frame.TargetValue)
			}
		}
	}
	return fd
}

// ConnectPluginDriver connects a primary-cooler DeviceDriver through DeviceOwnershipArbiter,
// sets up ControlWriteArbiter generation, publishes same-generation runtime snapshot, and starts host loops.
func (a *CoreApp) ConnectPluginDriver(
	ctx context.Context,
	drv driver.DeviceDriver,
	endpoint driver.DiscoveredEndpoint,
	settings map[string]any,
	pluginID string,
	instanceVersion uint64,
	userPinned bool,
	preemptionCheck bool,
) (uint64, error) {
	if a == nil || drv == nil {
		return 0, fmt.Errorf("驱动实例不可用")
	}
	if a.monitorOnlyActive() {
		return 0, fmt.Errorf("仅监控模式下禁止连接可控设备")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	meta := drv.Meta()
	if strings.TrimSpace(endpoint.DeviceFamily) == "" {
		endpoint.DeviceFamily = meta.DeviceFamily
	}
	if strings.TrimSpace(endpoint.Transport) == "" {
		endpoint.Transport = meta.Transport
	}
	if endpoint.TransportPriority == 0 {
		endpoint.TransportPriority = meta.TransportPriority
	}
	if endpoint.TransportPriority == 0 {
		endpoint.TransportPriority = driver.DefaultTransportPriority(endpoint.Transport)
	}

	res, err := drv.Connect(ctx, endpoint, settings)
	if err != nil {
		return 0, err
	}
	// Check the legacy transport's exclusive lease before committing ownership.
	// CommitConnect has already replaced the old session; rejecting after that point
	// leaves the arbiter pointing at a driver that is immediately disconnected.
	if preemptionCheck && !userPinned && a.deviceManager != nil && a.deviceManager.IsConnected() &&
		a.arbiterWrite().HasLeaseBlockingPreemption(a.activeConnectionGeneration()) {
		discCtx, cancel := context.WithTimeout(context.Background(), pluginDriverDisconnectTimeout)
		_ = drv.Disconnect(discCtx)
		cancel()
		return 0, fmt.Errorf("当前设备正处于独占租约保护中，暂不抢占")
	}

	controlUnit := strings.TrimSpace(res.ControlUnit)
	if controlUnit == "" {
		controlUnit = strings.TrimSpace(meta.ControlUnit)
	}
	if controlUnit == "" {
		controlUnit = driver.ControlUnitPercent
	}
	telemetryUnit := strings.TrimSpace(res.TelemetryUnit)
	if telemetryUnit == "" {
		telemetryUnit = strings.TrimSpace(meta.TelemetryUnit)
	}
	if telemetryUnit == "" {
		telemetryUnit = driver.TelemetryUnitRPM
	}
	displayName := strings.TrimSpace(res.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(meta.DisplayName)
	}
	if displayName == "" {
		displayName = meta.ID
	}
	minActive := res.MinActiveTarget
	if minActive == 0 {
		minActive = meta.MinActiveTarget
	}
	maxTarget := res.MaxTarget
	if maxTarget == 0 {
		maxTarget = meta.MaxTarget
	}

	prevGen := a.arbiterOwnership().Generation()
	newGen, replaced, ok, reason := a.arbiterOwnership().CommitConnect(prevGen, driver.ActiveSession{
		DriverID:        meta.ID,
		PluginID:        pluginID,
		InstanceVersion: instanceVersion,
		DeviceFamily:    meta.DeviceFamily,
		Endpoint:        endpoint,
		Driver:          drv,
		ControlUnit:     controlUnit,
		TelemetryUnit:   telemetryUnit,
		UserPinned:      userPinned,
		ConnectedAt:     time.Now(),
	}, preemptionCheck)
	if !ok {
		discCtx, cancel := context.WithTimeout(context.Background(), pluginDriverDisconnectTimeout)
		_ = drv.Disconnect(discCtx)
		cancel()
		return 0, fmt.Errorf("设备所有权仲裁拒绝接管: %s", reason)
	}

	// Capture previous device's curve & learning state before switching to the new device driver.
	if a.configManager != nil {
		a.mutex.Lock()
		prevCfg := a.configManager.Get()
		prevKey := a.activeDeviceCurveScopeKey(prevCfg)
		prevUnit := a.activeDeviceSpeedUnit(&prevCfg)
		if prevKey != "" {
			storeSmartControlOffsetsForDeviceKey(&prevCfg, prevKey)
			storeDeviceFanCurveStateForKeyAndUnit(&prevCfg, prevKey, prevCfg, prevUnit)
			_ = a.configManager.Update(prevCfg)
		}
		a.mutex.Unlock()
	}

	// Tear down any previously connected legacy manager or previous plugin driver.
	if replaced != nil && replaced.Driver != nil {
		a.stopPluginDriverLoopsOnly()
		discCtx, cancel := context.WithTimeout(context.Background(), pluginDriverDisconnectTimeout)
		_ = replaced.Driver.Disconnect(discCtx)
		cancel()
		if a.driverManager != nil && replaced.PluginID != "" && replaced.PluginID != pluginID {
			a.driverManager.StopExternalSidecarRunner(replaced.PluginID)
		}
	}
	if a.deviceManager != nil && a.deviceManager.IsConnected() {
		a.deviceManager.DisconnectSilently()
	}

	a.arbiterWrite().SetGeneration(newGen)
	a.arbiterWrite().BumpControlEpoch()
	a.stallDetector.Reset(newGen)
	a.stallAlertActive.Store(false)

	loopCtx, loopCancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	now := time.Now()
	devSettings := &types.DeviceSettings{
		Available: true,
		Source:    "plugin-driver:" + meta.ID,
		ReadAt:    now.UTC().Format(time.RFC3339),
		Model:     displayName,
	}
	state := &activePluginSessionState{
		driver:          drv,
		meta:            meta,
		pluginID:        pluginID,
		instanceVersion: instanceVersion,
		endpoint:        endpoint,
		generation:      newGen,
		displayName:     displayName,
		firmwareVersion: strings.TrimSpace(res.FirmwareVersion),
		controlUnit:     controlUnit,
		telemetryUnit:   telemetryUnit,
		minActiveTarget: minActive,
		maxTarget:       maxTarget,
		supportsZero:    res.SupportsZeroTarget || meta.SupportsZeroTarget,
		hostControls:    res.HostControlsSpeed || meta.HostControlsSpeed,
		connectedAt:     now,
		lastTelemetry:   res.InitialTelemetry,
		settings:        devSettings,
		cancel:          loopCancel,
		done:            doneCh,
	}
	state.lastFanData = buildPluginFanData(state, res.InitialTelemetry, a.arbiterWrite().ConfirmedTarget(), driver.StallStatus{})

	a.activePluginDriverMu.Lock()
	a.activePluginState = state
	a.activePluginDriverMu.Unlock()

	a.mutex.Lock()
	a.isConnected = true
	a.deviceSettings = devSettings
	a.lastSuccessfulDeviceReadAt = now
	a.lastPublishedFanData = state.lastFanData
	a.mutex.Unlock()

	// Switch active fan curve & smart-control learning bucket to this driver's isolated scope
	// so RPM devices (FlyDigi/BlackShark) and percent drivers (HKC/WiFi) never cross-contaminate.
	if a.configManager != nil {
		a.mutex.Lock()
		_, _, curveErr := a.applyConnectedRuntimeCurveState()
		a.mutex.Unlock()
		if curveErr != nil {
			a.logError("切换设备驱动曲线与学习作用域失败: %v", curveErr)
		}
	}
	a.rememberSuccessfulPluginConnection(pluginID, endpoint.ID)

	a.forceNextAutoTarget.Store(true)
	a.safeGo("plugin-driver-loops", func() {
		defer close(doneCh)
		a.runActivePluginDriverLoops(loopCtx, state)
	})

	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventDeviceConnected, map[string]any{
			"driverId":        meta.ID,
			"pluginId":        pluginID,
			"endpoint":        endpoint.Address,
			"displayName":     displayName,
			"firmwareVersion": state.firmwareVersion,
		})
		if state.lastFanData != nil {
			a.ipcServer.BroadcastEvent(ipc.EventFanDataUpdate, state.lastFanData)
		}
	}
	a.logInfo("插件驱动已接管主散热器槽位: %s (%s, gen=%d)", displayName, meta.ID, newGen)
	return newGen, nil
}

func (a *CoreApp) stopPluginDriverLoopsOnly() {
	a.activePluginDriverMu.Lock()
	st := a.activePluginState
	if st != nil && st.cancel != nil {
		st.cancel()
	}
	a.activePluginDriverMu.Unlock()
	if st != nil && st.done != nil {
		select {
		case <-st.done:
		case <-time.After(pluginDriverDisconnectTimeout):
		}
	}
}

// DisconnectPluginDriver detaches the active plugin driver using generation-first validation.
func (a *CoreApp) DisconnectPluginDriver(expectedGen uint64, reason string) bool {
	if a == nil {
		return false
	}
	var detached *activePluginSessionState
	released := a.arbiterOwnership().ReleaseIfGeneration(expectedGen, func(sess driver.ActiveSession) {
		a.arbiterWrite().CancelForGeneration(sess.Generation)
		a.activePluginDriverMu.Lock()
		if a.activePluginState != nil && a.activePluginState.generation == sess.Generation {
			detached = a.activePluginState
			a.activePluginState = nil
		}
		a.activePluginDriverMu.Unlock()
	})
	if !released {
		return false
	}
	a.teardownDetachedPluginSession(detached, reason)
	return true
}

// RevokePluginDriver atomically revokes an active session belonging to pluginID (hot-reload transaction step 1).
func (a *CoreApp) RevokePluginDriver(pluginID string, reason string) bool {
	if a == nil {
		return false
	}
	var detached *activePluginSessionState
	revoked := a.arbiterOwnership().RevokePlugin(pluginID, func(sess driver.ActiveSession) {
		a.arbiterWrite().CancelForGeneration(sess.Generation)
		a.activePluginDriverMu.Lock()
		if a.activePluginState != nil && a.activePluginState.generation == sess.Generation {
			detached = a.activePluginState
			a.activePluginState = nil
		}
		a.activePluginDriverMu.Unlock()
	})
	if !revoked {
		return false
	}
	a.teardownDetachedPluginSession(detached, reason)
	return true
}

func (a *CoreApp) teardownDetachedPluginSession(st *activePluginSessionState, reason string) {
	if st == nil {
		return
	}
	if st.cancel != nil {
		st.cancel()
	}
	if st.done != nil {
		select {
		case <-st.done:
		case <-time.After(pluginDriverDisconnectTimeout):
		}
	}
	if st.driver != nil {
		discCtx, cancel := context.WithTimeout(context.Background(), pluginDriverDisconnectTimeout)
		_ = st.driver.Disconnect(discCtx)
		cancel()
	}
	if a.driverManager != nil && st.pluginID != "" {
		a.driverManager.StopExternalSidecarRunner(st.pluginID)
	}
	if a.configManager != nil {
		a.mutex.Lock()
		cfg := a.configManager.Get()
		key := deviceCurveScopeKeyForProfile(buildPluginDriverProfile(st))
		unit := types.NormalizeFanSpeedUnit(st.controlUnit)
		if key != "" {
			storeSmartControlOffsetsForDeviceKey(&cfg, key)
			storeDeviceFanCurveStateForKeyAndUnit(&cfg, key, cfg, unit)
			_ = a.configManager.Update(cfg)
		}
		a.mutex.Unlock()
	}
	a.arbiterWrite().SetGeneration(a.activeConnectionGeneration())
	a.stallAlertActive.Store(false)
	a.mutex.Lock()
	a.lastSuccessfulDeviceReadAt = time.Time{}
	a.lastPublishedFanData = nil
	if a.deviceManager == nil || !a.deviceManager.IsConnected() {
		a.isConnected = false
		a.deviceSettings = nil
	}
	a.mutex.Unlock()
	if a.pluginManager != nil {
		a.pluginManager.NotifyDeviceDisconnected()
	}
	if a.ipcServer != nil {
		a.ipcServer.BroadcastEvent(ipc.EventDeviceDisconnected, map[string]any{
			"driverId": st.meta.ID,
			"reason":   reason,
		})
	}
	a.logInfo("插件驱动已断开: %s (%s)", st.meta.ID, reason)
}

// ApplyActivePluginDriverSettings applies updated settings to the active plugin driver through P1 arbitration.
func (a *CoreApp) ApplyActivePluginDriverSettings(pluginID string, expectedEndpoint string, expectedInstanceVersion uint64, settings map[string]any) (applied bool, err error) {
	st := a.activePluginSession()
	if st == nil || (st.pluginID != pluginID && st.meta.ID != pluginID) {
		return false, nil
	}
	if expectedEndpoint != "" && driver.NormalizeEndpointID(expectedEndpoint) != driver.NormalizeEndpointID(st.endpoint.ID) {
		return false, nil
	}
	if expectedInstanceVersion != 0 && st.instanceVersion != expectedInstanceVersion {
		return false, nil
	}
	done := make(chan driver.WriteResult, 1)
	a.arbiterWrite().Submit(driver.WriteTask{
		Priority:   driver.PriorityManualOrSettings,
		Generation: st.generation,
		Intent:     "apply-settings",
		Execute: func(ctx context.Context) (driver.WriteOutcome, error) {
			if err := st.driver.ApplySettings(ctx, settings); err != nil {
				return driver.OutcomeFailed, err
			}
			return driver.OutcomeWritten, nil
		},
		OnDone: func(r driver.WriteResult) { done <- r },
	})
	res := <-done
	if res.Outcome == driver.OutcomeWritten {
		return true, nil
	}
	if res.Err != nil {
		return false, res.Err
	}
	return false, fmt.Errorf("设置未能应用到活动设备 (%s)", res.Outcome)
}

func (a *CoreApp) runActivePluginDriverLoops(ctx context.Context, st *activePluginSessionState) {
	pollInterval := st.meta.TelemetryPoll
	if pollInterval <= 0 {
		pollInterval = pluginDriverDefaultPoll
	}
	kaInterval := st.meta.KeepaliveInterval

	var pollTicker *time.Ticker
	var pollTick <-chan time.Time
	if st.telemetryUnit != driver.TelemetryUnitNone {
		pollTicker = time.NewTicker(pollInterval)
		pollTick = pollTicker.C
		defer pollTicker.Stop()
	}

	var keepaliveTimer *time.Timer
	var keepaliveTick <-chan time.Time
	keepaliveDone := make(chan driver.WriteResult, 1)
	keepaliveInFlight := false
	confirmedUpdates := a.arbiterWrite().ConfirmedTargetUpdates()
	stopKeepalive := func() {
		if keepaliveTimer != nil {
			if !keepaliveTimer.Stop() {
				select {
				case <-keepaliveTimer.C:
				default:
				}
			}
		}
		keepaliveTick = nil
	}
	resetKeepalive := func(deadline time.Time) {
		if kaInterval <= 0 {
			stopKeepalive()
			return
		}
		if deadline.IsZero() {
			stopKeepalive()
			return
		}
		if keepaliveTimer == nil {
			keepaliveTimer = time.NewTimer(max(25*time.Millisecond, time.Until(deadline)))
		} else {
			if !keepaliveTimer.Stop() {
				select {
				case <-keepaliveTimer.C:
				default:
				}
			}
			delay := max(25*time.Millisecond, time.Until(deadline))
			keepaliveTimer.Reset(delay)
		}
		keepaliveTick = keepaliveTimer.C
	}
	scheduleKeepalive := func() {
		leaseActive, _, leaseGeneration, leaseScope := a.arbiterWrite().ActiveLeaseInfo()
		keepaliveBlocked := leaseActive && leaseGeneration == st.generation && !leaseScope.AllowKeepalive
		if keepaliveInFlight || keepaliveBlocked || kaInterval <= 0 || a.arbiterWrite().IsPowerSealed() {
			stopKeepalive()
			return
		}
		confirmed := a.arbiterWrite().ConfirmedTarget()
		if !confirmed.Valid || confirmed.Generation != st.generation || confirmed.NextKeepaliveAt.IsZero() {
			stopKeepalive()
			return
		}
		resetKeepalive(confirmed.NextKeepaliveAt)
	}
	if kaInterval > 0 {
		scheduleKeepalive()
		defer func() {
			if keepaliveTimer != nil {
				keepaliveTimer.Stop()
			}
		}()
	}

	consecutiveReadFailures := 0
	lastGoodReadAt := time.Now()

	for {
		select {
		case <-ctx.Done():
			return
		case <-confirmedUpdates:
			if a.arbiterWrite().Generation() != st.generation {
				return
			}
			scheduleKeepalive()
		case <-keepaliveDone:
			keepaliveInFlight = false
			scheduleKeepalive()
		case <-keepaliveTick:
			keepaliveTick = nil
			if keepaliveInFlight {
				continue
			}
			if a.arbiterWrite().IsPowerSealed() {
				scheduleKeepalive()
				continue
			}
			confirmed := a.arbiterWrite().ConfirmedTarget()
			if !confirmed.Valid || confirmed.Generation != st.generation {
				scheduleKeepalive()
				continue
			}
			if !confirmed.NextKeepaliveAt.IsZero() && time.Now().Before(confirmed.NextKeepaliveAt) {
				resetKeepalive(confirmed.NextKeepaliveAt)
				continue
			}
			keepaliveInFlight = true
			a.arbiterWrite().Submit(driver.WriteTask{
				Priority:          driver.PriorityKeepaliveTelemetry,
				Generation:        st.generation,
				Intent:            "keepalive",
				CoalesceKey:       "keepalive",
				HasTarget:         true,
				TargetValue:       confirmed.Value,
				TargetUnit:        confirmed.Unit,
				KeepaliveInterval: kaInterval,
				Execute: func(execCtx context.Context) (driver.WriteOutcome, error) {
					if a.arbiterWrite().ConfirmedTarget() != confirmed {
						return driver.OutcomeSkipped, nil
					}
					if err := st.driver.SendKeepalive(execCtx, confirmed.Value, confirmed.Unit); err != nil {
						return driver.OutcomeFailed, err
					}
					return driver.OutcomeWritten, nil
				},
				OnDone: func(res driver.WriteResult) {
					a.reportPluginControlWrite(res, "保活")
					keepaliveDone <- res
				},
			})

		case <-pollTick:
			if st.telemetryUnit == driver.TelemetryUnitNone || a.arbiterWrite().IsPowerSealed() {
				continue
			}
			leaseActive, _, leaseGeneration, leaseScope := a.arbiterWrite().ActiveLeaseInfo()
			keepaliveBlocked := leaseActive && leaseGeneration == st.generation && !leaseScope.AllowKeepalive
			pollTimeout := pluginTelemetryPollTimeout(time.Now(), a.arbiterWrite().ConfirmedTarget(), st.generation, keepaliveBlocked)
			if pollTimeout <= 0 {
				continue
			}
			done := make(chan driver.WriteResult, 1)
			var frame *driver.TelemetryFrame
			a.arbiterWrite().Submit(driver.WriteTask{
				Priority:    driver.PriorityKeepaliveTelemetry,
				Generation:  st.generation,
				Intent:      "telemetry",
				CoalesceKey: "telemetry",
				Execute: func(execCtx context.Context) (driver.WriteOutcome, error) {
					pollCtx, cancel := context.WithTimeout(execCtx, pollTimeout)
					defer cancel()
					f, err := st.driver.PollTelemetry(pollCtx)
					if err != nil {
						return driver.OutcomeFailed, err
					}
					frame = f
					return driver.OutcomeWritten, nil
				},
				OnDone: func(r driver.WriteResult) { done <- r },
			})
			select {
			case <-ctx.Done():
				return
			case res := <-done:
				switch res.Outcome {
				case driver.OutcomeWritten:
					consecutiveReadFailures = 0
					lastGoodReadAt = time.Now()
					if frame != nil {
						a.recordPluginDriverTelemetry(st.generation, frame)
					}
				case driver.OutcomeFailed:
					consecutiveReadFailures++
					if consecutiveReadFailures >= pluginDriverMaxReadFailures || time.Since(lastGoodReadAt) >= pluginDriverReadLossTimeout {
						a.logError("插件驱动 %s 遥测失联（连续失败 %d 次，距上次成功 %s），触发断开", st.meta.ID, consecutiveReadFailures, time.Since(lastGoodReadAt).Round(time.Millisecond))
						go a.DisconnectPluginDriver(st.generation, "telemetry-timeout")
						return
					}
				case driver.OutcomeSkipped, driver.OutcomeCoalesced, driver.OutcomeCancelled, driver.OutcomeSealed:
					// Queue deferral / lease skip / power sealing must NEVER increment hardware disconnect counter.
				}
			}
		}
	}
}

func (a *CoreApp) recordPluginDriverTelemetry(gen uint64, frame *driver.TelemetryFrame) {
	if a == nil || frame == nil {
		return
	}
	now := frame.ObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	confirmed := a.arbiterWrite().ConfirmedTarget()

	a.activePluginDriverMu.Lock()
	st := a.activePluginState
	if st == nil || st.generation != gen {
		a.activePluginDriverMu.Unlock()
		return
	}
	st.lastTelemetry = frame
	if strings.TrimSpace(frame.FirmwareVersion) != "" {
		st.firmwareVersion = strings.TrimSpace(frame.FirmwareVersion)
	}
	stall := a.stallDetector.Evaluate(driver.StallInput{
		Now:                 now,
		Generation:          gen,
		HasTarget:           confirmed.Valid,
		TargetValue:         confirmed.Value,
		MinActiveTarget:     st.minActiveTarget,
		PhysicalRPM:         frame.CurrentRPM,
		TelemetryFresh:      true,
		TelemetryValid:      frame.PhysicalRPMValid,
		HostControlled:      st.hostControls,
		StallDetectDuration: st.meta.StallDetectDuration,
	})
	fd := buildPluginFanData(st, frame, confirmed, stall)
	st.lastFanData = fd
	a.activePluginDriverMu.Unlock()

	a.handleStallAlertTransition(stall, st.displayName)

	a.mutex.Lock()
	a.lastSuccessfulDeviceReadAt = now
	a.lastPublishedFanData = fd
	a.mutex.Unlock()

	if a.pluginManager != nil && fd != nil {
		a.pluginManager.PublishFanData(fd)
	}
	if a.ipcServer != nil && fd != nil {
		a.ipcServer.BroadcastEvent(ipc.EventFanDataUpdate, fd)
	}
}

func (a *CoreApp) handleStallAlertTransition(stall driver.StallStatus, deviceName string) {
	if stall.AlertActive {
		if a.stallAlertActive.CompareAndSwap(false, true) {
			name := strings.TrimSpace(deviceName)
			if name == "" {
				name = "散热器"
			}
			a.logError("%s 疑似进入深停状态（下发转速后持续 %s 实测仍为 0 RPM），请按机身电源键唤醒", name, stall.StalledFor.Round(time.Second))
			if a.notifier != nil {
				a.notifier.Notify(
					"风扇疑似停转",
					fmt.Sprintf("%s 持续无转速反馈，请按机身电源键唤醒设备", name),
				)
			}
		}
		return
	}
	if a.stallAlertActive.CompareAndSwap(true, false) {
		a.logInfo("设备转速反馈已恢复正常，解除深停告警")
	}
}

func (a *CoreApp) executeLegacyTargetSpeedWrite(value int, unit string, blackSharkInverter bool) (driver.WriteOutcome, error) {
	if a.deviceManager != nil && a.deviceManager.IsBRB03Active() && blackSharkInverter {
		return driver.OutcomeSkipped, nil
	}
	if a.deviceManager != nil && types.IsBlackSharkDeviceProfileID(a.deviceManager.ActiveProfile().ID) &&
		types.IsRPMSpeedUnit(unit) && blackSharkInverter && !a.blackSharkHostControlsSpeed() {
		return driver.OutcomeSkipped, nil
	}
	if a.setLegacyTargetSpeedWithMode(value, unit, blackSharkInverter) {
		return driver.OutcomeWritten, nil
	}
	return driver.OutcomeFailed, fmt.Errorf("device speed write rejected")
}

// sealAndDispatchPowerEvent immediately enters PowerSealing with a single 600ms budget
// and dispatches at most one power transaction to the active driver (preventing duplicate frames
// across WM_ENDSESSION + Stop and preventing post-seal keepalives or noise-diag speed restores).
func (a *CoreApp) sealAndDispatchPowerEvent(event driver.PowerEventKind) {
	if a == nil {
		return
	}
	gen := a.activeConnectionGeneration()
	arb := a.arbiterWrite()
	token, _ := arb.BeginPowerSeal(gen, event, driver.DefaultPowerSealBudget)

	st := a.activePluginSession()
	if st == nil || st.driver == nil {
		return
	}

	res := arb.SubmitPowerTransaction(context.Background(), token, driver.WriteTask{
		Priority:             driver.PriorityPowerSafety,
		Generation:           st.generation,
		Intent:               "power-" + string(event),
		AllowDuringPowerSeal: true,
		Execute: func(txCtx context.Context) (driver.WriteOutcome, error) {
			if err := st.driver.OnPowerEvent(txCtx, event); err != nil {
				return driver.OutcomeFailed, err
			}
			return driver.OutcomeWritten, nil
		},
	})
	if res.Outcome == driver.OutcomeFailed && res.Err != nil {
		a.logError("插件驱动 %s 电源事件 %s 下发失败: %v", st.meta.ID, event, res.Err)
	}
}

func powerEventForSessionEndReason(reason powernotify.SessionEndReason) driver.PowerEventKind {
	if reason == powernotify.SessionEndReasonLogoff {
		return driver.PowerEventLogoff
	}
	return driver.PowerEventShutdown
}
