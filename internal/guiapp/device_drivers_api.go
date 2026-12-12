package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/config"
	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/marketplace"
	"github.com/Eureka-o/FanControlPortable/internal/plugins"
	"github.com/Eureka-o/FanControlPortable/internal/version"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// ManagedDeviceDriverState mirrors CoreApp's ManagedDeviceDriverInfo for Wails bindings.
type ManagedDeviceDriverState struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Vendor          string                `json:"vendor,omitempty"`
	DeviceFamily    string                `json:"deviceFamily,omitempty"`
	Transport       string                `json:"transport,omitempty"`
	Source          string                `json:"source"`
	Runtime         string                `json:"runtime,omitempty"`
	Version         string                `json:"version,omitempty"`
	Description     string                `json:"description,omitempty"`
	ControlUnit     string                `json:"controlUnit,omitempty"`
	TelemetryUnit   string                `json:"telemetryUnit,omitempty"`
	Capabilities    []string              `json:"capabilities,omitempty"`
	Enabled         bool                  `json:"enabled"`
	CanDisable      bool                  `json:"canDisable"`
	CanUninstall    bool                  `json:"canUninstall"`
	Connected       bool                  `json:"connected"`
	Endpoint        string                `json:"endpoint,omitempty"`
	FirmwareVersion string                `json:"firmwareVersion,omitempty"`
	InstanceVersion uint64                `json:"instanceVersion,omitempty"`
	Supported       bool                  `json:"supported"`
	Reason          string                `json:"reason,omitempty"`
	SettingsSchema  []driver.SettingField `json:"settingsSchema,omitempty"`
}

// ActiveDeviceDriverState mirrors CoreApp's ActiveDeviceDriverView for Wails bindings.
type ActiveDeviceDriverState struct {
	Active          bool                  `json:"active"`
	DriverID        string                `json:"driverId,omitempty"`
	DisplayName     string                `json:"displayName,omitempty"`
	FirmwareVersion string                `json:"firmwareVersion,omitempty"`
	Endpoint        string                `json:"endpoint,omitempty"`
	InstanceVersion uint64                `json:"instanceVersion,omitempty"`
	ControlUnit        string                `json:"controlUnit,omitempty"`
	TelemetryUnit      string                `json:"telemetryUnit,omitempty"`
	MinActiveTarget    int                   `json:"minActiveTarget,omitempty"`
	MaxTarget          int                   `json:"maxTarget,omitempty"`
	SupportsZeroTarget bool                  `json:"supportsZeroTarget,omitempty"`
	SettingsSchema     []driver.SettingField `json:"settingsSchema,omitempty"`
	SavedSettings      map[string]any        `json:"savedSettings,omitempty"`
}

func decodeDeviceDriversResponse(resp *ipc.Response) ([]ManagedDeviceDriverState, error) {
	if resp == nil {
		return nil, fmt.Errorf("empty ipc response")
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	var list []ManagedDeviceDriverState
	if err := json.Unmarshal(resp.Data, &list); err != nil {
		return nil, fmt.Errorf("decode device drivers: %w", err)
	}
	if list == nil {
		return []ManagedDeviceDriverState{}, nil
	}
	return list, nil
}

// GetDeviceDrivers returns all built-in native drivers and installed external device drivers.
func (a *App) GetDeviceDrivers() ([]ManagedDeviceDriverState, error) {
	resp, err := a.sendRequest(ipc.ReqGetDeviceDrivers, nil)
	if err != nil {
		return nil, err
	}
	return decodeDeviceDriversResponse(resp)
}

// SetDeviceDriverEnabled enables or disables a built-in native driver or external device driver.
func (a *App) SetDeviceDriverEnabled(driverID string, enabled bool) ([]ManagedDeviceDriverState, error) {
	resp, err := a.sendRequest(ipc.ReqSetDeviceDriverEnabled, ipc.SetDeviceDriverEnabledParams{
		DriverID: driverID,
		Enabled:  enabled,
	})
	if err != nil {
		return nil, err
	}
	return decodeDeviceDriversResponse(resp)
}

// GetActiveDeviceDriver returns the active primary device driver's identity, instanceVersion, and settings schema.
func (a *App) GetActiveDeviceDriver() (*ActiveDeviceDriverState, error) {
	resp, err := a.sendRequest(ipc.ReqGetActiveDeviceDriver, nil)
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	var out ActiveDeviceDriverState
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		return nil, fmt.Errorf("decode active device driver: %w", err)
	}
	return &out, nil
}

