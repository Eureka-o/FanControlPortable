package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/appmeta"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func mergeTemperatureMetadata(previous, incoming types.TemperatureData) types.TemperatureData {
	merged := incoming
	if merged.CpuSensors == nil {
		merged.CpuSensors = previous.CpuSensors
	}
	if merged.GpuSensors == nil {
		merged.GpuSensors = previous.GpuSensors
	}
	if merged.CpuPowerSensors == nil {
		merged.CpuPowerSensors = previous.CpuPowerSensors
	}
	if merged.GpuPowerSensors == nil {
		merged.GpuPowerSensors = previous.GpuPowerSensors
	}
	if merged.GpuDevices == nil {
		merged.GpuDevices = previous.GpuDevices
	}
	if merged.CpuModel == "" {
		merged.CpuModel = previous.CpuModel
	}
	if merged.GpuModel == "" {
		merged.GpuModel = previous.GpuModel
	}
	if merged.SelectedGpuDevice == "" {
		merged.SelectedGpuDevice = previous.SelectedGpuDevice
	}
	if merged.GPUReadState == "" {
		merged.GPUReadState = previous.GPUReadState
	}
	return merged
}

func coreServiceUnavailableMessage(detail string) string {
	if detail == "" {
		return fmt.Sprintf("核心服务不可用。请检查 %s 是否仍在安装目录中，或是否被安全软件隔离。", appmeta.CoreExecutableName)
	}
	return fmt.Sprintf("核心服务不可用：%s。请检查 %s 是否仍在安装目录中，或是否被安全软件隔离。", detail, appmeta.CoreExecutableName)
}

func (a *App) emitCoreServiceError(detail string) {
	a.emit("core-service-error", coreServiceUnavailableMessage(detail))
}

func (a *App) emitCoreServiceOK() {
	a.emit("core-service-ok", nil)
}

