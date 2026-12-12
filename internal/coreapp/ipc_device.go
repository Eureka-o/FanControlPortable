package coreapp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/deviceprofileexec"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/driverlua"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/marketplace"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func (a *CoreApp) handleDeviceIPCRequest(req ipc.Request) (ipc.Response, bool) {
	switch req.Type {
	case ipc.ReqConnect:
		success := a.ConnectDevice()
		return a.successResponse(success), true

	case ipc.ReqAutoScanDevices:
		return a.dataResponse(a.AutoScanDevices()), true

	case ipc.ReqScanDeviceCandidates:
		var params ipc.ScanDeviceCandidatesParams
		if len(req.Data) > 0 {
			if err := json.Unmarshal(req.Data, &params); err != nil {
				return a.errorResponse("解析设备扫描参数失败: " + err.Error()), true
			}
		}
		return a.dataResponse(a.ScanDeviceCandidates(params.Mode)), true

	case ipc.ReqConnectDeviceCandidate:
		var params ipc.ConnectDeviceCandidateParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析设备连接参数失败: " + err.Error()), true
		}
		success := a.ConnectDeviceCandidate(params.Candidate)
		return a.successResponse(success), true

	case ipc.ReqConnectNativeDevice:
		var params ipc.ConnectNativeDeviceParams
		if len(req.Data) > 0 {
			if err := json.Unmarshal(req.Data, &params); err != nil {
				return a.errorResponse("解析原生设备连接参数失败: " + err.Error()), true
			}
		}
		success := a.ConnectNativeDevice(params.ProfileID)
		return a.successResponse(success), true

	case ipc.ReqScanWiFiDevices:
		var params ipc.ScanWiFiDevicesParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析 WiFi 扫描参数失败: " + err.Error()), true
		}
		return a.dataResponse(a.ScanWiFiDevices(params.Mode)), true

	case ipc.ReqControlWiFiScan:
		var params ipc.ControlWiFiScanParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析 WiFi 扫描控制参数失败: " + err.Error()), true
		}
		if !a.ControlWiFiScan(params.Action) {
			return a.errorResponse("不支持的 WiFi 扫描控制动作"), true
		}
		return a.successResponse(true), true

	case ipc.ReqDisconnect:
		a.DisconnectDevice()
		return a.successResponse(true), true

	case ipc.ReqGetDeviceStatus:
		status := a.GetDeviceStatus()
		return a.dataResponse(status), true

	case ipc.ReqGetCurrentFanData:
		data := a.deviceManager.GetCurrentFanData()
		return a.dataResponse(data), true

	case ipc.ReqRefreshDeviceSettings:
		settings, err := a.RefreshDeviceSettings()
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.dataResponse(settings), true

	case ipc.ReqTransferDeviceImage:
		var params ipc.TransferDeviceImageParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析黑鲨屏幕图片参数失败: " + err.Error()), true
		}
		if err := a.TransferDeviceImage(params); err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.successResponse(true), true

	case ipc.ReqScanBLEDevices:
		var params types.BLEScanParams
		if len(req.Data) > 0 {
			if err := json.Unmarshal(req.Data, &params); err != nil {
				return a.errorResponse("解析蓝牙扫描参数失败: " + err.Error()), true
			}
		}
		devices, err := deviceprofileexec.ScanBLEDevices(params)
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.dataResponse(devices), true

	case ipc.ReqProbeBLEGATT:
		var params types.BLEGATTProbeParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析蓝牙 GATT 探测参数失败: " + err.Error()), true
		}
		result, err := deviceprofileexec.ProbeBLEGATT(params)
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.dataResponse(result), true

	case ipc.ReqListSerialPorts:
		ports, err := deviceprofileexec.ListSerialPorts()
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.dataResponse(ports), true

	case ipc.ReqValidateLuaDriverSource:
		var params ipc.ValidateLuaDriverSourceParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析 Lua 设备驱动校验参数失败: " + err.Error()), true
		}
		if err := marketplace.ValidateDeviceDriverPackageID(strings.TrimSpace(params.DriverID)); err != nil {
			return a.errorResponse(err.Error()), true
		}
		if strings.TrimSpace(params.ScriptName) == "" {
			return a.errorResponse("Lua 设备驱动入口不能为空"), true
		}
		if err := driverlua.ValidateSource(params.Source, params.ScriptName); err != nil {
			return a.errorResponse("设备驱动脚本校验失败: " + err.Error()), true
		}
		return a.successResponse(true), true

	case ipc.ReqGetDeviceDrivers:
		if a.driverManager != nil {
			a.driverManager.RefreshExternal()
		}
		return a.dataResponse(a.GetDeviceDrivers()), true

	case ipc.ReqSetDeviceDriverEnabled:
		var params ipc.SetDeviceDriverEnabledParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析设备驱动开关参数失败: " + err.Error()), true
		}
		updated, err := a.SetDeviceDriverEnabled(params.DriverID, params.Enabled)
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.dataResponse(updated), true

	case ipc.ReqGetActiveDeviceDriver:
		return a.dataResponse(a.ActiveDeviceDriverContext()), true

	case ipc.ReqSaveDeviceDriverSettings:
		var params ipc.SaveDeviceDriverSettingsParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析设备驱动设置参数失败: " + err.Error()), true
		}
		applied, err := a.SaveDeviceDriverSettings(params.DriverID, params.Endpoint, params.InstanceVersion, params.Settings)
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.dataResponse(ipc.SaveDeviceDriverSettingsResult{
			Saved:                 true,
			AppliedToActiveDevice: applied,
		}), true

	case ipc.ReqGetHardwareRecommendations:
		return a.dataResponse(a.GetHardwareRecommendations()), true

	case ipc.ReqSyncHardwareFingerprints:
		var params ipc.SyncHardwareFingerprintsParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析硬件指纹同步参数失败: " + err.Error()), true
		}
		var entries []driver.HardwareFingerprintEntry
		if len(params.Entries) > 0 {
			if err := json.Unmarshal(params.Entries, &entries); err != nil {
				return a.errorResponse("解析硬件指纹列表失败: " + err.Error()), true
			}
		}
		a.UpdateHardwareFingerprintCatalog(entries)
		return a.dataResponse(a.GetHardwareRecommendations()), true

	case ipc.ReqPrepareDeviceDriverHotReload:
		var params ipc.DeviceDriverIDParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析设备驱动热重载准备参数失败: " + err.Error()), true
		}
		id := strings.TrimSpace(params.DriverID)
		if err := marketplace.ValidateDeviceDriverPackageID(id); err != nil {
			return a.errorResponse(err.Error()), true
		}
		if _, builtin := findBuiltinNativeDriver(id); builtin || a.driverManager == nil {
			return a.errorResponse("设备驱动不可替换"), true
		}
		a.deviceDriverConnectMu.Lock()
		defer a.deviceDriverConnectMu.Unlock()
		if a.reloadingDeviceDrivers == nil {
			a.reloadingDeviceDrivers = make(map[string]bool)
		}
		a.reloadingDeviceDrivers[id] = true
		a.RevokePluginDriver(id, "driver-hot-reload-prepare")
		a.driverManager.StopExternalSidecarRunner(id)
		return a.successResponse(true), true

	case ipc.ReqFinishDeviceDriverHotReload:
		var params ipc.FinishDeviceDriverHotReloadParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析设备驱动热重载完成参数失败: " + err.Error()), true
		}
		id := strings.TrimSpace(params.DriverID)
		if err := marketplace.ValidateDeviceDriverPackageID(id); err != nil {
			return a.errorResponse(err.Error()), true
		}
		if _, builtin := findBuiltinNativeDriver(id); builtin || a.driverManager == nil || a.configManager == nil {
			return a.errorResponse("设备驱动不可替换"), true
		}
		a.deviceDriverConnectMu.Lock()
		err := a.driverManager.ReloadExternalPlugin(id, func(did string) {
			a.RevokePluginDriver(did, "driver-hot-reload-commit")
		}, nil)
		if err == nil && params.AutoEnable {
			_, err = a.setDeviceDriverEnabledWithOptions(id, true, false)
		}
		delete(a.reloadingDeviceDrivers, id)
		a.deviceDriverConnectMu.Unlock()
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		_, _, _, installed := a.driverManager.GetExternalManifest(id)
		if !installed || !a.isDeviceDriverEnabled(a.configManager.Get(), id) {
			return a.successResponse(false), true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		connected := a.tryConnectOnlyDeviceDriver(ctx, id, params.PreemptIfBusy)
		if connected {
			a.safeGo("hot-reload-driver-monitor", a.startTemperatureMonitoring)
		}
		return a.successResponse(connected), true

	case ipc.ReqConnectDeviceDriver:
		var params ipc.DeviceDriverIDParams
		if err := json.Unmarshal(req.Data, &params); err != nil {
			return a.errorResponse("解析连接设备驱动参数失败: " + err.Error()), true
		}
		ok, err := a.ConnectDeviceDriver(context.Background(), params.DriverID)
		if err != nil {
			return a.errorResponse(err.Error()), true
		}
		return a.successResponse(ok), true

	default:
		return ipc.Response{}, false
	}
}
