package coreapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/device"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func TestFanDataBroadcastSnapshotComparesValuesAndCopiesCapability(t *testing.T) {
	data := &types.FanData{
		CurrentRPM:        1200,
		TargetRPM:         1400,
		Transport:         types.DeviceTransportBLE,
		FlyDigiCapability: &types.FlyDigiRuntimeCapability{Available: true, MaxRPM: 3300},
	}
	snapshot := cloneFanDataForBroadcast(data)
	if snapshot == data || snapshot.FlyDigiCapability == data.FlyDigiCapability {
		t.Fatal("broadcast snapshot must not share mutable pointers")
	}
	if !fanDataEqualForBroadcast(snapshot, data) {
		t.Fatal("identical fan data should compare equal")
	}
	data.FlyDigiCapability.MaxRPM = 3600
	if fanDataEqualForBroadcast(snapshot, data) {
		t.Fatal("capability changes must trigger a new broadcast")
	}
	if fanDataEqualForBroadcast(nil, snapshot) {
		t.Fatal("nil and non-nil fan data must not compare equal")
	}
}

func TestManualDisconnectInvalidatesBlockedReconnectSuccess(t *testing.T) {
	app := &CoreApp{deviceManager: device.NewManager(nil)}
	ctx, cancel := context.WithCancel(context.Background())
	app.reconnectMutex.Lock()
	app.reconnectGeneration = 1
	app.reconnectCancel = cancel
	app.reconnectMutex.Unlock()

	attemptStarted := make(chan struct{})
	releaseAttempt := make(chan struct{})
	disconnected := make(chan struct{})
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		app.runReconnectLoop(ctx, "blocked-test", []time.Duration{0}, 1, func(context.Context) reconnectAttemptResult {
			close(attemptStarted)
			<-releaseAttempt
			return reconnectAttemptResult{
				connected: true,
				disconnect: func() {
					close(disconnected)
				},
			}
		})
	}()
	<-attemptStarted
	app.DisconnectDevice()
	close(releaseAttempt)

	select {
	case <-loopDone:
	case <-time.After(time.Second):
		t.Fatal("stale reconnect loop did not finish")
	}
	select {
	case <-disconnected:
	default:
		t.Fatal("stale successful connection was not silently disconnected")
	}
	if !app.autoReconnectSuppressed.Load() {
		t.Fatal("stale reconnect cleared manual suppression")
	}
	app.mutex.RLock()
	connected := app.isConnected
	app.mutex.RUnlock()
	if connected {
		t.Fatal("stale reconnect published a successful connection")
	}
}

func TestStaleReconnectCleanupCompletesBeforeNewGenerationCommit(t *testing.T) {
	app := &CoreApp{deviceManager: device.NewManager(nil)}
	app.reconnectMutex.Lock()
	app.reconnectGeneration = 2
	app.reconnectMutex.Unlock()

	cleanupStarted := make(chan struct{})
	releaseCleanup := make(chan struct{})
	var physicalConnected atomic.Bool
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		app.completeReconnectAttempt(context.Background(), 1, reconnectAttemptResult{
			connected: true,
			disconnect: func() {
				close(cleanupStarted)
				<-releaseCleanup
				physicalConnected.Store(false)
			},
		}, "old")
	}()
	<-cleanupStarted

	newAttemptStarted := make(chan struct{})
	newLoopDone := make(chan struct{})
	go func() {
		defer close(newLoopDone)
		app.runReconnectLoop(context.Background(), "new", []time.Duration{0}, 2, func(context.Context) reconnectAttemptResult {
			close(newAttemptStarted)
			physicalConnected.Store(true)
			return reconnectAttemptResult{
				connected:   true,
				isConnected: physicalConnected.Load,
			}
		})
	}()
	<-newAttemptStarted
	select {
	case <-newLoopDone:
		close(releaseCleanup)
		<-oldDone
		t.Fatal("new generation committed before stale cleanup completed")
	case <-time.After(25 * time.Millisecond):
	}

	close(releaseCleanup)
	select {
	case <-oldDone:
	case <-time.After(time.Second):
		t.Fatal("stale cleanup did not finish")
	}
	select {
	case <-newLoopDone:
	case <-time.After(time.Second):
		t.Fatal("new generation did not resume after stale cleanup")
	}
	if physicalConnected.Load() {
		t.Fatal("stale cleanup left the superseding connection physically connected")
	}
	app.mutex.RLock()
	connected := app.isConnected
	app.mutex.RUnlock()
	if connected {
		t.Fatal("new generation published success after stale cleanup disconnected it")
	}
}

func TestReconnectDelayCanBeCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitForReconnectDelay(ctx, time.Hour) {
		t.Fatal("canceled reconnect delay should stop immediately")
	}
}

func TestReconnectLoopRecordsReasonAttemptAndFailure(t *testing.T) {
	app := &CoreApp{
		deviceManager:     device.NewManager(nil),
		connectionFlights: newConnectionFlightRecorder(8, nil),
	}
	app.reconnectGeneration = 1

	app.runReconnectLoop(context.Background(), "health-check", []time.Duration{0}, 1, func(context.Context) reconnectAttemptResult {
		return reconnectAttemptResult{}
	})

	events := app.connectionFlights.snapshot(connectionFlightSnapshotInput{}).Events
	if len(events) != 3 {
		t.Fatalf("reconnect events = %#v, want start, attempt, failure", events)
	}
	if events[0].Stage != connectionFlightStageReconnecting || events[0].Reason != "health-check" {
		t.Fatalf("unexpected reconnect start event: %#v", events[0])
	}
	if events[1].Stage != connectionFlightStageConnecting || events[1].Attempt != 1 {
		t.Fatalf("unexpected reconnect attempt event: %#v", events[1])
	}
	if events[2].Stage != connectionFlightStageError || events[2].Reason != "reconnect-failed" || events[2].Attempt != 1 {
		t.Fatalf("unexpected reconnect failure event: %#v", events[2])
	}
}

func TestReconnectRequestCoalescesAndWakesWaitingGeneration(t *testing.T) {
	app := &CoreApp{}
	app.requestReconnect("first", []time.Duration{time.Hour})
	app.requestReconnect("second", []time.Duration{time.Hour})
	app.requestReconnect("wake", []time.Duration{0})

	app.reconnectMutex.Lock()
	generation := app.reconnectGeneration
	app.reconnectMutex.Unlock()
	if generation != 1 {
		t.Fatalf("reconnect generation = %d, want 1", generation)
	}

	app.cancelReconnect()
	deadline := time.Now().Add(time.Second)
	for app.reconnectInProgress.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if app.reconnectInProgress.Load() {
		t.Fatal("latest reconnect loop did not stop after cancellation")
	}
}

func TestManualDisconnectCancelsDelayedStartupReconnect(t *testing.T) {
	app := &CoreApp{deviceManager: device.NewManager(nil)}
	app.requestStartupReconnect()
	app.DisconnectDevice()

	deadline := time.Now().Add(time.Second)
	for app.reconnectInProgress.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if app.reconnectInProgress.Load() {
		t.Fatal("startup reconnect did not stop after manual disconnect")
	}
	if !app.autoReconnectSuppressed.Load() {
		t.Fatal("manual disconnect did not preserve reconnect suppression")
	}
}

func TestManualReconnectSuppressionSurvivesSystemResume(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	app := newDeviceProfileTestApp(t, cfg)
	app.autoReconnectSuppressed.Store(true)
	app.systemSuspended.Store(true)

	// Keep the resume path from starting a real temperature reader in this unit test.
	app.monitoringMutex.Lock()
	app.monitoringDone = make(chan struct{})
	app.monitoringMutex.Unlock()

	app.handleSystemResume("test", 0, true)
	if !app.autoReconnectSuppressed.Load() {
		t.Fatal("system resume cleared a user's manual disconnect suppression")
	}
	if app.reconnectInProgress.Load() {
		t.Fatal("system resume started reconnect despite manual suppression")
	}
}

func TestReconnectTransportChoiceRetriesLateNativeBeforeCompatibility(t *testing.T) {
	nativeReady := false
	nativeCalls := 0
	compatibilityCalls := 0
	tryNative := func() (bool, map[string]string) {
		nativeCalls++
		return nativeReady, map[string]string{"transport": types.DeviceTransportHID}
	}
	tryCompatibility := func() (bool, map[string]string) {
		compatibilityCalls++
		return false, nil
	}

	if connected, _ := reconnectTransport(false, false, tryNative, tryCompatibility); connected {
		t.Fatal("first reconnect unexpectedly succeeded")
	}
	nativeReady = true
	if connected, info := reconnectTransport(false, false, tryNative, tryCompatibility); !connected || info["transport"] != types.DeviceTransportHID {
		t.Fatalf("late native reconnect = connected %v, info %#v", connected, info)
	}
	if nativeCalls != 2 {
		t.Fatalf("native attempts = %d, want 2", nativeCalls)
	}
	if compatibilityCalls != 1 {
		t.Fatalf("compatibility attempts = %d, want 1 because native hit short-circuits it", compatibilityCalls)
	}
}

