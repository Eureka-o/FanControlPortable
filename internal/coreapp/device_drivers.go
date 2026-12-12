package coreapp

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/driverlua"
	"github.com/Eureka-o/FanControlPortable/internal/hidwin"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/Eureka-o/FanControlPortable/internal/plugins"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

// ManagedDeviceDriverInfo describes one built-in native Go driver or external sidecar driver
// displayed and managed inside Device Management (completely separate from Settings -> Plugins).
type ManagedDeviceDriverInfo struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Vendor          string                `json:"vendor,omitempty"`
	DeviceFamily    string                `json:"deviceFamily,omitempty"`
	Transport       string                `json:"transport,omitempty"`
	Source          string                `json:"source"` // "builtin-driver" | "external-driver"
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

// ActiveDeviceDriverView exposes the currently connected device driver's identity and settings schema.
type ActiveDeviceDriverView struct {
	Active             bool                  `json:"active"`
	DriverID           string                `json:"driverId,omitempty"`
	DisplayName        string                `json:"displayName,omitempty"`
	FirmwareVersion    string                `json:"firmwareVersion,omitempty"`
	Endpoint           string                `json:"endpoint,omitempty"`
	InstanceVersion    uint64                `json:"instanceVersion,omitempty"`
	ControlUnit        string                `json:"controlUnit,omitempty"`
	TelemetryUnit      string                `json:"telemetryUnit,omitempty"`
	MinActiveTarget    int                   `json:"minActiveTarget,omitempty"`
	MaxTarget          int                   `json:"maxTarget,omitempty"`
	SupportsZeroTarget bool                  `json:"supportsZeroTarget,omitempty"`
	SettingsSchema     []driver.SettingField `json:"settingsSchema,omitempty"`
	SavedSettings      map[string]any        `json:"savedSettings,omitempty"`
}

type builtinNativeDriverEntry struct {
	meta           driver.DriverMetadata
	vendor         string
	version        string
	description    string
	capabilities   []string
	settingsSchema func() []driver.SettingField
	factory        func(provider hidwin.Provider, logger func(level, msg string)) driver.DeviceDriver
}

func builtinNativeDrivers() []builtinNativeDriverEntry {
	// All new device drivers (starting with HKC F50 Pro) are distributed as pluggable,
	// removable external driver packages under <installDir>/device-drivers/.
	return nil
}

func findBuiltinNativeDriver(driverID string) (builtinNativeDriverEntry, bool) {
	id := strings.TrimSpace(driverID)
	for _, entry := range builtinNativeDrivers() {
		if entry.meta.ID == id {
			return entry, true
		}
	}
	return builtinNativeDriverEntry{}, false
}

func (a *CoreApp) hidProvider() hidwin.Provider {
	if a != nil && a.customHIDProvider != nil {
		return a.customHIDProvider
	}
	return hidwin.NewProvider()
}

func (a *CoreApp) isDeviceDriverEnabled(cfg types.AppConfig, driverID string) bool {
	if cfg.DeviceDrivers != nil {
		if enabled, configured := cfg.DeviceDrivers[driverID]; configured {
			return enabled
		}
	}
	// Built-in native drivers and installed external device drivers default to enabled.
	return true
}

func (a *CoreApp) driverEnabledMap(cfg types.AppConfig) map[string]bool {
	out := make(map[string]bool)
	for _, entry := range builtinNativeDrivers() {
		out[entry.meta.ID] = a.isDeviceDriverEnabled(cfg, entry.meta.ID)
	}
	if a.driverManager != nil {
		for _, rec := range a.driverManager.ListExternalDrivers(nil) {
			out[rec.Info.ID] = a.isDeviceDriverEnabled(cfg, rec.Info.ID)
		}
	}
	return out
}

func (a *CoreApp) driverLogger(driverID string) func(level, msg string) {
	return func(level, msg string) {
		switch level {
		case "error", "warn":
			a.logError("[driver:%s] %s", driverID, msg)
		case "debug":
			a.logDebug("[driver:%s] %s", driverID, msg)
		default:
			a.logInfo("[driver:%s] %s", driverID, msg)
		}
	}
}

