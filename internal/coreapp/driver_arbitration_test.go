package coreapp

import (
	"context"
	"errors"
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

	mu             sync.Mutex
	connected      bool
	disconnected   bool
	setCalls       []int
	setUnit        string
	keepaliveCalls []int
	keepaliveUnits []string
	keepaliveAt    []time.Time
	keepaliveError error
	powerEvents    []driver.PowerEventKind
	appliedSetting map[string]any
	pollRPM        atomic.Int32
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
	f.appliedSetting = settings
	f.mu.Unlock()
	return nil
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
