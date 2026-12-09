// Package types 定义 FanControl 使用的共享类型。
package types

import (
	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"maps"
	"math"
	"strings"
)

// FanCurvePoint 风扇曲线点
type FanCurvePoint struct {
	Temperature int `json:"temperature"` // 温度 °C
	RPM         int `json:"rpm"`         // 转速 RPM
}

const (
	FanCurveMaxTemperature              = 110
	FanSpeedMinPercent                  = 0
	FanSpeedMaxPercent                  = 100
	ThemeModeSystem                     = "system"
	ThemeModeLight                      = "light"
	ThemeModeDark                       = "dark"
	ThemeModeClassic                    = "fancontrol-classic"
	ThemeModeTHRM                       = "thrm" // legacy configuration value
	WindowBlurAcrylic = "acrylic"
	WindowBlurMica    = "mica"
	WindowBlurTabbed  = "tabbed"
	WindowBlurOff     = "off"

	BatteryMonitorOnlyAutoStart = "autostart"
	BatteryMonitorOnlyStartup   = "startup"
	BatteryMonitorOnlyOff       = "off"
	TempSourceMax                       = "max"
	TempSourceCPU                       = "cpu"
	TempSourceGPU                       = "gpu"
	TempDeviceAuto                      = "auto"
	TempSensorAuto                      = "auto"
	GPUReadStateActive                  = "active"
	GPUReadStateNotPolled               = "notPolled"
	GPUReadStateUnavailable             = "unavailable"
	GPUReadStateError                   = "error"
	GPUReadStateUnknown                 = "unknown"
	TelemetrySourceBridge               = "bridge"
	TelemetrySourceBridgeCache          = "bridge-cache"
	TelemetrySourceLocal                = "local"
	TelemetrySourceWMI                  = "wmi"
	TelemetrySourceNVIDIA               = "nvidia"
	TelemetrySourceUnknown              = "unknown"
	TelemetryFailureStageNone           = "none"
	TelemetryFailureStageStarting       = "starting"
	TelemetryFailureStageTransport      = "transport"
	TelemetryFailureStageEmpty          = "empty"
	TelemetryFailureStageEnumeration    = "enumeration"
	TelemetryFailureStageSelection      = "selection"
	TelemetryFailureStageFallback       = "fallback"
	TelemetryStateFresh                 = "fresh"
	TelemetryStateDelayed               = "delayed"
	TelemetryStateUnavailable           = "unavailable"
	GPUReadModeAuto                     = "auto"
	GPUReadModeAlways                   = "always"
	GPUReadModeNever                    = "never"
	LearningBiasBalanced                = "balanced"
	LearningBiasCooling                 = "cooling"
	LearningBiasQuiet                   = "quiet"
	DeviceTransportWiFi                 = "wifi"
	DeviceTransportHID                  = "hid"
	DeviceTransportUSB                  = "usb"
	DeviceTransportBLE                  = "ble"
	DeviceTransportSerial               = "serial"
	FanSpeedUnitPercent                 = "percent"
	FanSpeedUnitPercent1000             = "percent_1000"
	FanSpeedUnitRPM                     = "rpm"
	DefaultFanDeviceIP                  = "192.168.137.2"
	WiFiSmartStartStopStandbyMinPercent = 1
	PowerSpoofPercentMin                = 0
	PowerSpoofPercentMax                = 1000
	PowerSpoofOffsetMin                 = -10000
	PowerSpoofOffsetMax                 = 10000
)

const (
	DefaultTemperatureHistoryRetentionHours = 1
	MaxTemperatureHistoryRetentionHours     = 24
)

func NormalizeTemperatureHistoryRetentionHours(hours int) int {
	if hours < DefaultTemperatureHistoryRetentionHours {
		return DefaultTemperatureHistoryRetentionHours
	}
	if hours > MaxTemperatureHistoryRetentionHours {
		return MaxTemperatureHistoryRetentionHours
	}
	return hours
}

func NormalizeDeviceTransport(transport string) string {
	switch transport {
	case DeviceTransportHID:
		return DeviceTransportHID
	case DeviceTransportUSB:
		return DeviceTransportUSB
	case DeviceTransportBLE:
		return DeviceTransportBLE
	case DeviceTransportSerial:
		return DeviceTransportSerial
	default:
		return DeviceTransportWiFi
	}
}

func IsManualCompatibilityDeviceTransport(transport string) bool {
	switch NormalizeDeviceTransport(transport) {
	case DeviceTransportWiFi, DeviceTransportSerial:
		return true
	default:
		return false
	}
}

func IsNativeDeviceTransport(transport string) bool {
	switch NormalizeDeviceTransport(transport) {
	case DeviceTransportBLE, DeviceTransportHID, DeviceTransportUSB:
		return true
	default:
		return false
	}
}

func ClampFanPercent(percent int) int {
	if percent < FanSpeedMinPercent {
		return FanSpeedMinPercent
	}
	if percent > FanSpeedMaxPercent {
		return FanSpeedMaxPercent
	}
	return percent
}

func ClampWiFiSmartStartStopStandbyPercent(percent int) int {
	if percent < WiFiSmartStartStopStandbyMinPercent {
		return WiFiSmartStartStopStandbyMinPercent
	}
	return ClampFanPercent(percent)
}

// NormalizeThemeMode 归一化主题模式。
//
// 取值说明：
//   - system/light/dark：内置基础主题。
//   - 其它合法 id（小写字母/数字/-/_）：视为自定义主题 id（如 "fancontrol-classic"），原样透传，
//     由前端按安装目录/用户目录下发现的主题加载对应 CSS。
//   - 空值或非法字符：回退为 system。
func NormalizeThemeMode(mode string) string {
	switch mode {
	case ThemeModeLight:
		return ThemeModeLight
	case ThemeModeDark:
		return ThemeModeDark
	case ThemeModeSystem:
		return ThemeModeSystem
	case ThemeModeTHRM:
		return ThemeModeClassic
	}
	if isValidThemeID(mode) {
		return mode
	}
	return ThemeModeSystem
}

// NormalizeWindowBlur 归一化窗口材质，旧版 on/auto 与非法值回退为 Mica。
func NormalizeWindowBlur(mode string) string {
	switch mode {
	case WindowBlurAcrylic:
		return WindowBlurAcrylic
	case WindowBlurMica:
		return WindowBlurMica
	case WindowBlurTabbed:
		return WindowBlurTabbed
	case WindowBlurOff:
		return WindowBlurOff
	default:
		return WindowBlurMica
	}
}

// NormalizeBatteryMonitorOnlyMode 归一化离电启动仅监控节能方案，旧版空值与非法值回退为 autostart。
func NormalizeBatteryMonitorOnlyMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case BatteryMonitorOnlyAutoStart:
		return BatteryMonitorOnlyAutoStart
	case BatteryMonitorOnlyStartup:
		return BatteryMonitorOnlyStartup
	case BatteryMonitorOnlyOff:
		return BatteryMonitorOnlyOff
	default:
		return BatteryMonitorOnlyAutoStart
	}
}

// isValidThemeID 校验自定义主题 id：仅允许小写字母、数字、连字符、下划线。
// 与 internal/theme 包的校验保持一致，避免非法值被写入配置或用作 CSS 选择器。
func isValidThemeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return true
}

// NormalizeTempSource 归一化控温温度来源，非法值回退为 max。
func NormalizeTempSource(source string) string {
	switch source {
	case TempSourceCPU:
		return TempSourceCPU
	case TempSourceGPU:
		return TempSourceGPU
	default:
		return TempSourceMax
	}
}

func NormalizeGPUReadMode(mode string) string {
	switch mode {
	case GPUReadModeAlways:
		return GPUReadModeAlways
	case GPUReadModeNever:
		return GPUReadModeNever
	default:
		return GPUReadModeAuto
	}
}

