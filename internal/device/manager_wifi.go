//go:build !legacydevice

package device

import (
	"fmt"
	"github.com/Eureka-o/FanControlPortable/internal/appmeta"
	"github.com/Eureka-o/FanControlPortable/internal/deviceprofileexec"
	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"github.com/Eureka-o/FanControlPortable/internal/types"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	wifiOnlyModelName = appmeta.DeviceModelName
	bleReservedModel  = appmeta.DeviceModelName + "（蓝牙预留）"
)

// Manager is the default FanControl device manager.
// It keeps WiFi and profile-driven serial transports in the normal build.
type Manager struct {
	isConnected                       bool
	productID                         uint16
	deviceType                        string
	deviceTransport                   string
	wifiEndpoint                      string
	wifiHTTPClient                    *http.Client
	wifiProtocol                      string
	wifiConfig                        bool
	wifiHeartbeat                     bool
	wifiHbFailures                    int
	wifiHbStop                        chan struct{}
	wifiHbDone                        chan struct{}
	activeProfile                     types.DeviceProfile
	wifiExecutor                      *deviceprofileexec.WiFiExecutor
	bleConnector                      deviceprofileexec.BLEConnector
	bleScanner                        deviceprofileexec.BLEScanner
	bleExecutor                       *deviceprofileexec.BLEExecutor
	serialDialer                      deviceprofileexec.SerialDialer
	serialExecutor                    *deviceprofileexec.SerialExecutor
	flyDigiHID                        *flyDigiHIDDevice
	flyDigiHIDStop                    chan struct{}
	flyDigiHIDDone                    chan struct{}
	flyDigiRealtimeRPMActive          atomic.Bool
	flyDigiRealtimeRPMStateGeneration atomic.Uint64
	mutex                             sync.RWMutex
	autoNativeMu                      sync.Mutex
	operationControl                  deviceOperationControl
	logger                            types.Logger
	currentFanData                    atomic.Pointer[types.FanData]
	writesBlocked                     atomic.Bool
	connectionGen                     atomic.Uint64
	lastAutoBLEScanAt                 time.Time // legacy config compatibility; no longer controls candidate cooldowns
	failedAutoBLEScans                map[string]time.Time
	blackSharkBLEEndpoints            map[string]string
	blackSharkHostInfoFrame           atomic.Pointer[[]byte]
	blackSharkHostInfoRefreshStop     chan struct{}

	// ---- 黑鲨（BlackShark）BRB02 相关状态 ----
	// 设备句柄、读协程与它的两条接收通道、链路状态（承载缓存 / 待切档位 / 等待序号 /
	// 异步下发 Mission）都收在唯一 owner `link` 里，见 blackshark_link.go；别处一律通过 m.link 引用。
	link blackSharkLink
	// blackSharkActiveRgbSlot 是最近一次确认生效的灯效槽位（1..8），0 = 未知。
	blackSharkActiveRgbSlot atomic.Int32
	// 智能启停 / 通电自启向量（0x02）的最近一次下发值，0x03 读回失败时作兜底。
	blackSharkOnOffCmd atomic.Pointer[deviceproto.BlackSharkOnOffVector]
	// 官方固件版本清单缓存（只做版本检查，本工具不刷写固件）。
	blackSharkManifest atomic.Pointer[blackSharkManifestCache]
	// 固件版本检查结果缓存，供 GetDebugInfo 这类热路径无阻塞读取。
	blackSharkFirmware atomic.Pointer[types.BlackSharkFirmwareStatus]
	// blackSharkCurveTargetRPM / blackSharkCurveWorkMode 是"曲线跟随"形态下要显示的两个**主机侧**字段
	// （本机按当前温度算出的曲线目标 + 工作模式文案）。
	//
	// 为什么不直接放进 types.FanData：状态帧与 BLE 通知会**按帧重建** FanData，字段放在里面会被每帧
	// 清零，界面读数就会在"曲线目标"与旧值（最后一次固定写入）之间反复跳。用原子量而不是 m.mutex：
	// 收帧路径的契约是"持锁与不持锁两种上下文都能调用"（见 blackSharkHandleRXLocked）。
	blackSharkCurveTargetRPM atomic.Uint32
	blackSharkCurveWorkMode  atomic.Pointer[string]

	// 主机侧调速「上次发下去的目标转速」（0 = 还没发过 / 已作废）。
	// 用途：偏差小于死区就不再发帧 —— 0x24 高频重写会扰动设备，逐拍重复有害无益。
	// 模式切换/快照还原/重置曲线后由 ResetBlackSharkSpeedWriteState 归零。
	blackSharkLastPushedRPM atomic.Int32
	// 节奏化写入状态（官方行为：apply 仪式只进受控态发一次，之后只发提交帧）：
	// blackSharkFixedRitualDone = 本段受控态内是否已发过完整 apply 仪式；
	// blackSharkLastFixedWriteNanos = 上次实际写出（仪式或提交帧）的时刻，用于最小写入间隔。
	// 与 blackSharkLastPushedRPM 同一作废时机（ResetBlackSharkSpeedWriteState）。
	blackSharkFixedRitualDone    atomic.Bool
	blackSharkLastFixedWriteNano atomic.Int64
	// Consecutive FlyDigi HID realtime-write failures. Protected by mutex; a
	// persistent output failure must eventually enter the normal reconnect path.
	flyDigiRealtimeWriteFailures  int
	flyDigiWriteRecoveryScheduled bool

	onFanDataUpdate func(data *types.FanData)
	onDisconnect    func()

	lightCmdBuf [65]byte

	debugMutex  sync.Mutex
	queryMutex  sync.Mutex
	debugSeq    uint64
	debugFrames []debugFrameRecord
}

