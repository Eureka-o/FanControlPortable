package coreapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/config"
	"github.com/Eureka-o/FanControlPortable/internal/device"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/powernotify"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

type fakePluginDriver struct {
	meta driver.DriverMetadata

	mu                 sync.Mutex
	connected          bool
	disconnected       bool
	setCalls           []int
	setUnit            string
	keepaliveCalls     []int
	keepaliveUnits     []string
	keepaliveAt        []time.Time
	keepaliveError     error
	applySettingsError error
	powerEvents        []driver.PowerEventKind
	appliedSetting     map[string]any
	pollRPM            atomic.Int32
	pollCalls          atomic.Int32
}

type blockingTelemetryDriver struct {
	*fakePluginDriver
	pollStarted    chan struct{}
	pollCanceled   chan time.Time
	pollStartOnce  sync.Once
	pollCancelOnce sync.Once
}

func (f *blockingTelemetryDriver) PollTelemetry(ctx context.Context) (*driver.TelemetryFrame, error) {
	f.pollStartOnce.Do(func() { close(f.pollStarted) })
	<-ctx.Done()
	f.pollCancelOnce.Do(func() { f.pollCanceled <- time.Now() })
	return nil, ctx.Err()
}

func (f *fakePluginDriver) Meta() driver.DriverMetadata { return f.meta }

func (f *fakePluginDriver) Connect(_ context.Context, _ driver.DiscoveredEndpoint, _ map[string]any) (driver.ConnectResult, error) {
	f.mu.Lock()
	f.connected = true
	f.mu.Unlock()
	return driver.ConnectResult{
		DisplayName:             f.meta.DisplayName,
		FirmwareVersion:         "BL 0.4 / APP 0.8",
		ControlUnit:             f.meta.ControlUnit,
		TelemetryUnit:           f.meta.TelemetryUnit,
		HostControlsSpeed:       true,
		SupportsZeroTarget:      true,
		MinActiveTarget:         f.meta.MinActiveTarget,
		MaxTarget:               f.meta.MaxTarget,
		DeviceSettingsAvailable: true,
		InitialTelemetry: &driver.TelemetryFrame{
			CurrentRPM:       int(f.pollRPM.Load()),
			PhysicalRPMValid: true,
			FirmwareVersion:  "BL 0.4 / APP 0.8",
			HostControlled:   true,
			ObservedAt:       time.Now(),
		},
	}, nil
}

func (f *fakePluginDriver) Disconnect(_ context.Context) error {
	f.mu.Lock()
	f.disconnected = true
	f.mu.Unlock()
	return nil
}

func (f *fakePluginDriver) SetTargetSpeed(_ context.Context, value int, unit string) error {
	f.mu.Lock()
	f.setCalls = append(f.setCalls, value)
	f.setUnit = unit
	f.mu.Unlock()
	return nil
}

func (f *fakePluginDriver) SendKeepalive(_ context.Context, currentTarget int, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keepaliveCalls = append(f.keepaliveCalls, currentTarget)
	f.keepaliveUnits = append(f.keepaliveUnits, unit)
	f.keepaliveAt = append(f.keepaliveAt, time.Now())
	return f.keepaliveError
}

func (f *fakePluginDriver) PollTelemetry(_ context.Context) (*driver.TelemetryFrame, error) {
	f.pollCalls.Add(1)
	return &driver.TelemetryFrame{
		CurrentRPM:       int(f.pollRPM.Load()),
		PhysicalRPMValid: true,
		FirmwareVersion:  "BL 0.4 / APP 0.8",
		HostControlled:   true,
		ObservedAt:       time.Now(),
	}, nil
}

func (f *fakePluginDriver) ApplySettings(_ context.Context, settings map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appliedSetting = settings
	return f.applySettingsError
}

func (f *fakePluginDriver) OnPowerEvent(_ context.Context, ev driver.PowerEventKind) error {
	f.mu.Lock()
	f.powerEvents = append(f.powerEvents, ev)
	f.mu.Unlock()
	return nil
}

