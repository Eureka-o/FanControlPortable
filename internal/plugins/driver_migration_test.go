package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateLegacyDeviceDriversKeepsPawnIOAndExistingPackages(t *testing.T) {
	install := t.TempDir()
	legacy := filepath.Join(install, "drivers")
	target := filepath.Join(install, "device-drivers")
	writeDriver := func(root, id, version string) {
		t.Helper()
		dir := filepath.Join(root, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(Manifest{
			ID: id, Name: id, Version: version, Platform: PlatformAny,
			Runtime: RuntimeLuaDriver, ProtocolVersion: SupportedProtocolVersion,
			UISlot: "none", Entry: "driver.lua",
			Driver: &DriverManifestSpec{DeviceFamily: id, Transport: "hid"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "driver.lua"), []byte("return {}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeDriver(legacy, "driver-old", "1.0.0")
	writeDriver(legacy, "driver-conflict", "1.0.0")
	writeDriver(target, "driver-conflict", "2.0.0")
	pawnIO := filepath.Join(legacy, "PawnIO")
	if err := os.Mkdir(pawnIO, 0o755); err != nil {
		t.Fatal(err)
	}
	setup := filepath.Join(pawnIO, "PawnIO_setup.exe")
	if err := os.WriteFile(setup, []byte("setup"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := MigrateLegacyDeviceDrivers(legacy, target, "3.1.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(setup); err != nil {
		t.Fatalf("PawnIO component was moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "driver-old")); !os.IsNotExist(err) {
		t.Fatalf("old driver still present: %v", err)
	}
	_, manifests := DiscoverExternalWithDev(target, nil, CurrentPlatform(), "3.1.0")
	if manifests["driver-old"].Version != "1.0.0" || manifests["driver-conflict"].Version != "2.0.0" {
		t.Fatalf("unexpected migrated manifests: %#v", manifests)
	}
	if err := os.Rename(filepath.Join(target, "driver-conflict"), filepath.Join(target, ".uninstalled")); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDeviceDrivers(legacy, target, "3.1.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "driver-conflict")); !os.IsNotExist(err) {
		t.Fatalf("old duplicate was restored after uninstall: %v", err)
	}
}
