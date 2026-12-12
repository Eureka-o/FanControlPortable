package plugins

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
)

const (
	SupportedProtocolVersion   = 1
	SupportedHostAPIVersion    = 1
	MaxSupportedHostAPIVersion = 2
)

// FlexUint16 unmarshals either a JSON integer (17224) or hex/decimal string ("0x4348").
type FlexUint16 uint16

func (f *FlexUint16) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = 0
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		u, err := strconv.ParseUint(s, 0, 16)
		if err != nil {
			return fmt.Errorf("invalid uint16 value %q: %w", s, err)
		}
		*f = FlexUint16(u)
		return nil
	}
	var n uint16
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*f = FlexUint16(n)
	return nil
}

type HIDMatchRuleManifest struct {
	VID       FlexUint16 `json:"vid"`
	PID       FlexUint16 `json:"pid"`
	UsagePage FlexUint16 `json:"usagePage,omitempty"`
	Usage     FlexUint16 `json:"usage,omitempty"`
}

type BLEMatchRuleManifest struct {
	NamePrefixes        []string   `json:"namePrefixes,omitempty"`
	ServiceUUIDs        []string   `json:"serviceUuids,omitempty"`
	ManufacturerID      FlexUint16 `json:"manufacturerId,omitempty"`
	ManufacturerDataHex string     `json:"manufacturerDataHex,omitempty"`
}

type USBMatchRuleManifest struct {
	VID             FlexUint16 `json:"vid"`
	PID             FlexUint16 `json:"pid"`
	InterfaceClass  uint8      `json:"interfaceClass,omitempty"`
	ProductContains string     `json:"productContains,omitempty"`
}

type SerialMatchRuleManifest struct {
	VID             FlexUint16 `json:"vid"`
	PID             FlexUint16 `json:"pid"`
	ProductContains string     `json:"productContains,omitempty"`
}

type MDNSMatchRuleManifest struct {
	ServiceType string            `json:"serviceType"`
	TXTContains map[string]string `json:"txtContains,omitempty"`
}

type HardwareMatchManifest struct {
	HID        []HIDMatchRuleManifest    `json:"hid,omitempty"`
	ExcludeHID []HIDMatchRuleManifest    `json:"excludeHid,omitempty"`
	BLE        []BLEMatchRuleManifest    `json:"ble,omitempty"`
	USB        []USBMatchRuleManifest    `json:"usb,omitempty"`
	Serial     []SerialMatchRuleManifest `json:"serial,omitempty"`
	MDNS       []MDNSMatchRuleManifest   `json:"mdns,omitempty"`
}

// DriverManifestSpec declares device-driver metadata inside plugin.json.
type DriverManifestSpec struct {
	DeviceFamily          string                `json:"deviceFamily"`
	Transport             string                `json:"transport"` // hid
	TransportPriority     int                   `json:"transportPriority,omitempty"`
	ControlUnit           string                `json:"controlUnit,omitempty"`   // rpm | percent_1000 | percent | gear_only
	TelemetryUnit         string                `json:"telemetryUnit,omitempty"` // rpm | percent | none
	HostControlsSpeed     *bool                 `json:"hostControlsSpeed,omitempty"`
	SupportsZeroTarget    bool                  `json:"supportsZeroTarget,omitempty"`
	MinActiveTarget       int                   `json:"minActiveTarget,omitempty"`
	MaxTarget             int                   `json:"maxTarget,omitempty"`
	KeepaliveIntervalMs   int                   `json:"keepaliveIntervalMs,omitempty"`
	TelemetryPollMs       int                   `json:"telemetryPollMs,omitempty"`
	StallDetectDurationMs int                   `json:"stallDetectDurationMs,omitempty"`
	HardwareMatch         HardwareMatchManifest `json:"hardwareMatch,omitempty"`
}

