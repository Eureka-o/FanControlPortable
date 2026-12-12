package plugins

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
)

func TestManifestV2ExternalSidecarDriverAndIsolation(t *testing.T) {
	root := t.TempDir()
	drvDir := filepath.Join(root, "driver-demo-cooler")
	if err := os.MkdirAll(drvDir, 0755); err != nil {
		t.Fatal(err)
	}
	manifestJSON := `{
  "id": "driver-demo-cooler",
  "name": "Demo Cooler",
  "version": "1.0.0",
  "platform": "` + CurrentPlatform() + `",
  "minCoreVersion": "3.1.0",
  "protocolVersion": 1,
  "hostApiVersion": 2,
  "runtime": "sidecar",
  "role": "primary-cooler",
  "uiSlot": "none",
  "backend": "demo-driver.exe",
  "capabilities": ["device-driver"],
  "driver": {
    "deviceFamily": "demo-cooler",
    "transport": "hid",
    "transportPriority": 80,
    "controlUnit": "percent_1000",
    "telemetryUnit": "rpm",
    "supportsZeroTarget": true,
    "minActiveTarget": 200,
    "maxTarget": 1000,
    "keepaliveIntervalMs": 1500,
    "telemetryPollMs": 300,
    "hardwareMatch": {
      "hid": [{ "vid": "0x4348", "pid": "0xF500", "usagePage": "0xFF00", "usage": "0x0001" }],
      "excludeHid": [{ "vid": "0x4348", "pid": "0xF501" }]
    }
  },
  "settings": [
    {
      "key": "smartStartStop",
      "title": "智能启停",
      "titleI18n": { "en-US": "Smart Start/Stop", "ja-JP": "スマート発停" },
      "type": "boolean",
      "default": true
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(drvDir, "plugin.json"), []byte(manifestJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(drvDir, "demo-driver.exe"), []byte("bin"), 0644); err != nil {
		t.Fatal(err)
	}

	info, manifest, err := InspectPluginDir(drvDir, CurrentPlatform(), "3.1.0")
	if err != nil {
		t.Fatalf("InspectPluginDir failed: %v", err)
	}
	if !info.Supported || info.Runtime != RuntimeSidecar || info.Category != CategoryDeviceDriver || info.RestartRequired {
		t.Fatalf("unexpected external sidecar driver PluginInfo: %+v", info)
	}
	meta := manifest.ToDriverMetadata()
	if meta.DeviceFamily != "demo-cooler" || meta.ControlUnit != driver.ControlUnitPercent1000 || !meta.SupportsZeroTarget {
		t.Fatalf("unexpected DriverMetadata: %+v", meta)
	}
	if !meta.HardwareMatch.MatchesHID(0x4348, 0xF500, 0xFF00, 0x0001) {
		t.Fatal("expected HID rule match")
	}
	if meta.HardwareMatch.MatchesHID(0x4348, 0xF501, 0xFF00, 0x0001) {
		t.Fatal("excluded Bootloader PID 0xF501 must not match")
	}
	if schema := manifest.ToDriverSettingsSchema(); len(schema) != 1 || schema[0].Key != "smartStartStop" {
		t.Fatalf("unexpected converted driver settings schema: %+v", schema)
	}

	// Functional plugin manager with ExcludeDeviceDrivers(true) MUST NOT see driver packages.
	pluginMgr := NewManager(nil)
	pluginMgr.SetExcludeDeviceDrivers(true)
	pluginMgr.SetPluginsDir(root, "3.1.0")
	if list := pluginMgr.RefreshExternal(); len(list) != 0 {
		t.Fatalf("plugin manager should exclude device drivers, got %+v", list)
	}

	// Dedicated driver manager with OnlyDeviceDrivers(true) MUST see driver packages and bump InstanceVersion on reload.
	drvMgr := NewManager(nil)
	drvMgr.SetOnlyDeviceDrivers(true)
	drvMgr.SetPluginsDir(root, "3.1.0")
	drvMgr.RefreshExternal()

	m1, _, ver1, ok := drvMgr.GetExternalManifest("driver-demo-cooler")
	if !ok || m1.Version != "1.0.0" || ver1 == 0 {
		t.Fatalf("expected discovered 1.0.0 driver, got ok=%v ver=%s inst=%d", ok, m1.Version, ver1)
	}

	revoked := false
	err = drvMgr.ReloadExternalPlugin("driver-demo-cooler", func(id string) {
		if id == "driver-demo-cooler" {
			revoked = true
		}
	}, func() error {
		return os.WriteFile(filepath.Join(drvDir, "plugin.json"), []byte(`{
  "id": "driver-demo-cooler",
  "name": "Demo Cooler",
  "version": "1.2.0",
  "platform": "`+CurrentPlatform()+`",
  "protocolVersion": 1,
  "hostApiVersion": 2,
  "runtime": "sidecar",
  "backend": "demo-driver.exe",
  "driver": { "deviceFamily": "demo-cooler", "transport": "hid" }
}`), 0644)
	})
	if err != nil || !revoked {
		t.Fatalf("ReloadExternalPlugin failed: err=%v revoked=%v", err, revoked)
	}
	m2, _, ver2, ok := drvMgr.GetExternalManifest("driver-demo-cooler")
	if !ok || m2.Version != "1.2.0" || ver2 <= ver1 {
		t.Fatalf("expected 1.2.0 and bumped instanceVersion, got ver=%s inst1=%d inst2=%d", m2.Version, ver1, ver2)
	}

	// Sidecar MUST NOT allow platform="any".
	badSidecarDir := filepath.Join(root, "bad-sidecar")
	_ = os.MkdirAll(badSidecarDir, 0755)
	_ = os.WriteFile(filepath.Join(badSidecarDir, "app.exe"), []byte("bin"), 0644)
	_ = os.WriteFile(filepath.Join(badSidecarDir, "plugin.json"), []byte(`{
  "id": "bad-sidecar",
  "name": "Bad",
  "version": "1.0.0",
  "platform": "any",
  "protocolVersion": 1,
  "runtime": "sidecar",
  "backend": "app.exe"
}`), 0644)
	if _, _, err := InspectPluginDir(badSidecarDir, CurrentPlatform(), "3.1.0"); err == nil {
		t.Fatal("sidecar with platform=any should be rejected")
	}
}

func TestDeviceDriverManifestRejectsUnimplementedTransport(t *testing.T) {
	for _, transport := range []string{"usb", "ble", "serial", "wifi", "sidecar"} {
		t.Run(transport, func(t *testing.T) {
			dir := t.TempDir()
			manifest := `{
  "id": "driver-demo",
  "name": "Demo Cooler",
  "version": "1.0.0",
  "platform": "` + CurrentPlatform() + `",
  "protocolVersion": 1,
  "runtime": "lua-driver",
  "entry": "driver.lua",
  "driver": {"deviceFamily":"demo","transport":"` + transport + `","hardwareMatch":{"hid":[{"vid":"0x1234","pid":"0x5678"}]}}
}`
			if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "driver.lua"), []byte("return {}"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := InspectPluginDir(dir, CurrentPlatform(), "3.1.0"); err == nil {
				t.Fatalf("transport %q should be rejected until its discovery path exists", transport)
			}
		})
	}
}