// SaveDeviceDriverSettings persists driver defaults and applies them to the active device if endpoint/instanceVersion match.
func (a *App) SaveDeviceDriverSettings(driverID, endpoint string, instanceVersion uint64, settings map[string]any) (*ipc.SaveDeviceDriverSettingsResult, error) {
	resp, err := a.sendRequest(ipc.ReqSaveDeviceDriverSettings, ipc.SaveDeviceDriverSettingsParams{
		DriverID:        driverID,
		Endpoint:        endpoint,
		InstanceVersion: instanceVersion,
		Settings:        settings,
	})
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	var out ipc.SaveDeviceDriverSettingsResult
	if len(resp.Data) > 0 {
		_ = json.Unmarshal(resp.Data, &out)
	} else {
		out.Saved = true
	}
	return &out, nil
}

// GetHardwareRecommendations returns driver recommendations for currently attached unmatched hardware.
func (a *App) GetHardwareRecommendations() ([]driver.HardwareRecommendation, error) {
	resp, err := a.sendRequest(ipc.ReqGetHardwareRecommendations, nil)
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	var out []driver.HardwareRecommendation
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		return nil, fmt.Errorf("decode hardware recommendations: %w", err)
	}
	if out == nil {
		return []driver.HardwareRecommendation{}, nil
	}
	return out, nil
}

func (a *App) hasConnectedCooler() bool {
	a.mutex.Lock()
	connected := a.isConnected
	a.mutex.Unlock()
	return connected
}

// ConnectDeviceDriver explicitly enables and switches connection to the specified device driver.
func (a *App) ConnectDeviceDriver(driverID string) (bool, error) {
	resp, err := a.sendRequest(ipc.ReqConnectDeviceDriver, ipc.DeviceDriverIDParams{DriverID: strings.TrimSpace(driverID)})
	if err != nil {
		return false, err
	}
	if !resp.Success {
		return false, fmt.Errorf("%s", resp.Error)
	}
	return true, nil
}