func (h HardwareMatchManifest) ToDriverSpec() driver.HardwareMatchSpec {
	out := driver.HardwareMatchSpec{
		HID:        make([]driver.HIDMatchRule, 0, len(h.HID)),
		ExcludeHID: make([]driver.HIDMatchRule, 0, len(h.ExcludeHID)),
		BLE:        make([]driver.BLEMatchRule, 0, len(h.BLE)),
	}
	for _, r := range h.HID {
		out.HID = append(out.HID, driver.HIDMatchRule{
			VID:       uint16(r.VID),
			PID:       uint16(r.PID),
			UsagePage: uint16(r.UsagePage),
			Usage:     uint16(r.Usage),
		})
	}
	for _, r := range h.ExcludeHID {
		out.ExcludeHID = append(out.ExcludeHID, driver.HIDMatchRule{
			VID:       uint16(r.VID),
			PID:       uint16(r.PID),
			UsagePage: uint16(r.UsagePage),
			Usage:     uint16(r.Usage),
		})
	}
	for _, r := range h.BLE {
		var mfgPrefix []byte
		if hexStr := strings.TrimSpace(strings.TrimPrefix(r.ManufacturerDataHex, "0x")); hexStr != "" {
			if decoded, err := hex.DecodeString(hexStr); err == nil {
				mfgPrefix = decoded
			}
		}
		out.BLE = append(out.BLE, driver.BLEMatchRule{
			NamePrefixes:           append([]string(nil), r.NamePrefixes...),
			ServiceUUIDs:           append([]string(nil), r.ServiceUUIDs...),
			ManufacturerID:         uint16(r.ManufacturerID),
			ManufacturerDataPrefix: mfgPrefix,
		})
	}
	for _, r := range h.USB {
		out.USB = append(out.USB, driver.USBMatchRule{
			VID:             uint16(r.VID),
			PID:             uint16(r.PID),
			InterfaceClass:  r.InterfaceClass,
			ProductContains: strings.TrimSpace(r.ProductContains),
		})
	}
	for _, r := range h.Serial {
		out.Serial = append(out.Serial, driver.SerialMatchRule{
			VID:             uint16(r.VID),
			PID:             uint16(r.PID),
			ProductContains: strings.TrimSpace(r.ProductContains),
		})
	}
	for _, r := range h.MDNS {
		var txt map[string]string
		if len(r.TXTContains) > 0 {
			txt = make(map[string]string, len(r.TXTContains))
			for k, v := range r.TXTContains {
				txt[k] = v
			}
		}
		out.MDNS = append(out.MDNS, driver.MDNSMatchRule{
			ServiceType: strings.TrimSpace(r.ServiceType),
			TXTContains: txt,
		})
	}
	return out
}

// ToDriverMetadata converts a validated driver plugin Manifest into driver.DriverMetadata.
func (m Manifest) ToDriverMetadata() driver.DriverMetadata {
	role := strings.TrimSpace(m.Role)
	if role == "" {
		role = driver.RolePrimaryCooler
	}
	meta := driver.DriverMetadata{
		ID:                m.ID,
		DisplayName:       m.Name,
		Role:              role,
		HostControlsSpeed: true,
	}
	if m.Driver != nil {
		d := m.Driver
		meta.DeviceFamily = strings.TrimSpace(d.DeviceFamily)
		meta.Transport = strings.ToLower(strings.TrimSpace(d.Transport))
		meta.TransportPriority = d.TransportPriority
		if meta.TransportPriority == 0 {
			meta.TransportPriority = driver.DefaultTransportPriority(meta.Transport)
		}
		meta.ControlUnit = strings.ToLower(strings.TrimSpace(d.ControlUnit))
		meta.TelemetryUnit = strings.ToLower(strings.TrimSpace(d.TelemetryUnit))
		if d.HostControlsSpeed != nil {
			meta.HostControlsSpeed = *d.HostControlsSpeed
		}
		meta.SupportsZeroTarget = d.SupportsZeroTarget
		meta.MinActiveTarget = d.MinActiveTarget
		meta.MaxTarget = d.MaxTarget
		if d.KeepaliveIntervalMs > 0 {
			meta.KeepaliveInterval = time.Duration(d.KeepaliveIntervalMs) * time.Millisecond
		}
		if d.TelemetryPollMs > 0 {
			meta.TelemetryPoll = time.Duration(d.TelemetryPollMs) * time.Millisecond
		}
		if d.StallDetectDurationMs > 0 {
			meta.StallDetectDuration = time.Duration(d.StallDetectDurationMs) * time.Millisecond
		}
		meta.HardwareMatch = d.HardwareMatch.ToDriverSpec()
	}
	return meta
}

