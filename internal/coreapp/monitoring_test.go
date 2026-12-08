package coreapp

import (
	"context"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/smartcontrol"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func TestTemperatureMonitoringRestartWaitsForPreviousRun(t *testing.T) {
	app := &CoreApp{ctx: context.Background()}
	oldCtx, oldDone, started := app.beginTemperatureMonitoring()
	if !started {
		t.Fatal("first monitoring run did not start")
	}

	app.stopTemperatureMonitoring()
	select {
	case <-oldCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel the current monitoring run")
	}

	restarted := make(chan chan struct{}, 1)
	go func() {
		_, done, ok := app.beginTemperatureMonitoring()
		if ok {
			restarted <- done
		}
	}()
	select {
	case <-restarted:
		t.Fatal("new monitoring run started before the previous run exited")
	case <-time.After(20 * time.Millisecond):
	}

	app.finishTemperatureMonitoring(oldDone)
	select {
	case newDone := <-restarted:
		app.finishTemperatureMonitoring(newDone)
	case <-time.After(time.Second):
		t.Fatal("new monitoring run was lost after the previous run exited")
	}
}

func TestActiveTemperatureMonitorIntervalReturnsFromIdleToForeground(t *testing.T) {
	if got := activeTemperatureMonitorInterval(1, false, false); got != idleTemperatureMonitorInterval {
		t.Fatalf("idle interval = %v, want %v", got, idleTemperatureMonitorInterval)
	}
	if got := activeTemperatureMonitorInterval(1, true, false); got != time.Second {
		t.Fatalf("foreground interval = %v, want 1s", got)
	}
	// When autoControl is enabled in config but no device is connected/ready (autoControlActive = false),
	// background polling should still back off to idleTemperatureMonitorInterval.
	if got := activeTemperatureMonitorInterval(1, false, false); got != idleTemperatureMonitorInterval {
		t.Fatalf("disconnected autoControl idle interval = %v, want %v", got, idleTemperatureMonitorInterval)
	}
	if got := activeTemperatureMonitorInterval(1, false, true); got != time.Second {
		t.Fatalf("connected autoControl background interval = %v, want 1s", got)
	}
}

func TestMonitorOnlySamplingIntervalHasTwoSecondFloor(t *testing.T) {
	if got := monitorOnlySamplingInterval(time.Second, true); got != monitorOnlyTemperatureInterval {
		t.Fatalf("monitor-only interval = %v, want %v", got, monitorOnlyTemperatureInterval)
	}
	if got := monitorOnlySamplingInterval(3*time.Second, true); got != 3*time.Second {
		t.Fatalf("configured slow interval = %v, want 3s", got)
	}
	if got := monitorOnlySamplingInterval(time.Second, false); got != time.Second {
		t.Fatalf("normal interval = %v, want 1s", got)
	}
}

func TestSmartControlSampleContextChangesForTelemetryOrSpeedUnit(t *testing.T) {
	selection := types.TemperatureSelection{
		TempSource:     types.TempSourceCPU,
		CpuSensor:      "cpu/package",
		CpuPowerSensor: "cpu/package-power",
		GpuDevice:      types.TempDeviceAuto,
		GpuReadMode:    types.GPUReadModeAuto,
	}
	base := newSmartControlSampleContext(selection, types.FanSpeedUnitRPM)

	if base != newSmartControlSampleContext(selection, types.FanSpeedUnitRPM) {
		t.Fatal("same telemetry context must compare equal")
	}
	selection.CpuPowerSensor = "cpu/core-power"
	if base == newSmartControlSampleContext(selection, types.FanSpeedUnitRPM) {
		t.Fatal("power-sensor change must reset smart-control samples")
	}
	selection.CpuPowerSensor = "cpu/package-power"
	if base == newSmartControlSampleContext(selection, types.FanSpeedUnitPercent) {
		t.Fatal("speed-unit change must reset smart-control samples")
	}
}

func TestEffectiveTemperaturePowerRequiresFreshTelemetry(t *testing.T) {
	stale := types.TemperatureData{
		CPUTemp:       68,
		GPUTemp:       72,
		ControlTemp:   72,
		CPUPowerWatts: 45,
		GPUPowerWatts: 85,
		GPUReadState:  types.GPUReadStateActive,
	}
	if got := effectiveTemperaturePower(stale); got.CPUValid || got.GPUValid {
		t.Fatalf("stale telemetry must not provide effective power: %#v", got)
	}

	fresh := stale
	fresh.TelemetryFresh = true
	got := effectiveTemperaturePower(fresh)
	if !got.CPUValid || !got.GPUValid {
		t.Fatalf("fresh CPU/GPU power must be valid: %#v", got)
	}

	fresh.GPUReadState = types.GPUReadStateNotPolled
	got = effectiveTemperaturePower(fresh)
	if !got.CPUValid || got.GPUValid {
		t.Fatalf("not-polled GPU must not contribute effective power: %#v", got)
	}
}