// GetDeviceDrivers returns all built-in native Go drivers and installed external sidecar drivers
// for display and lifecycle management in Device Management.
func (a *CoreApp) GetDeviceDrivers() []ManagedDeviceDriverInfo {
	if a == nil {
		return []ManagedDeviceDriverInfo{}
	}
	var cfg types.AppConfig
	if a.configManager != nil {
		cfg = a.configManager.Get()
	}
	active := a.activePluginSession()

	out := make([]ManagedDeviceDriverInfo, 0, len(builtinNativeDrivers())+4)
	for _, entry := range builtinNativeDrivers() {
		enabled := a.isDeviceDriverEnabled(cfg, entry.meta.ID)
		info := ManagedDeviceDriverInfo{
			ID:              entry.meta.ID,
			Name:            entry.meta.DisplayName,
			Vendor:          entry.vendor,
			DeviceFamily:    entry.meta.DeviceFamily,
			Transport:       entry.meta.Transport,
			Source:          "builtin-driver",
			Runtime:         "builtin",
			Version:         entry.version,
			Description:     entry.description,
			ControlUnit:     entry.meta.ControlUnit,
			TelemetryUnit:   entry.meta.TelemetryUnit,
			Capabilities:    append([]string(nil), entry.capabilities...),
			Enabled:         enabled,
			CanDisable:      true,
			CanUninstall:    false,
			InstanceVersion: 1,
			Supported:       true,
			SettingsSchema:  entry.settingsSchema(),
		}
		if active != nil && active.pluginID == entry.meta.ID {
			info.Connected = true
			info.Endpoint = active.endpoint.ID
			info.FirmwareVersion = active.firmwareVersion
		}
		out = append(out, info)
	}

	if a.driverManager != nil {
		for _, rec := range a.driverManager.ListExternalDrivers(nil) {
			meta := rec.Manifest.ToDriverMetadata()
			enabled := a.isDeviceDriverEnabled(cfg, rec.Info.ID)
			if !rec.Info.Supported {
				enabled = false
			}
			caps := []string{"setSpeed"}
			if meta.TelemetryUnit != "" && meta.TelemetryUnit != driver.TelemetryUnitNone {
				caps = append([]string{"read"}, caps...)
			}
			info := ManagedDeviceDriverInfo{
				ID:              rec.Info.ID,
				Name:            rec.Info.Name,
				DeviceFamily:    meta.DeviceFamily,
				Transport:       meta.Transport,
				Source:          "external-driver",
				Runtime:         rec.Info.Runtime,
				Version:         rec.Info.Version,
				Description:     rec.Info.Description,
				ControlUnit:     meta.ControlUnit,
				TelemetryUnit:   meta.TelemetryUnit,
				Capabilities:    caps,
				Enabled:         enabled,
				CanDisable:      true,
				CanUninstall:    true,
				InstanceVersion: rec.InstanceVersion,
				Supported:       rec.Info.Supported,
				Reason:          rec.Info.Reason,
				SettingsSchema:  rec.Manifest.ToDriverSettingsSchema(),
			}
			if active != nil && active.pluginID == rec.Info.ID {
				info.Connected = true
				info.Endpoint = active.endpoint.ID
				info.FirmwareVersion = active.firmwareVersion
			}
			out = append(out, info)
		}
	}

	return out
}

// SetDeviceDriverEnabled toggles a built-in native driver or installed external device driver.
func (a *CoreApp) SetDeviceDriverEnabled(driverID string, enabled bool) ([]ManagedDeviceDriverInfo, error) {
	if a == nil {
		return nil, fmt.Errorf("核心配置尚未就绪")
	}
	a.deviceDriverConnectMu.Lock()
	defer a.deviceDriverConnectMu.Unlock()
	return a.setDeviceDriverEnabledWithOptions(driverID, enabled, true)
}