// ToDriverSettingsSchema converts plugin manifest setting fields to driver.SettingField.
func (m Manifest) ToDriverSettingsSchema() []driver.SettingField {
	if len(m.Settings) == 0 {
		return nil
	}
	out := make([]driver.SettingField, len(m.Settings))
	for i, f := range m.Settings {
		cp := driver.SettingField{
			Key:         f.Key,
			Title:       f.Title,
			Description: f.Description,
			Type:        f.Type,
			Default:     f.Default,
		}
		if len(f.TitleI18n) > 0 {
			cp.TitleI18n = make(map[string]string, len(f.TitleI18n))
			for k, v := range f.TitleI18n {
				cp.TitleI18n[k] = v
			}
		}
		if len(f.DescriptionI18n) > 0 {
			cp.DescriptionI18n = make(map[string]string, len(f.DescriptionI18n))
			for k, v := range f.DescriptionI18n {
				cp.DescriptionI18n[k] = v
			}
		}
		if len(f.Options) > 0 {
			cp.Options = make([]driver.SettingOption, len(f.Options))
			for j, opt := range f.Options {
				optCopy := driver.SettingOption{Label: opt.Label, Value: opt.Value}
				if len(opt.LabelI18n) > 0 {
					optCopy.LabelI18n = make(map[string]string, len(opt.LabelI18n))
					for k, v := range opt.LabelI18n {
						optCopy.LabelI18n[k] = v
					}
				}
				cp.Options[j] = optCopy
			}
		}
		if f.Min != nil {
			v := *f.Min
			cp.Min = &v
		}
		if f.Max != nil {
			v := *f.Max
			cp.Max = &v
		}
		if f.Step != nil {
			v := *f.Step
			cp.Step = &v
		}
		out[i] = cp
	}
	return out
}