func NewManager(logger types.Logger) *Manager {
	return &Manager{
		logger:          logger,
		deviceTransport: "",
		wifiEndpoint:    types.DefaultFanDeviceIP,
		wifiHTTPClient:  newWiFiHTTPClient(),
		activeProfile:   types.DeviceProfile{},
		bleConnector:    deviceprofileexec.DefaultBLEConnector{},
		serialDialer:    deviceprofileexec.DefaultSerialDialer{},
	}
}

func (m *Manager) SetCallbacks(onFanDataUpdate func(data *types.FanData), onDisconnect func()) {
	m.onFanDataUpdate = onFanDataUpdate
	m.onDisconnect = onDisconnect
}

func (m *Manager) Init() error {
	return initFlyDigiHIDAPI()
}

func (m *Manager) Exit() error {
	return exitFlyDigiHIDAPI()
}

func (m *Manager) Connect() (bool, map[string]string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if m.writesBlocked.Load() {
		return false, nil
	}
	if m.isConnected {
		if types.IsNativeDeviceTransport(m.deviceType) {
			return false, nil
		}
		return true, m.connectedInfoLocked()
	}
	ctx, finishOperation := m.operationControl.begin()
	defer finishOperation()
	if m.writesBlocked.Load() {
		return false, nil
	}

	if connected, info, handled := (compatibilityRuntime{}).connectLocked(ctx, m); handled {
		return connected, info
	}
	if m.shouldUseBLELocked() {
		return m.connectBLEWithContextLocked(ctx)
	}
	if m.shouldUseLegacyHIDLocked() {
		return m.connectLegacyHIDLocked()
	}
	if m.shouldUseBlackSharkUSBLocked() {
		return m.connectBlackSharkUSBLocked()
	}
	if strings.TrimSpace(m.deviceTransport) == "" {
		return false, nil
	}

	if !m.shouldUseWiFiLocked() {
		m.logWarn("蓝牙连接方式已预留，当前版本尚未启用 BLE 协议")
		return false, map[string]string{
			"manufacturer": "FanControl",
			"product":      "FanControl",
			"serial":       "",
			"model":        bleReservedModel,
			"transport":    m.deviceTransport,
			"endpoint":     "",
		}
	}
	return false, nil
}

func (m *Manager) Disconnect() {
	m.disconnect(true)
}

func (m *Manager) DisconnectSilently() {
	m.disconnect(false)
}

func (m *Manager) DisconnectIfConnectionGeneration(expected uint64) bool {
	return m.disconnectWithGeneration(false, expected)
}

func (m *Manager) DisconnectForRecovery() {
	m.disconnect(false)
}

func (m *Manager) disconnect(notify bool) {
	m.disconnectWithGeneration(notify, 0)
}

