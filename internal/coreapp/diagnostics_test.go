package coreapp

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/config"
	"github.com/Eureka-o/FanControlPortable/internal/device"
	"github.com/Eureka-o/FanControlPortable/internal/tray"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func TestExportDiagnosticsIncludesCachedRuntimeSnapshotsWithoutConnecting(t *testing.T) {
	installDir := t.TempDir()
	configManager := config.NewManager(installDir, nil)
	profile := types.FlyDigiBS1Profile()
	cfg := types.GetDefaultConfig(false)
	cfg.DeviceTransport = types.DeviceTransportBLE
	cfg.DeviceProfiles = []types.DeviceProfile{profile}
	cfg.ActiveDeviceProfileID = profile.ID
	cfg.ActiveDeviceProfileIDsByTransport = map[string]string{types.DeviceTransportBLE: profile.ID}
	cfg.ThemeMode = types.ThemeModeDark
	cfg.WindowBlur = types.WindowBlurMica
	cfg.MonitorOnly = true
	cfg.PowerSpoofEnabled = true
	configDir := filepath.Join(installDir, "config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	cfg.ConfigPath = filepath.Join(configDir, "config.json")
	configManager.Set(cfg)
	hardwareProfileJSON := `{"SchemaVersion":2,"GpuDevices":[{"Name":"AMD Radeon(TM) 780M Graphics","Discrete":false}]}`
	if err := os.WriteFile(filepath.Join(configDir, "hardware-profile.json"), []byte(hardwareProfileJSON), 0644); err != nil {
		t.Fatalf("write hardware-profile.json: %v", err)
	}

	deviceManager := device.NewManager(nil)
	if !deviceManager.ConfigureProfile(profile, "") {
		t.Fatal("ConfigureProfile() failed")
	}
	app := &CoreApp{
		configManager:     configManager,
		deviceManager:     deviceManager,
		trayManager:       tray.NewManager(nil, nil),
		connectionFlights: newConnectionFlightRecorder(defaultConnectionFlightCapacity, nil),
	}
	app.connectionFlights.record(connectionFlightEvent{
		Stage:     connectionFlightStageDisconnected,
		Reason:    "test-disconnect",
		Transport: types.DeviceTransportBLE,
		ProfileID: profile.ID,
	})
	app.setSmartControlDecision(smartControlDecisionSnapshot{
		Active:      true,
		SpeedUnit:   types.FanSpeedUnitRPM,
		FinalTarget: 2200,
		GateReason:  "target-change",
	})

	bundle, err := app.ExportDiagnostics()
	if err != nil {
		t.Fatalf("ExportDiagnostics() error = %v", err)
	}
	if deviceManager.IsConnected() {
		t.Fatal("ExportDiagnostics() connected the device manager")
	}

	files := readDiagnosticsFiles(t, bundle.DataBase64)
	for _, name := range []string{
		"config-summary.json",
		"connection-flight.json",
		"hardware-profile.json",
		"smart-control-decision.json",
		"runtime-device-profile.json",
	} {
		if _, ok := files[name]; !ok {
			t.Fatalf("diagnostics bundle is missing %s", name)
		}
	}

	var configSummary diagnosticsConfigSummary
	if err := json.Unmarshal(files["config-summary.json"], &configSummary); err != nil {
		t.Fatalf("decode config summary: %v", err)
	}
	if configSummary.ThemeMode != types.ThemeModeDark ||
		configSummary.WindowBlur != types.WindowBlurMica ||
		!configSummary.MonitorOnly ||
		!configSummary.PowerSpoofEnabled {
		t.Fatalf("config summary = %+v", configSummary)
	}
	if string(files["hardware-profile.json"]) != hardwareProfileJSON {
		t.Fatalf("hardware-profile.json = %s, want %s", string(files["hardware-profile.json"]), hardwareProfileJSON)
	}

	var flight connectionFlightSnapshot
	if err := json.Unmarshal(files["connection-flight.json"], &flight); err != nil {
		t.Fatalf("decode connection flight: %v", err)
	}
	if len(flight.Events) != 1 || flight.Events[0].Reason != "test-disconnect" {
		t.Fatalf("connection flight = %+v", flight)
	}

	var decision smartControlDecisionSnapshot
	if err := json.Unmarshal(files["smart-control-decision.json"], &decision); err != nil {
		t.Fatalf("decode SmartControl decision: %v", err)
	}
	if decision.FinalTarget != 2200 || decision.GateReason != "target-change" {
		t.Fatalf("SmartControl decision = %+v", decision)
	}

	var runtimeProfile diagnosticsDeviceProfileSummary
	if err := json.Unmarshal(files["runtime-device-profile.json"], &runtimeProfile); err != nil {
		t.Fatalf("decode runtime device profile: %v", err)
	}
	if runtimeProfile.ID != profile.ID {
		t.Fatalf("runtime profile ID = %q, want %q", runtimeProfile.ID, profile.ID)
	}
}

func readDiagnosticsFiles(t *testing.T, encoded string) map[string][]byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode diagnostics bundle: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open diagnostics bundle: %v", err)
	}
	files := make(map[string][]byte, len(zr.File))
	for _, file := range zr.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatalf("open %s: %v", file.Name, err)
		}
		contents, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatalf("read %s: %v", file.Name, err)
		}
		files[file.Name] = contents
	}
	return files
}