// NormalizeSensorSelection 归一化传感器选择，空值回退为 auto。
func NormalizeSensorSelection(selection string) string {
	if selection == "" {
		return TempSensorAuto
	}
	return selection
}

// NormalizePowerSpoofConfig keeps display-only power spoofing bounded and finite.
func NormalizePowerSpoofConfig(cfg *AppConfig) {
	if cfg == nil {
		return
	}
	cfg.PowerSpoofPercent, cfg.PowerSpoofOffsetWatts = normalizePowerSpoofPair(cfg.PowerSpoofPercent, cfg.PowerSpoofOffsetWatts)
	cfg.CPUPowerSpoofPercent, cfg.CPUPowerSpoofOffsetWatts = normalizePowerSpoofPair(cfg.CPUPowerSpoofPercent, cfg.CPUPowerSpoofOffsetWatts)
	cfg.GPUPowerSpoofPercent, cfg.GPUPowerSpoofOffsetWatts = normalizePowerSpoofPair(cfg.GPUPowerSpoofPercent, cfg.GPUPowerSpoofOffsetWatts)
}

func normalizePowerSpoofPair(percent, offset float64) (float64, float64) {
	if math.IsNaN(percent) || math.IsInf(percent, 0) {
		percent = 100
	}
	percent = math.Max(PowerSpoofPercentMin, math.Min(PowerSpoofPercentMax, percent))
	if math.IsNaN(offset) || math.IsInf(offset, 0) {
		offset = 0
	}
	offset = math.Max(PowerSpoofOffsetMin, math.Min(PowerSpoofOffsetMax, offset))
	return percent, offset
}

// SpoofDisplayedPower changes presentation only; callers keep real telemetry untouched.
func SpoofDisplayedPower(value, percent, offset float64) float64 {
	if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return value
	}
	result := value*percent/100 + offset
	if math.IsNaN(result) || math.IsInf(result, 0) {
		return value
	}
	return math.Max(0, result)
}

// NormalizeDeviceSelection 归一化设备选择，空值回退为 auto。
func NormalizeDeviceSelection(selection string) string {
	if selection == "" {
		return TempDeviceAuto
	}
	return selection
}

// NormalizeLearningBias 归一化学习倾向，非法值回退为 balanced。
func NormalizeLearningBias(bias string) string {
	switch bias {
	case LearningBiasCooling:
		return LearningBiasCooling
	case LearningBiasQuiet:
		return LearningBiasQuiet
	default:
		return LearningBiasBalanced
	}
}

// TemperatureSelection 温度读取选择配置。
type TemperatureSelection struct {
	TempSource            string `json:"tempSource"`
	GpuDevice             string `json:"gpuDevice"`
	CpuSensor             string `json:"cpuSensor"`
	GpuSensor             string `json:"gpuSensor"`
	CpuPowerSensor        string `json:"cpuPowerSensor"`
	GpuPowerSensor        string `json:"gpuPowerSensor"`
	GpuReadMode           string `json:"gpuReadMode"`
	GpuLowPowerProtection bool   `json:"gpuLowPowerProtection"`
	OmitSensorLists       bool   `json:"omitSensorLists,omitempty"`
	ForcePollGpu          bool   `json:"forcePollGpu,omitempty"`
	LowPowerMode          bool   `json:"lowPowerMode,omitempty"`
}

// NormalizeTemperatureSelection 归一化温度选择配置。
func NormalizeTemperatureSelection(selection TemperatureSelection) TemperatureSelection {
	selection.TempSource = NormalizeTempSource(selection.TempSource)
	selection.GpuDevice = NormalizeDeviceSelection(selection.GpuDevice)
	selection.CpuSensor = NormalizeSensorSelection(selection.CpuSensor)
	selection.GpuSensor = NormalizeSensorSelection(selection.GpuSensor)
	selection.CpuPowerSensor = NormalizeSensorSelection(selection.CpuPowerSensor)
	selection.GpuPowerSensor = NormalizeSensorSelection(selection.GpuPowerSensor)
	if selection.GpuReadMode == "" {
		if selection.GpuLowPowerProtection {
			selection.GpuReadMode = GPUReadModeAuto
		} else {
			selection.GpuReadMode = GPUReadModeAlways
		}
	}
	selection.GpuReadMode = NormalizeGPUReadMode(selection.GpuReadMode)
	selection.GpuLowPowerProtection = selection.GpuReadMode != GPUReadModeAlways
	if selection.GpuReadMode == GPUReadModeNever && selection.TempSource == TempSourceGPU {
		selection.TempSource = TempSourceCPU
	}
	return selection
}

// GetDefaultTemperatureSelection 获取默认温度选择配置。
func GetDefaultTemperatureSelection() TemperatureSelection {
	return TemperatureSelection{
		TempSource:            TempSourceMax,
		GpuDevice:             TempDeviceAuto,
		CpuSensor:             TempSensorAuto,
		GpuSensor:             TempSensorAuto,
		CpuPowerSensor:        TempSensorAuto,
		GpuPowerSensor:        TempSensorAuto,
		GpuReadMode:           GPUReadModeAuto,
		GpuLowPowerProtection: true,
	}
}

// TemperatureSensor 可选温度传感器信息。
type TemperatureSensor struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Value int    `json:"value"`
}

// TemperatureGPUDevice 可选 GPU 设备信息。
type TemperatureGPUDevice struct {
	Key          string              `json:"key"`
	Name         string              `json:"name"`
	Vendor       string              `json:"vendor"`
	Sensors      []TemperatureSensor `json:"sensors"`
	PowerSensors []PowerSensor       `json:"powerSensors"`
}

// PowerSensor 可选功耗传感器信息。
type PowerSensor struct {
	Key   string  `json:"key"`
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

// FanCurveProfile 温控曲线方案
type FanCurveProfile struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Curve []FanCurvePoint `json:"curve"`
}

// DeviceFanCurveProfilesState stores curve profiles for a single device.
type DeviceFanCurveProfilesState struct {
	Profiles      []FanCurveProfile         `json:"profiles"`
	ActiveID      string                    `json:"activeId"`
	FanCurve      []FanCurvePoint           `json:"fanCurve,omitempty"`
	ManualGearRPM map[string]map[string]int `json:"manualGearRpm,omitempty"`
}

// FanCurveProfilesPayload 风扇曲线方案返回载荷
type FanCurveProfilesPayload struct {
	Profiles []FanCurveProfile `json:"profiles"`
	ActiveID string            `json:"activeId"`
}

// FanData 风扇数据结构
type FanData struct {
	ReportID     uint8  `json:"reportId"`
	MagicSync    uint16 `json:"magicSync"`
	Command      uint8  `json:"command"`
	Status       uint8  `json:"status"`
	GearSettings uint8  `json:"gearSettings"`
	CurrentMode  uint8  `json:"currentMode"`
	Reserved1    uint8  `json:"reserved1"`
	CurrentRPM   uint16 `json:"currentRpm"`
	TargetRPM    uint16 `json:"targetRpm"`
	// CurveTargetRPM 是本机按当前温度在生效曲线上算出的目标转速（含已学偏移），**只给界面显示**。
	//
	// 与 TargetRPM 的分工：TargetRPM 表示"设备当前持有的目标"，只有固定转速写入才会更新，
	// 变频（曲线跟随）下主机不下发转速、该值会一直停在最后一次固定写入上；所以曲线模式的目标读数
	// 必须走本字段。它不参与任何下发节流判断（那些判断读的是 TargetRPM），改它不会影响控制行为。
	CurveTargetRPM    uint16                    `json:"curveTargetRpm"`
	MaxGear           string                    `json:"maxGear"`
	SetGear           string                    `json:"setGear"`
	WorkMode          string                    `json:"workMode"`
	Transport         string                    `json:"transport,omitempty"`
	SpeedUnit         string                    `json:"speedUnit,omitempty"`
	ControlUnit       string                    `json:"controlUnit,omitempty"`
	TelemetryUnit     string                    `json:"telemetryUnit,omitempty"`
	PhysicalRPM        int                       `json:"physicalRpm,omitempty"`
	PhysicalRPMValid   bool                      `json:"physicalRpmValid,omitempty"`
	TargetPercentTicks int                       `json:"targetPercentTicks,omitempty"`
	MinActiveTarget    int                       `json:"minActiveTarget,omitempty"`
	SupportsZeroTarget bool                      `json:"supportsZeroTarget,omitempty"`
	OperationalState   string                    `json:"operationalState,omitempty"`
	StallAlert        bool                      `json:"stallAlert,omitempty"`
	FlyDigiCapability *FlyDigiRuntimeCapability `json:"flyDigiCapability,omitempty"`
}

