package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// InstallMarketplaceDriver downloads, verifies SHA256, and installs an external device driver package into <installDir>/drivers/.
// When downloadURL is empty, it automatically resolves the entry from the active marketplace catalog.
func (a *App) InstallMarketplaceDriver(driverID, downloadURL, expectedSHA256 string) (*marketplace.InstallResult, error) {
	_, driversDir, _, _ := a.resolveMarketplaceDirs()
	id := strings.TrimSpace(driverID)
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

	activeBeforeInstall := a.hasConnectedCooler()
	_, _ = a.sendRequest(ipc.ReqPrepareDeviceDriverHotReload, ipc.DeviceDriverIDParams{DriverID: id})

	result, err := marketplace.InstallPluginFromZip(
		zipPath,
		driversDir,
		id,
		plugins.CurrentPlatform(),
		version.Get(),
		false,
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
	result.Kind = "driver"
	result.ActiveDeviceBusy = activeBeforeInstall
	result.ConnectedImmediately = !activeBeforeInstall

	_, _ = a.sendRequest(ipc.ReqFinishDeviceDriverHotReload, ipc.FinishDeviceDriverHotReloadParams{
		DriverID:      result.ID,
		AutoEnable:    true,
		PreemptIfBusy: !activeBeforeInstall,
	})

	a.emitMarketplaceProgress(marketplace.ProgressEvent{
		Kind:    "driver",
		ID:      result.ID,
		Stage:   "done",
		Percent: 100,
		Message: result.Message,
	})
	return result, nil
}

// UninstallDeviceDriver removes an installed external device driver package from <installDir>/drivers/.
func (a *App) UninstallDeviceDriver(driverID string, removeData bool) (*marketplace.InstallResult, error) {
	_, driversDir, _, configDir := a.resolveMarketplaceDirs()
	id := strings.TrimSpace(driverID)
	if id == "" {
		return nil, fmt.Errorf("设备驱动 ID 不能为空")
	}

	_, _ = a.sendRequest(ipc.ReqPrepareDeviceDriverHotReload, ipc.DeviceDriverIDParams{DriverID: id})
	result, err := marketplace.UninstallPlugin(driversDir, configDir, id, false, false)
	if err != nil {
		return nil, err
	}
	if removeData {
		_ = driver.DeleteDriverSettings(configDir, id)
	}
	result.Kind = "driver"
	_, _ = a.sendRequest(ipc.ReqFinishDeviceDriverHotReload, ipc.FinishDeviceDriverHotReloadParams{DriverID: id})
	return result, nil
}

// ImportDeviceDriverPackage opens a local .zip file dialog (or installs zipPath directly) into <installDir>/drivers/.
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

	kind, err := marketplace.DetectZipKind(selected)
	if err != nil {
		return nil, err
	}
	if kind != "device-driver" {
		return nil, fmt.Errorf("所选压缩包不是设备驱动包（检测类型: %s），请在插件或主题设置中导入", kind)
	}

	activeBeforeImport := a.hasConnectedCooler()
	_, driversDir, _, _ := a.resolveMarketplaceDirs()
	res, err := marketplace.InstallPluginFromZip(selected, driversDir, "", plugins.CurrentPlatform(), version.Get(), false)
	if err != nil {
		return nil, err
	}
	res.Kind = "driver"
	res.ActiveDeviceBusy = activeBeforeImport
	res.ConnectedImmediately = !activeBeforeImport
	_, _ = a.sendRequest(ipc.ReqFinishDeviceDriverHotReload, ipc.FinishDeviceDriverHotReloadParams{
		DriverID:      res.ID,
		AutoEnable:    true,
		PreemptIfBusy: !activeBeforeImport,
	})
	return res, nil
}

// OpenDriversFolder opens <install-dir>/drivers in the OS file manager.
func (a *App) OpenDriversFolder() error {
	dir := filepath.Join(config.GetInstallDir(), "drivers")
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