func TestReconnectTransportUsesCompatibilityFastPathAfterCompatibilitySuccess(t *testing.T) {
	nativeCalls := 0
	compatibilityCalls := 0
	connected, _ := reconnectTransport(
		true,
		false,
		func() (bool, map[string]string) {
			nativeCalls++
			return false, nil
		},
		func() (bool, map[string]string) {
			compatibilityCalls++
			return true, nil
		},
	)
	if !connected || nativeCalls != 0 || compatibilityCalls != 1 {
		t.Fatalf("connected=%v nativeCalls=%d compatibilityCalls=%d, want compatibility-only reconnect", connected, nativeCalls, compatibilityCalls)
	}
}

func TestReconnectTransportPriorityScansNativeAfterWiFiMiss(t *testing.T) {
	var calls []string
	connected, info := reconnectTransportWithPriority(
		true,
		false,
		false,
		func() (bool, map[string]string) {
			calls = append(calls, "native")
			return true, map[string]string{"transport": types.DeviceTransportBLE}
		},
		func() (bool, map[string]string) {
			calls = append(calls, "wifi")
			return true, map[string]string{"transport": types.DeviceTransportWiFi}
		},
	)
	if !connected || info["transport"] != types.DeviceTransportBLE {
		t.Fatalf("priority reconnect = connected %v info %#v, want BLE", connected, info)
	}
	if len(calls) != 1 || calls[0] != "native" {
		t.Fatalf("priority call order = %#v, want [native] after the WiFi scan missed", calls)
	}
}

func TestReconnectTransportPriorityFallsBackToCompatibilityAfterNativeMiss(t *testing.T) {
	var calls []string
	connected, info := reconnectTransportWithPriority(
		true,
		true,
		false,
		func() (bool, map[string]string) {
			calls = append(calls, "native")
			return false, nil
		},
		func() (bool, map[string]string) {
			calls = append(calls, "compatibility")
			return true, map[string]string{"transport": types.DeviceTransportSerial}
		},
	)
	if !connected || info["transport"] != types.DeviceTransportSerial {
		t.Fatalf("priority reconnect = connected %v info %#v, want compatibility fallback", connected, info)
	}
	if !reflect.DeepEqual(calls, []string{"native", "compatibility"}) {
		t.Fatalf("priority call order = %#v, want [native compatibility]", calls)
	}
}

func TestReconnectReasonPriorityKeepsHealthChecksBelowArrival(t *testing.T) {
	if reconnectReasonPriority("health-check") >= reconnectReasonPriority("ble-interface-arrival") {
		t.Fatal("health check must not outrank a device arrival")
	}
}

func TestHigherReconnectIntentReplacesLowerPriorityGeneration(t *testing.T) {
	app := &CoreApp{}
	app.requestReconnect("health-check", []time.Duration{time.Hour})
	app.requestReconnect("ble-interface-arrival", []time.Duration{time.Hour})

	app.reconnectMutex.Lock()
	generation := app.reconnectGeneration
	priority := app.reconnectIntentPriority.Load()
	app.reconnectMutex.Unlock()
	if generation != 2 || priority != reconnectReasonPriority("ble-interface-arrival") {
		t.Fatalf("reconnect generation=%d priority=%d, want generation 2 and arrival priority", generation, priority)
	}
	app.cancelReconnect()
}

func TestLowerPriorityWakeDoesNotPreemptStartupDelay(t *testing.T) {
	app := &CoreApp{}
	app.requestReconnect("startup", []time.Duration{time.Hour})
	app.requestReconnect("health-check", []time.Duration{0})

	app.reconnectMutex.Lock()
	generation := app.reconnectGeneration
	priority := app.reconnectIntentPriority.Load()
	app.reconnectMutex.Unlock()
	if generation != 1 || priority != reconnectReasonPriority("startup") {
		t.Fatalf("reconnect generation=%d priority=%d, want startup generation unchanged", generation, priority)
	}
	app.cancelReconnect()
}