// DeviceDebugFrame is a captured low-level device protocol frame.
type DeviceDebugFrame struct {
	ID               uint64 `json:"id"`
	Direction        string `json:"direction"`
	Transport        string `json:"transport"`
	Timestamp        string `json:"timestamp"`
	RawHex           string `json:"rawHex"`
	FrameHex         string `json:"frameHex"`
	Command          string `json:"command"`
	Length           int    `json:"length"`
	PayloadHex       string `json:"payloadHex"`
	ChecksumOK       bool   `json:"checksumOk"`
	ChecksumRule     string `json:"checksumRule,omitempty"`
	ChecksumExpected string `json:"checksumExpected,omitempty"`
	Description      string `json:"description"`
	Decoded          string `json:"decoded,omitempty"`
	Parsed           any    `json:"parsed,omitempty"`
}

// DeviceSettings contains settings read back from the device firmware.
type DeviceSettings struct {
	Available         bool                      `json:"available"`
	Source            string                    `json:"source"`
	ReadAt            string                    `json:"readAt"`
	Model             string                    `json:"model,omitempty"`
	GearRPMTable      []DeviceGearRPM           `json:"gearRpmTable,omitempty"`
	WorkMode          string                    `json:"workMode,omitempty"`
	WorkModeName      string                    `json:"workModeName,omitempty"`
	RGBState          string                    `json:"rgbState,omitempty"`
	RGBStateName      string                    `json:"rgbStateName,omitempty"`
	Status            *DeviceStatusRead         `json:"status,omitempty"`
	FlyDigiCapability *FlyDigiRuntimeCapability `json:"flyDigiCapability,omitempty"`
	RawFrames         []DeviceDebugFrame        `json:"rawFrames,omitempty"`
}

type DeviceGearRPM struct {
	Gear  int    `json:"gear"`
	Label string `json:"label"`
	RPM   int    `json:"rpm"`
}

type DeviceStatusRead struct {
	GearSetting        string `json:"gearSetting,omitempty"`
	MaxGear            string `json:"maxGear,omitempty"`
	Selected           string `json:"selected,omitempty"`
	Mode               string `json:"mode,omitempty"`
	ModeName           string `json:"modeName,omitempty"`
	SmartStartStop     string `json:"smartStartStop,omitempty"`
	SmartStartStopName string `json:"smartStartStopName,omitempty"`
	CurrentRPM         int    `json:"currentRpm,omitempty"`
	TargetRPM          int    `json:"targetRpm,omitempty"`
}

// DeviceDebugCommandPreset describes a safe command that can be sent from the debug panel.
type DeviceDebugCommandPreset struct {
	Name        string `json:"name"`
	CommandHex  string `json:"commandHex"`
	Description string `json:"description"`
}

// DeviceDebugCommandResult is returned after sending a debug command.
type DeviceDebugCommandResult struct {
	Transport string             `json:"transport"`
	InputHex  string             `json:"inputHex"`
	FrameHex  string             `json:"frameHex"`
	RawHex    string             `json:"rawHex"`
	WaitMs    int                `json:"waitMs"`
	Frames    []DeviceDebugFrame `json:"frames"`
}

// GearCommand 挡位命令结构
type GearCommand struct {
	Name    string `json:"name"`    // 挡位名称
	Command []byte `json:"command"` // 命令字节
	RPM     int    `json:"rpm"`     // 对应转速
}

// TemperatureData 温度数据
type TemperatureData struct {
	CPUTemp               int                    `json:"cpuTemp"` // CPU温度
	GPUTemp               int                    `json:"gpuTemp"` // GPU温度
	CPUPowerWatts         float64                `json:"cpuPowerWatts,omitempty"`
	GPUPowerWatts         float64                `json:"gpuPowerWatts,omitempty"`
	GPUReadState          string                 `json:"gpuReadState,omitempty"`
	MaxTemp               int                    `json:"maxTemp"`           // 最高温度
	ControlTemp           int                    `json:"controlTemp"`       // 当前控温基准温度
	ControlSource         string                 `json:"controlSource"`     // 当前控温基准来源
	SelectedGpuDevice     string                 `json:"selectedGpuDevice"` // 当前选中的 GPU 设备 key
	CpuModel              string                 `json:"cpuModel"`          // 当前识别的 CPU 型号
	GpuModel              string                 `json:"gpuModel"`          // 当前识别的 GPU 型号
	CpuSensors            []TemperatureSensor    `json:"cpuSensors"`        // 当前识别到的 CPU 温度传感器
	GpuSensors            []TemperatureSensor    `json:"gpuSensors"`        // 当前识别到的 GPU 温度传感器
	CpuPowerSensors       []PowerSensor          `json:"cpuPowerSensors"`   // 当前识别到的 CPU 功耗传感器
	GpuPowerSensors       []PowerSensor          `json:"gpuPowerSensors"`   // 当前识别到的 GPU 功耗传感器
	GpuDevices            []TemperatureGPUDevice `json:"gpuDevices"`        // 当前识别到的 GPU 设备列表
	UpdateTime            int64                  `json:"updateTime"`        // 更新时间戳
	BridgeOk              bool                   `json:"bridgeOk"`          // 桥接程序是否正常
	BridgeMsg             string                 `json:"bridgeMessage"`     // 桥接故障提示
	TelemetrySource       string                 `json:"telemetrySource,omitempty"`
	CPUTelemetrySource    string                 `json:"cpuTelemetrySource,omitempty"`
	GPUTelemetrySource    string                 `json:"gpuTelemetrySource,omitempty"`
	TelemetryFailureStage     string                 `json:"telemetryFailureStage,omitempty"`
	TelemetryState            string                 `json:"telemetryState"` // 前端展示用的遥测可信度
	TelemetryFresh            bool                   `json:"-"`              // 本轮是否直接读取到有效桥接遥测
	BridgeGpuMonitoringActive bool                   `json:"-"`              // 内部诊断：桥接当前是否已开启 GPU 传感器轮询
}

// TemperatureHistoryPoint CPU/GPU 温度历史点。
type TemperatureHistoryPoint struct {
	Timestamp     int64   `json:"timestamp"`
	CPUTemp       int     `json:"cpuTemp"`
	GPUTemp       int     `json:"gpuTemp"`
	FanRPM        int     `json:"fanRpm"`
	CPUPowerWatts float64 `json:"cpuPowerWatts,omitempty"`
	GPUPowerWatts float64 `json:"gpuPowerWatts,omitempty"`
	// GapBeforeSeconds 本点与上一个点之间的空洞秒数（设备独占任务把采样循环饿住时 > 0）。
	// 图表据此断开折线，而不是把十几秒的空洞画成一条直线。0 = 正常连续采样。
	GapBeforeSeconds int `json:"gapBeforeSeconds,omitempty"`
}

// TemperatureHistoryPayload 温度历史返回载荷。
type TemperatureHistoryPayload struct {
	Enabled               bool                      `json:"enabled"`
	SampleIntervalSeconds int                       `json:"sampleIntervalSeconds"`
	RetentionHours        int                       `json:"retentionHours"`
	Points                []TemperatureHistoryPoint `json:"points"`
}