func TestEffectiveTemperaturePowerIsolatesMissingCpuPowerAndBadCpuTemperature(t *testing.T) {
	base := types.TemperatureData{
		TelemetryFresh: true,
		CPUTemp:        68,
		GPUTemp:        72,
		ControlTemp:    72,
		GPUPowerWatts:  85,
		GPUReadState:   types.GPUReadStateActive,
	}
	if got := effectiveTemperaturePower(base); got.CPUValid || !got.GPUValid {
		t.Fatalf("missing CPU power must remain unknown without losing GPU power: %#v", got)
	}

	badCPU := base
	badCPU.CPUTemp = 150
	badCPU.CPUPowerWatts = 45
	if got := effectiveTemperaturePower(badCPU); got.CPUValid || !got.GPUValid {
		t.Fatalf("bad CPU temperature must isolate only CPU power: %#v", got)
	}

	badControl := badCPU
	badControl.ControlTemp = badCPU.CPUTemp
	if got := effectiveTemperaturePower(badControl); got.CPUValid || got.GPUValid {
		t.Fatalf("bad control temperature must not enter prediction or learning: %#v", got)
	}

	tinyNoise := base
	tinyNoise.CPUPowerWatts = 0.04
	if got := effectiveTemperaturePower(tinyNoise); got.CPUValid || got.CPUWatts != 0 || !got.GPUValid {
		t.Fatalf("sub-threshold CPU power noise must be treated as invalid: %#v", got)
	}

	cpuOnlyControl := base
	cpuOnlyControl.ControlSource = types.TempSourceCPU
	cpuOnlyControl.CPUPowerWatts = 0
	if got := effectiveTemperaturePower(cpuOnlyControl); got.CPUValid || got.GPUValid || got.GPUWatts != 0 {
		t.Fatalf("CPU-only control with unreadable CPU power must not borrow GPU power: %#v", got)
	}
}

func TestSmartControlTelemetryIsolationKeepsValidGPUWhenCPUIsBad(t *testing.T) {
	temp := types.TemperatureData{
		TelemetryFresh: true,
		CPUTemp:        150,
		GPUTemp:        72,
		ControlTemp:    72,
		CPUPowerWatts:  45,
		GPUPowerWatts:  85,
		GPUReadState:   types.GPUReadStateActive,
		ControlSource:  types.TempSourceMax,
	}
	if !hasUsableSmartControlTelemetry(temp) {
		t.Fatal("valid max-control GPU telemetry must remain usable when only CPU telemetry is bad")
	}
	stale := temp
	stale.TelemetryFresh = false
	if hasUsableSmartControlTelemetry(stale) {
		t.Fatal("stale telemetry must not enter prediction or learning")
	}

	power := effectiveTemperaturePower(temp)
	sample := newSmartControlRisePredictionSample(time.Now(), temp, temp.ControlTemp, power, 1800, 1700, true)
	if sample.CPUTemp != 0 || sample.CPUPowerValid {
		t.Fatalf("bad CPU telemetry must be removed from prediction sample: %#v", sample)
	}
	if sample.GPUTemp != 72 || !sample.GPUPowerValid || sample.ControlSource != types.TempSourceMax {
		t.Fatalf("valid GPU telemetry must remain intact: %#v", sample)
	}

	temp.ControlSource = types.TempSourceCPU
	temp.ControlTemp = 68
	if hasUsableSmartControlTelemetry(temp) {
		t.Fatal("bad CPU telemetry must not be usable when CPU is the control source")
	}

	temp.ControlSource = types.TempSourceMax
	temp.ControlTemp = 150
	if hasUsableSmartControlTelemetry(temp) {
		t.Fatal("abnormal control temperature must never enter prediction or learning")
	}
}