func (a *CoreApp) setDeviceDriverEnabledWithOptions(driverID string, enabled bool, probe bool) ([]ManagedDeviceDriverInfo, error) {
	if a == nil || a.configManager == nil {
		return nil, fmt.Errorf("核心配置尚未就绪")
	}
	id := strings.TrimSpace(driverID)
	if id == "" {
		return nil, fmt.Errorf("设备驱动 ID 不能为空")
	}

	_, isBuiltin := findBuiltinNativeDriver(id)
	isExternal := false
	if !isBuiltin && a.driverManager != nil {
		if _, info, _, ok := a.driverManager.GetExternalManifest(id); ok {
			isExternal = true
			if !info.Supported && enabled {
				if info.Reason != "" {
					return nil, fmt.Errorf("%s", info.Reason)
				}
				return nil, fmt.Errorf("设备驱动 %s 当前不兼容", id)
			}
		}
	}
	if !isBuiltin && !isExternal {
		return nil, fmt.Errorf("未找到设备驱动: %s", id)
	}

	_, err := a.commitConfigMutation(func(current *types.AppConfig) {
		if current.DeviceDrivers == nil {
			current.DeviceDrivers = map[string]bool{}
		}
		current.DeviceDrivers[id] = enabled
	}, func(cfg types.AppConfig) {
		if !enabled {
			a.RevokePluginDriver(id, "driver-disabled")
			if isExternal && a.driverManager != nil {
				_, _ = a.driverManager.SetExternalEnabled(id, false)
			}
			return
		}
		if probe && !a.monitorOnlyActive() {
			a.safeGo("enable-device-driver-probe", func() {
				if a.tryConnectOnlyDeviceDriver(context.Background(), id, true) {
					a.startTemperatureMonitoring()
				}
			})
		}
	})
	if err != nil {
		return nil, err
	}
	return a.GetDeviceDrivers(), nil
}

// DiscoverDeviceDriverEndpoints scans present HID interfaces against enabled built-in native drivers
// and installed external sidecar drivers, while detecting unmatched known hardware for recommendations.
func (a *CoreApp) DiscoverDeviceDriverEndpoints() ([]driver.DiscoveredEndpoint, []driver.HardwareRecommendation) {
	if a == nil {
		return nil, nil
	}
	a.deviceDriverConnectMu.Lock()
	defer a.deviceDriverConnectMu.Unlock()
	return a.discoverDeviceDriverEndpointsLocked("")
}

func (a *CoreApp) discoverDeviceDriverEndpointsLocked(targetDriverID string) ([]driver.DiscoveredEndpoint, []driver.HardwareRecommendation) {
	if a == nil || a.configManager == nil {
		return nil, nil
	}
	hidDevices, err := a.hidProvider().Enumerate(hidwin.Filter{})
	if err != nil {
		return nil, nil
	}

	cfg := a.configManager.Get()
	builtins := builtinNativeDrivers()
	var externalRecords []plugins.ExternalDriverRecord
	if a.driverManager != nil {
		externalRecords = a.driverManager.ListExternalDrivers(nil)
	}

	knownDriverIDs := make(map[string]bool, len(builtins)+len(externalRecords))
	for _, b := range builtins {
		knownDriverIDs[b.meta.ID] = true
	}
	for _, rec := range externalRecords {
		knownDriverIDs[rec.Info.ID] = true
	}

	endpoints := make([]driver.DiscoveredEndpoint, 0)
	recs := make([]driver.HardwareRecommendation, 0)
	seenRec := make(map[string]bool)

	for _, dev := range hidDevices {
		matched := false

		// 1) Check enabled external sidecar drivers first (allows external override over built-ins if same family).
		for _, rec := range externalRecords {
			if (targetDriverID != "" && rec.Info.ID != targetDriverID) || !rec.Info.Supported ||
				!a.isDeviceDriverEnabled(cfg, rec.Info.ID) || a.reloadingDeviceDrivers[rec.Info.ID] {
				continue
			}
			meta := rec.Manifest.ToDriverMetadata()
			if meta.Role != "" && meta.Role != driver.RolePrimaryCooler {
				continue
			}
			if !strings.EqualFold(meta.Transport, "hid") {
				continue
			}
			if meta.HardwareMatch.MatchesHID(dev.VID, dev.PID, dev.UsagePage, dev.Usage) {
				matched = true
				displayName := meta.DisplayName
				if strings.TrimSpace(displayName) == "" {
					displayName = dev.Product
				}
				endpoints = append(endpoints, driver.DiscoveredEndpoint{
					ID:                dev.NormalizedID,
					DriverID:          meta.ID,
					ProfileID:         "driver." + meta.ID,
					DeviceFamily:      meta.DeviceFamily,
					Transport:         "hid",
					TransportPriority: meta.TransportPriority,
					DisplayName:       displayName,
					Address:           dev.Path,
					VID:               dev.VID,
					PID:               dev.PID,
					UsagePage:         dev.UsagePage,
					Usage:             dev.Usage,
					Version:           dev.Version,
					Source:            driver.EndpointSourceExternalPlugin,
				})
				break
			}
		}

		// 2) Check enabled built-in native Go drivers (e.g., HKC F50 Pro).
		if !matched {
			for _, b := range builtins {
				if (targetDriverID != "" && b.meta.ID != targetDriverID) || !a.isDeviceDriverEnabled(cfg, b.meta.ID) {
					continue
				}
				if b.meta.Role != "" && b.meta.Role != driver.RolePrimaryCooler {
					continue
				}
				if !strings.EqualFold(b.meta.Transport, "hid") {
					continue
				}
				if b.meta.HardwareMatch.MatchesHID(dev.VID, dev.PID, dev.UsagePage, dev.Usage) {
					matched = true
					displayName := b.meta.DisplayName
					if strings.TrimSpace(displayName) == "" {
						displayName = dev.Product
					}
					endpoints = append(endpoints, driver.DiscoveredEndpoint{
						ID:                dev.NormalizedID,
						DriverID:          b.meta.ID,
						ProfileID:         "driver." + b.meta.ID,
						DeviceFamily:      b.meta.DeviceFamily,
						Transport:         "hid",
						TransportPriority: b.meta.TransportPriority,
						DisplayName:       displayName,
						Address:           dev.Path,
						VID:               dev.VID,
						PID:               dev.PID,
						UsagePage:         dev.UsagePage,
						Usage:             dev.Usage,
						Version:           dev.Version,
						Source:            driver.EndpointSourceBuiltinDriver,
					})
					break
				}
			}
		}

		// 3) Check unknown-hardware recommendation index (built-in & installed drivers excluded).
		if !matched && targetDriverID == "" {
			if rec, ok := a.fingerprintIndex().MatchHID(dev.Path, dev.VID, dev.PID, dev.UsagePage, dev.Usage, knownDriverIDs); ok {
				if !seenRec[rec.PluginID] {
					seenRec[rec.PluginID] = true
					recs = append(recs, rec)
				}
			}
		}
	}

	if targetDriverID == "" {
		a.hardwareRecsMu.Lock()
		a.hardwareRecs = recs
		a.hardwareRecsMu.Unlock()
	}

	return endpoints, recs
}