// BridgeTemperatureData 桥接程序返回的温度数据
type BridgeTemperatureData struct {
	CpuTemp               int                    `json:"cpuTemp"`
	GpuTemp               int                    `json:"gpuTemp"`
	CpuPowerWatts         float64                `json:"cpuPowerWatts,omitempty"`
	GpuPowerWatts         float64                `json:"gpuPowerWatts,omitempty"`
	GPUReadState          string                 `json:"gpuReadState,omitempty"`
	MaxTemp               int                    `json:"maxTemp"`
	ControlTemp           int                    `json:"controlTemp"`
	ControlSource         string                 `json:"controlSource"`
	SelectedGpuDevice     string                 `json:"selectedGpuDevice"`
	CpuModel              string                 `json:"cpuModel"`
	GpuModel              string                 `json:"gpuModel"`
	CpuSensors            []TemperatureSensor    `json:"cpuSensors"`
	GpuSensors            []TemperatureSensor    `json:"gpuSensors"`
	CpuPowerSensors       []PowerSensor          `json:"cpuPowerSensors"`
	GpuPowerSensors       []PowerSensor          `json:"gpuPowerSensors"`
	GpuDevices            []TemperatureGPUDevice `json:"gpuDevices"`
	UpdateTime            int64                  `json:"updateTime"`
	Success               bool                   `json:"success"`
	Error                 string                 `json:"error"`
	TelemetrySource       string                 `json:"telemetrySource,omitempty"`
	TelemetryFailureStage string                 `json:"telemetryFailureStage,omitempty"`
	GpuMonitoringActive   bool                   `json:"gpuMonitoringActive,omitempty"`
}

// BridgeCommand 桥接程序命令
type BridgeCommand struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

// BridgeResponse 桥接程序响应
type BridgeResponse struct {
	Success bool                   `json:"success"`
	Error   string                 `json:"error"`
	Data    *BridgeTemperatureData `json:"data"`
}

// RGBColor RGB 颜色
type RGBColor struct {
	R byte `json:"r"`
	G byte `json:"g"`
	B byte `json:"b"`
}

// LightStripConfig 灯带配置
type LightStripConfig struct {
	Mode       string     `json:"mode"`       // off/smart_temp/static_single/static_multi/rotation/flowing/breathing
	Speed      string     `json:"speed"`      // fast/medium/slow
	Brightness int        `json:"brightness"` // 0-100
	Colors     []RGBColor `json:"colors"`     // 颜色列表
}

// SmartControlConfig 智能控温配置
type FanGearTarget struct {
	Gear  string `json:"gear"`
	Level string `json:"level"`
}

type LegionFnQConfig struct {
	Enabled     bool                     `json:"enabled"`
	TakeOverFan bool                     `json:"takeOverFan"`
	ModeMapping map[string]FanGearTarget `json:"modeMapping"`
}

type LegionFnQSupportCache struct {
	Checked   bool `json:"checked"`
	Supported bool `json:"supported"`
}

const DefaultRTSSUpdateIntervalMS = 1000

const (
	RTSSPositionModeAnchor = "anchor"
	RTSSPositionModeCustom = "custom"
	defaultRTSSPositionX   = 0
	defaultRTSSPositionY   = 0
	minRTSSPosition        = -1000
	maxRTSSPosition        = 1000
)

type RTSSConfig struct {
	Enabled          bool   `json:"enabled"`
	UpdateIntervalMS int    `json:"updateIntervalMs"`
	PositionMode     string `json:"positionMode"`
	PositionX        int    `json:"positionX"`
	PositionY        int    `json:"positionY"`
}

func GetDefaultRTSSConfig() RTSSConfig {
	return RTSSConfig{
		Enabled:          false,
		UpdateIntervalMS: DefaultRTSSUpdateIntervalMS,
		PositionMode:     RTSSPositionModeAnchor,
		PositionX:        defaultRTSSPositionX,
		PositionY:        defaultRTSSPositionY,
	}
}

func NormalizeRTSSConfig(cfg RTSSConfig) (RTSSConfig, bool) {
	changed := false
	switch cfg.UpdateIntervalMS {
	case 250, 500, 1000, 2000:
	default:
		cfg.UpdateIntervalMS = DefaultRTSSUpdateIntervalMS
		changed = true
	}
	if cfg.PositionMode == "" {
		cfg.PositionMode = RTSSPositionModeAnchor
		changed = true
	}
	if cfg.PositionMode != RTSSPositionModeAnchor && cfg.PositionMode != RTSSPositionModeCustom {
		cfg.PositionMode = RTSSPositionModeAnchor
		changed = true
	}
	if cfg.PositionX < minRTSSPosition {
		cfg.PositionX = minRTSSPosition
		changed = true
	} else if cfg.PositionX > maxRTSSPosition {
		cfg.PositionX = maxRTSSPosition
		changed = true
	}
	if cfg.PositionY < minRTSSPosition {
		cfg.PositionY = minRTSSPosition
		changed = true
	} else if cfg.PositionY > maxRTSSPosition {
		cfg.PositionY = maxRTSSPosition
		changed = true
	}
	return cfg, changed
}

type SmartControlConfig struct {
	Enabled                           bool             `json:"enabled"`              // 智能耦合控制开关
	Learning                          bool             `json:"learning"`             // 学习开关
	LearningBias                      string           `json:"learningBias"`         // 学习倾向: balanced/cooling/quiet
	FilterTransientSpike              bool             `json:"filterTransientSpike"` // 是否过滤孤立温度尖峰
	TargetTemp                        int              `json:"targetTemp"`           // 目标温度(°C)
	Aggressiveness                    int              `json:"aggressiveness"`       // 响应激进度(1-10)
	Hysteresis                        int              `json:"hysteresis"`           // 滞回温差(°C)
	MinRPMChange                      int              `json:"minRpmChange"`         // 最小生效转速变化(RPM)
	RampUpLimit                       int              `json:"rampUpLimit"`          // 每次更新最大升速(RPM)
	RampDownLimit                     int              `json:"rampDownLimit"`        // 每次更新最大降速(RPM)
	LearnRate                         int              `json:"learnRate"`            // 学习速度(1-10)
	LearnWindow                       int              `json:"learnWindow"`          // 稳态学习窗口(采样点)
	LearnDelay                        int              `json:"learnDelay"`           // 学习延迟步数(处理热惯性)
	OverheatWeight                    int              `json:"overheatWeight"`       // 过热惩罚权重
	RPMDeltaWeight                    int              `json:"rpmDeltaWeight"`       // 转速变化惩罚权重
	NoiseWeight                       int              `json:"noiseWeight"`          // 高转速噪音惩罚权重
	TrendGain                         int              `json:"trendGain"`            // 温升趋势前馈增益
	MaxLearnOffset                    int              `json:"maxLearnOffset"`       // 学习偏移上限(RPM)
	LearnedOffsets                    []int            `json:"learnedOffsets"`       // 每个曲线点的学习偏移(RPM)
	LearnedOffsetsHeat                []int            `json:"learnedOffsetsHeat"`   // 升温工况学习偏移(RPM)
	LearnedOffsetsCool                []int            `json:"learnedOffsetsCool"`   // 降温工况学习偏移(RPM)
	LearnedRateHeat                   []int            `json:"learnedRateHeat"`      // 升温变化率学习偏置(分桶RPM)
	LearnedRateCool                   []int            `json:"learnedRateCool"`      // 降温变化率学习偏置(分桶RPM)
	LearnedOffsetsByProfile           map[string][]int `json:"learnedOffsetsByProfile,omitempty"`
	TemperatureRisePrediction         bool             `json:"temperatureRisePrediction"`
	TemperatureRisePredictionMaxBoost int              `json:"temperatureRisePredictionMaxBoost"`
}