func TestConnectCompatibilityRetriesAfterEndpointRecovery(t *testing.T) {
	connectCalls := 0
	recoverCalls := 0
	connected, info := connectCompatibilityWithRecovery(
		func() (bool, map[string]string) {
			connectCalls++
			if connectCalls == 1 {
				return false, nil
			}
			return true, map[string]string{"endpoint": "http://192.168.1.21"}
		},
		func() bool {
			recoverCalls++
			return true
		},
	)

	if !connected || info["endpoint"] != "http://192.168.1.21" {
		t.Fatalf("recovered compatibility connection = connected %v, info %#v", connected, info)
	}
	if connectCalls != 2 || recoverCalls != 1 {
		t.Fatalf("connectCalls=%d recoverCalls=%d, want 2 and 1", connectCalls, recoverCalls)
	}
}

func TestKnownDeviceReconnectDefersDiscoveryForThreeAttempts(t *testing.T) {
	profile := types.FlyDigiBS3Profile()
	cfg := types.GetDefaultConfig(false)
	for i := range cfg.DeviceProfiles {
		if cfg.DeviceProfiles[i].ID == profile.ID {
			cfg.DeviceProfiles[i] = profile
			break
		}
	}
	app := newDeviceProfileTestApp(t, cfg)
	app.lastSuccessfulConnection = &successfulDeviceConnection{
		profile: profile, configuredProfile: profile,
		profileKey: deviceProfileConnectionKeyForProfile(profile, cfg.FanControlDeviceIp),
	}
	for attempt := 0; attempt < knownDeviceReconnectAttempts; attempt++ {
		_, _, handled := app.reconnectLastSuccessfulDevice(context.Background(), app.configManager.Get(), func(got types.DeviceProfile) (bool, map[string]string) {
			if got.ID != types.FlyDigiBS3ProfileID || got.Transport != types.DeviceTransportHID {
				t.Fatalf("known reconnect profile = %#v", got)
			}
			return false, nil
		})
		if !handled {
			t.Fatalf("attempt %d should prioritize the known device", attempt+1)
		}
	}
	_, _, handled := app.reconnectLastSuccessfulDevice(context.Background(), app.configManager.Get(), func(types.DeviceProfile) (bool, map[string]string) {
		t.Fatal("known device must not be retried after three failures")
		return false, nil
	})
	if handled {
		t.Fatal("discovery should resume after three known-device failures")
	}
}

func TestKnownBLERetryPreservesSuccessfulEndpoint(t *testing.T) {
	profile := types.FlyDigiBS1Profile()
	profile.Connection.Endpoint = "AA:BB:CC:DD:EE:FF"
	cfg := types.GetDefaultConfig(false)
	for i := range cfg.DeviceProfiles {
		if cfg.DeviceProfiles[i].ID == profile.ID {
			cfg.DeviceProfiles[i] = profile
			break
		}
	}
	app := newDeviceProfileTestApp(t, cfg)
	app.lastSuccessfulConnection = &successfulDeviceConnection{
		profile: profile, configuredProfile: profile,
		profileKey: deviceProfileConnectionKeyForProfile(profile, cfg.FanControlDeviceIp),
	}
	connected, _, handled := app.reconnectLastSuccessfulDevice(context.Background(), cfg, func(got types.DeviceProfile) (bool, map[string]string) {
		if got.Connection.Endpoint != profile.Connection.Endpoint {
			t.Fatalf("BLE endpoint = %q, want saved endpoint %q", got.Connection.Endpoint, profile.Connection.Endpoint)
		}
		return true, nil
	})
	if !handled || !connected {
		t.Fatalf("known BLE retry = connected %v handled %v, want both true", connected, handled)
	}
}

func TestKnownDeviceReconnectSkipsModifiedProfile(t *testing.T) {
	profile := types.FlyDigiBS3Profile()
	cfg := types.GetDefaultConfig(false)
	profileIndex := -1
	for i := range cfg.DeviceProfiles {
		if cfg.DeviceProfiles[i].ID == profile.ID {
			profileIndex = i
			break
		}
	}
	if profileIndex < 0 {
		t.Fatal("BS3 profile missing from default config")
	}
	app := newDeviceProfileTestApp(t, cfg)
	app.lastSuccessfulConnection = &successfulDeviceConnection{
		profile: profile, configuredProfile: profile,
		profileKey: deviceProfileConnectionKeyForProfile(profile, cfg.FanControlDeviceIp),
	}
	cfg.DeviceProfiles[profileIndex].DisplayName = "Modified by user"
	if app.hasRetryableKnownDevice(cfg) {
		t.Fatal("modified profile must not be retried from the stale snapshot")
	}
}