var (
	pluginIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	settingKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

// IsValidPluginID reports whether id can address one plugin package directory.
func IsValidPluginID(id string) bool {
	return pluginIDPattern.MatchString(id) && filepath.IsLocal(id)
}

// Manifest describes an external plugin package stored under <install-dir>/plugins/<id>/plugin.json.
type Manifest struct {
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	Version         string              `json:"version"`
	Platform        string              `json:"platform"`
	MinCoreVersion  string              `json:"minCoreVersion,omitempty"`
	ProtocolVersion int                 `json:"protocolVersion"`
	Runtime         string              `json:"runtime,omitempty"` // inproc-dll | sidecar | frontend-only | lua-driver
	Role            string              `json:"role,omitempty"`    // primary-cooler | auxiliary-controller
	UISlot          string              `json:"uiSlot,omitempty"`  // sidebar-page | settings-panel | none
	Entry           string              `json:"entry,omitempty"`   // lua-driver script entry (e.g. driver.lua)
	Backend         string              `json:"backend,omitempty"`
	Frontend        string              `json:"frontend,omitempty"`
	Style           string              `json:"style,omitempty"`
	Icon            string              `json:"icon,omitempty"`
	Author          string              `json:"author,omitempty"`
	Homepage        string              `json:"homepage,omitempty"`
	HostAPIVersion  int                 `json:"hostApiVersion,omitempty"`
	Capabilities    []string            `json:"capabilities,omitempty"`
	Description     string              `json:"description,omitempty"`
	Driver          *DriverManifestSpec `json:"driver,omitempty"`
	Settings        []SettingField      `json:"settings,omitempty"`
}

func CurrentPlatform() string {
	return goruntime.GOOS + "-" + goruntime.GOARCH
}

// DiscoverExternal scans plugins/<id>/plugin.json non-recursively and returns validated metadata.
func DiscoverExternal(pluginsDir, currentPlatform, coreVersion string) []PluginInfo {
	infos, _ := DiscoverExternalWithDev(pluginsDir, nil, currentPlatform, coreVersion)
	return infos
}

// DiscoverExternalWithDev scans pluginsDir and optional developer plugin directories,
// returning validated PluginInfo records plus parsed manifests indexed by plugin ID.
func DiscoverExternalWithDev(pluginsDir string, devDirs []string, currentPlatform, coreVersion string) ([]PluginInfo, map[string]Manifest) {
	if strings.TrimSpace(currentPlatform) == "" {
		currentPlatform = CurrentPlatform()
	}

	out := make([]PluginInfo, 0)
	manifests := make(map[string]Manifest)
	seen := make(map[string]bool)

	if strings.TrimSpace(pluginsDir) != "" {
		if entries, err := os.ReadDir(pluginsDir); err == nil {
			resolvedRoot, rootErr := filepath.EvalSymlinks(pluginsDir)
			if rootErr != nil {
				resolvedRoot = filepath.Clean(pluginsDir)
			}
			for _, entry := range entries {
				dirName := entry.Name()
				if strings.HasPrefix(dirName, ".") {
					continue
				}
				pluginDir := filepath.Join(pluginsDir, dirName)
				stat, statErr := os.Stat(pluginDir)
				if statErr != nil || !stat.IsDir() {
					continue
				}
				manifestPath := filepath.Join(pluginDir, "plugin.json")
				if _, err := os.Stat(manifestPath); err != nil {
					continue
				}
				info, manifest := inspectExternalPluginDir(resolvedRoot, pluginDir, dirName, manifestPath, currentPlatform, coreVersion, false)
				seen[info.ID] = true
				out = append(out, info)
				if info.Supported && manifest.ID != "" {
					manifests[manifest.ID] = manifest
				}
			}
		}
	}

	for _, devDir := range devDirs {
		cleaned := strings.TrimSpace(devDir)
		if cleaned == "" {
			continue
		}
		absDir, err := filepath.Abs(cleaned)
		if err != nil {
			continue
		}
		stat, statErr := os.Stat(absDir)
		if statErr != nil || !stat.IsDir() {
			continue
		}
		manifestPath := filepath.Join(absDir, "plugin.json")
		if _, err := os.Stat(manifestPath); err != nil {
			continue
		}
		dirName := filepath.Base(absDir)
		parentRoot := filepath.Dir(absDir)
		resolvedParent, rootErr := filepath.EvalSymlinks(parentRoot)
		if rootErr != nil {
			resolvedParent = parentRoot
		}
		info, manifest := inspectExternalPluginDir(resolvedParent, absDir, dirName, manifestPath, currentPlatform, coreVersion, true)
		if seen[info.ID] {
			continue
		}
		seen[info.ID] = true
		out = append(out, info)
		if info.Supported && manifest.ID != "" {
			manifests[manifest.ID] = manifest
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out, manifests
}

// InspectPluginDir validates an arbitrary unpacked plugin directory using the exact manifest contract.
func InspectPluginDir(pluginDir, currentPlatform, coreVersion string) (PluginInfo, Manifest, error) {
	if strings.TrimSpace(currentPlatform) == "" {
		currentPlatform = CurrentPlatform()
	}
	absDir, err := filepath.Abs(strings.TrimSpace(pluginDir))
	if err != nil {
		return PluginInfo{}, Manifest{}, fmt.Errorf("无效插件目录: %w", err)
	}
	manifestPath := filepath.Join(absDir, "plugin.json")
	if _, err := os.Stat(manifestPath); err != nil {
		return PluginInfo{}, Manifest{}, fmt.Errorf("缺少 plugin.json: %w", err)
	}
	parentRoot := filepath.Dir(absDir)
	resolvedParent, rootErr := filepath.EvalSymlinks(parentRoot)
	if rootErr != nil {
		resolvedParent = parentRoot
	}
	dirName := filepath.Base(absDir)
	info, manifest := inspectExternalPluginDir(resolvedParent, absDir, dirName, manifestPath, currentPlatform, coreVersion, false)
	if !info.Supported {
		return info, manifest, fmt.Errorf("%s", info.Reason)
	}
	return info, manifest, nil
}

// InspectPluginDirLooseID validates an unpacked directory (e.g. a temporary extraction dir whose
// folder name is random) without enforcing directory name == manifest.ID, while still verifying
// paths stay inside pluginDir.
func InspectPluginDirLooseID(pluginDir, currentPlatform, coreVersion string) (PluginInfo, Manifest, error) {
	if strings.TrimSpace(currentPlatform) == "" {
		currentPlatform = CurrentPlatform()
	}
	absDir, err := filepath.Abs(strings.TrimSpace(pluginDir))
	if err != nil {
		return PluginInfo{}, Manifest{}, fmt.Errorf("无效插件目录: %w", err)
	}
	manifestPath := filepath.Join(absDir, "plugin.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return PluginInfo{}, Manifest{}, fmt.Errorf("读取 plugin.json 失败: %w", err)
	}
	var peek Manifest
	if err := json.Unmarshal(data, &peek); err != nil {
		return PluginInfo{}, Manifest{}, fmt.Errorf("解析 plugin.json 失败: %w", err)
	}
	expectedDirName := strings.TrimSpace(peek.ID)
	resolvedRoot, rootErr := filepath.EvalSymlinks(filepath.Dir(absDir))
	if rootErr != nil {
		resolvedRoot = filepath.Dir(absDir)
	}
	info, manifest := inspectExternalPluginDir(resolvedRoot, absDir, expectedDirName, manifestPath, currentPlatform, coreVersion, false)
	if !info.Supported {
		return info, manifest, fmt.Errorf("%s", info.Reason)
	}
	return info, manifest, nil
}

func inspectExternalPluginDir(resolvedRoot, pluginDir, dirName, manifestPath, currentPlatform, coreVersion string, devMode bool) (PluginInfo, Manifest) {
	baseInfo := PluginInfo{
		ID:        dirName,
		Name:      dirName,
		Kind:      KindExternal,
		Category:  "extension",
		State:     StateIncompatible,
		Supported: false,
		DevMode:   devMode,
		Path:      pluginDir,
	}

	resolvedDir, err := filepath.EvalSymlinks(pluginDir)
	if err != nil || !isSubPath(resolvedRoot, resolvedDir) {
		baseInfo.Reason = "插件目录越界或符号链接不可用"
		return baseInfo, Manifest{}
	}

	data, err := os.ReadFile(manifestPath)
	if err != nil {
		baseInfo.Reason = fmt.Sprintf("读取 plugin.json 失败: %v", err)
		return baseInfo, Manifest{}
	}

	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		baseInfo.Reason = fmt.Sprintf("解析 plugin.json 失败: %v", err)
		return baseInfo, Manifest{}
	}

	manifest.ID = strings.TrimSpace(manifest.ID)
	manifest.Name = strings.TrimSpace(manifest.Name)
	manifest.Version = strings.TrimSpace(manifest.Version)
	manifest.Platform = strings.TrimSpace(manifest.Platform)
	manifest.MinCoreVersion = strings.TrimSpace(manifest.MinCoreVersion)
	manifest.Runtime = strings.ToLower(strings.TrimSpace(manifest.Runtime))
	manifest.Role = strings.ToLower(strings.TrimSpace(manifest.Role))
	manifest.UISlot = strings.ToLower(strings.TrimSpace(manifest.UISlot))
	manifest.Entry = strings.TrimSpace(manifest.Entry)
	manifest.Backend = strings.TrimSpace(manifest.Backend)
	manifest.Frontend = strings.TrimSpace(manifest.Frontend)
	manifest.Style = strings.TrimSpace(manifest.Style)
	manifest.Icon = strings.TrimSpace(manifest.Icon)
	manifest.Description = strings.TrimSpace(manifest.Description)

	if manifest.ID != "" {
		baseInfo.ID = manifest.ID
	}
	if manifest.Name != "" {
		baseInfo.Name = manifest.Name
	}
	baseInfo.Version = manifest.Version
	baseInfo.Description = manifest.Description
	baseInfo.Frontend = manifest.Frontend
	baseInfo.Style = manifest.Style
	baseInfo.Icon = manifest.Icon
	if len(manifest.Capabilities) > 0 {
		baseInfo.Capabilities = append([]string(nil), manifest.Capabilities...)
	}

	if !IsValidPluginID(manifest.ID) {
		baseInfo.Reason = "无效的插件 ID"
		return baseInfo, manifest
	}
	if dirName != "" && manifest.ID != dirName {
		baseInfo.Reason = fmt.Sprintf("插件目录名 (%s) 与清单 ID (%s) 不一致", dirName, manifest.ID)
		return baseInfo, manifest
	}
	if manifest.Name == "" || manifest.Version == "" {
		baseInfo.Reason = "缺少插件名称或版本号"
		return baseInfo, manifest
	}
	if manifest.ProtocolVersion != SupportedProtocolVersion {
		baseInfo.Reason = fmt.Sprintf("协议版本不兼容（需要 %d）", manifest.ProtocolVersion)
		return baseInfo, manifest
	}
	if manifest.HostAPIVersion != 0 && (manifest.HostAPIVersion < SupportedHostAPIVersion || manifest.HostAPIVersion > MaxSupportedHostAPIVersion) {
		baseInfo.Reason = fmt.Sprintf("宿主接口版本不兼容（v%d）", manifest.HostAPIVersion)
		return baseInfo, manifest
	}
	if manifest.MinCoreVersion != "" && !isCoreVersionCompatible(coreVersion, manifest.MinCoreVersion) {
		baseInfo.Reason = fmt.Sprintf("需要核心版本 >= %s", manifest.MinCoreVersion)
		return baseInfo, manifest
	}

	if manifest.Backend == "" && manifest.Frontend == "" && manifest.Entry == "" {
		baseInfo.Reason = "清单未声明可运行的后端、驱动脚本或前端入口"
		return baseInfo, manifest
	}

	resolvedRuntime, err := normalizeAndValidateRuntime(manifest.Runtime, manifest.Backend, manifest.Entry)
	if err != nil {
		baseInfo.Reason = err.Error()
		return baseInfo, manifest
	}
	manifest.Runtime = resolvedRuntime
	baseInfo.Runtime = resolvedRuntime
	baseInfo.Entry = manifest.Entry
	baseInfo.RestartRequired = resolvedRuntime == RuntimeInprocDLL

	allowAnyPlatform := resolvedRuntime == RuntimeFrontendOnly || resolvedRuntime == RuntimeLuaDriver
	if manifest.Platform != currentPlatform && !(allowAnyPlatform && strings.EqualFold(manifest.Platform, PlatformAny)) {
		baseInfo.Reason = fmt.Sprintf("平台不匹配（需要 %s，当前 %s）", manifest.Platform, currentPlatform)
		return baseInfo, manifest
	}

	if resolvedRuntime == RuntimeLuaDriver && manifest.Driver == nil {
		baseInfo.Reason = "lua-driver 驱动包必须声明 driver 元数据"
		return baseInfo, manifest
	}

	if manifest.Driver != nil {
		if strings.TrimSpace(manifest.Driver.DeviceFamily) == "" || strings.TrimSpace(manifest.Driver.Transport) == "" {
			baseInfo.Reason = "设备驱动包必须声明 driver.deviceFamily 与 driver.transport"
			return baseInfo, manifest
		}
		manifest.Driver.Transport = strings.ToLower(strings.TrimSpace(manifest.Driver.Transport))
		if manifest.Driver.Transport != "hid" {
			baseInfo.Reason = fmt.Sprintf("当前核心只支持 HID 设备驱动，不支持传输方式: %s", manifest.Driver.Transport)
			return baseInfo, manifest
		}
		if manifest.Role == "" {
			manifest.Role = driver.RolePrimaryCooler
		}
		baseInfo.Category = CategoryDeviceDriver
		baseInfo.Role = manifest.Role
		baseInfo.Driver = manifest.Driver
	} else if manifest.Role != "" {
		baseInfo.Role = manifest.Role
	}

	resolvedSlot, err := normalizeAndValidateUISlot(manifest.UISlot, manifest.Frontend)
	if err != nil {
		baseInfo.Reason = err.Error()
		return baseInfo, manifest
	}
	manifest.UISlot = resolvedSlot
	baseInfo.UISlot = resolvedSlot

	for _, entryRel := range []string{manifest.Backend, manifest.Entry, manifest.Frontend, manifest.Style} {
		if entryRel == "" {
			continue
		}
		if err := validateRelativeEntry(resolvedDir, entryRel); err != nil {
			baseInfo.Reason = err.Error()
			return baseInfo, manifest
		}
	}
	if manifest.Icon != "" && isRelativeFileReference(manifest.Icon) {
		if err := validateRelativeEntry(resolvedDir, manifest.Icon); err != nil {
			baseInfo.Reason = err.Error()
			return baseInfo, manifest
		}
	}

	if err := validateSettingsSchema(manifest.Settings); err != nil {
		baseInfo.Reason = err.Error()
		return baseInfo, manifest
	}
	if len(manifest.Settings) > 0 {
		baseInfo.Settings = cloneSettingFields(manifest.Settings)
	}

	baseInfo.Supported = true
	baseInfo.State = StateDiscovered
	return baseInfo, manifest
}

func normalizeAndValidateRuntime(runtimeName, backend, entry string) (string, error) {
	if runtimeName == "" {
		switch {
		case strings.HasSuffix(strings.ToLower(entry), ".lua"):
			return RuntimeLuaDriver, nil
		case strings.HasSuffix(strings.ToLower(backend), ".dll"):
			return RuntimeInprocDLL, nil
		case backend != "":
			return RuntimeSidecar, nil
		default:
			return RuntimeFrontendOnly, nil
		}
	}

	switch runtimeName {
	case RuntimeLuaDriver:
		if entry == "" || !strings.HasSuffix(strings.ToLower(entry), ".lua") {
			return "", fmt.Errorf("lua-driver 插件必须声明 .lua 驱动脚本入口")
		}
		if backend != "" {
			return "", fmt.Errorf("lua-driver 插件不能同时声明二进制后端入口")
		}
		return RuntimeLuaDriver, nil
	case RuntimeInprocDLL:
		if backend == "" || !strings.HasSuffix(strings.ToLower(backend), ".dll") {
			return "", fmt.Errorf("inproc-dll 插件必须声明 .dll 后端入口")
		}
		return RuntimeInprocDLL, nil
	case RuntimeSidecar:
		if backend == "" {
			return "", fmt.Errorf("sidecar 插件必须声明后端可执行入口")
		}
		return RuntimeSidecar, nil
	case RuntimeFrontendOnly:
		if backend != "" || entry != "" {
			return "", fmt.Errorf("frontend-only 插件不能声明后端入口")
		}
		return RuntimeFrontendOnly, nil
	default:
		return "", fmt.Errorf("不支持的运行模式: %s", runtimeName)
	}
}

func normalizeAndValidateUISlot(uiSlot, frontend string) (string, error) {
	if uiSlot == "" {
		if frontend != "" {
			return UISlotSettingsPanel, nil
		}
		return UISlotNone, nil
	}
	switch uiSlot {
	case UISlotSidebarPage, UISlotSettingsPanel, UISlotNone:
		return uiSlot, nil
	default:
		return "", fmt.Errorf("不支持的插件界面位置: %s", uiSlot)
	}
}

func isRelativeFileReference(val string) bool {
	if strings.ContainsAny(val, `/\`) {
		return true
	}
	ext := strings.ToLower(filepath.Ext(val))
	return ext != ""
}

func validateSettingsSchema(fields []SettingField) error {
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(fields))
	for i := range fields {
		key := strings.TrimSpace(fields[i].Key)
		if !settingKeyPattern.MatchString(key) {
			return fmt.Errorf("无效的插件设置项键名: %s", fields[i].Key)
		}
		if seen[key] {
			return fmt.Errorf("重复的插件设置项键名: %s", key)
		}
		seen[key] = true
		if strings.TrimSpace(fields[i].Title) == "" {
			return fmt.Errorf("插件设置项缺少标题: %s", key)
		}
		switch strings.ToLower(strings.TrimSpace(fields[i].Type)) {
		case "boolean", "string", "number", "slider":
		case "select":
			if len(fields[i].Options) == 0 {
				return fmt.Errorf("select 类型设置项缺少选项: %s", key)
			}
		default:
			return fmt.Errorf("不支持的插件设置项类型: %s (%s)", fields[i].Type, key)
		}
	}
	return nil
}

func cloneSettingFields(input []SettingField) []SettingField {
	if len(input) == 0 {
		return nil
	}
	out := make([]SettingField, len(input))
	for i, field := range input {
		if len(field.TitleI18n) > 0 {
			cp := make(map[string]string, len(field.TitleI18n))
			for k, v := range field.TitleI18n {
				cp[k] = v
			}
			field.TitleI18n = cp
		}
		if len(field.DescriptionI18n) > 0 {
			cp := make(map[string]string, len(field.DescriptionI18n))
			for k, v := range field.DescriptionI18n {
				cp[k] = v
			}
			field.DescriptionI18n = cp
		}
		if len(field.Options) > 0 {
			opts := make([]SettingOption, len(field.Options))
			for j, opt := range field.Options {
				if len(opt.LabelI18n) > 0 {
					cp := make(map[string]string, len(opt.LabelI18n))
					for k, v := range opt.LabelI18n {
						cp[k] = v
					}
					opt.LabelI18n = cp
				}
				opts[j] = opt
			}
			field.Options = opts
		}
		if field.Min != nil {
			v := *field.Min
			field.Min = &v
		}
		if field.Max != nil {
			v := *field.Max
			field.Max = &v
		}
		if field.Step != nil {
			v := *field.Step
			field.Step = &v
		}
		out[i] = field
	}
	return out
}

func validateRelativeEntry(resolvedPluginDir, relPath string) error {
	trimmed := strings.TrimSpace(relPath)
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, `\`) || strings.HasPrefix(trimmed, `/`) {
		return fmt.Errorf("入口路径不允许为绝对路径: %s", trimmed)
	}
	candidate := filepath.Clean(filepath.Join(resolvedPluginDir, filepath.FromSlash(trimmed)))
	if !isSubPath(resolvedPluginDir, candidate) {
		return fmt.Errorf("入口路径越出插件目录: %s", trimmed)
	}
	resolvedFile, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return fmt.Errorf("缺少入口文件: %s", trimmed)
	}
	if !isSubPath(resolvedPluginDir, resolvedFile) {
		return fmt.Errorf("入口文件符号链接越出插件目录: %s", trimmed)
	}
	info, err := os.Stat(resolvedFile)
	if err != nil || info.IsDir() {
		return fmt.Errorf("无效的入口文件: %s", trimmed)
	}
	return nil
}

func isSubPath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isCoreVersionCompatible(current, minimum string) bool {
	curTrimmed := strings.TrimSpace(current)
	if curTrimmed == "" || strings.EqualFold(curTrimmed, "dev") {
		return true
	}
	curParts, curOK := parseSemverTuple(curTrimmed)
	minParts, minOK := parseSemverTuple(minimum)
	if !minOK {
		return false
	}
	if !curOK {
		return true
	}
	for i := 0; i < 3; i++ {
		if curParts[i] > minParts[i] {
			return true
		}
		if curParts[i] < minParts[i] {
			return false
		}
	}
	return true
}

func parseSemverTuple(raw string) ([3]int, bool) {
	var parts [3]int
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if dash := strings.IndexAny(cleaned, "-+"); dash >= 0 {
		cleaned = cleaned[:dash]
	}
	segs := strings.Split(cleaned, ".")
	if len(segs) < 2 || len(segs) > 3 {
		return parts, false
	}
	for i := 0; i < len(segs); i++ {
		n, err := strconv.Atoi(segs[i])
		if err != nil || n < 0 {
			return parts, false
		}
		parts[i] = n
	}
	return parts, true
}