// AppConfig 应用配置
type AppConfig struct {
	LegionFnQ        LegionFnQConfig       `json:"legionFnQ"`
	LegionFnQSupport LegionFnQSupportCache `json:"legionFnQSupport"`
	RTSS             RTSSConfig            `json:"rtss"`
	Plugins          map[string]bool       `json:"plugins,omitempty"`
	DeviceDrivers    map[string]bool       `json:"deviceDrivers,omitempty"`
	PluginDevPaths   []string              `json:"pluginDevPaths,omitempty"`
	PluginCatalogURL string                `json:"pluginCatalogUrl,omitempty"`
	// NativeAutoBLEScanUnix 是上一次自动连接真的做过 BLE 扫描的 Unix 秒，0 表示没记录。
	// 它是 device.Manager.lastAutoBLEScanAt（内存字段）的落盘镜像，用于重启后在冷却窗口内
	// 跳过注定失败的 BLE 扫描。
	NativeAutoBLEScanUnix             int64                                  `json:"nativeAutoBLEScanUnix,omitempty"`
	ActiveDeviceProfileID             string                                 `json:"activeDeviceProfileId"`
	ActiveDeviceProfileIDsByTransport map[string]string                      `json:"activeDeviceProfileIdsByTransport,omitempty"`
	DeviceProfiles                    []DeviceProfile                        `json:"deviceProfiles,omitempty"`
	DeviceTransport                   string                                 `json:"deviceTransport"`          // 设备连接方式
	FanControlDeviceIp                string                                 `json:"fanControlDeviceIp"`       // WiFi 控制器地址
	WiFiCompatibilityEnabled          bool                                   `json:"wifiCompatibilityEnabled"` // WiFi 兼容模式
	WiFiConnectionPriorityEnabled     bool                                   `json:"wifiConnectionPriorityEnabled"`
	WiFiDynamicIPCompatibilityEnabled bool                                   `json:"wifiDynamicIpCompatibilityEnabled"`
	WiFiSmartStartStopEnabled         bool                                   `json:"wifiSmartStartStopEnabled"`
	WiFiSmartStartStopStandbySpeed    int                                    `json:"wifiSmartStartStopStandbySpeed"`
	SerialCompatibilityEnabled        bool                                   `json:"serialCompatibilityEnabled"` // 虚拟串口/COM 兼容模式
	AutoControl                       bool                                   `json:"autoControl"`                // 智能变频开关
	ManualGearToggleHotkey            string                                 `json:"manualGearToggleHotkey"`     // 切换手动挡位快捷键
	AutoControlToggleHotkey           string                                 `json:"autoControlToggleHotkey"`    // 开关智能变频快捷键
	CurveProfileToggleHotkey          string                                 `json:"curveProfileToggleHotkey"`   // 切换温控曲线方案快捷键
	ManualGearLevels                  map[string]string                      `json:"manualGearLevels"`           // 每个大挡位记忆的小挡位(低中高)
	ManualGearRPM                     map[string]map[string]int              `json:"manualGearRpm"`              // 每个大挡位低/中/高的自定义转速
	FanCurve                          []FanCurvePoint                        `json:"fanCurve"`                   // 风扇曲线
	FanCurveProfiles                  []FanCurveProfile                      `json:"fanCurveProfiles"`           // 风扇曲线方案列表
	FanCurveProfilesByDevice          map[string]DeviceFanCurveProfilesState `json:"fanCurveProfilesByDevice,omitempty"`
	NoiseDiagnosticsByDevice          map[string]NoiseDiagnosticResult       `json:"noiseDiagnosticsByDevice,omitempty"`
	AxisNoiseProfilesByDevice         map[string]AxisNoiseProfile            `json:"axisNoiseProfilesByDevice,omitempty"`
	ActiveFanCurveProfileID           string                                 `json:"activeFanCurveProfileId"`      // 当前激活曲线方案ID
	SceneRules                        []SceneRule                            `json:"sceneRules,omitempty"`         // 情景规则（按前台进程自动施加档位/灯效）
	SceneBaselineGear                 int                                    `json:"sceneBaselineGear"`            // 无情景匹配时要回落到的档位；0=不改变（显式回落，不用隐式状态）
	BlackSharkLcdItems                []int                                  `json:"blackSharkLcdItems,omitempty"` // LCD 显示参数（0xC2）：屏上三格显示哪三项，顺序即左右顺序
	// BlackSharkRgbCache 是上次从设备读到的那份灯效状态：读一次要逐个模式发 0x14，慢；
	// 不缓存则每次重启界面都是空的、必须再点一次「读取灯效」。
	BlackSharkRgbCache       *BlackSharkRgbLighting `json:"blackSharkRgbCache,omitempty"`
	BlackSharkRgbCacheAtUnix int64                  `json:"blackSharkRgbCacheAtUnix,omitempty"`
	// BlackSharkStateCache 是上次从设备读到的那份黑鲨状态（开关族 + 四档配置），
	// 与灯效缓存分开存：那是"按槽位逐个读"的另一条链路，读一次 13 条查询、BLE 上要好几秒。
	// 落盘之后进设备页/风扇页零设备 IO 就能出画面，设备回读只在后台做校验。
	BlackSharkStateCache       *BlackSharkStateSnapshot `json:"blackSharkStateCache,omitempty"`
	BlackSharkStateCacheAtUnix int64                    `json:"blackSharkStateCacheAtUnix,omitempty"`
	// BlackSharkFirmwareCache 是最近一次成功的固件更新检查结果，落盘供重启后直接显示
	// （设备侧的检查缓存只在内存里，重启即失；CheckedAt 也用它做"多久没查了"的节流判据）。
	BlackSharkFirmwareCache *BlackSharkFirmwareStatus `json:"blackSharkFirmwareCache,omitempty"`
	BlackSharkLcdPos        int                       `json:"blackSharkLcdPos"` // 0xC2 的 pos 字段（官方取值域 0..3）；目前只标定到 0，越界拒发（见 deviceproto.BlackSharkLcdCalibratedPosMax）

	// BlackSharkHostVariableSpeed 决定黑鲨变频由谁实现（两套实现并存，只能二选一）：
	//   · false（默认）= 设备侧跟随：主机把该档的真实 4 点曲线写进设备，之后只推温度，设备自己插值；
	//   · true = 主机侧调速（对齐上游）：主机每拍插值出目标转速，用 `0x24` 固定值形态（form=0）下发。
	// 打开主机侧调速后设备停在"固定转速"形态，黑鲨固件因此不再运行 LCD 屏保（见面板上的说明）。
	BlackSharkHostVariableSpeed bool `json:"blackSharkHostVariableSpeed,omitempty"`

	// BlackSharkLcdScreenBeforeHostSpeed 记录"主机侧调速接管前 LCD 屏保是不是开着的"。
	// 指针而非 bool：nil（没接管过/已归还）与 false（接管时本来就是关的）是两件事，
	// 混淆会让本该恢复的屏保永远回不来。
	BlackSharkLcdScreenBeforeHostSpeed *bool `json:"blackSharkLcdScreenBeforeHostSpeed,omitempty"`

	GearLight                bool               `json:"gearLight"`             // 挡位灯
	PowerOnStart             bool               `json:"powerOnStart"`          // 通电自启动
	PowerSpoofEnabled        bool               `json:"powerSpoofEnabled"`     // 仅前端显示功耗欺骗
	PowerSpoofPercent        float64            `json:"powerSpoofPercent"`     // 旧版显示功耗倍率百分比
	PowerSpoofOffsetWatts    float64            `json:"powerSpoofOffsetWatts"` // 旧版显示功耗固定偏移(W)
	CPUPowerSpoofPercent     float64            `json:"cpuPowerSpoofPercent"`
	CPUPowerSpoofOffsetWatts float64            `json:"cpuPowerSpoofOffsetWatts"`
	GPUPowerSpoofPercent     float64            `json:"gpuPowerSpoofPercent"`
	GPUPowerSpoofOffsetWatts float64            `json:"gpuPowerSpoofOffsetWatts"`
	WindowsAutoStart         bool               `json:"windowsAutoStart"`                 // Windows开机自启动
	MonitorOnly              bool               `json:"monitorOnly"`                      // 仅监控模式（持久配置）
	BatteryMonitorOnlyMode   string             `json:"batteryMonitorOnlyMode"`           // 离电启动仅监控节能方案: autostart/startup/off
	ThemeMode                string             `json:"themeMode"`                        // 主题模式: system/light/dark/thrm
	WindowBlur               string             `json:"windowBlur"`                       // 窗口材质: acrylic/mica/tabbed/off
	SmartStartStop           string             `json:"smartStartStop"`                   // 智能启停
	Brightness               int                `json:"brightness"`                       // 亮度
	TempUpdateRate           int                `json:"tempUpdateRate"`                   // 温度更新频率(秒)
	TempSampleCount          int                `json:"tempSampleCount"`                  // 温度采样次数(用于平均)
	HistoryEnabled           *bool              `json:"temperatureHistoryEnabled,omitempty"` // 温度历史后台记录开关
	HistoryRetentionHours    int                `json:"temperatureHistoryRetentionHours"` // 温度历史后台保留时长(小时)
	TempSource               string             `json:"tempSource"`                       // 控温温度来源: max/cpu/gpu
	GpuDevice                string             `json:"gpuDevice"`                        // GPU 设备选择: auto 或设备 key
	CpuSensor                string             `json:"cpuSensor"`                        // CPU 传感器选择: auto 或传感器 key
	GpuSensor                string             `json:"gpuSensor"`                        // GPU 传感器选择: auto 或传感器 key
	CpuPowerSensor           string             `json:"cpuPowerSensor"`                   // CPU 功耗传感器选择: auto 或传感器 key
	GpuPowerSensor           string             `json:"gpuPowerSensor"`                   // GPU 功耗传感器选择: auto 或传感器 key
	GpuReadMode              string             `json:"gpuReadMode"`
	GpuLowPowerProtection    bool               `json:"gpuLowPowerProtection"`
	ConfigPath               string             `json:"configPath"`              // 配置文件路径
	ManualGear               string             `json:"manualGear"`              // 手动挡位设置
	ManualLevel              string             `json:"manualLevel"`             // 手动挡位级别(低中高)
	DebugMode                bool               `json:"debugMode"`               // 调试模式
	GuiMonitoring            bool               `json:"guiMonitoring"`           // GUI监控开关
	CustomSpeedEnabled       bool               `json:"customSpeedEnabled"`      // 自定义转速开关
	CustomSpeedRPM           int                `json:"customSpeedRPM"`          // 自定义转速值(无上下限)
	IgnoreDeviceOnReconnect  bool               `json:"ignoreDeviceOnReconnect"` // 断连后忽略设备状态(保持APP配置)
	SmartControl             SmartControlConfig `json:"smartControl"`            // 学习型智能控温配置
	LightStrip               LightStripConfig   `json:"lightStrip"`              // 灯带配置
}