func TestKnownDeviceReconnectSkipsRemovedOrDisabledCompatibilityProfile(t *testing.T) {
	profile := testSerialDeviceProfile()
	cfg := types.GetDefaultConfig(false)
	cfg.SerialCompatibilityEnabled = true
	cfg.DeviceTransport = types.DeviceTransportSerial
	cfg.ActiveDeviceProfileID = profile.ID
	cfg.DeviceProfiles = []types.DeviceProfile{profile}
	app := newDeviceProfileTestApp(t, cfg)
	app.lastSuccessfulConnection = &successfulDeviceConnection{
		profile: profile, configuredProfile: profile,
		profileKey: deviceProfileConnectionKeyForProfile(profile, cfg.FanControlDeviceIp),
	}
	cfg.SerialCompatibilityEnabled = false
	if app.hasRetryableKnownDevice(cfg) {
		t.Fatal("disabled serial profile must not be retried")
	}
	cfg.SerialCompatibilityEnabled = true
	cfg.DeviceProfiles = nil
	if app.hasRetryableKnownDevice(cfg) {
		t.Fatal("removed serial profile must not be retried")
	}
}

func TestSupportedHIDArrivalReconnectPolicy(t *testing.T) {
	if !shouldReconnectOnNativeArrival(false, false, false, false, false) {
		t.Fatal("available HID arrival should trigger reconnect")
	}
	for _, test := range []struct {
		name       string
		stopping   bool
		suspended  bool
		suppressed bool
		core       bool
		manager    bool
	}{
		{name: "stopping", stopping: true},
		{name: "suspended", suspended: true},
		{name: "manual disconnect", suppressed: true},
		{name: "core connected", core: true},
		{name: "manager connected", manager: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if shouldReconnectOnNativeArrival(test.stopping, test.suspended, test.suppressed, test.core, test.manager) {
				t.Fatal("HID arrival should not trigger reconnect")
			}
		})
	}
}

func TestReapplyConfigAfterReconnectKeepsNativeRuntimeProfile(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	cfg.AutoControl = true
	app := newDeviceProfileTestApp(t, cfg)
	app.deviceManager.ConfigureProfile(types.FlyDigiBS1Profile(), "")

	app.reapplyConfigAfterReconnect()

	if got := app.deviceManager.ActiveProfile().ID; got != types.FlyDigiBS1ProfileID {
		t.Fatalf("active profile = %q, want %q", got, types.FlyDigiBS1ProfileID)
	}
}

func TestReconnectRuntimeReadyRequiresControllableReadyState(t *testing.T) {
	if reconnectRuntimeReady(deviceRuntimeSnapshotData{
		Runtime: deviceRuntimeStatus{State: deviceRuntimeStateCapabilities, CanControl: true},
	}) {
		t.Fatal("capabilities state must not permit reconnect speed restore")
	}
	if reconnectRuntimeReady(deviceRuntimeSnapshotData{
		Runtime: deviceRuntimeStatus{State: deviceRuntimeStateReady},
	}) {
		t.Fatal("ready state without control permission must not permit reconnect speed restore")
	}
	if !reconnectRuntimeReady(deviceRuntimeSnapshotData{
		Runtime: deviceRuntimeStatus{State: deviceRuntimeStateReady, CanControl: true},
	}) {
		t.Fatal("controllable ready state should permit reconnect speed restore")
	}
}

func TestUnrelatedConfigUpdateKeepsNativeRuntimeProfile(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	app := newDeviceProfileTestApp(t, cfg)
	app.deviceManager.ConfigureProfile(types.FlyDigiBS1Profile(), "")

	cfg.ThemeMode = types.ThemeModeDark
	if err := app.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig() error = %v", err)
	}

	if profile := app.deviceManager.ActiveProfile(); profile.ID != types.FlyDigiBS1ProfileID || profile.Transport != types.DeviceTransportBLE {
		t.Fatalf("unrelated config update replaced native runtime profile: %#v", profile)
	}
}