func decodeDeviceConnectedPayload(data json.RawMessage) (map[string]any, error) {
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// handleCoreEvent 处理核心服务推送的事件
func (a *App) handleCoreEvent(event ipc.Event) {
	if a == nil || (a.ctx == nil && a.emitEvent == nil) {
		return
	}

	hidden := a.windowHidden.Load()

	switch event.Type {
	case ipc.EventFanDataUpdate:
		var fanData types.FanData
		if err := json.Unmarshal(event.Data, &fanData); err == nil {
			a.mutex.Lock()
			copied := fanData
			a.latestFanData = &copied
			a.mutex.Unlock()
			if hidden {
				a.telemetryDirty.Store(true)
				return
			}
			a.emit("fan-data-update", fanData)
		}

	case ipc.EventBlackSharkHostEffects:
		// 主机侧灯效状态：核心推、界面订阅，取代界面每秒轮询。
		var hostFx types.BlackSharkHostEffects
		if err := json.Unmarshal(event.Data, &hostFx); err == nil {
			a.mutex.Lock()
			copied := hostFx
			a.latestHostEffects = &copied
			a.mutex.Unlock()
			if hidden {
				a.telemetryDirty.Store(true)
				return
			}
			a.emit("blackshark-host-effects", hostFx)
		}

	case ipc.EventBlackSharkConnectionSnapshot:
		// 连接后取到的设备现状：核心推、界面订阅，取代界面只在"连上"瞬间读一次缓存
		// （那次读发生在快照落盘之前，拿到的是上一次连接留下的值）。
		// 载荷必须整包转发：rgb 给灯效页铺设备真值，info.switches 给开关区吃权威开关态
		// （LCD 屏保恢复、写入失败回退都依赖这条推送到达）。
		var payload map[string]any
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.emit("blackshark-connection-snapshot", payload)
		}

	case ipc.EventPowerStatusUpdate:
		var payload ipc.PowerStatusPayload
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.onBattery.Store(payload.OnBattery)
			a.syncProcessEcoQoS()
			a.emit("power-status-update", payload)
		}

	case ipc.EventTemperatureUpdate:
		var temp types.TemperatureData
		if err := json.Unmarshal(event.Data, &temp); err == nil {
			a.mutex.Lock()
			temp = mergeTemperatureMetadata(a.currentTemp, temp)
			a.currentTemp = temp
			a.mutex.Unlock()
			if hidden {
				a.telemetryDirty.Store(true)
				return
			}
			a.emit("temperature-update", temp)
		}

	case ipc.EventTemperatureHistoryUpdate:
		if hidden {
			a.historyDirty.Store(true)
			return
		}
		var point types.TemperatureHistoryPoint
		if err := json.Unmarshal(event.Data, &point); err == nil {
			a.emit("temperature-history-update", point)
		}

	case ipc.EventScreenImageTransferProgress:
		// 屏幕图片传输进度：核心推（设备层每 16 帧一次），图传弹窗的进度条订阅它。
		// 注意这里是个白名单 switch —— 新事件不加分支就会被静默丢掉（前端只会停在 0%）。
		a.lastImageTransferNs.Store(time.Now().UnixNano())
		var progress struct {
			Sent  int `json:"sent"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal(event.Data, &progress); err == nil {
			a.emit("screen-image-transfer-progress", progress)
		}

	case ipc.EventDeviceConnected:
		deviceInfo, err := decodeDeviceConnectedPayload(event.Data)
		if err != nil {
			guiLogger.Errorf("解析设备连接事件失败: %v", err)
			return
		}
		a.mutex.Lock()
		a.isConnected = true
		a.mutex.Unlock()
		a.emit("device-connected", deviceInfo)

	case ipc.EventDeviceDisconnected:
		a.mutex.Lock()
		a.isConnected = false
		a.mutex.Unlock()
		a.emit("device-disconnected", nil)

	case ipc.EventDeviceError:
		var errMsg string
		json.Unmarshal(event.Data, &errMsg)
		a.emit("device-error", errMsg)

	case ipc.EventConfigUpdate:
		var cfg types.AppConfig
		if err := json.Unmarshal(event.Data, &cfg); err == nil {
			a.emit("config-update", cfg)
		}

	case ipc.EventSystemResume:
		var payload map[string]any
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.emit("system-resume", payload)
		}

	case ipc.EventHotkeyTriggered:
		var payload map[string]any
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.emit("hotkey-triggered", payload)
		}

	case ipc.EventLegionPowerModeUpdate:
		var payload map[string]any
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.emit("legion-power-mode-update", payload)
		}

	case ipc.EventPluginsUpdate:
		var payload json.RawMessage
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.emit("plugins-update", payload)
		}

	case ipc.EventPluginEvent:
		var payload json.RawMessage
		if err := json.Unmarshal(event.Data, &payload); err == nil {
			a.emit("plugin-event", payload)
		}

	case ipc.EventHealthPing:
		if hidden {
			return
		}
		var timestamp int64
		json.Unmarshal(event.Data, &timestamp)
		a.emit("health-ping", timestamp)

	case ipc.EventHeartbeat:
		if hidden {
			return
		}
		var timestamp int64
		json.Unmarshal(event.Data, &timestamp)
		a.emit("heartbeat", timestamp)

	case "show-window":
		a.ShowWindow()

	case "quit":
		a.QuitApp()
	}
}

// sendRequest 发送请求到核心服务
func (a *App) sendRequest(reqType ipc.RequestType, data any) (*ipc.Response, error) {
	return a.sendRequestWithTimeout(reqType, data, 10*time.Second)
}

func ipcRequestRetryable(reqType ipc.RequestType) bool {
	switch reqType {
	case ipc.ReqGetDeviceStatus, ipc.ReqGetCurrentFanData, ipc.ReqRefreshDeviceSettings,
		ipc.ReqGetConfig, ipc.ReqGetFanCurve, ipc.ReqGetDeviceProfiles,
		ipc.ReqGetSupportedDeviceProfiles, ipc.ReqGetUserDeviceProfiles,
		ipc.ReqExportDeviceProfiles, ipc.ReqGetFanCurveProfiles,
		ipc.ReqExportFanCurveProfiles, ipc.ReqGetAvailableGears,
		ipc.ReqGetTemperature, ipc.ReqGetTemperatureHistory,
		ipc.ReqTestTemperatureReading, ipc.ReqGetBridgeProgramStatus,
		ipc.ReqSetSensorCatalogActive,
		ipc.ReqCheckWindowsAutoStart, ipc.ReqIsRunningAsAdmin,
		ipc.ReqGetAutoStartMethod, ipc.ReqGetDebugInfo, ipc.ReqGetBlackSharkInfo,
		ipc.ReqExportDiagnostics, ipc.ReqGetDeviceDebugFrames,
		ipc.ReqPing, ipc.ReqIsAutoStartLaunch:
		return true
	default:
		return false
	}
}

func (a *App) connectIPCLocked() error {
	a.ipcClient.SetEventHandler(a.handleCoreEvent)
	if a.ipcClient.IsConnected() {
		return nil
	}
	if !EnsureCoreServiceRunning() {
		return fmt.Errorf("核心服务未运行且启动失败")
	}
	if err := a.ipcClient.Connect(); err != nil {
		return err
	}
	if a.windowHidden.Load() {
		a.syncCoreVisibilityAsync(false)
	}
	return nil
}

func (a *App) ensureIPCConnected() error {
	a.ipcReconnectMutex.Lock()
	defer a.ipcReconnectMutex.Unlock()
	return a.connectIPCLocked()
}

func (a *App) recoverIPCConnection(failedGeneration uint64) error {
	a.ipcReconnectMutex.Lock()
	defer a.ipcReconnectMutex.Unlock()
	a.ipcClient.CloseGeneration(failedGeneration)
	return a.connectIPCLocked()
}

func (a *App) sendRequestWithTimeout(reqType ipc.RequestType, data any, timeout time.Duration) (*ipc.Response, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if reqType != ipc.ReqPing && reqType != ipc.ReqSetClientVisibility {
		a.lastUserActivityNs.Store(time.Now().UnixNano())
	}
	if !a.ipcClient.IsConnected() {
		if err := a.ensureIPCConnected(); err != nil {
			wrapped := fmt.Errorf("未连接到核心服务: %v", err)
			a.emitCoreServiceError(wrapped.Error())
			return nil, wrapped
		}
		a.emitCoreServiceOK()
	}

	resp, requestGeneration, err := a.ipcClient.SendRequestWithTimeoutGeneration(reqType, data, timeout)
	if err == nil {
		a.emitCoreServiceOK()
		return resp, nil
	}

	// 请求超时但连接保持不动：不重连也不重放，因为核心可能仍在执行该请求。
	if errors.Is(err, ipc.ErrRequestTimeout) {
		guiLogger.Warnf("IPC 请求超时（连接保持不动，不重连也不重放）: %v", err)
		a.emitCoreServiceOK() // 连接是好的，别让界面显示"核心服务异常"
		return nil, err
	}

	guiLogger.Warnf("IPC 请求失败，尝试重新连接核心服务后重试: %v", err)
	if connectErr := a.recoverIPCConnection(requestGeneration); connectErr != nil {
		wrapped := fmt.Errorf("重新连接核心服务失败: %v；原始错误: %v", connectErr, err)
		a.emitCoreServiceError(wrapped.Error())
		return nil, wrapped
	}
	if !ipcRequestRetryable(reqType) {
		wrapped := fmt.Errorf("IPC 请求 %s 可能已执行但响应丢失；已恢复核心连接，为避免重复写入未自动重放: %v", reqType, err)
		a.emitCoreServiceOK()
		return nil, wrapped
	}

	resp, err = a.ipcClient.SendRequestWithTimeout(reqType, data, timeout)
	if err != nil {
		a.emitCoreServiceError(err.Error())
		return nil, err
	}
	a.emitCoreServiceOK()
	return resp, nil
}