func TestCompactTemperatureEventPayload(t *testing.T) {
	sharedCPUSensors := []types.TemperatureSensor{{Key: "cpu-package", Name: "CPU Package", Value: 71}}
	sharedGPUSensors := []types.TemperatureSensor{{Key: "gpu-core", Name: "GPU Core", Value: 66}}
	sharedCPUPowerSensors := []types.PowerSensor{{Key: "cpu-package-power", Name: "CPU Package", Value: 45.5}}
	sharedGPUPowerSensors := []types.PowerSensor{{Key: "gpu-board-power", Name: "GPU Board", Value: 88.5}}
	sharedGPUDevices := []types.TemperatureGPUDevice{{
		Key:    "gpu0",
		Name:   "GPU 0",
		Vendor: "nvidia",
		Sensors: []types.TemperatureSensor{{
			Key:   "gpu-core",
			Name:  "GPU Core",
			Value: 66,
		}},
		PowerSensors: []types.PowerSensor{{
			Key:   "gpu-board-power",
			Name:  "GPU Board",
			Value: 88.5,
		}},
	}}

	previous := types.TemperatureData{
		CPUTemp:         70,
		CpuSensors:      sharedCPUSensors,
		GpuSensors:      sharedGPUSensors,
		CpuPowerSensors: sharedCPUPowerSensors,
		GpuPowerSensors: sharedGPUPowerSensors,
		GpuDevices:      sharedGPUDevices,
	}
	current := previous
	current.CPUTemp = 72

	compact := compactTemperatureEventPayload(current, previous)
	if compact.CpuSensors != nil {
		t.Fatal("compactTemperatureEventPayload() should strip unchanged cpuSensors")
	}
	if compact.GpuSensors != nil {
		t.Fatal("compactTemperatureEventPayload() should strip unchanged gpuSensors")
	}
	if compact.CpuPowerSensors != nil {
		t.Fatal("compactTemperatureEventPayload() should strip unchanged cpuPowerSensors")
	}
	if compact.GpuPowerSensors != nil {
		t.Fatal("compactTemperatureEventPayload() should strip unchanged gpuPowerSensors")
	}
	if compact.GpuDevices != nil {
		t.Fatal("compactTemperatureEventPayload() should strip unchanged gpuDevices")
	}

	changed := current
	changed.GpuSensors = []types.TemperatureSensor{{Key: "gpu-hotspot", Name: "GPU Hotspot", Value: 77}}
	compactChanged := compactTemperatureEventPayload(changed, previous)
	if len(compactChanged.GpuSensors) != 1 || compactChanged.GpuSensors[0].Key != "gpu-hotspot" {
		t.Fatal("compactTemperatureEventPayload() should keep changed gpuSensors")
	}

	changedPower := current
	changedPower.GpuPowerSensors = []types.PowerSensor{{Key: "gpu-chip-power", Name: "GPU Chip", Value: 76.5}}
	compactChangedPower := compactTemperatureEventPayload(changedPower, previous)
	if len(compactChangedPower.GpuPowerSensors) != 1 || compactChangedPower.GpuPowerSensors[0].Key != "gpu-chip-power" {
		t.Fatal("compactTemperatureEventPayload() should keep changed gpuPowerSensors")
	}

	cleared := current
	cleared.CpuSensors = []types.TemperatureSensor{}
	compactCleared := compactTemperatureEventPayload(cleared, previous)
	if compactCleared.CpuSensors == nil {
		t.Fatal("compactTemperatureEventPayload() should keep explicit empty cpuSensors to clear stale metadata")
	}
	if len(compactCleared.CpuSensors) != 0 {
		t.Fatalf("compactTemperatureEventPayload() kept unexpected cpuSensors length: %d", len(compactCleared.CpuSensors))
	}

	valueOnlyChanged := current
	valueOnlyChanged.CpuSensors = []types.TemperatureSensor{{Key: "cpu-package", Name: "CPU Package", Value: 73}}
	compactValueOnlyChanged := compactTemperatureEventPayload(valueOnlyChanged, previous)
	if len(compactValueOnlyChanged.CpuSensors) != 1 || compactValueOnlyChanged.CpuSensors[0].Value != 73 {
		t.Fatal("compactTemperatureEventPayload() should keep value-only temperature sensor changes")
	}

	powerValueOnlyChanged := current
	powerValueOnlyChanged.CpuPowerSensors = []types.PowerSensor{{Key: "cpu-package-power", Name: "CPU Package", Value: 47.5}}
	compactPowerValueOnlyChanged := compactTemperatureEventPayload(powerValueOnlyChanged, previous)
	if len(compactPowerValueOnlyChanged.CpuPowerSensors) != 1 || compactPowerValueOnlyChanged.CpuPowerSensors[0].Value != 47.5 {
		t.Fatal("compactTemperatureEventPayload() should keep value-only power sensor changes")
	}

	gpuDeviceValueOnlyChanged := current
	gpuDeviceValueOnlyChanged.GpuDevices = []types.TemperatureGPUDevice{{
		Key:    "gpu0",
		Name:   "GPU 0",
		Vendor: "nvidia",
		Sensors: []types.TemperatureSensor{{
			Key:   "gpu-core",
			Name:  "GPU Core",
			Value: 68,
		}},
		PowerSensors: sharedGPUDevices[0].PowerSensors,
	}}
	compactGPUDeviceValueOnlyChanged := compactTemperatureEventPayload(gpuDeviceValueOnlyChanged, previous)
	if len(compactGPUDeviceValueOnlyChanged.GpuDevices) != 1 || compactGPUDeviceValueOnlyChanged.GpuDevices[0].Sensors[0].Value != 68 {
		t.Fatal("compactTemperatureEventPayload() should keep nested GPU sensor value changes")
	}

	explicitEmptyPrevious := types.TemperatureData{CpuSensors: nil}
	explicitEmptyCurrent := types.TemperatureData{CpuSensors: []types.TemperatureSensor{}}
	compactExplicitEmpty := compactTemperatureEventPayload(explicitEmptyCurrent, explicitEmptyPrevious)
	if compactExplicitEmpty.CpuSensors == nil {
		t.Fatal("compactTemperatureEventPayload() should keep empty cpuSensors when previous was nil")
	}
}

func TestMergeTemperatureHardwareMetadataKeepsProfileWhenGpuNotPolled(t *testing.T) {
	previous := types.TemperatureData{
		CpuModel: "Ryzen 7",
		GpuModel: "GeForce RTX 4060",
		CpuSensors: []types.TemperatureSensor{{
			Key:   "cpu-package",
			Name:  "CPU Package",
			Value: 71,
		}},
		GpuSensors: []types.TemperatureSensor{{
			Key:   "gpu-core",
			Name:  "GPU Core",
			Value: 66,
		}},
		GpuPowerSensors: []types.PowerSensor{{
			Key:   "gpu-board-power",
			Name:  "GPU Board",
			Value: 88.5,
		}},
		GpuDevices: []types.TemperatureGPUDevice{{
			Key:    "gpu0",
			Name:   "GeForce RTX 4060",
			Vendor: "nvidia",
		}},
	}
	incoming := types.TemperatureData{
		CPUTemp:      72,
		GPUReadState: types.GPUReadStateNotPolled,
		GpuSensors:   []types.TemperatureSensor{},
		GpuDevices:   []types.TemperatureGPUDevice{},
	}

	got := mergeTemperatureHardwareMetadata(previous, incoming)
	if got.CpuModel != previous.CpuModel {
		t.Fatalf("cpu model = %q, want %q", got.CpuModel, previous.CpuModel)
	}
	if got.GpuModel != previous.GpuModel {
		t.Fatalf("gpu model = %q, want %q", got.GpuModel, previous.GpuModel)
	}
	if len(got.GpuSensors) != 1 || got.GpuSensors[0].Key != "gpu-core" {
		t.Fatalf("gpu sensors = %#v, want previous gpu sensor metadata", got.GpuSensors)
	}
	if len(got.GpuPowerSensors) != 1 || got.GpuPowerSensors[0].Key != "gpu-board-power" {
		t.Fatalf("gpu power sensors = %#v, want previous gpu power metadata", got.GpuPowerSensors)
	}
	if len(got.GpuDevices) != 1 || got.GpuDevices[0].Name != "GeForce RTX 4060" {
		t.Fatalf("gpu devices = %#v, want previous gpu device metadata", got.GpuDevices)
	}
}