func TestConfigureDeviceManagerKeepsCompatibilityDisabled(t *testing.T) {
	app := newDeviceProfileTestApp(t, types.GetDefaultConfig(false))
	app.configureDeviceManager(types.GetDefaultConfig(false))

	if profile := app.deviceManager.ActiveProfile(); profile.ID != "" || profile.Transport != "" {
		t.Fatalf("disabled compatibility configured runtime profile: %#v", profile)
	}
	if connected, info := app.deviceManager.Connect(); connected || info != nil {
		t.Fatalf("disabled compatibility Connect() = %v, %#v, want false/nil", connected, info)
	}
}

func TestConfigureDeviceManagerRejectsInvalidRuntimeProfile(t *testing.T) {
	app := newDeviceProfileTestApp(t, types.GetDefaultConfig(false))
	cfg := types.GetDefaultConfig(false)
	cfg.DeviceProfiles = []types.DeviceProfile{{
		ID:          "user.invalid",
		DisplayName: "Invalid",
		Transport:   "unknown",
		SpeedUnit:   types.FanSpeedUnitPercent,
		Capabilities: types.DeviceCapabilities{
			SupportsSetSpeed: true,
		},
	}}
	cfg.ActiveDeviceProfileID = "user.invalid"
	cfg.DeviceTransport = "unknown"
	app.configureDeviceManager(cfg)

	if profile := app.deviceManager.ActiveProfile(); profile.ID != "" || profile.Transport != "" {
		t.Fatalf("invalid profile configured runtime manager: %#v", profile)
	}
}

func TestDidDeviceSwitchToManualModeRecognizesProtocolLabels(t *testing.T) {
	if !didDeviceSwitchToManualMode("auto/realtime RPM mode", "manual/fixed gear mode") {
		t.Fatal("expected protocol manual mode to be recognized")
	}
	if didDeviceSwitchToManualMode("manual/fixed gear mode", "挡位工作模式") {
		t.Fatal("manual alias to manual alias should not count as a new switch")
	}
	if didDeviceSwitchToManualMode("auto/realtime RPM mode", "hid") {
		t.Fatal("transport-only status should not count as manual mode")
	}
}

// 设备切到挡位模式时必须基于「新克隆」把 AutoControl=false 持久化，
// 缓存快照只用于读判据，绝不能被写路径共享（见 monitoringConfigSnapshot）。
func TestOnFanDataUpdateManualModeSwitchPersistsAutoControlOff(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	cfg.AutoControl = true
	cfg.IgnoreDeviceOnReconnect = false
	app := newDeviceProfileTestApp(t, cfg)

	app.onFanDataUpdate(&types.FanData{WorkMode: "auto/realtime RPM mode"})
	if !app.configManager.Get().AutoControl {
		t.Fatal("non-manual report must not disable auto control")
	}

	app.onFanDataUpdate(&types.FanData{WorkMode: "manual/fixed gear mode"})

	if got := app.configManager.Get().AutoControl; got {
		t.Fatal("manual-mode switch did not persist AutoControl=false")
	}

	// 手动模式持续上报：模式没有再次切换，不应反复写配置。
	revisionAfterSwitch := app.configManager.Revision()
	app.onFanDataUpdate(&types.FanData{WorkMode: "manual/fixed gear mode"})
	if app.configManager.Revision() != revisionAfterSwitch {
		t.Fatal("repeated manual-mode reports re-committed the config")
	}
}

// 断连保持配置模式开着时，同样的模式切换必须保持配置不变。
func TestOnFanDataUpdateManualModeSwitchKeepsConfigWhenReconnectPreserved(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	cfg.AutoControl = true
	cfg.IgnoreDeviceOnReconnect = true
	app := newDeviceProfileTestApp(t, cfg)

	app.onFanDataUpdate(&types.FanData{WorkMode: "auto/realtime RPM mode"})
	app.onFanDataUpdate(&types.FanData{WorkMode: "挡位工作模式"})

	if got := app.configManager.Get().AutoControl; !got {
		t.Fatal("reconnect-preserve mode must keep AutoControl unchanged")
	}
}