func (m *Manager) disconnectWithGeneration(notify bool, expected uint64) bool {
	if expected != 0 {
		if !m.connectionGen.CompareAndSwap(expected, expected+1) {
			return false
		}
		m.operationControl.cancelActive()
		m.CancelPendingSpeedPush()
		m.mutex.Lock()
		if m.connectionGen.Load() != expected+1 {
			m.mutex.Unlock()
			return false
		}
	} else {
		m.operationControl.cancelActive()
		m.CancelPendingSpeedPush()
		m.mutex.Lock()
		m.connectionGen.Add(1)
	}
	if !m.isConnected {
		m.mutex.Unlock()
		return false
	}

	if !(compatibilityRuntime{}).disconnectLocked(m) {
		if m.deviceType == types.DeviceTransportBLE {
			m.disconnectBLELocked()
		} else if m.deviceType == types.DeviceTransportHID || m.deviceType == types.DeviceTransportUSB {
			m.disconnectFlyDigiHIDLocked()
		} else {
			m.disconnectWiFiLocked()
		}
	}
	shouldNotify := notify && m.onDisconnect != nil
	m.mutex.Unlock()

	m.logInfo("网络风扇控制器连接已断开")
	if shouldNotify {
		m.onDisconnect()
	}
	return true
}

func (m *Manager) IsConnected() bool {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return m.isConnected
}

func (m *Manager) ConnectionGeneration() uint64 {
	return m.connectionGen.Load()
}

func (m *Manager) GetProductID() uint16 {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return m.productID
}

func (m *Manager) GetModelName() string {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	if m.deviceType == types.DeviceTransportHID || m.deviceType == types.DeviceTransportUSB {
		if isBlackSharkProfileID(m.activeProfile.ID) {
			return m.activeProfile.DisplayName
		}
		return flyDigiHIDModelName(m.productID)
	}
	if m.deviceType == types.DeviceTransportBLE && m.activeProfile.ID == types.FlyDigiBS1ProfileID {
		return "BS1"
	}
	return m.activeProfileDisplayNameLocked(wifiOnlyModelName)
}

func (m *Manager) GetDeviceType() string {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return m.deviceType
}

func (m *Manager) IsBS1() bool {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return m.deviceType == types.DeviceTransportBLE && m.activeProfile.ID == types.FlyDigiBS1ProfileID
}

func (m *Manager) GetCurrentFanData() *types.FanData {
	data := m.currentFanData.Load()
	if generation := m.link.brb03RXGeneration.Load(); generation != 0 &&
		generation == m.connectionGen.Load() && data != nil && !m.brb03HeartbeatFresh() {
		return nil
	}
	return data
}

func (m *Manager) SetPercentSpeed(percent int) bool {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if m.writesBlocked.Load() || !m.isConnected {
		return false
	}
	ctx, finishOperation := m.operationControl.begin()
	defer finishOperation()
	if m.writesBlocked.Load() {
		return false
	}
	if written, handled := (compatibilityRuntime{}).setPercentSpeedLocked(ctx, m, percent); handled {
		return written
	}
	if m.deviceType == types.DeviceTransportBLE {
		if types.IsRPMSpeedUnit(m.activeProfile.SpeedUnit) {
			m.logWarn("percent speed command rejected because the active BLE profile uses RPM")
			return false
		}
		return m.setBLETargetSpeedWithContextLocked(ctx, types.NewPercentSpeed(percent))
	}
	return false
}