func (f *fakePluginDriver) HealthCheck(_ context.Context) error { return nil }

func newTestCoreAppForArbitration(t *testing.T) *CoreApp {
	t.Helper()
	dir := t.TempDir()
	cfgMgr := config.NewManager(dir, nil)
	devMgr := device.NewManager(nil)
	app := &CoreApp{
		ctx:               context.Background(),
		configManager:     cfgMgr,
		deviceManager:     devMgr,
		connectionFlights: newConnectionFlightRecorder(defaultConnectionFlightCapacity, nil),
		quitChan:          make(chan bool, 1),
	}
	app.ensureArbiters()
	return app
}

func TestConnectPluginDriverRuntimeReadyKeepaliveAndPowerSealing(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	drv := &fakePluginDriver{
		meta: driver.DriverMetadata{
			ID:                  "driver-hkc-f50pro",
			DisplayName:         "HKC F50 Pro",
			DeviceFamily:        "hkc-f50pro",
			Transport:           "hid",
			TransportPriority:   driver.TransportPriorityHID,
			Role:                driver.RolePrimaryCooler,
			ControlUnit:         driver.ControlUnitPercent1000,
			TelemetryUnit:       driver.TelemetryUnitRPM,
			HostControlsSpeed:   true,
			SupportsZeroTarget:  true,
			MinActiveTarget:     200,
			MaxTarget:           1000,
			KeepaliveInterval:   80 * time.Millisecond,
			TelemetryPoll:       60 * time.Millisecond,
			StallDetectDuration: 18 * time.Second,
		},
	}
	drv.pollRPM.Store(1850)

	ep := driver.DiscoveredEndpoint{
		ID:           `\\?\hid#vid_4348&pid_f500#7&13a38004&0&0000`,
		Address:      `\\?\hid#vid_4348&pid_f500#7&13a38004&0&0000`,
		DeviceFamily: "hkc-f50pro",
		Transport:    "hid",
		VID:          0x4348,
		PID:          0xF500,
		UsagePage:    0xFF00,
		Usage:        0x0001,
		Source:       driver.EndpointSourceExternalPlugin,
	}

	gen, err := app.ConnectPluginDriver(context.Background(), drv, ep, nil, "driver-hkc-f50pro", 1, false, false)
	if err != nil {
		t.Fatalf("ConnectPluginDriver failed: %v", err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")

	// Runtime snapshot must reach Ready + CanControl=true immediately (DeviceSettings.Available=true).
	snap := app.deviceRuntimeSnapshot()
	if !snap.Connected || snap.Runtime.State != deviceRuntimeStateReady || !snap.Runtime.CanControl {
		t.Fatalf("expected ready runtime snapshot, got %+v", snap.Runtime)
	}
	if snap.CurrentData == nil || snap.CurrentData.ControlUnit != driver.ControlUnitPercent1000 ||
		snap.CurrentData.TelemetryUnit != driver.TelemetryUnitRPM || !snap.CurrentData.PhysicalRPMValid || snap.CurrentData.PhysicalRPM != 1850 {
		t.Fatalf("unexpected dual-unit FanData: %+v", snap.CurrentData)
	}

	// Sending explicit 0 target (0%) must succeed and keepalive must carry 0 (valid target!).
	if !app.setTargetSpeedWithMode(0, types.FanSpeedUnitPercent, false) {
		t.Fatal("setTargetSpeedWithMode(0) failed")
	}

	deadline := time.Now().Add(800 * time.Millisecond)
	for time.Now().Before(deadline) {
		drv.mu.Lock()
		kaCount := len(drv.keepaliveCalls)
		drv.mu.Unlock()
		if kaCount > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	drv.mu.Lock()
	if len(drv.keepaliveCalls) == 0 || drv.keepaliveCalls[0] != 0 {
		drv.mu.Unlock()
		t.Fatalf("expected keepalive with target 0, got %v", drv.keepaliveCalls)
	}
	drv.mu.Unlock()

	// Apply settings with matching endpoint & instanceVersion succeeds; mismatched instanceVersion is ignored.
	applied, err := app.ApplyActivePluginDriverSettings("driver-hkc-f50pro", ep.ID, 99, map[string]any{"smartStartStop": false})
	if err != nil || applied {
		t.Fatalf("stale instanceVersion should not apply: applied=%v err=%v", applied, err)
	}
	applied, err = app.ApplyActivePluginDriverSettings("driver-hkc-f50pro", ep.ID, 1, map[string]any{"smartStartStop": true})
	if err != nil || !applied {
		t.Fatalf("valid settings should apply: applied=%v err=%v", applied, err)
	}

	// Simulate WM_ENDSESSION(shutdown) followed by Stop() PowerEventAppExit -> MUST send only ONE shutdown frame!
	app.onSystemEndSessionWithReason(powernotify.SessionEndReasonShutdown)
	app.sealAndDispatchPowerEvent(driver.PowerEventAppExit)

	drv.mu.Lock()
	events := append([]driver.PowerEventKind(nil), drv.powerEvents...)
	drv.mu.Unlock()
	if len(events) != 1 || events[0] != driver.PowerEventShutdown {
		t.Fatalf("expected single PowerEventShutdown without duplicate app_exit, got %v", events)
	}

	// RevokePluginDriver detaches only matching plugin and increments generation.
	if app.RevokePluginDriver("other-plugin", "test") {
		t.Fatal("RevokePluginDriver must not detach unrelated plugin")
	}
	if !app.RevokePluginDriver("driver-hkc-f50pro", "hot-reload") {
		t.Fatal("RevokePluginDriver failed to detach active plugin")
	}
	if app.arbiterOwnership().Generation() <= gen {
		t.Fatal("generation must advance after revoke")
	}
}

func TestPluginTelemetryTimeoutLeavesTimeForKeepalive(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	base := &fakePluginDriver{meta: driver.DriverMetadata{
		ID: "driver-poll-timeout", DisplayName: "Test", DeviceFamily: "test", Transport: "hid",
		TransportPriority: driver.TransportPriorityHID, Role: driver.RolePrimaryCooler,
		ControlUnit: driver.ControlUnitPercent1000, TelemetryUnit: driver.TelemetryUnitRPM,
		HostControlsSpeed: true, SupportsZeroTarget: true,
		KeepaliveInterval: 800 * time.Millisecond, TelemetryPoll: 80 * time.Millisecond,
	}}
	drv := &blockingTelemetryDriver{
		fakePluginDriver: base,
		pollStarted:      make(chan struct{}),
		pollCanceled:     make(chan time.Time, 1),
	}
	ep := driver.DiscoveredEndpoint{
		ID: "hid://poll-timeout", DeviceFamily: base.meta.DeviceFamily,
		Transport: base.meta.Transport, Source: driver.EndpointSourceExternalPlugin,
	}
	if _, err := app.ConnectPluginDriver(context.Background(), drv, ep, nil, base.meta.ID, 1, false, false); err != nil {
		t.Fatalf("ConnectPluginDriver failed: %v", err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")
	if !app.setTargetSpeedWithMode(0, types.FanSpeedUnitPercent, false) {
		t.Fatal("setTargetSpeedWithMode failed")
	}
	confirmed := app.arbiterWrite().ConfirmedTarget()
	if !confirmed.Valid || confirmed.NextKeepaliveAt.IsZero() {
		t.Fatalf("expected a confirmed keepalive deadline, got %+v", confirmed)
	}

	select {
	case <-drv.pollStarted:
	case <-time.After(time.Second):
		t.Fatal("telemetry poll did not start")
	}

	var canceledAt time.Time
	select {
	case canceledAt = <-drv.pollCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked telemetry poll was not canceled")
	}
	if !canceledAt.Before(confirmed.NextKeepaliveAt) {
		t.Fatalf("telemetry poll held the arbiter past keepalive deadline: canceled=%s deadline=%s", canceledAt, confirmed.NextKeepaliveAt)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		base.mu.Lock()
		calls := append([]time.Time(nil), base.keepaliveAt...)
		base.mu.Unlock()
		if len(calls) > 0 {
			if calls[0].After(confirmed.NextKeepaliveAt.Add(100 * time.Millisecond)) {
				t.Fatalf("keepalive ran too late: at=%s deadline=%s", calls[0], confirmed.NextKeepaliveAt)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("keepalive was not dispatched after the telemetry timeout")
}

func TestConnectPluginDriverKeepsOwnershipOnLegacyLeaseRejection(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/data" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"speed": 50, "targetSpeed": 50, "wifiTargetSpeed": 50,
				"wifiControl": true, "controlMode": "wifi",
			})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/speed" {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "controlMode": "wifi"})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	cfg := types.GetDefaultConfig(false)
	cfg.FanControlDeviceIp = server.URL
	cfg.WiFiCompatibilityEnabled = true
	cfg.DeviceTransport = types.DeviceTransportWiFi
	cfg.DeviceProfiles = []types.DeviceProfile{types.DefaultWiFiPercentProfile(server.URL)}
	app.configManager.Set(cfg)
	app.deviceManager.ConfigureProfile(types.DefaultWiFiPercentProfile(server.URL), server.URL)
	if connected, _ := app.deviceManager.Connect(); !connected {
		t.Fatal("connect legacy Wi-Fi device")
	}
	app.ensureArbiters()
	legacyGeneration := app.activeConnectionGeneration()
	app.arbiterWrite().SetGeneration(legacyGeneration)
	lease, err := app.arbiterWrite().AcquireLease(legacyGeneration, "blackshark-image", driver.WireExclusiveLeaseScope(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	drv := &fakePluginDriver{meta: driver.DriverMetadata{
		ID: "test.driver", DisplayName: "Test", DeviceFamily: "test", Transport: "hid",
		TransportPriority: driver.TransportPriorityHID, Role: driver.RolePrimaryCooler,
		ControlUnit: driver.ControlUnitRPM, TelemetryUnit: driver.TelemetryUnitRPM,
	}}
	endpoint := driver.DiscoveredEndpoint{ID: "hid://test", DriverID: drv.meta.ID, DeviceFamily: drv.meta.DeviceFamily,
		Transport: "hid", Source: driver.EndpointSourceExternalPlugin}
	if _, err := app.ConnectPluginDriver(context.Background(), drv, endpoint, nil, drv.meta.ID, 1, false, true); err == nil {
		t.Fatal("expected plugin takeover to be rejected while the legacy wire is leased")
	}
	if active := app.arbiterOwnership().Active(); active != nil {
		t.Fatalf("plugin takeover left ghost ownership session: %+v", active)
	}
	if !app.deviceManager.IsConnected() {
		t.Fatal("legacy connection should remain active")
	}
	if !app.deviceManager.SetPercentSpeed(60) {
		t.Fatal("legacy target write should still succeed after rejected plugin takeover")
	}
}

func TestSaveDeviceDriverSettingsReportsSavedWhenLiveApplyFails(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	settingsErr := errors.New("device rejected settings")
	drv := &fakePluginDriver{
		meta: driver.DriverMetadata{
			ID:            "driver-test",
			DeviceFamily:  "test",
			Transport:     "hid",
			Role:          driver.RolePrimaryCooler,
			ControlUnit:   driver.ControlUnitPercent,
			TelemetryUnit: driver.TelemetryUnitNone,
		},
		applySettingsError: settingsErr,
	}
	endpoint := driver.DiscoveredEndpoint{ID: "hid://device", DriverID: "driver-test", DeviceFamily: "test", Transport: "hid"}
	if _, err := app.ConnectPluginDriver(context.Background(), drv, endpoint, nil, "driver-test", 1, false, false); err != nil {
		t.Fatal(err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")

	applied, err := app.SaveDeviceDriverSettings("driver-test", endpoint.ID, 1, map[string]any{"mode": "quiet"})
	if err != nil || applied {
		t.Fatalf("SaveDeviceDriverSettings = (%v, %v), want saved defaults without live apply error", applied, err)
	}
	loaded, err := driver.LoadDriverSettings(app.pluginConfigDir(app.configManager.Get()), "driver-test", []driver.SettingField{{Key: "mode", Type: "string", Default: "balanced"}})
	if err != nil || loaded["mode"] != "quiet" {
		t.Fatalf("persisted settings = %#v, err=%v; want saved value after live apply failure", loaded, err)
	}
}

func TestConnectPluginDriverBlockedByMonitorOnly(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	app.monitorOnly.Store(true)
	drv := &fakePluginDriver{meta: driver.DriverMetadata{ID: "driver-hkc-f50pro", Transport: "hid"}}
	if _, err := app.ConnectPluginDriver(context.Background(), drv, driver.DiscoveredEndpoint{ID: "hid://1"}, nil, "driver-hkc-f50pro", 1, false, false); err == nil {
		t.Fatal("expected ConnectPluginDriver to fail in monitor-only mode")
	}
}

func TestPluginAutomaticTargetAndFailedKeepaliveUseConfirmedWireUnit(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	interval := 150 * time.Millisecond
	d := &fakePluginDriver{
		meta: driver.DriverMetadata{
			ID:                "driver-test-percent",
			Transport:         "hid",
			ControlUnit:       driver.ControlUnitPercent1000,
			TelemetryUnit:     driver.TelemetryUnitNone,
			KeepaliveInterval: interval,
		},
		keepaliveError: errors.New("HID write failed"),
	}
	if _, err := app.ConnectPluginDriver(context.Background(), d, driver.DiscoveredEndpoint{ID: "test-hid"}, nil, d.meta.ID, 1, false, false); err != nil {
		t.Fatal(err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")

	arbiter := app.arbiterWrite()
	task := pluginTargetWriteTask(app.activePluginSession(), 804, types.FanSpeedUnitPercent)
	task.Priority = driver.PrioritySmartControl
	task.ControlEpoch = arbiter.ControlEpoch()
	done := make(chan driver.WriteResult, 1)
	task.OnDone = func(res driver.WriteResult) { done <- res }
	arbiter.Submit(task)
	select {
	case res := <-done:
		if res.Outcome != driver.OutcomeWritten {
			t.Fatalf("automatic target failed: %+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("automatic write was not dispatched")
	}
	confirmed := arbiter.ConfirmedTarget()
	if !confirmed.Valid || confirmed.Value != 804 || confirmed.Unit != driver.ControlUnitPercent1000 {
		t.Fatalf("unexpected confirmed target: %+v", confirmed)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		if len(d.keepaliveAt) >= 2 {
			value, unit, gap := d.keepaliveCalls[1], d.keepaliveUnits[1], d.keepaliveAt[1].Sub(d.keepaliveAt[0])
			setValue, setUnit := d.setCalls[0], d.setUnit
			d.mu.Unlock()
			if value != setValue || unit != setUnit {
				t.Fatalf("keepalive (%d %s) differs from initial write (%d %s)", value, unit, setValue, setUnit)
			}
			if gap < interval {
				t.Fatalf("keepalive retried after %s, before interval %s", gap, interval)
			}
			after := arbiter.ConfirmedTarget()
			if after.ConfirmedAt != confirmed.ConfirmedAt {
				t.Fatal("failed keepalive changed the last successful write timestamp")
			}
			return
		}
		d.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("keepalive did not retry")
}

func TestPluginKeepaliveWaitsForConfirmedTargetAndReschedulesLatestTarget(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	interval := 240 * time.Millisecond
	d := &fakePluginDriver{meta: driver.DriverMetadata{
		ID: "driver-test-no-telemetry", DisplayName: "Test", DeviceFamily: "test", Transport: "hid",
		TransportPriority: driver.TransportPriorityHID, Role: driver.RolePrimaryCooler,
		ControlUnit: driver.ControlUnitPercent, TelemetryUnit: driver.TelemetryUnitNone,
		KeepaliveInterval: interval, TelemetryPoll: 10 * time.Millisecond,
	}}
	endpoint := driver.DiscoveredEndpoint{ID: "hid://no-telemetry", DeviceFamily: "test", Transport: "hid"}
	if _, err := app.ConnectPluginDriver(context.Background(), d, endpoint, nil, d.meta.ID, 1, false, false); err != nil {
		t.Fatal(err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")

	// A driver declaring no telemetry must not start the poll loop.
	time.Sleep(60 * time.Millisecond)
	if calls := d.pollCalls.Load(); calls != 0 {
		t.Fatalf("PollTelemetry called %d times for telemetryUnit=none", calls)
	}
	if confirmed := app.arbiterWrite().ConfirmedTarget(); confirmed.Valid {
		t.Fatalf("connection without a target must not confirm one: %+v", confirmed)
	}

	if !app.setTargetSpeedWithMode(types.PercentToTicks(20), types.FanSpeedUnitPercent, false) {
		t.Fatal("initial target write failed")
	}
	time.Sleep(50 * time.Millisecond)
	if !app.setTargetSpeedWithMode(types.PercentToTicks(65), types.FanSpeedUnitPercent, false) {
		t.Fatal("updated target write failed")
	}
	confirmed := app.arbiterWrite().ConfirmedTarget()
	if !confirmed.Valid || confirmed.Value != 65 {
		t.Fatalf("latest target was not confirmed: %+v", confirmed)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		if len(d.keepaliveCalls) > 0 {
			at, target := d.keepaliveAt[0], d.keepaliveCalls[0]
			d.mu.Unlock()
			if target != 65 {
				t.Fatalf("keepalive used stale target %d, want 65", target)
			}
			if at.Before(confirmed.NextKeepaliveAt.Add(-20 * time.Millisecond)) {
				t.Fatalf("keepalive used stale deadline: at=%s latestDeadline=%s", at, confirmed.NextKeepaliveAt)
			}
			return
		}
		d.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("keepalive was not sent for the confirmed target")
}

func TestPluginLeaseBlocksKeepaliveWithoutStarvingTelemetry(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	interval := 80 * time.Millisecond
	d := &fakePluginDriver{meta: driver.DriverMetadata{
		ID: "driver-lease-scope", DisplayName: "Test", DeviceFamily: "test", Transport: "hid",
		TransportPriority: driver.TransportPriorityHID, Role: driver.RolePrimaryCooler,
		ControlUnit: driver.ControlUnitPercent1000, TelemetryUnit: driver.TelemetryUnitRPM,
		SupportsZeroTarget: true, KeepaliveInterval: interval, TelemetryPoll: 20 * time.Millisecond,
	}}
	endpoint := driver.DiscoveredEndpoint{ID: "hid://lease-scope", DeviceFamily: "test", Transport: "hid"}
	if _, err := app.ConnectPluginDriver(context.Background(), d, endpoint, nil, d.meta.ID, 1, false, false); err != nil {
		t.Fatal(err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")
	if !app.setTargetSpeedWithMode(500, types.FanSpeedUnitPercent, false) {
		t.Fatal("target write failed")
	}

	lease, err := app.arbiterWrite().AcquireLease(1, "test-telemetry-only", driver.LeaseScope{
		AllowTelemetry: true, AllowKeepalive: false,
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	time.Sleep(250 * time.Millisecond)
	d.mu.Lock()
	keepalivesDuringLease := len(d.keepaliveCalls)
	d.mu.Unlock()
	if keepalivesDuringLease != 0 {
		t.Fatalf("keepalive retried while lease blocked it: %d calls", keepalivesDuringLease)
	}
	if calls := d.pollCalls.Load(); calls < 3 {
		t.Fatalf("telemetry was starved by an expired keepalive deadline: %d polls", calls)
	}

	lease.Release()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		calls := len(d.keepaliveCalls)
		d.mu.Unlock()
		if calls > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("keepalive did not resume after lease release")
}