// GetDefaultLightStripConfig 获取默认灯带配置
func GetDefaultLightStripConfig() LightStripConfig {
	return LightStripConfig{
		Mode:       "smart_temp",
		Speed:      "medium",
		Brightness: 100,
		Colors: []RGBColor{
			{R: 255, G: 0, B: 0},
			{R: 0, G: 255, B: 0},
			{R: 0, G: 128, B: 255},
		},
	}
}

// GetDefaultSmartControlConfig 获取默认智能控温配置
func GetDefaultSmartControlConfig(curve []FanCurvePoint) SmartControlConfig {
	return GetDefaultSmartControlConfigForUnit(curve, FanSpeedUnitPercent)
}

func GetDefaultSmartControlConfigForUnit(curve []FanCurvePoint, unit string) SmartControlConfig {
	offsets := make([]int, len(curve))
	heatOffsets := make([]int, len(curve))
	coolOffsets := make([]int, len(curve))
	heatRate := make([]int, 7)
	coolRate := make([]int, 7)

	if IsRPMSpeedUnit(unit) {
		return SmartControlConfig{
			Enabled:                           true,
			Learning:                          true,
			LearningBias:                      LearningBiasBalanced,
			FilterTransientSpike:              true,
			TargetTemp:                        68,
			Aggressiveness:                    5,
			Hysteresis:                        2,
			MinRPMChange:                      50,
			RampUpLimit:                       220,
			RampDownLimit:                     160,
			LearnRate:                         3,
			LearnWindow:                       8,
			LearnDelay:                        3,
			OverheatWeight:                    8,
			RPMDeltaWeight:                    5,
			NoiseWeight:                       4,
			TrendGain:                         5,
			MaxLearnOffset:                    300,
			LearnedOffsets:                    offsets,
			LearnedOffsetsHeat:                heatOffsets,
			LearnedOffsetsCool:                coolOffsets,
			LearnedRateHeat:                   heatRate,
			LearnedRateCool:                   coolRate,
			TemperatureRisePrediction:         true,
			TemperatureRisePredictionMaxBoost: 80,
		}
	}

	return SmartControlConfig{
		Enabled:                           true,
		Learning:                          true,
		LearningBias:                      LearningBiasBalanced,
		FilterTransientSpike:              true,
		TargetTemp:                        68,
		Aggressiveness:                    5,
		Hysteresis:                        2,
		MinRPMChange:                      20,
		RampUpLimit:                       80,
		RampDownLimit:                     60,
		LearnRate:                         3,
		LearnWindow:                       8,
		LearnDelay:                        3,
		OverheatWeight:                    8,
		RPMDeltaWeight:                    5,
		NoiseWeight:                       4,
		TrendGain:                         5,
		MaxLearnOffset:                    200,
		LearnedOffsets:                    offsets,
		LearnedOffsetsHeat:                heatOffsets,
		LearnedOffsetsCool:                coolOffsets,
		LearnedRateHeat:                   heatRate,
		LearnedRateCool:                   coolRate,
		TemperatureRisePrediction:         true,
		TemperatureRisePredictionMaxBoost: 60,
	}
}

// Logger 日志记录器接口
func GetDefaultLegionFnQConfig() LegionFnQConfig {
	return LegionFnQConfig{
		Enabled:     false,
		TakeOverFan: false,
		ModeMapping: map[string]FanGearTarget{
			"Quiet":       {Gear: "静音", Level: "中"},
			"Balance":     {Gear: "标准", Level: "中"},
			"Performance": {Gear: "强劲", Level: "中"},
			"Extreme":     {Gear: "超频", Level: "中"},
			"GodMode":     {Gear: "超频", Level: "高"},
		},
	}
}

func NormalizeLegionFnQConfig(cfg LegionFnQConfig) LegionFnQConfig {
	defaults := GetDefaultLegionFnQConfig()
	if cfg.ModeMapping == nil {
		cfg.ModeMapping = map[string]FanGearTarget{}
	}

	for mode, target := range defaults.ModeMapping {
		existing, ok := cfg.ModeMapping[mode]
		if !ok {
			cfg.ModeMapping[mode] = target
			continue
		}
		cfg.ModeMapping[mode] = normalizeFanGearTarget(existing, target)
	}

	for mode, target := range cfg.ModeMapping {
		defaultTarget, ok := defaults.ModeMapping[mode]
		if !ok {
			delete(cfg.ModeMapping, mode)
			continue
		}
		cfg.ModeMapping[mode] = normalizeFanGearTarget(target, defaultTarget)
	}

	return cfg
}

func normalizeFanGearTarget(target, fallback FanGearTarget) FanGearTarget {
	if _, ok := GearCommands[target.Gear]; !ok {
		target.Gear = fallback.Gear
	}
	if target.Level != "低" && target.Level != "中" && target.Level != "高" {
		target.Level = fallback.Level
	}
	return target
}

type Logger interface {
	Info(format string, v ...any)
	Error(format string, v ...any)
	Warn(format string, v ...any)
	Debug(format string, v ...any)
	Close()
	CleanOldLogs()
	SetDebugMode(enabled bool)
	GetLogDir() string
}