// 用户刚通过界面设置过自动控制（userSetAutoControl）时，模式切换不得覆盖用户意图。
func TestOnFanDataUpdateManualModeSwitchRespectsUserSetAutoControl(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	cfg.AutoControl = true
	cfg.IgnoreDeviceOnReconnect = false
	app := newDeviceProfileTestApp(t, cfg)

	app.mutex.Lock()
	app.userSetAutoControl = true
	app.lastDeviceMode = "auto/realtime RPM mode"
	app.mutex.Unlock()

	app.onFanDataUpdate(&types.FanData{WorkMode: "manual/fixed gear mode"})

	if got := app.configManager.Get().AutoControl; !got {
		t.Fatal("manual-mode switch overrode a user-initiated auto-control setting")
	}
	app.mutex.RLock()
	userSet := app.userSetAutoControl
	app.mutex.RUnlock()
	if userSet {
		t.Fatal("user-set flag was not consumed by the report")
	}
}

func TestGetDeviceStatusRequiresManagerConnection(t *testing.T) {
	cfg := types.GetDefaultConfig(false)
	app := newDeviceProfileTestApp(t, cfg)
	app.mutex.Lock()
	app.isConnected = true
	app.mutex.Unlock()

	status := app.GetDeviceStatus()
	if connected, _ := status["connected"].(bool); connected {
		t.Fatalf("connected = true with disconnected manager: %#v", status)
	}
	if _, ok := status["deviceProfile"]; ok {
		t.Fatalf("disconnected status should not expose configured deviceProfile: %#v", status)
	}
	if _, ok := status["deviceCapabilities"]; ok {
		t.Fatalf("disconnected status should not expose configured capabilities: %#v", status)
	}
}

func TestGetDeviceStatusIncludesLatestSmartControlDecision(t *testing.T) {
	app := newDeviceProfileTestApp(t, types.GetDefaultConfig(false))
	app.setSmartControlDecision(smartControlDecisionSnapshot{FinalTarget: 320, GateReason: "first"})
	app.setSmartControlDecision(smartControlDecisionSnapshot{FinalTarget: 480, GateReason: "minimum-change"})

	status := app.GetDeviceStatus()
	decision, ok := status["smartControlDecision"].(smartControlDecisionSnapshot)
	if !ok {
		t.Fatalf("smartControlDecision type = %T, want smartControlDecisionSnapshot", status["smartControlDecision"])
	}
	if decision.FinalTarget != 480 || decision.GateReason != "minimum-change" {
		t.Fatalf("smartControlDecision = %#v, want latest snapshot", decision)
	}
}

func TestGetDeviceStatusDoesNotWaitForDisconnectedManagerOperation(t *testing.T) {
	requestStarted := make(chan struct{}, 1)
	releaseRequest := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case requestStarted <- struct{}{}:
		default:
		}
		<-releaseRequest
		_, _ = w.Write([]byte(`{"fan_speed":0}`))
	}))
	defer server.Close()

	cfg := types.GetDefaultConfig(false)
	profile := types.DefaultWiFiPercentProfile(server.URL)
	app := newDeviceProfileTestApp(t, cfg)
	app.deviceManager.ConfigureProfile(profile, server.URL)

	connectDone := make(chan struct{})
	go func() {
		defer close(connectDone)
		app.deviceManager.Connect()
	}()
	select {
	case <-requestStarted:
	case <-time.After(time.Second):
		close(releaseRequest)
		<-connectDone
		t.Fatal("device operation did not start")
	}

	statusDone := make(chan map[string]any, 1)
	go func() {
		statusDone <- app.GetDeviceStatus()
	}()

	var status map[string]any
	timedOut := false
	select {
	case status = <-statusDone:
	case <-time.After(100 * time.Millisecond):
		timedOut = true
	}
	close(releaseRequest)
	<-connectDone
	if timedOut {
		t.Fatal("GetDeviceStatus waited for an unrelated device operation")
	}
	if connected, _ := status["connected"].(bool); connected {
		t.Fatalf("connected = true during disconnected device operation: %#v", status)
	}
}

func TestDeviceDisconnectReconnectDelaysStartsFast(t *testing.T) {
	delays := deviceDisconnectReconnectDelays()
	if len(delays) < 2 {
		t.Fatalf("deviceDisconnectReconnectDelays() len = %d, want >= 2", len(delays))
	}
	if delays[0] <= 0 || delays[0] >= time.Second {
		t.Fatalf("first disconnect reconnect delay = %v, want sub-second fast probe", delays[0])
	}
	if delays[1] != 2*time.Second {
		t.Fatalf("second disconnect reconnect delay = %v, want 2s backoff", delays[1])
	}
}