func TestTrackBridgeTemperatureStaleness(t *testing.T) {
	tests := []struct {
		name           string
		temp           types.TemperatureData
		lastUpdate     int64
		staleCount     int
		wantUpdate     int64
		wantStaleCount int
		wantRestartNow bool
	}{
		{
			name:           "reset when bridge is not ok",
			temp:           types.TemperatureData{BridgeOk: false, UpdateTime: 1000},
			lastUpdate:     1000,
			staleCount:     2,
			wantUpdate:     0,
			wantStaleCount: 0,
		},
		{
			name:           "accept fresh update time",
			temp:           types.TemperatureData{BridgeOk: true, UpdateTime: 2000},
			lastUpdate:     1000,
			staleCount:     2,
			wantUpdate:     2000,
			wantStaleCount: 0,
		},
		{
			name:           "trigger restart after repeated stale update",
			temp:           types.TemperatureData{BridgeOk: true, UpdateTime: 2000},
			lastUpdate:     2000,
			staleCount:     staleBridgeUpdateThreshold - 1,
			wantUpdate:     2000,
			wantStaleCount: staleBridgeUpdateThreshold,
			wantRestartNow: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotUpdate, gotStaleCount, gotRestartNow := trackBridgeTemperatureStaleness(tt.temp, tt.lastUpdate, tt.staleCount)
			if gotUpdate != tt.wantUpdate {
				t.Fatalf("trackBridgeTemperatureStaleness() update = %d, want %d", gotUpdate, tt.wantUpdate)
			}
			if gotStaleCount != tt.wantStaleCount {
				t.Fatalf("trackBridgeTemperatureStaleness() staleCount = %d, want %d", gotStaleCount, tt.wantStaleCount)
			}
			if gotRestartNow != tt.wantRestartNow {
				t.Fatalf("trackBridgeTemperatureStaleness() restart = %v, want %v", gotRestartNow, tt.wantRestartNow)
			}
		})
	}
}

func TestShouldSendTargetSpeedWakesStoppedFan(t *testing.T) {
	tests := []struct {
		name    string
		fanData *types.FanData
		unit    string
	}{
		{
			name:    "rpm current zero",
			unit:    types.FanSpeedUnitRPM,
			fanData: &types.FanData{CurrentRPM: 0, TargetRPM: 1500},
		},
		{
			name:    "rpm target zero",
			unit:    types.FanSpeedUnitRPM,
			fanData: &types.FanData{CurrentRPM: 1200, TargetRPM: 0},
		},
		{
			name:    "percent current zero",
			unit:    types.FanSpeedUnitPercent,
			fanData: &types.FanData{CurrentRPM: 0, TargetRPM: 40},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !shouldSendTargetSpeed(500, 500, 20, tt.fanData, tt.unit) {
				t.Fatal("shouldSendTargetSpeed() should resend a positive target when device reports stopped/zero target")
			}
		})
	}
}

func TestShouldSendTargetSpeedIgnoresSmallStableDrift(t *testing.T) {
	fanData := &types.FanData{CurrentRPM: 1505, TargetRPM: 1504}
	if shouldSendTargetSpeed(1500, 1500, 20, fanData, types.FanSpeedUnitRPM) {
		t.Fatal("shouldSendTargetSpeed() should not resend for small stable RPM drift")
	}
}

func TestApplyFlyDigiRuntimeCapabilityToTargetClampsHIDRPM(t *testing.T) {
	capability := types.DecodeFlyDigiRuntimeCapabilityFromGearSettings(0x4A, nil)
	fanData := &types.FanData{
		Transport:         types.DeviceTransportHID,
		SpeedUnit:         types.FanSpeedUnitRPM,
		GearSettings:      0x4A,
		FlyDigiCapability: &capability,
	}

	got, limited := applyFlyDigiRuntimeCapabilityToTarget(4000, fanData, types.FanSpeedUnitRPM)
	if got != 3300 || !limited {
		t.Fatalf("applyFlyDigiRuntimeCapabilityToTarget() = (%d, %v), want (3300, true)", got, limited)
	}
}

func TestApplyFlyDigiRuntimeCapabilityToTargetLeavesNonFlyDigiPathsAlone(t *testing.T) {
	fanData := &types.FanData{Transport: types.DeviceTransportWiFi, SpeedUnit: types.FanSpeedUnitRPM}
	got, limited := applyFlyDigiRuntimeCapabilityToTarget(4000, fanData, types.FanSpeedUnitRPM)
	if got != 4000 || limited {
		t.Fatalf("WiFi target should not be limited: (%d, %v)", got, limited)
	}

	hidPercent := &types.FanData{Transport: types.DeviceTransportHID, SpeedUnit: types.FanSpeedUnitPercent, GearSettings: 0x2A}
	got, limited = applyFlyDigiRuntimeCapabilityToTarget(500, hidPercent, types.FanSpeedUnitPercent)
	if got != 500 || limited {
		t.Fatalf("percent target should not be limited: (%d, %v)", got, limited)
	}
}

func TestTemperatureSafetyFallbackTransitions(t *testing.T) {
	var state temperatureSafetyFallback
	for sample := 1; sample < temperatureSafetyFallbackThreshold; sample++ {
		apply, recovered := state.observe(true, false)
		if apply || recovered {
			t.Fatalf("invalid sample %d transitioned early: apply=%v recovered=%v", sample, apply, recovered)
		}
	}
	apply, recovered := state.observe(true, false)
	if !apply || recovered {
		t.Fatalf("threshold transition = apply %v recovered %v, want true/false", apply, recovered)
	}
	state.markApplied()
	if apply, _ := state.observe(true, false); !apply {
		t.Fatal("active safety fallback stopped requesting the next ramp step")
	}
	apply, recovered = state.observe(true, true)
	if apply || !recovered {
		t.Fatalf("recovery transition = apply %v recovered %v, want false/true", apply, recovered)
	}
	if apply, recovered = state.observe(false, false); apply || recovered || state.invalidSamples != 0 || state.active {
		t.Fatalf("disabled automatic control did not reset fallback state: %#v", state)
	}
}

