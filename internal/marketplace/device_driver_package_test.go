package marketplace

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/plugins"
)

const testDeviceDriverManifest = `{
	"id": "test-driver",
	"name": "Test Driver",
	"version": "2.0.0",
	"platform": "any",
	"protocolVersion": 1,
	"runtime": "lua-driver",
	"entry": "driver.lua",
	"driver": {"deviceFamily":"test","transport":"hid"}
}`

func writeDriverTestZip(t *testing.T, manifest string, files map[string]string) string {
	t.Helper()
	files["plugin.json"] = manifest
	data, _ := buildTestZip(t, files)
	path := filepath.Join(t.TempDir(), "driver.zip")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallDeviceDriverValidatesBeforePreparing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		manifest string
		expected string
		files    map[string]string
	}{
		{"missing entry", testDeviceDriverManifest, "test-driver", map[string]string{}},
		{"invalid Lua", testDeviceDriverManifest, "test-driver", map[string]string{"driver.lua": "return {"}},
		{"unexpected ID", testDeviceDriverManifest, "another-driver", map[string]string{"driver.lua": "return {}"}},
		{"reserved ID", strings.Replace(testDeviceDriverManifest, "test-driver", "pawnio", 1), "", map[string]string{"driver.lua": "return {}"}},
		{
			"name and category without a driver",
			`{"id":"test-driver","name":"Test","version":"1","platform":"any","protocolVersion":1,"category":"device-driver","frontend":"index.js"}`,
			"test-driver", map[string]string{"index.js": "// mock"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeDriverTestZip(t, tc.manifest, tc.files)
			lifecycle := DeviceDriverPackageLifecycle{
				Prepare: func(string) error { t.Fatal("prepared runtime before validating the package"); return nil },
				Finish:  func(string) error { t.Fatal("finished an invalid package"); return nil },
				Restore: func(string) error { t.Fatal("restored an untouched runtime"); return nil },
			}
			if _, err := InstallDeviceDriverFromZip(path, t.TempDir(), tc.expected, plugins.CurrentPlatform(), "3.0.0", lifecycle); err == nil {
				t.Fatal("invalid device driver ZIP was accepted")
			}
		})
	}
}

func TestDeviceDriverPackageTransaction(t *testing.T) {
	errIPC := errors.New("reload rejected")
	const newDriver = `return {connect = function() end, set_target = function() end}`
	for _, tc := range []struct {
		name            string
		installed       bool
		uninstall       bool
		prepareErr      error
		finishErr       error
		wantPhases      []string
		wantDriver      string
		wantDriverError error
	}{
		{"install", false, false, nil, nil, []string{"prepare", "finish"}, newDriver, nil},
		{"replace", true, false, nil, nil, []string{"prepare", "finish"}, newDriver, nil},
		{"uninstall", true, true, nil, nil, []string{"prepare", "finish"}, "", os.ErrNotExist},
		{"prepare rejected", true, false, errIPC, nil, []string{"prepare", "restore"}, "old", nil},
		{"install rollback", false, false, nil, errIPC, []string{"prepare", "finish", "prepare", "restore"}, "", os.ErrNotExist},
		{"replace rollback", true, false, nil, errIPC, []string{"prepare", "finish", "prepare", "restore"}, "old", nil},
		{"uninstall rollback", true, true, nil, errIPC, []string{"prepare", "finish", "restore"}, "old", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "test-driver"
			driversDir := t.TempDir()
			target := filepath.Join(driversDir, id, "driver.lua")
			if tc.installed {
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			assertDriver := func(want string, wantErr error) {
				t.Helper()
				got, err := os.ReadFile(target)
				if !errors.Is(err, wantErr) || string(got) != want {
					t.Fatalf("driver = %q, %v; want %q, %v", got, err, want, wantErr)
				}
			}

			var phases []string
			lifecycle := DeviceDriverPackageLifecycle{
				ValidateLuaSource: func(driverID, scriptName, source string) error {
					if driverID != "test-driver" || scriptName != "driver.lua" || source != newDriver {
						t.Fatalf("unexpected Lua validation request: id=%q entry=%q source=%q", driverID, scriptName, source)
					}
					return nil
				},
				Prepare: func(preparedID string) error {
					if preparedID != id {
						t.Fatalf("preparing ID %q, want %q", preparedID, id)
					}
					if len(phases) == 0 && tc.installed {
						assertDriver("old", nil)
					}
					phases = append(phases, "prepare")
					return tc.prepareErr
				},
				Finish: func(string) error {
					phases = append(phases, "finish")
					if tc.uninstall {
						assertDriver("", os.ErrNotExist)
					} else {
						assertDriver(newDriver, nil)
					}
					return tc.finishErr
				},
				Restore: func(string) error {
					phases = append(phases, "restore")
					assertDriver(tc.wantDriver, tc.wantDriverError)
					return nil
				},
			}
			var err error
			if tc.uninstall {
				_, err = UninstallDeviceDriver(driversDir, id, lifecycle)
			} else {
				zipPath := writeDriverTestZip(t, testDeviceDriverManifest, map[string]string{"driver.lua": newDriver})
				_, err = InstallDeviceDriverFromZip(zipPath, driversDir, id, plugins.CurrentPlatform(), "3.0.0", lifecycle)
			}
			if want := errors.Join(tc.prepareErr, tc.finishErr); (err == nil) != (want == nil) || (want != nil && !errors.Is(err, errIPC)) {
				t.Fatalf("transaction error = %v; want %v", err, want)
			}
			if !slices.Equal(phases, tc.wantPhases) {
				t.Fatalf("lifecycle = %v; want %v", phases, tc.wantPhases)
			}
			assertDriver(tc.wantDriver, tc.wantDriverError)
			entries, err := os.ReadDir(driversDir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != id {
					t.Errorf("transaction left temporary directory %s", entry.Name())
				}
			}
		})
	}
}