func TestCompleteReconnectAttemptDoesNotBlockControlLockOrClobberLiveConnection(t *testing.T) {
	app := &CoreApp{
		deviceManager:     device.NewManager(nil),
		connectionFlights: newConnectionFlightRecorder(8, nil),
	}
	app.reconnectMutex.Lock()
	app.reconnectGeneration = 2
	app.reconnectMutex.Unlock()

	app.mutex.Lock()
	app.isConnected = true
	app.mutex.Unlock()

	disconnectEntered := make(chan struct{})
	releaseDisconnect := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.completeReconnectAttempt(context.Background(), 1, reconnectAttemptResult{
			connected: true,
			// Simulates a newer generation remaining physically connected while stale disconnect is a no-op.
			isConnected: func() bool { return true },
			disconnect: func() {
				close(disconnectEntered)
				<-releaseDisconnect
			},
		}, "stale")
	}()
	<-disconnectEntered

	// Control-plane cancelReconnect must not deadlock/block behind slow disconnect I/O.
	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		app.cancelReconnect()
	}()
	select {
	case <-cancelDone:
	case <-time.After(200 * time.Millisecond):
		close(releaseDisconnect)
		<-done
		t.Fatal("cancelReconnect blocked while completeReconnectAttempt ran slow cleanup")
	}

	close(releaseDisconnect)
	<-done

	app.mutex.RLock()
	stillConnected := app.isConnected
	app.mutex.RUnlock()
	if !stillConnected {
		t.Fatal("stale reconnect cleanup clobbered live connection state")
	}
}

func TestCompleteReconnectAttemptRejectsWhenMonitorOnlyActive(t *testing.T) {
	app := &CoreApp{
		deviceManager:     device.NewManager(nil),
		connectionFlights: newConnectionFlightRecorder(8, nil),
	}
	app.monitorOnly.Store(true)
	app.reconnectMutex.Lock()
	app.reconnectGeneration = 1
	app.reconnectMutex.Unlock()

	disconnected := false
	current, connected := app.completeReconnectAttempt(context.Background(), 1, reconnectAttemptResult{
		connected:  true,
		disconnect: func() { disconnected = true },
	}, "monitor-only-check")
	if current || connected {
		t.Fatalf("completeReconnectAttempt() = (%v, %v), want (false, false) under monitor-only", current, connected)
	}
	if !disconnected {
		t.Fatal("expected connection created while entering monitor-only to be disconnected")
	}
}

func TestStalePluginReconnectReleasesOnlyItsSession(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	ctx := context.Background()
	connect := func(id string) uint64 {
		t.Helper()
		drv := &fakePluginDriver{meta: driver.DriverMetadata{ID: id, Transport: "hid"}}
		gen, err := app.ConnectPluginDriver(ctx, drv, driver.DiscoveredEndpoint{ID: id}, nil, id, 1, false, false)
		if err != nil {
			t.Fatalf("connect fake driver %s: %v", id, err)
		}
		t.Cleanup(func() { app.DisconnectPluginDriver(gen, "test-cleanup") })
		return gen
	}

	oldGen := connect("old")
	app.reconnectGeneration = 2
	oldResult := reconnectAttemptResult{connected: true, pluginGeneration: oldGen}
	if current, connected := app.completeReconnectAttempt(ctx, 1, oldResult, "stale"); current || connected || app.hasActivePluginDriver() {
		t.Fatalf("stale plugin session survived cleanup: current=%v, connected=%v", current, connected)
	}

	newGen := connect("new")
	app.completeReconnectAttempt(ctx, 1, oldResult, "stale")
	if active := app.activePluginSession(); active == nil || active.generation != newGen || !app.deviceRuntimeSnapshot().Connected {
		t.Fatalf("stale cleanup disturbed newer session generation %d: %+v", newGen, active)
	}
}

func TestReconnectReasonPriorityIncludesBlackSharkUSBTakeover(t *testing.T) {
	if got := reconnectReasonPriority("blackshark-usb-takeover"); got != reconnectReasonPriority("blackshark-usb-arrival") {
		t.Fatalf("blackshark-usb-takeover priority = %d, want %d", got, reconnectReasonPriority("blackshark-usb-arrival"))
	}
}
