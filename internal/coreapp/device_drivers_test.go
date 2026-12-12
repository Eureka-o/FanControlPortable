package coreapp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/config"
	"github.com/Eureka-o/FanControlPortable/internal/device"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/hidwin"
	"github.com/Eureka-o/FanControlPortable/internal/plugins"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

type fakeCoreHIDDevice struct {
	mu          sync.Mutex
	info        hidwin.DeviceInfo
	writes      [][]byte
	outputErr   error
	inputReport []byte
	closed      bool
}

func (f *fakeCoreHIDDevice) Info() hidwin.DeviceInfo { return f.info }
func (f *fakeCoreHIDDevice) WriteInterrupt(_ []byte, _ time.Time) (hidwin.WriteOutcome, error) {
	// Simulate Windows accepting an interrupt write without changing the HKC target.
	return hidwin.WriteSucceeded, nil
}
func (f *fakeCoreHIDDevice) SetOutputReport(report []byte, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outputErr != nil {
		return f.outputErr
	}
	f.writes = append(f.writes, append([]byte(nil), report...))
	return nil
}
func (f *fakeCoreHIDDevice) WriteWithFallback(report []byte, deadline time.Time) error {
	_, err := f.WriteInterrupt(report, deadline)
	return err
}
func (f *fakeCoreHIDDevice) ReadInterrupt(_ time.Time) ([]byte, error) {
	return nil, context.DeadlineExceeded
}
func (f *fakeCoreHIDDevice) GetInputReport(_ byte, length int, _ time.Time) ([]byte, error) {
	out := make([]byte, length)
	copy(out, f.inputReport)
	return out, nil
}
func (f *fakeCoreHIDDevice) GetFeatureReport(_ byte, _ int, _ time.Time) ([]byte, error) {
	return nil, context.DeadlineExceeded
}
func (f *fakeCoreHIDDevice) SetFeatureReport(_ []byte, _ time.Time) error {
	return context.DeadlineExceeded
}
func (f *fakeCoreHIDDevice) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}
func (f *fakeCoreHIDDevice) lastWrite() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		return nil
	}
	return append([]byte(nil), f.writes[len(f.writes)-1]...)
}

type fakeCoreHIDProvider struct {
	devices []hidwin.DeviceInfo
	devByID map[string]*fakeCoreHIDDevice
}