// InstallMarketplaceDriver downloads, verifies SHA256, and installs an external package into <installDir>/device-drivers/.
// When downloadURL is empty, it automatically resolves the entry from the active marketplace catalog.
func (a *App) InstallMarketplaceDriver(driverID, downloadURL, expectedSHA256 string) (*marketplace.InstallResult, error) {
	id := strings.TrimSpace(driverID)
	if err := marketplace.ValidateDeviceDriverPackageID(id); err != nil {
		return nil, err
	}
	resolvedURL := strings.TrimSpace(downloadURL)
	resolvedSHA := strings.TrimSpace(expectedSHA256)
	if resolvedURL == "" {
		catalog, catErr := a.FetchMarketplaceCatalog("")
		if catErr != nil {
			return nil, fmt.Errorf("无法获取设备驱动目录（%v），请检查网络或使用「导入离线包」安装", catErr)
		}
		candidates := make([]marketplace.CatalogPluginView, 0, len(catalog.Drivers)+len(catalog.Plugins))
		candidates = append(candidates, catalog.Drivers...)
		candidates = append(candidates, catalog.Plugins...)
		for _, item := range candidates {
			if item.ID == id {
				if !item.Compatible {
					reason := strings.TrimSpace(item.Reason)
					if reason == "" {
						reason = "驱动与当前版本不兼容"
					}
					return nil, fmt.Errorf("%s", reason)
				}
				resolvedURL = strings.TrimSpace(item.DownloadURL)
				resolvedSHA = strings.TrimSpace(item.SHA256)
				break
			}
		}
		if resolvedURL == "" {
			return nil, fmt.Errorf("未在驱动目录中找到 %s，请尝试刷新目录或使用「导入离线包」安装", id)
		}
	}

	a.emitMarketplaceProgress(marketplace.ProgressEvent{
		Kind:    "driver",
		ID:      id,
		Stage:   "downloading",
		Percent: 0,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	zipPath, _, cleanup, err := marketplace.DownloadAndVerify(
		ctx,
		resolvedURL,
		resolvedSHA,
		a.marketplaceHTTPClientFactory(3*time.Minute),
		func(received, total int64) {
			pct := 0
			if total > 0 {
				pct = int(received * 90 / total)
			}
			a.emitMarketplaceProgress(marketplace.ProgressEvent{
				Kind:     "driver",
				ID:       id,
				Stage:    "downloading",
				Percent:  pct,
				Received: received,
				Total:    total,
			})
		},
	)
	if err != nil {
		a.emitMarketplaceProgress(marketplace.ProgressEvent{
			Kind:    "driver",
			ID:      id,
			Stage:   "error",
			Percent: -1,
			Message: err.Error(),
		})
		return nil, err
	}
	defer cleanup()

	a.emitMarketplaceProgress(marketplace.ProgressEvent{
		Kind:    "driver",
		ID:      id,
		Stage:   "extracting",
		Percent: 95,
	})

	result, err := a.installDeviceDriverPackage(zipPath, id)
	if err != nil {
		a.emitMarketplaceProgress(marketplace.ProgressEvent{
			Kind:    "driver",
			ID:      id,
			Stage:   "error",
			Percent: -1,
			Message: err.Error(),
		})
		return nil, err
	}
	a.emitMarketplaceProgress(marketplace.ProgressEvent{
		Kind:    "driver",
		ID:      result.ID,
		Stage:   "done",
		Percent: 100,
		Message: result.Message,
	})
	return result, nil
}

// UninstallDeviceDriver removes an installed external package from <installDir>/device-drivers/.
func (a *App) UninstallDeviceDriver(driverID string, removeData bool) (*marketplace.InstallResult, error) {
	id := strings.TrimSpace(driverID)
	if err := marketplace.ValidateDeviceDriverPackageID(id); err != nil {
		return nil, err
	}
	_, driversDir, _, configDir := a.resolveMarketplaceDirs()
	lifecycle, _ := a.deviceDriverPackageLifecycle(false)
	if removeData {
		finish := lifecycle.Finish
		lifecycle.Finish = func(id string) error {
			if err := finish(id); err != nil {
				return err
			}
			if err := driver.DeleteDriverSettings(configDir, id); err != nil {
				return fmt.Errorf("删除设备驱动设置失败: %w", err)
			}
			return nil
		}
	}
	return marketplace.UninstallDeviceDriver(driversDir, id, lifecycle)
}

// ImportDeviceDriverPackage selects a local ZIP or installs zipPath into <installDir>/device-drivers/.
func (a *App) ImportDeviceDriverPackage(zipPath string) (*marketplace.InstallResult, error) {
	selected := strings.TrimSpace(zipPath)
	if selected == "" {
		if a.ctx == nil {
			return nil, fmt.Errorf("窗口上下文尚未就绪")
		}
		chosen, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
			Title: "选择设备驱动包 (.zip)",
			Filters: []runtime.FileFilter{
				{DisplayName: "FanControl 设备驱动包 (*.zip)", Pattern: "*.zip"},
			},
		})
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(chosen) == "" {
			return nil, nil
		}
		selected = chosen
	}

	return a.installDeviceDriverPackage(selected, "")
}

func (a *App) installDeviceDriverPackage(zipPath, expectedID string) (*marketplace.InstallResult, error) {
	driversDir := config.DeviceDriversDir(config.GetInstallDir())
	lifecycle, connection := a.deviceDriverPackageLifecycle(true)
	result, err := marketplace.InstallDeviceDriverFromZip(zipPath, driversDir, expectedID, plugins.CurrentPlatform(), version.Get(), lifecycle)
	if err != nil {
		return nil, err
	}
	result.ConnectedImmediately = connection.connected
	result.ActiveDeviceBusy = connection.busy && !connection.connected
	return result, nil
}

type deviceDriverPackageConnection struct {
	busy      bool
	connected bool
}