func (m *Manager) SetTargetSpeed(value int, unit string) bool {
	unit = types.NormalizeFanSpeedUnit(unit)

	m.mutex.Lock()
	defer m.mutex.Unlock()

	if m.writesBlocked.Load() || !m.isConnected {
		return false
	}
	ctx, finishOperation := m.operationControl.begin()
	defer finishOperation()
	if m.writesBlocked.Load() {
		return false
	}
	if written, handled := (compatibilityRuntime{}).setTargetSpeedLocked(ctx, m, value, unit); handled {
		return written
	}
	if types.IsRPMSpeedUnit(unit) {
		if types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID) {
			return m.setBRB03FixedSpeedLocked(0, value)
		}
		// 黑鲨不分传输：转速写入经 blackSharkFrameBackendLocked 选后端（BLE 优先、USB 兜底），
		// BLE 与 USB 共用同一条主机侧调速实现；执行器侧的固定档位路径不经此处。
		if isBlackSharkProfileID(m.activeProfile.ID) {
			return m.setBlackSharkHIDTargetSpeedLocked(types.NewRPMSpeed(value))
		}
		if m.deviceType == types.DeviceTransportHID || m.deviceType == types.DeviceTransportUSB {
			return m.setFlyDigiHIDTargetSpeedLocked(types.NewRPMSpeed(value))
		}
		if m.deviceType == types.DeviceTransportBLE {
			return m.setBLETargetSpeedWithContextLocked(ctx, types.NewRPMSpeed(value))
		}
		return false
	}
	if m.deviceType == types.DeviceTransportBLE {
		return m.setBLETargetSpeedWithContextLocked(ctx, types.NewPercentTickSpeed(value))
	}
	return false
}

func (m *Manager) SetFanSpeed(percent int) bool {
	return m.SetPercentSpeed(percent)
}

func (m *Manager) SetCustomFanSpeed(percent int) bool {
	return m.SetPercentSpeed(percent)
}

func (m *Manager) EnterAutoMode() error {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if m.writesBlocked.Load() {
		return fmt.Errorf("device writes are blocked during system suspend")
	}
	if !m.isConnected {
		return fmt.Errorf("设备未连接")
	}
	if m.deviceType == types.DeviceTransportHID || m.deviceType == types.DeviceTransportUSB {
		if isBlackSharkProfileID(m.activeProfile.ID) {
			return fmt.Errorf("黑鲨 HID 不支持飞智实时模式命令")
		}
		return m.writeFlyDigiHIDFrameLocked(deviceproto.CmdEnterRealtimeRPM, nil, hidControlReportLen)
	}
	return nil
}

func (m *Manager) SetManualGear(gear, level string) bool {
	fanData := m.GetCurrentFanData()
	if fanData != nil && fanData.SpeedUnit == types.FanSpeedUnitPercent && fanData.TargetRPM > 0 && fanData.TargetRPM <= types.FanSpeedMaxPercent {
		return m.SetPercentSpeed(int(fanData.TargetRPM))
	}
	return m.SetPercentSpeed(50)
}

func (m *Manager) SetManualGearRPM(gear, level string, rpm int) bool {
	m.mutex.RLock()
	unit := types.NormalizeFanSpeedUnit(m.activeProfile.SpeedUnit)
	brb03 := types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID)
	m.mutex.RUnlock()
	if brb03 {
		index, ok := types.GearIndex(gear)
		return ok && index < 3 && m.SetBlackSharkFixedSpeedForGear(index+1, rpm)
	}
	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		m.mutex.RLock()
		blackShark := isBlackSharkProfileID(m.activeProfile.ID)
		m.mutex.RUnlock()
		if blackShark {
			return m.SetTargetSpeed(rpm, unit)
		}
		return m.setFlyDigiHIDManualGearRPM(gear, level, rpm)
	}
	if types.IsRPMSpeedUnit(unit) {
		return m.SetTargetSpeed(rpm, unit)
	}
	return m.SetPercentSpeed(rpm)
}

func (m *Manager) SetGearLight(enabled bool) bool {
	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		m.mutex.RLock()
		blackShark := isBlackSharkProfileID(m.activeProfile.ID)
		m.mutex.RUnlock()
		if blackShark {
			return m.setBlackSharkHIDRGBEnabled(enabled)
		}
		return m.setFlyDigiHIDGearLight(enabled)
	}
	if m.GetDeviceType() == types.DeviceTransportBLE {
		m.mutex.RLock()
		blackShark := m.activeProfile.ID == types.BlackSharkBRB02ProfileID
		executor := m.bleExecutor
		m.mutex.RUnlock()
		if blackShark && executor != nil {
			return executor.SetBlackSharkRGBEnabled(nil, enabled) == nil
		}
	}
	return false
}

func (m *Manager) SetPowerOnStart(enabled bool) bool {
	m.mutex.Lock()
	if m.isWiFiFirmwareV2Locked() {
		ok := m.setWiFiFirmwareConfigLocked(map[string]any{"powerOnStart": enabled})
		m.mutex.Unlock()
		return ok
	}
	m.mutex.Unlock()

	if m.IsBS1() {
		return m.setFlyDigiBS1PowerOnStart(enabled)
	}
	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		return m.setFlyDigiHIDPowerOnStart(enabled)
	}
	return false
}