func TestRampTemperatureSafetyFallbackTarget(t *testing.T) {
	tests := []struct {
		name                       string
		target, previous, up, down int
		want                       int
	}{
		{name: "first fallback keeps ceiling", target: 4000, previous: -1, up: 220, down: 160, want: 4000},
		{name: "fallback ramps upward", target: 4000, previous: 1800, up: 220, down: 160, want: 2020},
		{name: "fallback ramps downward after limit change", target: 3000, previous: 3400, up: 220, down: 160, want: 3240},
		{name: "unchanged target stays unchanged", target: 3000, previous: 3000, up: 220, down: 160, want: 3000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rampTemperatureSafetyFallbackTarget(tt.target, tt.previous, tt.up, tt.down); got != tt.want {
				t.Fatalf("rampTemperatureSafetyFallbackTarget() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestFanDataTargetForControlUnitUsesMatchingDeviceBaseline(t *testing.T) {
	tests := []struct {
		name string
		data *types.FanData
		unit string
		want int
	}{
		{name: "rpm target", data: &types.FanData{SpeedUnit: types.FanSpeedUnitRPM, TargetRPM: 1800, CurrentRPM: 1500}, unit: types.FanSpeedUnitRPM, want: 1800},
		{name: "rpm current fallback", data: &types.FanData{SpeedUnit: types.FanSpeedUnitRPM, CurrentRPM: 1500}, unit: types.FanSpeedUnitRPM, want: 1500},
		{name: "percent target", data: &types.FanData{SpeedUnit: types.FanSpeedUnitPercent, TargetRPM: 40}, unit: types.FanSpeedUnitPercent, want: 400},
		{name: "unit mismatch", data: &types.FanData{SpeedUnit: types.FanSpeedUnitRPM, TargetRPM: 1800}, unit: types.FanSpeedUnitPercent, want: -1},
		{name: "missing status", data: nil, unit: types.FanSpeedUnitRPM, want: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fanDataTargetForControlUnit(tt.data, tt.unit); got != tt.want {
				t.Fatalf("fanDataTargetForControlUnit() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestTemperatureSafetyFallbackTargetUsesCurveMaximumAndDeviceLimit(t *testing.T) {
	curve := []types.FanCurvePoint{{Temperature: 40, RPM: 1200}, {Temperature: 80, RPM: 4000}}
	capability := types.DecodeFlyDigiRuntimeCapabilityFromGearSettings(0x4A, nil)
	fanData := &types.FanData{
		Transport:         types.DeviceTransportHID,
		SpeedUnit:         types.FanSpeedUnitRPM,
		GearSettings:      0x4A,
		FlyDigiCapability: &capability,
	}
	if got := temperatureSafetyFallbackTarget(curve, types.FanSpeedUnitRPM, fanData); got != 3300 {
		t.Fatalf("RPM safety target = %d, want capability-limited 3300", got)
	}
	percentCurve := []types.FanCurvePoint{{Temperature: 40, RPM: 30}, {Temperature: 80, RPM: 100}}
	if got := temperatureSafetyFallbackTarget(percentCurve, types.FanSpeedUnitPercent, nil); got != 1000 {
		t.Fatalf("percent safety target = %d, want 1000 ticks", got)
	}
}

func TestBridgeRestartCooldown(t *testing.T) {
	tests := []struct {
		attempts int
		want     time.Duration
	}{
		{attempts: 0, want: 10 * time.Second},
		{attempts: 1, want: 20 * time.Second},
		{attempts: 2, want: 40 * time.Second},
		{attempts: 3, want: 60 * time.Second},
		{attempts: 4, want: 60 * time.Second},
	}

	for _, tt := range tests {
		if got := bridgeRestartCooldown(tt.attempts); got != tt.want {
			t.Fatalf("bridgeRestartCooldown(%d) = %s, want %s", tt.attempts, got, tt.want)
		}
	}
}

func TestAdvanceTemperatureEMAConvergesOnSmallPositiveStep(t *testing.T) {
	if _, got := advanceTemperatureEMA(0, false, 50, 6); got != 50 {
		t.Fatalf("initial sample = %d, want 50", got)
	}
	if _, got := advanceTemperatureEMA(50, true, 51, 1); got != 51 {
		t.Fatalf("sampleCount=1 step = %d, want 51", got)
	}

	for _, sampleCount := range []int{4, 6} {
		ema := 50.0
		var display int
		for i := 0; i < 12; i++ {
			ema, display = advanceTemperatureEMA(ema, true, 51, sampleCount)
		}
		if display != 51 {
			t.Fatalf("sampleCount=%d +1C EMA converged to %d (%v), want 51", sampleCount, display, ema)
		}
	}
}

func TestUpdateSmartControlDecisionWriteResultMatchesTimestampOnly(t *testing.T) {
	app := &CoreApp{}
	const ts1 = "2026-11-26T08:00:00Z"
	const ts2 = "2026-11-26T08:00:01Z"

	app.setSmartControlDecision(smartcontrol.Decision{
		Timestamp:      ts1,
		WriteAttempted: true,
		GateReason:     "target-change",
	})
	app.updateSmartControlDecisionWriteResult(ts1, true)
	got := app.getSmartControlDecision()
	if !got.WriteSucceeded || got.GateReason != "target-change" {
		t.Fatalf("decision after async success = %+v, want WriteSucceeded=true GateReason=target-change", got)
	}

	app.setSmartControlDecision(smartcontrol.Decision{
		Timestamp:      ts2,
		WriteAttempted: true,
		GateReason:     "forced",
	})
	app.updateSmartControlDecisionWriteResult(ts1, false)
	gotStale := app.getSmartControlDecision()
	if gotStale.Timestamp != ts2 || gotStale.GateReason != "forced" || gotStale.WriteSucceeded {
		t.Fatalf("stale timestamp overwrote newer decision: %+v", gotStale)
	}

	app.updateSmartControlDecisionWriteResult(ts2, false)
	gotFail := app.getSmartControlDecision()
	if gotFail.WriteSucceeded || gotFail.GateReason != "write-failed" {
		t.Fatalf("decision after async failure = %+v, want WriteSucceeded=false GateReason=write-failed", gotFail)
	}
}

func TestShouldRecycleIdleGpuBridge(t *testing.T) {
	baseNow := time.Unix(1_717_000_000, 0)
	baseTemp := types.TemperatureData{
		BridgeOk:                  true,
		TelemetryFresh:            true,
		BridgeGpuMonitoringActive: true,
		GPUReadState:              types.GPUReadStateNotPolled,
	}
	autoSel := types.TemperatureSelection{
		TempSource:            types.TempSourceMax,
		GpuReadMode:           types.GPUReadModeAuto,
		GpuLowPowerProtection: true,
	}

	idleSince, recycle := shouldRecycleIdleGpuBridge(baseTemp, autoSel, false, false, false, time.Time{}, time.Time{}, baseNow)
	if recycle || !idleSince.Equal(baseNow) {
		t.Fatalf("first idle tick = (%v, %v), want (%v, false)", idleSince, recycle, baseNow)
	}

	// Not yet elapsed delay
	idleSince2, recycle2 := shouldRecycleIdleGpuBridge(baseTemp, autoSel, false, false, false, idleSince, time.Time{}, baseNow.Add(idleGpuBridgeRecycleDelay-time.Second))
	if recycle2 || !idleSince2.Equal(baseNow) {
		t.Fatalf("before delay = (%v, %v), want (%v, false)", idleSince2, recycle2, baseNow)
	}

	// Paused when sensor catalog or gpu probe active
	if gotSince, gotRecycle := shouldRecycleIdleGpuBridge(baseTemp, autoSel, true, false, false, idleSince, time.Time{}, baseNow.Add(idleGpuBridgeRecycleDelay)); gotRecycle || !gotSince.IsZero() {
		t.Fatalf("sensorCatalogActive = (%v, %v), want (zero, false)", gotSince, gotRecycle)
	}

	// Skipped when gpuReadMode != auto or TempSource == gpu or !TelemetryFresh
	alwaysSel := autoSel
	alwaysSel.GpuReadMode = types.GPUReadModeAlways
	if gotSince, gotRecycle := shouldRecycleIdleGpuBridge(baseTemp, alwaysSel, false, false, false, idleSince, time.Time{}, baseNow.Add(idleGpuBridgeRecycleDelay)); gotRecycle || !gotSince.IsZero() {
		t.Fatalf("gpuReadMode always = (%v, %v), want (zero, false)", gotSince, gotRecycle)
	}

	// Triggers at delay when cooldown clear
	gotSince, gotRecycle := shouldRecycleIdleGpuBridge(baseTemp, autoSel, false, false, false, idleSince, time.Time{}, baseNow.Add(idleGpuBridgeRecycleDelay))
	if !gotRecycle || !gotSince.IsZero() {
		t.Fatalf("at delay = (%v, %v), want (zero, true)", gotSince, gotRecycle)
	}

	// Honors cooldown after recent recycle
	lastRecycle := baseNow.Add(idleGpuBridgeRecycleDelay)
	if gotSinceC, gotRecycleC := shouldRecycleIdleGpuBridge(baseTemp, autoSel, false, false, false, baseNow, lastRecycle, lastRecycle.Add(idleGpuBridgeRecycleCooldown-time.Second)); gotRecycleC || !gotSinceC.Equal(baseNow) {
		t.Fatalf("within cooldown = (%v, %v), want (%v, false)", gotSinceC, gotRecycleC, baseNow)
	}
}

func TestEvaluateCoreMemoryReleaseScheduleAndBusyDeferral(t *testing.T) {
	startedAt := time.Unix(1_717_000_000, 0)

	// Too early after startup: no release
	if run, _, nextDefer := evaluateCoreMemoryRelease(startedAt.Add(29*time.Second), startedAt, time.Time{}, time.Time{}, false, false, false, false); run || !nextDefer.IsZero() {
		t.Fatalf("before startup cooldown = (%v, %v), want (false, zero)", run, nextDefer)
	}

	// Headless startup release after 30s trims working set
	run, trimWS, nextDefer := evaluateCoreMemoryRelease(startedAt.Add(idleMemoryReleaseCooldown), startedAt, time.Time{}, time.Time{}, false, false, false, false)
	if !run || !trimWS || !nextDefer.IsZero() {
		t.Fatalf("startup headless release = (%v, %v, %v), want (true, true, zero)", run, trimWS, nextDefer)
	}

	// Disconnect triggers release with working set trim once cooldown satisfied
	lastRelease := startedAt.Add(idleMemoryReleaseCooldown)
	disconnectAt := lastRelease.Add(idleMemoryReleaseCooldown)
	run, trimWS, _ = evaluateCoreMemoryRelease(disconnectAt, startedAt, lastRelease, time.Time{}, true, true, false, false)
	if !run || !trimWS {
		t.Fatalf("disconnect release = (%v, %v), want (true, true)", run, trimWS)
	}

	// Periodic 155s trigger with GUI connected releases heap without trimming working set
	periodicAt := lastRelease.Add(periodicMemoryReleaseInterval)
	run, trimWS, _ = evaluateCoreMemoryRelease(periodicAt, startedAt, lastRelease, time.Time{}, true, true, true, false)
	if !run || trimWS {
		t.Fatalf("periodic interactive release = (%v, %v), want (true, false)", run, trimWS)
	}

	// Busy state defers release by 20s and respects deferUntil
	run, _, deferUntil := evaluateCoreMemoryRelease(periodicAt, startedAt, lastRelease, time.Time{}, true, false, false, true)
	if run || !deferUntil.Equal(periodicAt.Add(memoryReleaseBusyDefer)) {
		t.Fatalf("busy deferral = (%v, %v), want (false, %v)", run, deferUntil, periodicAt.Add(memoryReleaseBusyDefer))
	}
	run, _, nextDefer = evaluateCoreMemoryRelease(periodicAt.Add(10*time.Second), startedAt, lastRelease, deferUntil, true, false, false, false)
	if run || !nextDefer.Equal(deferUntil) {
		t.Fatalf("inside defer window = (%v, %v), want (false, %v)", run, nextDefer, deferUntil)
	}
	run, trimWS, nextDefer = evaluateCoreMemoryRelease(deferUntil, startedAt, lastRelease, deferUntil, true, false, false, false)
	if !run || !trimWS || !nextDefer.IsZero() {
		t.Fatalf("after defer window when quiet = (%v, %v, %v), want (true, true, zero)", run, trimWS, nextDefer)
	}
}

func TestCoreAppIsMemoryReleaseBusy(t *testing.T) {
	now := time.Unix(1_717_000_500, 0)
	app := &CoreApp{}
	if app.isMemoryReleaseBusy(now) {
		t.Fatal("fresh app should not be busy")
	}

	app.sensorCatalogActive.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("sensorCatalogActive should block memory release")
	}
	app.sensorCatalogActive.Store(false)

	app.gpuSensorProbeActive.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("gpuSensorProbeActive should block memory release")
	}
	app.gpuSensorProbeActive.Store(false)

	app.wifiScanRunning.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("wifiScanRunning should block memory release")
	}
	app.wifiScanRunning.Store(false)

	app.reconnectInProgress.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("reconnectInProgress should block memory release")
	}
	app.reconnectInProgress.Store(false)

	app.resumeRecoveryRunning.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("resumeRecoveryRunning should block memory release")
	}
	app.resumeRecoveryRunning.Store(false)

	app.temperatureBridgeRecoveryRunning.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("temperatureBridgeRecoveryRunning should block memory release")
	}
	app.temperatureBridgeRecoveryRunning.Store(false)

	app.blackSharkStateRefreshing.Store(true)
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("blackSharkStateRefreshing should block memory release")
	}
	app.blackSharkStateRefreshing.Store(false)

	app.blackSharkImageTransferMu.Lock()
	app.blackSharkImageTransfers = map[uint64]context.CancelFunc{1: func() {}}
	app.blackSharkImageTransferMu.Unlock()
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("active image transfer should block memory release")
	}
	app.blackSharkImageTransferMu.Lock()
	app.blackSharkImageTransfers = nil
	app.blackSharkImageTransferMu.Unlock()

	app.bulkDeviceOpEndUnix.Store(now.Add(-5 * time.Second).UnixNano())
	if !app.isMemoryReleaseBusy(now) {
		t.Fatal("recent bulk device op should block memory release")
	}
	app.bulkDeviceOpEndUnix.Store(now.Add(-recentBulkDeviceOpGuard - time.Second).UnixNano())
	if app.isMemoryReleaseBusy(now) {
		t.Fatal("expired bulk device op guard should no longer block memory release")
	}
}