// GetHardwareRecommendations returns driver recommendations for currently attached unmatched hardware.
func (a *CoreApp) GetHardwareRecommendations() []driver.HardwareRecommendation {
	if a == nil {
		return []driver.HardwareRecommendation{}
	}
	_, recs := a.DiscoverDeviceDriverEndpoints()
	if recs == nil {
		return []driver.HardwareRecommendation{}
	}
	return recs
}

// UpdateHardwareFingerprintCatalog merges remote catalog hardware fingerprints into Core's live index.
func (a *CoreApp) UpdateHardwareFingerprintCatalog(entries []driver.HardwareFingerprintEntry) {
	if a == nil {
		return
	}
	a.fingerprintIndex().UpdateRemote(entries)
}

func (a *CoreApp) driverSettingsSchema(driverID string) ([]driver.SettingField, bool) {
	if entry, ok := findBuiltinNativeDriver(driverID); ok {
		return entry.settingsSchema(), true
	}
	if a.driverManager != nil {
		if manifest, _, _, ok := a.driverManager.GetExternalManifest(driverID); ok {
			return manifest.ToDriverSettingsSchema(), true
		}
	}
	return nil, false
}

// ActiveDeviceDriverContext returns the active primary device driver's identity, instanceVersion, and settings schema.
func (a *CoreApp) ActiveDeviceDriverContext() ActiveDeviceDriverView {
	st := a.activePluginSession()
	if st == nil {
		return ActiveDeviceDriverView{Active: false}
	}
	view := ActiveDeviceDriverView{
		Active:             true,
		DriverID:           st.meta.ID,
		DisplayName:        st.displayName,
		FirmwareVersion:    st.firmwareVersion,
		Endpoint:           st.endpoint.ID,
		InstanceVersion:    st.instanceVersion,
		ControlUnit:        st.controlUnit,
		TelemetryUnit:      st.telemetryUnit,
		MinActiveTarget:    st.minActiveTarget,
		MaxTarget:          st.maxTarget,
		SupportsZeroTarget: st.supportsZero,
	}
	if schema, ok := a.driverSettingsSchema(st.pluginID); ok {
		view.SettingsSchema = schema
		if a.configManager != nil {
			cfg := a.configManager.Get()
			if saved, err := driver.LoadDriverSettings(a.pluginConfigDir(cfg), st.pluginID, schema); err == nil {
				view.SavedSettings = saved
			}
		}
	}
	return view
}