func (m *Manager) SetSmartStartStop(mode string) bool {
	mode = normalizeWiFiSmartStartStopMode(mode)
	m.mutex.Lock()
	if m.isWiFiFirmwareV2Locked() {
		payload := map[string]any{"smartStartStop": mode}
		if mode == "delayed" {
			payload["delaySeconds"] = 60
		}
		ok := m.setWiFiFirmwareConfigLocked(payload)
		m.mutex.Unlock()
		return ok
	}
	m.mutex.Unlock()

	if m.GetDeviceType() == types.DeviceTransportHID {
		return m.setFlyDigiHIDSmartStartStop(mode)
	}
	return false
}

func (m *Manager) SetWiFiSmartStartStopStandbySpeed(percent int) bool {
	percent = types.ClampWiFiSmartStartStopStandbyPercent(percent)
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if !m.isWiFiFirmwareV2Locked() {
		return false
	}
	return m.setWiFiFirmwareConfigLocked(map[string]any{"standbySpeed": percent})
}

func (m *Manager) SetBrightness(percentage int) bool {
	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		m.mutex.RLock()
		blackShark := isBlackSharkProfileID(m.activeProfile.ID)
		m.mutex.RUnlock()
		if blackShark {
			return false
		}
		return m.setFlyDigiHIDBrightness(percentage)
	}
	return false
}

func (m *Manager) SetLightStrip(cfg types.LightStripConfig) error {
	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		m.mutex.RLock()
		blackShark := isBlackSharkProfileID(m.activeProfile.ID)
		m.mutex.RUnlock()
		if blackShark {
			return m.setBlackSharkHIDLighting(cfg)
		}
		return m.setFlyDigiHIDLightStrip(cfg)
	}
	if m.GetDeviceType() == types.DeviceTransportBLE {
		m.mutex.RLock()
		blackShark := m.activeProfile.ID == types.BlackSharkBRB02ProfileID
		executor := m.bleExecutor
		m.mutex.RUnlock()
		if blackShark && executor != nil {
			return executor.SetBlackSharkLighting(nil, cfg)
		}
	}
	return fmt.Errorf("active device does not support lighting")
}

func (m *Manager) SetRGBOff() bool {
	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		m.mutex.RLock()
		blackShark := isBlackSharkProfileID(m.activeProfile.ID)
		m.mutex.RUnlock()
		if blackShark {
			return m.setBlackSharkHIDRGBEnabled(false)
		}
		return m.setFlyDigiHIDRGBOff()
	}
	return false
}

func (m *Manager) QueryDeviceSettings() (types.DeviceSettings, error) {
	m.mutex.RLock()
	available := m.isConnected
	source := m.deviceType
	if source == "" {
		source = m.deviceTransport
	}
	model := m.activeProfileDisplayNameLocked(wifiOnlyModelName)
	brb03 := types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID)
	m.mutex.RUnlock()

	if !brb03 && (source == types.DeviceTransportHID || source == types.DeviceTransportUSB) {
		m.mutex.RLock()
		blackShark := isBlackSharkProfileID(m.activeProfile.ID)
		m.mutex.RUnlock()
		if blackShark {
			return m.queryBlackSharkHIDDeviceSettings()
		}
		return m.queryFlyDigiHIDDeviceSettings()
	}

	settings := types.DeviceSettings{
		Available: available,
		Source:    source,
		ReadAt:    time.Now().Format("2006-01-02 15:04:05"),
		Model:     model,
	}

	fanData := m.GetCurrentFanData()
	if fanData != nil {
		settings.WorkMode = fanData.WorkMode
		settings.WorkModeName = fanData.WorkMode
		settings.Status = &types.DeviceStatusRead{
			ModeName:   fanData.WorkMode,
			CurrentRPM: int(fanData.CurrentRPM),
			TargetRPM:  int(fanData.TargetRPM),
		}
	}

	if !settings.Available {
		return settings, fmt.Errorf("设备未连接")
	}
	return settings, nil
}