func TestApplyStartupBatteryMonitorOnly(t *testing.T) {
	// Default autostart mode: autostart on battery enables single-session monitor-only without persisting.
	autoBattery := &CoreApp{isAutoStartLaunch: true}
	if !autoBattery.applyStartupBatteryMonitorOnly(false, types.BatteryMonitorOnlyAutoStart, true) {
		t.Fatal("expected autostart on battery to activate session monitor-only")
	}
	if !autoBattery.sessionMonitorOnly.Load() || !autoBattery.batteryAutoMonitorOnly.Load() || !autoBattery.onBatteryPower.Load() {
		t.Fatal("autostart battery flags were not set")
	}
	if !autoBattery.monitorOnlySessionActive() {
		t.Fatal("monitorOnlySessionActive() should be true for battery autostart")
	}

	// Default autostart mode: manual launch (or restart) on battery must NOT re-enter battery monitor-only.
	manualBattery := &CoreApp{isAutoStartLaunch: false}
	if manualBattery.applyStartupBatteryMonitorOnly(false, types.BatteryMonitorOnlyAutoStart, true) {
		t.Fatal("manual launch/restart on battery must not auto-enable monitor-only in autostart mode")
	}
	if manualBattery.sessionMonitorOnly.Load() || manualBattery.batteryAutoMonitorOnly.Load() {
		t.Fatal("manual launch/restart should stay out of session monitor-only")
	}
	if !manualBattery.onBatteryPower.Load() {
		t.Fatal("manual launch on battery should still track onBatteryPower for power savings")
	}

	// Every-startup mode: manual launch on battery enters single-session monitor-only unless explicitly skipped.
	startupBattery := &CoreApp{isAutoStartLaunch: false}
	if !startupBattery.applyStartupBatteryMonitorOnly(false, types.BatteryMonitorOnlyStartup, true) {
		t.Fatal("startup mode on battery should activate session monitor-only on manual launch")
	}
	if !startupBattery.sessionMonitorOnly.Load() || !startupBattery.batteryAutoMonitorOnly.Load() {
		t.Fatal("startup mode battery flags were not set")
	}

	skippedStartup := &CoreApp{isAutoStartLaunch: false}
	skippedStartup.SetSkipBatteryAutoMonitorOnly(true)
	if skippedStartup.applyStartupBatteryMonitorOnly(false, types.BatteryMonitorOnlyStartup, true) {
		t.Fatal("explicit skip flag must prevent re-entering battery monitor-only when exiting from Home")
	}

	// Off mode: autostart on battery stays in normal mode.
	offBattery := &CoreApp{isAutoStartLaunch: true}
	if offBattery.applyStartupBatteryMonitorOnly(false, types.BatteryMonitorOnlyOff, true) {
		t.Fatal("off mode must not auto-enable monitor-only on battery")
	}

	// Autostart on AC must NOT enable monitor-only.
	autoAC := &CoreApp{isAutoStartLaunch: true}
	if autoAC.applyStartupBatteryMonitorOnly(false, types.BatteryMonitorOnlyAutoStart, false) || autoAC.sessionMonitorOnly.Load() {
		t.Fatal("autostart on AC should not enable session monitor-only")
	}

	// Persisted monitor-only should not be reported as temporary session-only.
	persisted := &CoreApp{isAutoStartLaunch: true}
	if persisted.applyStartupBatteryMonitorOnly(true, types.BatteryMonitorOnlyAutoStart, true) || persisted.sessionMonitorOnly.Load() {
		t.Fatal("persisted monitor-only should not mark temporary battery session flag")
	}
}