// DeviceType 设备类型
const (
	DeviceTypeHID = "hid" // BS2/BS2PRO (HID 通信)
	DeviceTypeBLE = "ble" // BS1 (BLE 通信)
)

// BS1GearCommands BS1 挡位命令（无子级别，只有4个固定挡位）
// 命令格式: 5AA5 08 03 <gear_number> <checksum>
var BS1GearCommands = map[string]GearCommand{
	"静音": {"静音", deviceproto.BuildFrame(0x08, 0x01), 1300},
	"标准": {"标准", deviceproto.BuildFrame(0x08, 0x02), 2100},
	"强劲": {"强劲", deviceproto.BuildFrame(0x08, 0x03), 2800},
	"超频": {"超频", deviceproto.BuildFrame(0x08, 0x04), 3500},
}

// BS1 BLE 命令常量
var (
	// BS1CmdEnterDynamic 进入动态转速模式
	BS1CmdEnterDynamic = deviceproto.BuildFrame(deviceproto.CmdRGBEnable, 0x01)
	// BS1CmdPowerOnStartEnable 开启通电自启动
	BS1CmdPowerOnStartEnable = deviceproto.BuildFrame(deviceproto.CmdSetPowerOnStart, 0x01)
	// BS1CmdPowerOnStartDisable 关闭通电自启动
	BS1CmdPowerOnStartDisable = deviceproto.BuildFrame(deviceproto.CmdSetPowerOnStart, 0x02)
	// BS1CmdHeartbeat1 动态模式心跳包1
	BS1CmdHeartbeat1 = deviceproto.BuildFrame(deviceproto.CmdEnterRealtimeRPM)
	// BS1CmdHeartbeat2 动态模式心跳包2
	BS1CmdHeartbeat2 = deviceproto.BuildFrame(deviceproto.CmdRGBStatus)
)

// BS1DeviceName BS1 蓝牙设备名称
const BS1DeviceName = "Flydigi BS1"

// GearCommands 预设挡位命令
var GearCommands = map[string][]GearCommand{
	"静音": {
		{"1挡低", buildGearRPMCommand(0, 1300), 1300},
		{"1挡中", buildGearRPMCommand(0, 1700), 1700},
		{"1挡高", buildGearRPMCommand(0, 1900), 1900},
	},
	"标准": {
		{"2挡低", buildGearRPMCommand(1, 2100), 2100},
		{"2挡中", buildGearRPMCommand(1, 2400), 2400},
		{"2挡高", buildGearRPMCommand(1, 2700), 2700},
	},
	"强劲": {
		{"3挡低", buildGearRPMCommand(2, 2800), 2800},
		{"3挡中", buildGearRPMCommand(2, 3000), 3000},
		{"3挡高", buildGearRPMCommand(2, 3300), 3300},
	},
	"超频": {
		{"4挡低", buildGearRPMCommand(3, 3500), 3500},
		{"4挡中", buildGearRPMCommand(3, 3700), 3700},
		{"4挡高", buildGearRPMCommand(3, 4000), 4000},
	},
}

func buildGearRPMCommand(gear int, rpm int) []byte {
	return deviceproto.BuildFrame(deviceproto.CmdSetGearRPM, byte(gear), byte(rpm), byte(rpm>>8))
}

// 手动挡位转速约束（固件不上报最高转速, 也不做上限裁剪, 由 App 约束）
const (
	ManualGearMinRPM = FanSpeedMinPercent
	ManualGearMaxRPM = FanSpeedMaxPercent
)

// ManualGearOrder 四个大挡位从低到高顺序
var ManualGearOrder = []string{"静音", "标准", "强劲", "超频"}

// ManualLevelOrder 每个大挡位的小挡位从低到高顺序
var ManualLevelOrder = []string{"低", "中", "高"}

// DefaultManualGearRPM 出厂默认的 12 个挡位转速 (gear -> level -> rpm)
var DefaultManualGearRPM = map[string]map[string]int{
	"静音": {"低": 25, "中": 40, "高": 55},
	"标准": {"低": 45, "中": 55, "高": 65},
	"强劲": {"低": 65, "中": 75, "高": 85},
	"超频": {"低": 85, "中": 95, "高": 100},
}

// CloneDefaultManualGearRPM 返回默认挡位转速表的深拷贝
func CloneDefaultManualGearRPM() map[string]map[string]int {
	out := make(map[string]map[string]int, len(DefaultManualGearRPM))
	for gear, levels := range DefaultManualGearRPM {
		inner := make(map[string]int, len(levels))
		maps.Copy(inner, levels)
		out[gear] = inner
	}
	return out
}

// GearIndex 返回大挡位对应的设备挡位索引(0-3)
func GearIndex(gear string) (int, bool) {
	for i, g := range ManualGearOrder {
		if g == gear {
			return i, true
		}
	}
	return 0, false
}

// BuildGearRPMCommand 构建 0x26 挡位转速设置命令(可下发任意 16 位转速)
func BuildGearRPMCommand(gear int, rpm int) []byte {
	return buildGearRPMCommand(gear, rpm)
}

// DefaultGearRPM 返回某挡位某级别的出厂默认转速
func DefaultGearRPM(gear, level string) int {
	return DefaultGearRPMForUnit(gear, level, FanSpeedUnitPercent)
}

func DefaultGearRPMForUnit(gear, level string, unit string) int {
	defaults := DefaultManualGearRPM
	if IsRPMSpeedUnit(unit) {
		defaults = CloneDefaultRPMManualGearRPM()
	}
	if levels, ok := defaults[gear]; ok {
		if rpm, ok := levels[level]; ok {
			return rpm
		}
	}
	return 0
}

// ResolveGearRPM 返回配置中某挡位某级别的转速(优先自定义, 回退默认)
func (c *AppConfig) ResolveGearRPM(gear, level string) int {
	if c != nil && c.ManualGearRPM != nil {
		if levels, ok := c.ManualGearRPM[gear]; ok {
			if rpm, ok := levels[level]; ok && rpm > 0 {
				return rpm
			}
		}
	}
	return DefaultGearRPMForUnit(gear, level, DeviceProfileSpeedUnit(c))
}

func clampManualGearRPM(rpm int) int {
	return clampManualGearRPMForUnit(rpm, FanSpeedUnitPercent)
}

func clampManualGearRPMForUnit(rpm int, unit string) int {
	minRPM, maxRPM := ManualGearMinRPM, ManualGearMaxRPM
	if IsRPMSpeedUnit(unit) {
		minRPM, maxRPM = LegacyRPMManualGearMin, LegacyRPMManualGearMax
	}
	if rpm < minRPM {
		return minRPM
	}
	if rpm > maxRPM {
		return maxRPM
	}
	return rpm
}

// NormalizeManualGearRPM 校验并补全 12 个自定义挡位转速:
// 缺失项用默认值补全; 限制在 [ManualGearMinRPM, ManualGearMaxRPM];
// 按从低到高(静音低 -> 超频高)强制非递减。返回是否发生修改。
func NormalizeManualGearRPM(cfg *AppConfig) bool {
	return NormalizeManualGearRPMForUnit(cfg, DeviceProfileSpeedUnit(cfg))
}

func NormalizeManualGearRPMForUnit(cfg *AppConfig, unit string) bool {
	if cfg == nil {
		return false
	}
	unit = NormalizeFanSpeedUnit(unit)
	changed := false
	if cfg.ManualGearRPM == nil {
		cfg.ManualGearRPM = map[string]map[string]int{}
		changed = true
	}
	minRPM, maxRPM := ManualGearMinRPM, ManualGearMaxRPM
	if IsRPMSpeedUnit(unit) {
		minRPM, maxRPM = LegacyRPMManualGearMin, LegacyRPMManualGearMax
	}
	prev := 0
	for _, gear := range ManualGearOrder {
		levels, ok := cfg.ManualGearRPM[gear]
		if !ok || levels == nil {
			levels = map[string]int{}
			cfg.ManualGearRPM[gear] = levels
			changed = true
		}
		for _, level := range ManualLevelOrder {
			rpm, ok := levels[level]
			if !ok || rpm < minRPM || rpm > maxRPM {
				rpm = DefaultGearRPMForUnit(gear, level, unit)
			}
			rpm = max(clampManualGearRPMForUnit(rpm, unit), prev)
			if levels[level] != rpm {
				levels[level] = rpm
				changed = true
			}
			prev = rpm
		}
	}
	return changed
}