func (m *Manager) activeProfileDisplayNameLocked(fallback string) string {
	displayName := strings.TrimSpace(m.activeProfile.DisplayName)
	if displayName != "" {
		return displayName
	}
	model := strings.TrimSpace(m.activeProfile.Model)
	if model != "" {
		return model
	}
	fallback = strings.TrimSpace(fallback)
	if fallback != "" {
		return fallback
	}
	return appmeta.DeviceModelName
}

func (m *Manager) activeProfileVendorLocked() string {
	vendor := strings.TrimSpace(m.activeProfile.Vendor)
	if vendor != "" {
		return vendor
	}
	return "FanControl"
}

func DebugCommandPresets() []types.DeviceDebugCommandPreset {
	return []types.DeviceDebugCommandPreset{}
}

func (m *Manager) currentDebugSeq() uint64 {
	m.debugMutex.Lock()
	defer m.debugMutex.Unlock()
	return m.debugSeq
}

// recordDebugFrame 只做一次 raw 拷贝并登记（解析推迟到读取时，见 debugFrameRecord）。
func (m *Manager) recordDebugFrame(direction, transport string, raw []byte) uint64 {
	record := newDebugFrameRecord(direction, transport, raw)
	m.debugMutex.Lock()
	defer m.debugMutex.Unlock()
	return appendBoundedDebugRecord(&m.debugSeq, &m.debugFrames, record)
}

func (m *Manager) debugFramesAfter(seq uint64) []types.DeviceDebugFrame {
	m.debugMutex.Lock()
	defer m.debugMutex.Unlock()
	return materializeDebugFramesAfter(m.debugFrames, seq)
}

func (m *Manager) GetDebugFrames() []types.DeviceDebugFrame {
	m.debugMutex.Lock()
	defer m.debugMutex.Unlock()
	return materializeDebugFrames(m.debugFrames)
}

func (m *Manager) SendDebugCommand(input string, waitMs int) (types.DeviceDebugCommandResult, error) {
	if waitMs < 0 {
		waitMs = 0
	}
	if waitMs > 5000 {
		waitMs = 5000
	}

	if m.GetDeviceType() == types.DeviceTransportHID || m.GetDeviceType() == types.DeviceTransportUSB {
		return m.sendFlyDigiHIDDebugCommand(input, waitMs)
	}

	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return types.DeviceDebugCommandResult{}, fmt.Errorf("raw debug command is empty")
	}

	raw := []byte(trimmed)
	rawHex := trimmed
	if frame, err := deviceproto.NormalizeDebugInput(trimmed); err == nil {
		raw = frame
		rawHex = deviceproto.Hex(frame)
	}

	startSeq := m.currentDebugSeq()
	m.recordDebugFrame("tx", types.DeviceTransportWiFi, raw)

	return types.DeviceDebugCommandResult{
		Transport: types.DeviceTransportWiFi,
		InputHex:  input,
		RawHex:    rawHex,
		WaitMs:    waitMs,
		Frames:    m.debugFramesAfter(startSeq),
	}, fmt.Errorf("网络风扇控制器不支持原始协议调试命令")
}

func (m *Manager) logInfo(format string, v ...any) {
	if m.logger != nil {
		m.logger.Info(format, v...)
	}
}

func (m *Manager) logError(format string, v ...any) {
	if m.logger != nil {
		m.logger.Error(format, v...)
	}
}

func (m *Manager) logWarn(format string, v ...any) {
	if m.logger != nil {
		m.logger.Warn(format, v...)
	}
}

func (m *Manager) logDebug(format string, v ...any) {
	if m.logger != nil {
		m.logger.Debug(format, v...)
	}
}

// PushSpeedAsync 提交一次异步速度下发：队列里只保留最新目标，由唯一 worker 串行执行。
func (m *Manager) PushSpeedAsync(write func() bool, done func(ok bool)) {
	m.link.pushMu.Lock()
	m.link.pushEpoch++
	req := &speedPushRequest{write: write, done: done, epoch: m.link.pushEpoch}
	m.link.pushPending = req
	start := !m.link.pushRunning
	if start {
		m.link.pushRunning = true
	}
	m.link.pushMu.Unlock()
	if start {
		go m.link.speedPushWorker()
	}
}