func TestInstallDeviceDriverRejectsLuaWithoutCoreValidation(t *testing.T) {
	const newDriver = `return {connect = function() end, set_target = function() end}`
	path := writeDriverTestZip(t, testDeviceDriverManifest, map[string]string{"driver.lua": newDriver})
	driversDir := t.TempDir()
	prepared := false
	_, err := InstallDeviceDriverFromZip(path, driversDir, "test-driver", plugins.CurrentPlatform(), "3.0.0", DeviceDriverPackageLifecycle{
		Prepare: func(string) error { prepared = true; return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "核心不支持") {
		t.Fatalf("error = %v; want missing Core validation error", err)
	}
	if prepared {
		t.Fatal("package lifecycle started before Core Lua validation")
	}
}

func TestInstallDeviceDriverCoreValidationRejectsBeforePrepare(t *testing.T) {
	const newDriver = `return {connect = function() end, set_target = function() end}`
	path := writeDriverTestZip(t, testDeviceDriverManifest, map[string]string{"driver.lua": newDriver})
	prepared := false
	_, err := InstallDeviceDriverFromZip(path, t.TempDir(), "test-driver", plugins.CurrentPlatform(), "3.0.0", DeviceDriverPackageLifecycle{
		ValidateLuaSource: func(_, _, _ string) error { return errors.New("old core rejected Lua validation") },
		Prepare:           func(string) error { prepared = true; return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "old core rejected") {
		t.Fatalf("error = %v; want Core rejection", err)
	}
	if prepared {
		t.Fatal("package lifecycle started after Core rejected Lua validation")
	}
}

func TestInstallDeviceDriverRejectsOversizedLuaBeforeCoreAndPrepare(t *testing.T) {
	path := writeDriverTestZip(t, testDeviceDriverManifest, map[string]string{
		"driver.lua": strings.Repeat(" ", MaxLuaDriverSourceBytes+1),
	})
	coreCalled := false
	prepareCalled := false
	_, err := InstallDeviceDriverFromZip(path, t.TempDir(), "test-driver", plugins.CurrentPlatform(), "3.0.0", DeviceDriverPackageLifecycle{
		ValidateLuaSource: func(_, _, _ string) error { coreCalled = true; return nil },
		Prepare:           func(string) error { prepareCalled = true; return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "大小限制") {
		t.Fatalf("error = %v; want Lua size limit error", err)
	}
	if coreCalled || prepareCalled {
		t.Fatalf("validation phases ran for oversized source: core=%t prepare=%t", coreCalled, prepareCalled)
	}
}

func TestUninstallDeviceDriverRejectsUnsafeTarget(t *testing.T) {
	base := t.TempDir()
	driversDir := filepath.Join(base, "device-drivers")
	pawnIO := filepath.Join(driversDir, "PawnIO")
	if err := os.MkdirAll(pawnIO, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", ".", "..", "../device-drivers", `..\device-drivers`, "C:device-drivers", "PawnIO", "pawnio", "missing"} {
		if _, err := UninstallDeviceDriver(driversDir, id, DeviceDriverPackageLifecycle{}); err == nil {
			t.Errorf("uninstall unexpectedly accepted ID %q", id)
		}
	}
	if info, err := os.Stat(pawnIO); err != nil || !info.IsDir() {
		t.Fatalf("PawnIO directory was changed: %v", err)
	}

	link := filepath.Join(driversDir, "outside-driver")
	if err := os.Symlink(base, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	if _, err := UninstallDeviceDriver(driversDir, "outside-driver", DeviceDriverPackageLifecycle{}); err == nil {
		t.Fatal("uninstall unexpectedly accepted a linked directory")
	}
	if _, err := os.Stat(pawnIO); err != nil {
		t.Fatalf("linked target was changed: %v", err)
	}
}