func (a *App) deviceDriverPackageLifecycle(installing bool) (marketplace.DeviceDriverPackageLifecycle, *deviceDriverPackageConnection) {
	connection := &deviceDriverPackageConnection{}
	var snapshotTaken, needsRestore, finishing bool
	var previouslyInstalled, previouslyDisabled bool

	finish := func(id string, autoEnable bool) (bool, error) {
		return decodeDeviceDriverIPCResult(a.sendRequest(ipc.ReqFinishDeviceDriverHotReload, ipc.FinishDeviceDriverHotReloadParams{
			DriverID:   id,
			AutoEnable: autoEnable,
		}))
	}
	return marketplace.DeviceDriverPackageLifecycle{
		ValidateLuaSource: func(driverID, scriptName, source string) error {
			resp, err := a.sendRequest(ipc.ReqValidateLuaDriverSource, ipc.ValidateLuaDriverSourceParams{
				DriverID:   driverID,
				ScriptName: scriptName,
				Source:     source,
			})
			if err != nil {
				return err
			}
			if resp == nil {
				return fmt.Errorf("核心未返回 Lua 设备驱动校验结果")
			}
			if !resp.Success {
				return fmt.Errorf("%s", resp.Error)
			}
			return nil
		},
		Prepare: func(id string) error {
			if !snapshotTaken {
				drivers, err := a.GetDeviceDrivers()
				if err != nil {
					return err
				}
				connection.busy = a.hasConnectedCooler()
				for _, state := range drivers {
					if state.ID == id {
						previouslyInstalled = true
						if !state.CanUninstall {
							return fmt.Errorf("无法替换或卸载内置驱动: %s", id)
						}
						previouslyDisabled = state.Supported && !state.Enabled
						if state.Connected {
							connection.busy = false
						}
					}
				}
				snapshotTaken = true
			}

			resp, err := a.sendRequest(ipc.ReqPrepareDeviceDriverHotReload, ipc.DeviceDriverIDParams{DriverID: id})
			// A lost response leaves the runtime state uncertain even though the files have not moved.
			needsRestore = needsRestore || err != nil || resp == nil || resp.Success
			prepared, err := decodeDeviceDriverIPCResult(resp, err)
			if err != nil {
				return fmt.Errorf("准备驱动热重载失败: %w", err)
			}
			if !prepared {
				return fmt.Errorf("核心未确认驱动热重载准备: %s", id)
			}
			return nil
		},
		Finish: func(id string) error {
			finishing = true
			connected, err := finish(id, driverPackageShouldAutoEnable(installing, previouslyInstalled, previouslyDisabled))
			if err != nil {
				return fmt.Errorf("完成驱动热重载失败: %w", err)
			}
			connection.connected = connected
			return nil
		},
		Restore: func(id string) error {
			if !needsRestore {
				return nil
			}
			var settingsErr error
			if installing && finishing && previouslyDisabled {
				_, settingsErr = a.SetDeviceDriverEnabled(id, false)
			}
			_, err := finish(id, false)
			if err != nil || settingsErr != nil {
				return fmt.Errorf("恢复驱动运行状态失败: %w", errors.Join(settingsErr, err))
			}
			return nil
		},
	}, connection
}

func driverPackageShouldAutoEnable(installing, previouslyInstalled, previouslyDisabled bool) bool {
	return installing && (!previouslyInstalled || !previouslyDisabled)
}

func decodeDeviceDriverIPCResult(resp *ipc.Response, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	if resp == nil {
		return false, fmt.Errorf("核心未返回设备驱动状态")
	}
	if !resp.Success {
		return false, fmt.Errorf("%s", resp.Error)
	}
	var result *bool
	if err := json.Unmarshal(resp.Data, &result); err != nil {
		return false, fmt.Errorf("解析设备驱动 IPC 结果失败: %w", err)
	}
	if result == nil {
		return false, fmt.Errorf("核心返回空的设备驱动状态")
	}
	return *result, nil
}

// OpenDriversFolder opens <install-dir>/device-drivers in the OS file manager.
func (a *App) OpenDriversFolder() error {
	dir := config.DeviceDriversDir(config.GetInstallDir())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		guiLogger.Warnf("创建驱动文件夹失败: %v", err)
	}

	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", dir)
	case "darwin":
		cmd = exec.Command("open", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开驱动文件夹失败: %w", err)
	}
	return nil
}