func (p *fakeCoreHIDProvider) Enumerate(filter hidwin.Filter) ([]hidwin.DeviceInfo, error) {
	out := make([]hidwin.DeviceInfo, 0, len(p.devices))
	for _, d := range p.devices {
		if d.MatchesFilter(filter) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *fakeCoreHIDProvider) OpenPath(path string) (hidwin.Device, error) {
	if dev, ok := p.devByID[hidwin.NormalizePath(path)]; ok {
		dev.mu.Lock()
		dev.closed = false
		dev.mu.Unlock()
		return dev, nil
	}
	return nil, hidwin.ErrDeviceClosed
}

func installTestHKCLuaDriver(t *testing.T, driversDir string) {
	t.Helper()
	// Set this to the plugin source directory to run the same assertions against a package under development.
	srcDir := os.Getenv("FANCONTROL_TEST_HKC_DRIVER_DIR")
	if srcDir == "" {
		srcDir = filepath.Join("testdata", "driver-hkc-f50pro")
	}
	manifestBytes, err := os.ReadFile(filepath.Join(srcDir, "plugin.json"))
	if err != nil {
		t.Fatalf("read HKC plugin.json: %v", err)
	}
	luaBytes, err := os.ReadFile(filepath.Join(srcDir, "driver.lua"))
	if err != nil {
		t.Fatalf("read HKC driver.lua: %v", err)
	}
	dstDir := filepath.Join(driversDir, "driver-hkc-f50pro")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatalf("mkdir dstDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "plugin.json"), manifestBytes, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "driver.lua"), luaBytes, 0o644); err != nil {
		t.Fatalf("write driver.lua: %v", err)
	}
}

func TestExternalHKCLuaDriverLifecycleLearningIsolationAndProtocol(t *testing.T) {
	installDir := t.TempDir()
	driversDir := config.DeviceDriversDir(installDir)
	cfgMgr := config.NewManager(installDir, nil)
	_ = cfgMgr.Load(false)

	// Seed FlyDigi RPM curve and RPM learned offsets so we can verify strict isolation
	// when HKC F50 Pro (% control + RPM telemetry) connects.
	seedCfg := cfgMgr.Get()
	seedCfg.DeviceTransport = types.DeviceTransportHID
	seedCfg.FanCurve = []types.FanCurvePoint{
		{Temperature: 40, RPM: 1200},
		{Temperature: 60, RPM: 2200},
		{Temperature: 80, RPM: 3400},
	}
	seedCfg.SmartControl.LearnedOffsets = []int{150, 200, 100}
	seedCfg.SmartControl.LearnedOffsetsHeat = []int{80, 90, 60}
	seedCfg.SmartControl.LearnedOffsetsCool = []int{-40, -50, -30}
	_ = cfgMgr.Update(seedCfg)

	drvMgr := plugins.NewManager(nil)
	drvMgr.SetOnlyDeviceDrivers(true)
	drvMgr.SetPluginsDir(driversDir, "3.1.0")
	drvMgr.SetConfigDir(installDir)

	hkcPath := `\\?\hid#vid_4348&pid_f500#1`
	hkcDev := &fakeCoreHIDDevice{
		info: hidwin.DeviceInfo{
			Path:                hkcPath,
			NormalizedID:        hidwin.NormalizePath(hkcPath),
			VID:                 0x4348,
			PID:                 0xF500,
			UsagePage:           0xFF00,
			Usage:               0x0001,
			InputReportByteLen:  64,
			OutputReportByteLen: 64,
		},
		inputReport: []byte{0x02, 0xD0, 0x07, 0x02, 0x01, 0x04, 0x03}, // 2000 RPM, BL 1.2 / APP 3.4
	}
	provider := &fakeCoreHIDProvider{
		devices: []hidwin.DeviceInfo{hkcDev.info},
		devByID: map[string]*fakeCoreHIDDevice{
			hkcDev.info.NormalizedID: hkcDev,
		},
	}

	app := &CoreApp{
		configManager:     cfgMgr,
		driverManager:     drvMgr,
		deviceManager:     device.NewManager(nil),
		customHIDProvider: provider,
	}

	// 1. Before installing external HKC Lua driver:
	//    - No built-in undeletable HKC driver exists.
	//    - Offline hardware fingerprint immediately recommends driver-hkc-f50pro.
	if drivers := app.GetDeviceDrivers(); len(drivers) != 0 {
		t.Fatalf("expected 0 built-in device drivers before install, got %d", len(drivers))
	}
	recs := app.GetHardwareRecommendations()
	if len(recs) != 1 || recs[0].PluginID != "driver-hkc-f50pro" || recs[0].Source != "builtin-index" {
		t.Fatalf("expected offline HKC recommendation before install, got %+v", recs)
	}

	// 2. Install HKC Lua driver into <installDir>/device-drivers/ and refresh.
	installTestHKCLuaDriver(t, driversDir)
	drvMgr.RefreshExternal()

	drivers := app.GetDeviceDrivers()
	if len(drivers) != 1 || drivers[0].ID != "driver-hkc-f50pro" {
		t.Fatalf("expected installed external HKC driver, got %+v", drivers)
	}
	if drivers[0].Source != "external-driver" || drivers[0].Runtime != plugins.RuntimeLuaDriver || !drivers[0].CanUninstall {
		t.Fatalf("unexpected external Lua driver metadata: %+v", drivers[0])
	}
	if recsAfter := app.GetHardwareRecommendations(); len(recsAfter) != 0 {
		t.Fatalf("installed HKC driver must not appear in unmatched recommendations: %+v", recsAfter)
	}

	// 3. Connect the explicitly selected external Lua driver.
	app.monitoringDone = make(chan struct{})
	app.reloadingDeviceDrivers = map[string]bool{"driver-hkc-f50pro": true}
	if endpoints, _ := app.DiscoverDeviceDriverEndpoints(); len(endpoints) != 0 {
		t.Fatalf("reloading driver exposed reconnect candidates: %+v", endpoints)
	}
	delete(app.reloadingDeviceDrivers, "driver-hkc-f50pro")
	connected, err := app.ConnectDeviceDriver(context.Background(), "driver-hkc-f50pro")
	if !connected || err != nil {
		t.Fatalf("expected HKC Lua driver connection, got ok=%v err=%v", connected, err)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")
	if owner := app.arbiterOwnership().Active(); owner == nil || !owner.UserPinned ||
		owner.Endpoint.Source != driver.EndpointSourceExternalPlugin {
		t.Fatalf("expected pinned external Lua driver ownership, got %+v", owner)
	}

	// Verify active driver view + split-domain telemetry.
	active := app.ActiveDeviceDriverContext()
	if !active.Active || active.DriverID != "driver-hkc-f50pro" || active.FirmwareVersion != "BL 1.2 / APP 3.4" || !active.SupportsZeroTarget || active.MinActiveTarget != 200 {
		t.Fatalf("unexpected active driver view: %+v", active)
	}
	st := app.activePluginSession()
	if st == nil || st.lastFanData == nil || !st.lastFanData.PhysicalRPMValid || st.lastFanData.PhysicalRPM != 2000 {
		t.Fatalf("expected initial 2000 RPM physical telemetry, got %+v", st)
	}
	if err := st.driver.OnPowerEvent(context.Background(), driver.PowerEventResume); err != nil {
		t.Fatalf("resume without a confirmed target failed: %v", err)
	}
	if frame := hkcDev.lastWrite(); len(frame) != 0 {
		t.Fatalf("resume without a confirmed target must not write a frame, got %x", frame)
	}

	// Verify learning & curve isolation: HKC must get percent curve (<=100) and zeroed isolated learning offsets.
	afterCfg := cfgMgr.Get()
	for _, pt := range afterCfg.FanCurve {
		if pt.RPM > 100 {
			t.Fatalf("HKC percent curve leaked RPM point: %+v", afterCfg.FanCurve)
		}
	}
	for i, off := range afterCfg.SmartControl.LearnedOffsets {
		if off != 0 {
			t.Fatalf("HKC isolated learning offset[%d] leaked non-zero value %d", i, off)
		}
	}
	for i, off := range afterCfg.SmartControl.LearnedOffsetsHeat {
		if off != 0 {
			t.Fatalf("HKC transient heat offset[%d] leaked non-zero value %d", i, off)
		}
	}

	// 4. Verify wire protocol for 0% stop, sub-startup 10% -> 20% clamp, and 45.5% (455 ticks).
	if !app.setTargetSpeedWithMode(0, types.FanSpeedUnitPercent, false) {
		t.Fatal("expected 0% stop write to succeed")
	}
	f0 := hkcDev.lastWrite()
	if len(f0) != 64 || f0[0] != 0x01 || f0[1] != 0x00 || f0[2] != 0x00 || f0[3] != 0x5A || f0[4] != 0x01 || f0[7] != 0xA5 {
		t.Fatalf("unexpected 0%% stop frame: %x", f0)
	}
	if f0[6] != 0x5B || f0[9] != 0x5B {
		t.Fatalf("0%% stop checksums = (%02x,%02x), want (5b,5b)", f0[6], f0[9])
	}

	if !app.setTargetSpeedWithMode(100, types.FanSpeedUnitPercent, false) {
		t.Fatal("expected 10% write to succeed with 20% startup floor clamp")
	}
	f10 := hkcDev.lastWrite()
	if gotPWM := int(f10[1]) | (int(f10[2]) << 8); gotPWM != 200 {
		t.Fatalf("expected 100 ticks clamped to 200 (20.0%%), got %d", gotPWM)
	}

	if !app.setTargetSpeedWithMode(455, types.FanSpeedUnitPercent, false) {
		t.Fatal("expected 45.5% (455 ticks) write to succeed")
	}
	f455 := hkcDev.lastWrite()
	if gotPWM := int(f455[1]) | (int(f455[2]) << 8); gotPWM != 455 {
		t.Fatalf("expected exact 455 ticks (45.5%%), got %d", gotPWM)
	}
	var wantSum1, wantSum2 byte
	for i := 1; i <= 5; i++ {
		wantSum1 += f455[i]
	}
	for i := 1; i <= 8; i++ {
		wantSum2 += f455[i]
	}
	if f455[6] != wantSum1 || f455[9] != wantSum2 {
		t.Fatalf("checksum mismatch: got (%02x,%02x) want (%02x,%02x)", f455[6], f455[9], wantSum1, wantSum2)
	}
	if !app.setTargetSpeedWithMode(740, types.FanSpeedUnitPercent, false) {
		t.Fatal("expected 74.0%% known checksum vector write to succeed")
	}
	wantKnownFrame := [64]byte{0x01, 0xE4, 0x02, 0x5A, 0x01, 0x00, 0x41, 0xA5, 0x00, 0x27}
	if got := hkcDev.lastWrite(); !bytes.Equal(got, wantKnownFrame[:]) {
		t.Fatalf("74.0%% known control frame = %x, want %x", got, wantKnownFrame)
	}
	if !app.setTargetSpeedWithMode(455, types.FanSpeedUnitPercent, false) {
		t.Fatal("expected 45.5%% target restore to succeed")
	}
	if err := st.driver.OnPowerEvent(context.Background(), driver.PowerEventResume); err != nil {
		t.Fatalf("resume with a confirmed target failed: %v", err)
	}
	wantResume := [64]byte{0x01, 0xC7, 0x01, 0x5A, 0x01, 0x03, 0x26, 0xA5, 0x00, 0xF1}
	if got := hkcDev.lastWrite(); !bytes.Equal(got, wantResume[:]) {
		t.Fatalf("resume frame = %x, want %x", got, wantResume)
	}

	if err := st.driver.SendKeepalive(context.Background(), 950, driver.ControlUnitPercent1000); err != nil {
		t.Fatalf("SendKeepalive failed: %v", err)
	}
	wantKeepalive := [64]byte{0x01, 0xB6, 0x03, 0x5A, 0x01, 0x00, 0x14, 0xA5, 0x00, 0xCD}
	if got := hkcDev.lastWrite(); !bytes.Equal(got, wantKeepalive[:]) {
		t.Fatalf("95%% keepalive frame = %x, want %x", got, wantKeepalive)
	}

	// 5. Verify settings persistence + independent shutdown bit1=1 when smartStartStop=false.
	applied, err := app.SaveDeviceDriverSettings("driver-hkc-f50pro", active.Endpoint, active.InstanceVersion, map[string]any{
		"smartStartStop": false,
		"delayOffSec":    "30",
	})
	if err != nil || !applied {
		t.Fatalf("SaveDeviceDriverSettings failed: applied=%v err=%v", applied, err)
	}
	if err := st.driver.OnPowerEvent(context.Background(), driver.PowerEventShutdown); err != nil {
		t.Fatalf("OnPowerEvent shutdown failed: %v", err)
	}
	fShut := hkcDev.lastWrite()
	if fShut[4] != 0x02 || fShut[5] != 0x01 || fShut[8] != 0x01 {
		t.Fatalf("expected independent shutdown delay frame (flags=0x02, event=1, gear=1), got flags=%02x event=%02x gear=%02x", fShut[4], fShut[5], fShut[8])
	}

	hkcDev.mu.Lock()
	hkcDev.outputErr = errors.New("test output transfer failed")
	hkcDev.mu.Unlock()
	if err := st.driver.SetTargetSpeed(context.Background(), 800, driver.ControlUnitPercent1000); err == nil || !strings.Contains(err.Error(), "test output transfer failed") {
		t.Fatalf("expected the output transfer error, got %v", err)
	}
	hkcDev.mu.Lock()
	hkcDev.outputErr = nil
	hkcDev.mu.Unlock()
	if err := st.driver.ApplySettings(context.Background(), map[string]any{
		"smartStartStop": false,
		"delayOffSec":    "30",
	}); err != nil {
		t.Fatalf("ApplySettings after a failed target write: %v", err)
	}
	if frame := hkcDev.lastWrite(); len(frame) != 64 || int(frame[1])|int(frame[2])<<8 != 950 {
		t.Fatalf("settings must resend the last accepted target of 950 ticks, got %x", frame)
	}

	// 6. Verify disabling driver revokes session & closes HID handle cleanly.
	updated, err := app.SetDeviceDriverEnabled("driver-hkc-f50pro", false)
	if err != nil {
		t.Fatalf("disable driver failed: %v", err)
	}
	if len(updated) != 1 || updated[0].Enabled || updated[0].Connected {
		t.Fatalf("expected disabled & disconnected HKC driver, got %+v", updated)
	}
	if !hkcDev.closed {
		t.Fatal("expected HID handle closed on driver disable")
	}

	if _, err := app.setDeviceDriverEnabledWithOptions("driver-hkc-f50pro", true, false); err != nil {
		t.Fatalf("re-enable driver for reconnect: %v", err)
	}
	result := app.reconnectDevice(context.Background())
	if !result.connected || result.pluginGeneration == 0 || app.deviceManager.IsConnected() {
		t.Fatalf("reconnect should produce a plugin session, got %+v", result)
	}
	app.reconnectMutex.Lock()
	reconnectGeneration := app.reconnectGeneration
	app.reconnectMutex.Unlock()
	if current, connected := app.completeReconnectAttempt(context.Background(), reconnectGeneration, result, "driver-reconnect"); !current || !connected {
		t.Fatalf("plugin reconnect completion = (%v, %v), want (true, true)", current, connected)
	}
	reconnected := app.activePluginSession()
	if reconnected == nil || reconnected.generation != result.pluginGeneration || reconnected.settings == nil {
		t.Fatalf("plugin reconnect did not retain runtime settings: %+v", reconnected)
	}
	if connected, err := app.ConnectDeviceDriver(context.Background(), "driver-hkc-f50pro"); !connected || err != nil {
		t.Fatalf("select connected driver = (%v, %v), want (true, nil)", connected, err)
	}
	if owner := app.arbiterOwnership().Active(); owner == nil || owner.Generation != result.pluginGeneration || !owner.UserPinned {
		t.Fatalf("expected explicit selection to pin the open session, got %+v", owner)
	}
}

func TestReconnectRetriesLastExternalDriverEndpoint(t *testing.T) {
	installDir := t.TempDir()
	cfgMgr := config.NewManager(installDir, nil)
	cfgMgr.Load(false)
	cfg := cfgMgr.Get()
	cfg.DeviceDrivers = map[string]bool{"driver-hkc-f50pro": true}
	if err := cfgMgr.Update(cfg); err != nil {
		t.Fatal(err)
	}
	driversDir := config.DeviceDriversDir(installDir)
	installTestHKCLuaDriver(t, driversDir)
	drvMgr := plugins.NewManager(nil)
	drvMgr.SetOnlyDeviceDrivers(true)
	drvMgr.SetPluginsDir(driversDir, "3.1.0")
	drvMgr.RefreshExternal()

	makeDevice := func(path string, serial byte) *fakeCoreHIDDevice {
		return &fakeCoreHIDDevice{
			info: hidwin.DeviceInfo{
				Path: path, NormalizedID: hidwin.NormalizePath(path),
				VID: 0x4348, PID: 0xF500, UsagePage: 0xFF00, Usage: 1,
				InputReportByteLen: 64, OutputReportByteLen: 64,
			},
			inputReport: []byte{0x02, 0xD0, 0x07, 0x02, 0x01, 0x04, serial},
		}
	}
	first := makeDevice(`\\?\hid#vid_4348&pid_f500#a`, 1)
	second := makeDevice(`\\?\hid#vid_4348&pid_f500#b`, 2)
	provider := &fakeCoreHIDProvider{
		devices: []hidwin.DeviceInfo{first.info, second.info},
		devByID: map[string]*fakeCoreHIDDevice{
			first.info.NormalizedID:  first,
			second.info.NormalizedID: second,
		},
	}
	app := &CoreApp{
		configManager:     cfgMgr,
		driverManager:     drvMgr,
		deviceManager:     device.NewManager(nil),
		customHIDProvider: provider,
		monitoringDone:    make(chan struct{}),
	}

	if ok, err := app.ConnectDeviceDriver(context.Background(), "driver-hkc-f50pro"); err != nil || !ok {
		t.Fatalf("initial driver connection failed: connected=%v err=%v", ok, err)
	}
	previous := app.activePluginSession()
	if previous == nil {
		t.Fatal("driver session was not established")
	}
	previousEndpoint := previous.endpoint.ID
	if !app.DisconnectPluginDriver(previous.generation, "test-reconnect") {
		t.Fatal("failed to disconnect driver before reconnect")
	}

	result, handled := app.reconnectLastSuccessfulPluginDriver(context.Background(), cfgMgr.Get())
	if !handled || !result.connected || result.pluginGeneration == 0 {
		t.Fatalf("recent driver reconnect = %+v, handled=%v", result, handled)
	}
	defer app.DisconnectPluginDriver(0, "test-cleanup")
	active := app.activePluginSession()
	if active == nil {
		t.Fatal("reconnect did not establish an active driver session")
	}
	if active.endpoint.ID != previousEndpoint {
		t.Fatalf("reconnect selected endpoint %q, want prior endpoint %q", active.endpoint.ID, previousEndpoint)
	}
}

func TestPreferredDeviceDriverEndpointUsesRecentDeviceThenStableOrder(t *testing.T) {
	app := &CoreApp{}
	endpoints := []driver.DiscoveredEndpoint{
		{ID: `hid://device-b`, DriverID: "driver-demo"},
		{ID: `hid://device-a`, DriverID: "driver-demo"},
	}
	if got := app.preferredDeviceDriverEndpoint("driver-demo", endpoints); got.ID != "hid://device-a" {
		t.Fatalf("without a previous endpoint selected %q, want stable first endpoint", got.ID)
	}
	app.lastSuccessfulConnection = &successfulDeviceConnection{
		pluginID:         "driver-demo",
		pluginEndpointID: driver.NormalizeEndpointID("hid://device-b"),
	}
	if got := app.preferredDeviceDriverEndpoint("driver-demo", endpoints); got.ID != "hid://device-b" {
		t.Fatalf("recent endpoint selected %q, want hid://device-b", got.ID)
	}
}

func TestShouldSendTargetSpeedWithZeroAndSplitDomainTelemetry(t *testing.T) {
	hkcFanData := &types.FanData{
		Transport:          "hid",
		SpeedUnit:          types.FanSpeedUnitPercent,
		ControlUnit:        driver.ControlUnitPercent1000,
		TelemetryUnit:      driver.TelemetryUnitRPM,
		CurrentRPM:         2000,
		PhysicalRPM:        2000,
		PhysicalRPMValid:   true,
		TargetPercentTicks: 500,
		TargetRPM:          50,
		SupportsZeroTarget: true,
	}

	// Transition from 50% -> 0% stop must send!
	if !shouldSendTargetSpeedWithZero(0, 500, 20, hkcFanData, types.FanSpeedUnitPercent, true) {
		t.Fatal("expected 0% stop transition to be sent when supportsZeroTarget=true")
	}
	// Once already stopped (prev=0, targetTicks=0, rpm=0), must not spam!
	stoppedData := *hkcFanData
	stoppedData.PhysicalRPM = 0
	stoppedData.CurrentRPM = 0
	stoppedData.TargetPercentTicks = 0
	stoppedData.TargetRPM = 0
	if shouldSendTargetSpeedWithZero(0, 0, 20, &stoppedData, types.FanSpeedUnitPercent, true) {
		t.Fatal("expected already-stopped 0% target not to spam writes")
	}
	// Cross-unit telemetry must never interpret 2000 physical RPM as a percent control target.
	noTargetYet := *hkcFanData
	noTargetYet.TargetPercentTicks = 0
	noTargetYet.TargetRPM = 0
	if got := fanDataTargetForControlUnit(&noTargetYet, types.FanSpeedUnitPercent); got != -1 {
		t.Fatalf("expected -1 when split-domain device has no target yet (must not use 2000 RPM as %%), got %d", got)
	}
}

func TestHardwareFingerprintMatchBLE(t *testing.T) {
	idx := driver.NewHardwareFingerprintIndex([]driver.HardwareFingerprintEntry{
		{
			PluginID:     "driver-ble-demo",
			Name:         "Demo BLE Cooler",
			DeviceFamily: "demo-ble",
			Transport:    "ble",
			Role:         driver.RolePrimaryCooler,
			HardwareMatch: driver.HardwareMatchSpec{
				BLE: []driver.BLEMatchRule{
					{
						NamePrefixes:           []string{"CoolerX"},
						ServiceUUIDs:           []string{"0000ffe0-0000-1000-8000-00805f9b34fb"},
						ManufacturerID:         0x0123,
						ManufacturerDataPrefix: []byte{0xAA, 0x55},
					},
				},
			},
		},
	})
	rec, ok := idx.MatchBLE("aa:bb:cc:dd:ee:ff", "CoolerX-Pro", []string{"0000FFE0-0000-1000-8000-00805F9B34FB"}, 0x0123, []byte{0xAA, 0x55, 0x01}, nil)
	if !ok || rec.PluginID != "driver-ble-demo" {
		t.Fatalf("expected BLE fingerprint match, got ok=%v rec=%+v", ok, rec)
	}
	if _, ok := idx.MatchBLE("aa:bb:cc:dd:ee:ff", "CoolerX-Pro", []string{"0000FFE0-0000-1000-8000-00805F9B34FB"}, 0x0123, []byte{0xBB, 0x00}, nil); ok {
		t.Fatal("expected mismatched manufacturer prefix not to match")
	}
}

func TestTrayFanDisplayPrefersPhysicalRPMForSplitDomainDevices(t *testing.T) {
	hkc := &types.FanData{
		SpeedUnit:        types.FanSpeedUnitPercent,
		TelemetryUnit:    driver.TelemetryUnitRPM,
		CurrentRPM:       2000,
		PhysicalRPM:      2000,
		PhysicalRPMValid: true,
	}
	rpm, unit := trayFanDisplayFromData(hkc, types.FanSpeedUnitPercent)
	if rpm != 2000 || unit != types.FanSpeedUnitRPM {
		t.Fatalf("hkc tray display = (%d, %q), want (2000, %q)", rpm, unit, types.FanSpeedUnitRPM)
	}

	wifi := &types.FanData{
		SpeedUnit:  types.FanSpeedUnitPercent,
		CurrentRPM: 65,
	}
	pct, pctUnit := trayFanDisplayFromData(wifi, types.FanSpeedUnitPercent)
	if pct != 65 || pctUnit != types.FanSpeedUnitPercent {
		t.Fatalf("wifi tray display = (%d, %q), want (65, %q)", pct, pctUnit, types.FanSpeedUnitPercent)
	}
}