// BS1Checksum 计算 BS1 命令校验和: (sum of all bytes + 1) & 0xFF
func BS1Checksum(data []byte) byte {
	var sum int
	for _, b := range data {
		sum += int(b)
	}
	return byte((sum + 1) & 0xFF)
}

// BuildBS1RPMCommand 构建 BS1 动态转速设置命令
// 格式: 5AA5 21 04 <rpm_lo> <rpm_hi> <checksum>
func BuildBS1RPMCommand(rpm int) []byte {
	lo := byte(rpm & 0xFF)
	hi := byte((rpm >> 8) & 0xFF)
	return deviceproto.BuildFrame(deviceproto.CmdSetRealtimeRPM, lo, hi)
}

// GetDefaultFanCurve 获取默认风扇曲线
func GetDefaultFanCurve() []FanCurvePoint {
	return []FanCurvePoint{
		{Temperature: 20, RPM: 0},
		{Temperature: 25, RPM: 10},
		{Temperature: 30, RPM: 18},
		{Temperature: 35, RPM: 24},
		{Temperature: 40, RPM: 30},
		{Temperature: 45, RPM: 36},
		{Temperature: 50, RPM: 42},
		{Temperature: 55, RPM: 48},
		{Temperature: 60, RPM: 55},
		{Temperature: 65, RPM: 62},
		{Temperature: 70, RPM: 70},
		{Temperature: 75, RPM: 78},
		{Temperature: 80, RPM: 86},
		{Temperature: 85, RPM: 92},
		{Temperature: 90, RPM: 96},
		{Temperature: 95, RPM: 100},
		{Temperature: 100, RPM: 100},
		{Temperature: 105, RPM: 100},
		{Temperature: 110, RPM: 100},
	}
}

func GetDefaultRPMFanCurve() []FanCurvePoint {
	return []FanCurvePoint{
		{Temperature: 20, RPM: 1000},
		{Temperature: 25, RPM: 1000},
		{Temperature: 30, RPM: 1000},
		{Temperature: 35, RPM: 1200},
		{Temperature: 40, RPM: 1400},
		{Temperature: 45, RPM: 1600},
		{Temperature: 50, RPM: 1800},
		{Temperature: 55, RPM: 2000},
		{Temperature: 60, RPM: 2300},
		{Temperature: 65, RPM: 2600},
		{Temperature: 70, RPM: 2900},
		{Temperature: 75, RPM: 3200},
		{Temperature: 80, RPM: 3500},
		{Temperature: 85, RPM: 3800},
		{Temperature: 90, RPM: 4000},
		{Temperature: 95, RPM: 4000},
		{Temperature: 100, RPM: 4000},
		{Temperature: 105, RPM: 4000},
		{Temperature: 110, RPM: 4000},
	}
}

func CloneDefaultRPMManualGearRPM() map[string]map[string]int {
	return map[string]map[string]int{
		"静音": {"低": 1300, "中": 1700, "高": 1900},
		"标准": {"低": 2100, "中": 2400, "高": 2700},
		"强劲": {"低": 2800, "中": 3000, "高": 3300},
		"超频": {"低": 3500, "中": 3700, "高": 4000},
	}
}

func CloneDefaultManualGearRPMForUnit(unit string) map[string]map[string]int {
	if IsRPMSpeedUnit(unit) {
		return CloneDefaultRPMManualGearRPM()
	}
	return CloneDefaultManualGearRPM()
}

// GetDefaultConfig 获取默认配置
func GetDefaultConfig(isAutoStart bool) AppConfig {
	defaultCurve := GetDefaultFanCurve()
	defaultTempSelection := GetDefaultTemperatureSelection()
	defaultDeviceProfiles := append(FlyDigiBuiltInProfiles(), BlackSharkBRB02Profile(), BlackSharkBRB02USBProfile())
	defaultHistoryEnabled := true

	return AppConfig{
		DeviceTransport:                   "",
		FanControlDeviceIp:                DefaultFanDeviceIP,
		WiFiCompatibilityEnabled:          false,
		WiFiConnectionPriorityEnabled:     false,
		WiFiDynamicIPCompatibilityEnabled: true,
		WiFiSmartStartStopEnabled:         false,
		WiFiSmartStartStopStandbySpeed:    WiFiSmartStartStopStandbyMinPercent,
		SerialCompatibilityEnabled:        false,
		ActiveDeviceProfileID:             "",
		ActiveDeviceProfileIDsByTransport: map[string]string{},
		DeviceProfiles:                    defaultDeviceProfiles,
		AutoControl:                       false,
		ManualGearToggleHotkey:            "Ctrl+Alt+Shift+M",
		AutoControlToggleHotkey:           "Ctrl+Alt+Shift+A",
		CurveProfileToggleHotkey:          "Ctrl+Alt+Shift+C",
		ManualGearLevels: map[string]string{
			"静音": "中",
			"标准": "中",
			"强劲": "中",
			"超频": "中",
		},
		ManualGearRPM: CloneDefaultManualGearRPM(),
		FanCurve:      defaultCurve,
		FanCurveProfiles: []FanCurveProfile{
			{ID: "default", Name: "默认", Curve: defaultCurve},
		},
		ActiveFanCurveProfileID:  "default",
		GearLight:                true,
		PowerOnStart:             false,
		PowerSpoofEnabled:        false,
		PowerSpoofPercent:        100,
		PowerSpoofOffsetWatts:    0,
		CPUPowerSpoofPercent:     100,
		CPUPowerSpoofOffsetWatts: 0,
		GPUPowerSpoofPercent:     100,
		GPUPowerSpoofOffsetWatts: 0,
		WindowsAutoStart:         false,
		BatteryMonitorOnlyMode:   BatteryMonitorOnlyAutoStart,
		ThemeMode:                ThemeModeSystem,
		WindowBlur:               WindowBlurMica,
		SmartStartStop:           "off",
		Brightness:               100,
		TempUpdateRate:           2,
		TempSampleCount:          1,
		HistoryEnabled:           &defaultHistoryEnabled,
		HistoryRetentionHours:    DefaultTemperatureHistoryRetentionHours,
		TempSource:               defaultTempSelection.TempSource,
		GpuDevice:                defaultTempSelection.GpuDevice,
		CpuSensor:                defaultTempSelection.CpuSensor,
		GpuSensor:                defaultTempSelection.GpuSensor,
		CpuPowerSensor:           defaultTempSelection.CpuPowerSensor,
		GpuPowerSensor:           defaultTempSelection.GpuPowerSensor,
		GpuReadMode:              defaultTempSelection.GpuReadMode,
		GpuLowPowerProtection:    defaultTempSelection.GpuLowPowerProtection,
		ConfigPath:               "",
		ManualGear:               "标准",
		ManualLevel:              "中",
		DebugMode:                false,
		GuiMonitoring:            true,
		CustomSpeedEnabled:       false,
		CustomSpeedRPM:           45,
		IgnoreDeviceOnReconnect:  true, // 默认开启，防止断连后误判用户手动切换
		SmartControl:             GetDefaultSmartControlConfig(defaultCurve),
		LightStrip:               GetDefaultLightStripConfig(),
		LegionFnQ:                GetDefaultLegionFnQConfig(),
		LegionFnQSupport:         LegionFnQSupportCache{},
		RTSS:                     GetDefaultRTSSConfig(),
		Plugins:                  map[string]bool{},
	}
}