func TestHealthCheckAndMemoryReleaseBatteryIntervals(t *testing.T) {
	if got := healthCheckInterval(true, true, false); got != healthCheckIntervalBatteryIdle {
		t.Fatalf("healthCheckInterval(battery, monitorOnly, headless) = %v, want %v", got, healthCheckIntervalBatteryIdle)
	}
	if got := healthCheckInterval(true, true, true); got != healthCheckIntervalNormal {
		t.Fatalf("healthCheckInterval(battery, monitorOnly, foreground) = %v, want %v", got, healthCheckIntervalNormal)
	}
	if got := healthCheckInterval(true, false, false); got != healthCheckIntervalNormal {
		t.Fatalf("healthCheckInterval(battery, activeDevice, headless) = %v, want %v", got, healthCheckIntervalNormal)
	}
	if got := healthCheckInterval(false, true, false); got != healthCheckIntervalNormal {
		t.Fatalf("healthCheckInterval(AC, monitorOnly, headless) = %v, want %v", got, healthCheckIntervalNormal)
	}

	if got := corePeriodicMemoryReleaseInterval(true, false); got != periodicMemoryReleaseIntervalBattery {
		t.Fatalf("corePeriodicMemoryReleaseInterval(battery, headless) = %v, want %v", got, periodicMemoryReleaseIntervalBattery)
	}
	if got := corePeriodicMemoryReleaseInterval(true, true); got != periodicMemoryReleaseInterval {
		t.Fatalf("corePeriodicMemoryReleaseInterval(battery, foreground) = %v, want %v", got, periodicMemoryReleaseInterval)
	}
	if got := corePeriodicMemoryReleaseInterval(false, false); got != periodicMemoryReleaseInterval {
		t.Fatalf("corePeriodicMemoryReleaseInterval(AC, headless) = %v, want %v", got, periodicMemoryReleaseInterval)
	}

	app := &CoreApp{}
	app.syncPowerEconomyState(true)
	if !app.ecoQoSApplied.Load() {
		t.Fatal("syncPowerEconomyState(true) should enable EcoQoS on battery even outside monitor-only")
	}
	app.syncPowerEconomyState(false)
	if app.ecoQoSApplied.Load() {
		t.Fatal("syncPowerEconomyState(false) should restore normal QoS on AC")
	}
}