// SaveDeviceDriverSettings persists driver defaults in <configDir>/driver-settings/<driverID>.json
// and applies them live when endpoint/instanceVersion match the currently active session.
func (a *CoreApp) SaveDeviceDriverSettings(driverID, endpoint string, instanceVersion uint64, settings map[string]any) (appliedToActive bool, err error) {
	if a == nil || a.configManager == nil {
		return false, fmt.Errorf("核心配置尚未就绪")
	}
	id := strings.TrimSpace(driverID)
	if id == "" {
		return false, fmt.Errorf("设备驱动 ID 不能为空")
	}
	cfg := a.configManager.Get()
	if err := driver.SaveDriverSettings(a.pluginConfigDir(cfg), id, settings); err != nil {
		return false, err
	}
	applied, applyErr := a.ApplyActivePluginDriverSettings(id, endpoint, instanceVersion, settings)
	if applyErr != nil {
		a.logError("保存设备驱动 %s 默认设置成功，但应用到当前活动设备失败: %v", id, applyErr)
		return false, nil
	}
	return applied, nil
}

// TryConnectDeviceDriver evaluates discovered native/external driver endpoints via DeviceOwnershipArbiter
// and connects the selected driver if present.
func (a *CoreApp) TryConnectDeviceDriver(ctx context.Context, preferredEndpointID string, preemptionCheck bool) (bool, map[string]string) {
	if a == nil {
		return false, nil
	}
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	if !preemptionCheck && preferredEndpointID == "" && a.isAnyCoolerConnected() {
		return false, nil
	}
	generation, info := a.tryConnectDeviceDriver(ctx, preferredEndpointID, preemptionCheck)
	return generation != 0, info
}

func (a *CoreApp) tryConnectOnlyDeviceDriver(ctx context.Context, driverID string, preemptIfBusy bool) bool {
	if a == nil || strings.TrimSpace(driverID) == "" {
		return false
	}
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	a.deviceDriverConnectMu.Lock()
	defer a.deviceDriverConnectMu.Unlock()
	if a.reloadingDeviceDrivers[driverID] || a.stopping.Load() || a.systemSuspended.Load() || a.monitorOnlyActive() {
		return false
	}
	if st := a.activePluginSession(); st != nil && st.pluginID == driverID {
		return true
	}
	if !preemptIfBusy && a.isAnyCoolerConnected() {
		return false
	}
	generation, _ := a.tryConnectDeviceDriverLocked(ctx, driverID, "", true)
	return generation != 0
}

func (a *CoreApp) tryConnectDeviceDriver(ctx context.Context, preferredEndpointID string, preemptionCheck bool) (uint64, map[string]string) {
	a.deviceDriverConnectMu.Lock()
	defer a.deviceDriverConnectMu.Unlock()
	return a.tryConnectDeviceDriverLocked(ctx, "", preferredEndpointID, preemptionCheck)
}

