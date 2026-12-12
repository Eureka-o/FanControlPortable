package coreapp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/config"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/plugins"
)

func TestDriverHotReloadInstallsWithoutClaimingAbsentHardwareConnected(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	app.configManager.Load(false)
	root := config.DeviceDriversDir(t.TempDir())
	installTestHKCLuaDriver(t, root)
	app.driverManager = plugins.NewManager(nil)
	app.driverManager.SetOnlyDeviceDrivers(true)
	app.driverManager.SetPluginsDir(root, "3.1.0")
	app.customHIDProvider = &fakeCoreHIDProvider{}

	const id = "driver-hkc-f50pro"
	request := func(kind ipc.RequestType, params any) ipc.Response {
		t.Helper()
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		res, handled := app.handleDeviceIPCRequest(ipc.Request{Type: kind, Data: data})
		if !handled || !res.Success {
			t.Fatalf("%s failed: %+v", kind, res)
		}
		return res
	}
	request(ipc.ReqPrepareDeviceDriverHotReload, ipc.DeviceDriverIDParams{DriverID: id})
	if !app.reloadingDeviceDrivers[id] {
		t.Fatal("driver probing was not paused during replacement")
	}
	res := request(ipc.ReqFinishDeviceDriverHotReload, ipc.FinishDeviceDriverHotReloadParams{
		DriverID: id, AutoEnable: true,
	})
	if string(res.Data) != "false" || app.hasActivePluginDriver() {
		t.Fatalf("reported disconnected hardware as connected: %s", res.Data)
	}
	if app.reloadingDeviceDrivers[id] || !app.configManager.Get().DeviceDrivers[id] {
		t.Fatal("driver did not finish reload enabled and available for probing")
	}
}

func TestValidateLuaDriverSourceIPCCompilesOnlySource(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	request := func(params ipc.ValidateLuaDriverSourceParams) ipc.Response {
		t.Helper()
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		res, handled := app.handleDeviceIPCRequest(ipc.Request{Type: ipc.ReqValidateLuaDriverSource, Data: data})
		if !handled {
			t.Fatal("Lua validation request was not handled")
		}
		return res
	}

	valid := request(ipc.ValidateLuaDriverSourceParams{
		DriverID: "test-driver", ScriptName: "driver.lua",
		Source: `return {connect = function() end, set_target = function() end}`,
	})
	if !valid.Success {
		t.Fatalf("valid Lua source rejected: %+v", valid)
	}
	invalid := request(ipc.ValidateLuaDriverSourceParams{
		DriverID: "test-driver", ScriptName: "driver.lua", Source: "return {",
	})
	if invalid.Success || !strings.Contains(invalid.Error, "脚本校验失败") {
		t.Fatalf("invalid Lua source response = %+v", invalid)
	}
	badID := request(ipc.ValidateLuaDriverSourceParams{
		DriverID: "../outside", ScriptName: "driver.lua", Source: "return {}",
	})
	if badID.Success {
		t.Fatal("invalid driver ID was accepted")
	}
}