func TestBatteryIdleSamplingIntervalCappedAtThreeSeconds(t *testing.T) {
	if idleTemperatureMonitorInterval > 3*time.Second {
		t.Fatalf("idleTemperatureMonitorInterval = %v, want <= 3s", idleTemperatureMonitorInterval)
	}
	if got := monitorOnlySamplingInterval(activeTemperatureMonitorInterval(1, false, false), true); got > 3*time.Second {
		t.Fatalf("background monitor-only sampling interval = %v, want <= 3s", got)
	}
}

func TestBuildMonitoringTemperatureSelectionProtectsGpuOnBattery(t *testing.T) {
	app := &CoreApp{}
	app.onBatteryPower.Store(true)

	sel, _ := app.buildMonitoringTemperatureSelection(types.TemperatureSelection{
		GpuReadMode:           types.GPUReadModeAuto,
		GpuLowPowerProtection: false,
	}, true)
	if !sel.GpuLowPowerProtection {
		t.Fatal("auto GPU mode on battery should enforce GpuLowPowerProtection")
	}
	if !sel.LowPowerMode {
		t.Fatal("on battery should mark TemperatureSelection.LowPowerMode=true")
	}

	forced, _ := app.buildMonitoringTemperatureSelection(types.TemperatureSelection{
		GpuReadMode:           types.GPUReadModeAlways,
		GpuLowPowerProtection: false,
	}, true)
	if forced.GpuLowPowerProtection {
		t.Fatal("explicit always GPU mode should respect user override")
	}
	if !forced.LowPowerMode {
		t.Fatal("explicit always GPU mode on battery should still forward LowPowerMode=true")
	}

	app.onBatteryPower.Store(false)
	acSel, _ := app.buildMonitoringTemperatureSelection(types.TemperatureSelection{
		GpuReadMode:           types.GPUReadModeAuto,
		GpuLowPowerProtection: true,
	}, true)
	if acSel.LowPowerMode {
		t.Fatal("on AC should mark TemperatureSelection.LowPowerMode=false")
	}
}