func (a *CoreApp) tryConnectDeviceDriverLocked(ctx context.Context, targetDriverID, preferredEndpointID string, preemptionCheck bool) (uint64, map[string]string) {
	if a.configManager == nil || a.stopping.Load() || a.systemSuspended.Load() || a.monitorOnlyActive() {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pinnedEndpointID := driver.NormalizeEndpointID(preferredEndpointID)
	if ctx.Err() != nil || (pinnedEndpointID == "" && a.autoReconnectSuppressed.Load()) {
		return 0, nil
	}

	endpoints, recs := a.discoverDeviceDriverEndpointsLocked(targetDriverID)
	if len(recs) > 0 && a.ipcServer != nil {
		a.ipcServer.BroadcastEvent("hardware-recommendations-updated", recs)
	}
	cfg := a.configManager.Get()
	wifiPriority := shouldPrioritizeWiFiConnection(cfg)
	decision := a.arbiterOwnership().EvaluateCandidates(endpoints, pinnedEndpointID, wifiPriority)
	if decision.Kind != driver.DecisionConnect || decision.Selected == nil {
		return 0, nil
	}

	userPinned := pinnedEndpointID != "" && pinnedEndpointID == decision.Selected.ID
	if pinnedEndpointID != "" && !userPinned {
		return 0, nil
	}
	return a.connectDeviceDriverEndpoint(ctx, cfg, *decision.Selected, userPinned, preemptionCheck)
}

func (a *CoreApp) connectDeviceDriverEndpoint(ctx context.Context, cfg types.AppConfig, selected driver.DiscoveredEndpoint, userPinned, preemptionCheck bool) (uint64, map[string]string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || a.stopping.Load() || a.systemSuspended.Load() || a.monitorOnlyActive() {
		return 0, nil
	}
	if preemptionCheck {
		if allowed, _ := a.arbiterOwnership().CanPreempt(selected); !allowed {
			return 0, nil
		}
	}

	var (
		drv     driver.DeviceDriver
		schema  []driver.SettingField
		instVer uint64 = 1
	)

	if selected.Source == driver.EndpointSourceExternalPlugin && a.driverManager != nil {
		manifest, info, ver, ok := a.driverManager.GetExternalManifest(selected.DriverID)
		if !ok || !info.Supported {
			return 0, nil
		}
		switch manifest.Runtime {
		case plugins.RuntimeLuaDriver:
			scriptPath := filepath.Join(info.Path, manifest.Entry)
			luaDrv, err := driverlua.LoadFile(scriptPath, driverlua.Options{
				Meta:         manifest.ToDriverMetadata(),
				Capabilities: manifest.Capabilities,
				HIDProvider:  a.hidProvider(),
				Logger:       a.driverLogger(manifest.ID),
				ScriptName:   manifest.ID + "/" + manifest.Entry,
			})
			if err != nil {
				a.logError("加载外部 Lua 设备驱动 %s 失败: %v", manifest.ID, err)
				a.arbiterOwnership().MarkEndpointFailed(selected.ID, 15*time.Second)
				return 0, nil
			}
			drv = luaDrv
			schema = manifest.ToDriverSettingsSchema()
			instVer = ver
		case plugins.RuntimeSidecar:
			runner, err := a.driverManager.EnsureExternalSidecarRunner(manifest.ID)
			if err != nil {
				a.logError("启动外部设备驱动 %s 失败: %v", manifest.ID, err)
				a.arbiterOwnership().MarkEndpointFailed(selected.ID, 15*time.Second)
				return 0, nil
			}
			drv = plugins.NewSidecarDriverBridge(manifest, runner)
			schema = manifest.ToDriverSettingsSchema()
			instVer = ver
		default:
			return 0, nil
		}
	} else if entry, ok := findBuiltinNativeDriver(selected.DriverID); ok {
		drv = entry.factory(a.hidProvider(), a.driverLogger(entry.meta.ID))
		schema = entry.settingsSchema()
		instVer = 1
	} else {
		return 0, nil
	}

	savedSettings, _ := driver.LoadDriverSettings(a.pluginConfigDir(cfg), selected.DriverID, schema)
	generation, err := a.ConnectPluginDriver(ctx, drv, selected, savedSettings, selected.DriverID, instVer, userPinned, preemptionCheck)
	if err != nil {
		_ = drv.Disconnect(context.Background())
		a.logError("连接设备驱动 %s 失败: %v", selected.DriverID, err)
		if ctx.Err() == nil && !a.stopping.Load() && !a.systemSuspended.Load() && !a.monitorOnlyActive() {
			a.arbiterOwnership().MarkEndpointFailed(selected.ID, 15*time.Second)
		}
		return 0, nil
	}

	return generation, map[string]string{
		"profileId":   "driver." + selected.DriverID,
		"displayName": selected.DisplayName,
		"transport":   selected.Transport,
		"endpoint":    selected.Address,
		"driverId":    selected.DriverID,
	}
}

func (a *CoreApp) isAnyCoolerConnected() bool {
	if a == nil {
		return false
	}
	if a.hasActivePluginDriver() {
		return true
	}
	if a.deviceManager != nil && a.deviceManager.IsConnected() {
		return true
	}
	a.mutex.RLock()
	conn := a.isConnected
	a.mutex.RUnlock()
	return conn
}

// ConnectDeviceDriver explicitly enables and connects a specific installed device driver,
// clearing endpoint failure cooldowns and switching away from any currently connected device.
func (a *CoreApp) ConnectDeviceDriver(ctx context.Context, driverID string) (bool, error) {
	if a == nil || a.configManager == nil {
		return false, fmt.Errorf("核心配置尚未就绪")
	}
	if a.monitorOnlyActive() {
		return false, fmt.Errorf("当前处于纯监控模式，无法连接设备")
	}
	id := strings.TrimSpace(driverID)
	if id == "" {
		return false, fmt.Errorf("设备驱动 ID 不能为空")
	}
	a.connectMutex.Lock()
	defer a.connectMutex.Unlock()
	a.deviceDriverConnectMu.Lock()
	defer a.deviceDriverConnectMu.Unlock()
	if a.reloadingDeviceDrivers[id] {
		return false, fmt.Errorf("设备驱动 %s 正在更新，请稍后重试", id)
	}
	if _, err := a.setDeviceDriverEnabledWithOptions(id, true, false); err != nil {
		return false, err
	}
	if st := a.activePluginSession(); st != nil && st.pluginID == id &&
		a.arbiterOwnership().PinActiveIfGeneration(st.generation) {
		a.autoReconnectSuppressed.Store(false)
		return true, nil
	}
	endpoints, _ := a.discoverDeviceDriverEndpointsLocked(id)
	if len(endpoints) == 0 {
		return false, fmt.Errorf("未检测到与驱动 %s 匹配的已连接硬件", id)
	}
	a.cancelReconnect()
	selected := a.preferredDeviceDriverEndpoint(id, endpoints)
	a.arbiterOwnership().ClearEndpointCooldown(selected.ID)
	generation, _ := a.connectDeviceDriverEndpoint(ctx, a.configManager.Get(), selected, true, false)
	if generation == 0 {
		return false, fmt.Errorf("连接驱动 %s 失败，请检查设备供电与连接", id)
	}
	a.autoReconnectSuppressed.Store(false)
	a.safeGo("connect-device-driver-monitoring", a.startTemperatureMonitoring)
	return true, nil
}

func (a *CoreApp) preferredDeviceDriverEndpoint(driverID string, endpoints []driver.DiscoveredEndpoint) driver.DiscoveredEndpoint {
	sort.Slice(endpoints, func(i, j int) bool {
		return driver.NormalizeEndpointID(endpoints[i].ID) < driver.NormalizeEndpointID(endpoints[j].ID)
	})

	a.lastSuccessfulConnectionMu.Lock()
	previous := a.lastSuccessfulConnection
	if previous != nil && previous.pluginID == driverID {
		for _, endpoint := range endpoints {
			if driver.NormalizeEndpointID(endpoint.ID) == previous.pluginEndpointID {
				a.lastSuccessfulConnectionMu.Unlock()
				return endpoint
			}
		}
	}
	a.lastSuccessfulConnectionMu.Unlock()
	return endpoints[0]
}

// onAnyHIDArrival handles any Windows HID interface arrival for built-in FlyDigi,
// built-in native drivers (e.g. HKC F50 Pro), external sidecar drivers, and unmatched hardware recommendations.
func (a *CoreApp) onAnyHIDArrival(devicePath string) {
	if a == nil || a.stopping.Load() || a.systemSuspended.Load() || a.monitorOnlyActive() {
		return
	}
	lower := strings.ToLower(devicePath)
	isFlyDigi := strings.Contains(lower, fmt.Sprintf("vid_%04x", types.FlyDigiHIDVendorID))

	endpoints, recs := a.DiscoverDeviceDriverEndpoints()
	if len(recs) > 0 && a.ipcServer != nil {
		a.ipcServer.BroadcastEvent("hardware-recommendations-updated", recs)
	}

	if isFlyDigi {
		a.onSupportedHIDArrival(devicePath)
		return
	}
	if len(endpoints) == 0 {
		return
	}

	a.mutex.RLock()
	coreConnected := a.isConnected
	a.mutex.RUnlock()
	if a.autoReconnectSuppressed.Load() {
		return
	}
	if !coreConnected && !a.hasActivePluginDriver() && (a.deviceManager == nil || !a.deviceManager.IsConnected()) {
		a.logInfo("检测到已启用驱动的 HID 设备到达，立即尝试接管: %s", devicePath)
		a.safeGo("hid-arrival-driver-connect", func() {
			if ok, _ := a.TryConnectDeviceDriver(context.Background(), "", false); ok {
				a.startTemperatureMonitoring()
			}
		})
	} else {
		a.safeGo("hid-arrival-driver-preempt", func() {
			_, _ = a.TryConnectDeviceDriver(context.Background(), "", true)
		})
	}
}

var _ = ipc.EventDeviceConnected
