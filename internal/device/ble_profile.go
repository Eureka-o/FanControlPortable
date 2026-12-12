//go:build !legacydevice

package device

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/deviceprofileexec"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func (m *Manager) shouldUseBLELocked() bool {
	return m.deviceTransport == types.DeviceTransportBLE
}

func (m *Manager) bleConnectedInfoLocked() map[string]string {
	profile := types.NormalizeDeviceProfile(m.activeProfile, "")
	conn := profile.Connection
	endpoint := strings.TrimSpace(conn.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(conn.BLENameFilter)
	}
	if endpoint == "" {
		endpoint = strings.TrimSpace(conn.BLEServiceUUID)
	}
	displayName := strings.TrimSpace(profile.DisplayName)
	if displayName == "" {
		displayName = "BLE device"
	}
	vendor := strings.TrimSpace(profile.Vendor)
	if vendor == "" {
		vendor = "FanControl"
	}
	model := strings.TrimSpace(profile.Model)
	if model == "" {
		model = displayName
	}
	return map[string]string{
		"manufacturer": vendor,
		"product":      displayName,
		"serial":       endpoint,
		"model":        model,
		"transport":    types.DeviceTransportBLE,
		"endpoint":     endpoint,
		"profileId":    strings.TrimSpace(profile.ID),
	}
}

func (m *Manager) connectBLELocked() (bool, map[string]string) {
	return m.connectBLEWithContextLocked(context.Background())
}

func (m *Manager) connectBLEWithContextLocked(ctx context.Context) (bool, map[string]string) {
	if !m.shouldUseBLELocked() {
		return false, nil
	}
	if m.bleExecutor == nil {
		executor, err := deviceprofileexec.NewBLEExecutor(m.activeProfile, m.bleConnector)
		if err != nil {
			m.logError("BLE profile executor configuration failed: %v", err)
			return false, nil
		}
		m.bleExecutor = executor
	}
	expectedGeneration := m.connectionGen.Load()
	m.bleExecutor.SetConnectionLostCallback(func() {
		m.onBLEConnectionLost(expectedGeneration)
	})
	m.bleExecutor.SetNotificationCallback(func(data *types.FanData) {
		m.onBLENotification(expectedGeneration, data)
	})

	fanData, err := m.readBLEStateWithContextLocked(ctx)
	if err != nil {
		if m.activeProfile.ID == types.BlackSharkBRB02ProfileID {
			// BRB02 只在配对模式下广播(长按按键 3-5 秒);重连失败多半是设备已退出
			// 广播,继续重试也不会出现在扫描结果里。
			m.logError("BLE controller connection failed: %v (黑鲨 BRB02 未在广播:请长按设备按键 3-5 秒重新进入配对模式后重试)", err)
		} else {
			m.logError("BLE controller connection failed for profile %q: %v", m.activeProfile.ID, err)
		}
		return false, nil
	}

	m.isConnected = true
	delete(m.failedAutoBLEScans, nativeBLEAutoConnectCandidateKey(m.activeProfile))
	m.deviceType = types.DeviceTransportBLE
	m.productID = 0
	if isBlackSharkProfileID(m.activeProfile.ID) {
		if address := m.bleExecutor.ConnectedAddress(); address != "" {
			m.activeProfile.Connection.Endpoint = address
		}
		if endpoint := strings.TrimSpace(m.activeProfile.Connection.Endpoint); endpoint != "" {
			if m.blackSharkBLEEndpoints == nil {
				m.blackSharkBLEEndpoints = make(map[string]string, 2)
			}
			m.blackSharkBLEEndpoints[m.activeProfile.ID] = endpoint
			delete(m.failedAutoBLEScans, nativeBLEAutoConnectCandidateKey(m.activeProfile))
		}
	}
	m.applyBlackSharkCurveTargetDisplay(fanData)
	m.currentFanData.Store(fanData)
	if types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID) {
		m.link.brb03Heartbeat.Store(time.Now().UnixNano())
		m.link.brb03RXGeneration.Store(expectedGeneration)
		m.ensureBlackSharkRXLocked()
		m.ensureBlackSharkBLERXHook(m.bleExecutor)
	}
	if m.onFanDataUpdate != nil {
		go m.onFanDataUpdate(fanData)
	}

	return true, m.bleConnectedInfoLocked()
}

func (m *Manager) disconnectBLELocked() bool {
	if m.deviceType != types.DeviceTransportBLE {
		return false
	}
	if m.bleExecutor != nil {
		if err := m.bleExecutor.Close(); err != nil {
			m.logWarn("BLE controller close failed: %v", err)
		}
	}
	if types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID) {
		m.stopBlackSharkHostInfoRefreshLocked()
	}
	m.isConnected = false
	m.deviceType = ""
	m.productID = 0
	m.currentFanData.Store(nil)
	return true
}

func (m *Manager) markBLEDisconnectedLocked() func() {
	if !m.isConnected || m.deviceType != types.DeviceTransportBLE {
		return nil
	}
	m.connectionGen.Add(1)
	m.disconnectBLELocked()
	return m.onDisconnect
}

func (m *Manager) onBLEConnectionLost(expectedGeneration uint64) {
	m.mutex.Lock()
	if expectedGeneration != 0 && m.connectionGen.Load() != expectedGeneration {
		m.mutex.Unlock()
		return
	}
	callback := m.markBLEDisconnectedLocked()
	m.mutex.Unlock()
	if callback != nil {
		callback()
	}
}

func (m *Manager) onBLENotification(expectedGeneration uint64, data *types.FanData) {
	if data == nil {
		return
	}
	m.mutex.Lock()
	if expectedGeneration != 0 && m.connectionGen.Load() != expectedGeneration {
		m.mutex.Unlock()
		return
	}
	if !m.isConnected || m.deviceType != types.DeviceTransportBLE {
		m.mutex.Unlock()
		return
	}
	// 通知载荷里没有那两个主机侧显示字段（曲线目标 / 工作模式文案），而 FanData 是每帧重建的 ⇒
	// 落库前补上；先复制一份，别改 executor 那边持有的对象。
	local := *data
	m.applyBlackSharkCurveTargetDisplay(&local)
	m.currentFanData.Store(&local)
	callback := m.onFanDataUpdate
	m.mutex.Unlock()
	if callback != nil {
		callback(&local)
	}
}

// refreshBLEStateWithChangeDetection 是 RefreshBLEState 的内部比较逻辑，
// 用轻量字段比较替代 reflect.DeepEqual（BLE 刷新频率高，避免每次反射开销）。
func refreshBLEStateWithChangeDetection(prev, next *types.FanData) bool {
	if prev == nil || next == nil {
		return prev != next
	}
	// 实际控制关心的字段：当前转速和目标转速。
	if prev.CurrentRPM != next.CurrentRPM {
		return true
	}
	if prev.TargetRPM != next.TargetRPM {
		return true
	}
	// FlyDigiCapability 指针比较。
	if (prev.FlyDigiCapability == nil) != (next.FlyDigiCapability == nil) {
		return true
	}
	if prev.FlyDigiCapability != nil && next.FlyDigiCapability != nil {
		if prev.FlyDigiCapability.GearSettings != next.FlyDigiCapability.GearSettings {
			return true
		}
		if prev.FlyDigiCapability.SelectedGearCode != next.FlyDigiCapability.SelectedGearCode {
			return true
		}
	}
	return false
}

func (m *Manager) RefreshBLEState() bool {
	if m.GetDeviceType() != types.DeviceTransportBLE {
		return true
	}

	m.mutex.Lock()
	if !m.isConnected {
		m.mutex.Unlock()
		return false
	}
	if types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID) {
		fresh := m.bleExecutor != nil && m.bleExecutor.IsConnected() && m.brb03HeartbeatFresh()
		m.mutex.Unlock()
		return fresh
	}
	if m.activeProfile.ID == types.FlyDigiBS1ProfileID || m.activeProfile.ID == types.BlackSharkBRB02ProfileID {
		if m.bleExecutor == nil || !m.bleExecutor.IsConnected() {
			m.mutex.Unlock()
			return false
		}
		// THRM treats BS1 notifications as the source of truth. A health poll
		// must not consume the next notification or start a second scan.
		fanData := m.currentFanData.Load()
		m.mutex.Unlock()
		return fanData != nil
	}
	fanData, err := m.refreshBLEStateLocked()
	if err != nil {
		m.mutex.Unlock()
		m.logError("BLE controller state refresh failed: %v", err)
		return false
	}
	var callback func(data *types.FanData)
	if refreshBLEStateWithChangeDetection(m.currentFanData.Load(), fanData) {
		// 刷新来的状态里同样没有那两个主机侧显示字段 ⇒ 落库前补上。
		m.applyBlackSharkCurveTargetDisplay(fanData)
		m.currentFanData.Store(fanData)
		callback = m.onFanDataUpdate
	}
	m.mutex.Unlock()

	if callback != nil {
		callback(fanData)
	}
	return true
}

func (m *Manager) readBLEStateLocked() (*types.FanData, error) {
	return m.readBLEStateWithContextLocked(context.Background())
}

func (m *Manager) readBLEStateWithContextLocked(ctx context.Context) (*types.FanData, error) {
	if m.bleExecutor == nil {
		return nil, fmt.Errorf("ble profile executor is not configured")
	}
	fanData, err := m.bleExecutor.Open(ctx)
	if err != nil {
		return nil, err
	}
	fanData.Transport = types.DeviceTransportBLE
	fanData.SpeedUnit = types.NormalizeFanSpeedUnit(m.activeProfile.SpeedUnit)
	return fanData, nil
}

func (m *Manager) refreshBLEStateLocked() (*types.FanData, error) {
	if m.bleExecutor == nil {
		return nil, fmt.Errorf("ble profile executor is not configured")
	}
	fanData, err := m.bleExecutor.ReadState(nil)
	if err != nil {
		return nil, err
	}
	fanData.Transport = types.DeviceTransportBLE
	fanData.SpeedUnit = types.NormalizeFanSpeedUnit(m.activeProfile.SpeedUnit)
	return fanData, nil
}

func (m *Manager) setBLETargetSpeedLocked(speed types.FanSpeedValue) bool {
	return m.setBLETargetSpeedWithContextLocked(context.Background(), speed)
}

func (m *Manager) setBLETargetSpeedWithContextLocked(ctx context.Context, speed types.FanSpeedValue) bool {
	speed = speed.Normalized()
	if speed.Unit != types.NormalizeFanSpeedUnit(m.activeProfile.SpeedUnit) {
		m.logError("BLE speed unit mismatch: got %s, profile expects %s", speed.Unit, m.activeProfile.SpeedUnit)
		return false
	}
	if m.bleExecutor == nil {
		m.logError("BLE profile executor is not configured")
		return false
	}

	next, err := m.bleExecutor.SetSpeed(ctx, speed)
	if err != nil {
		m.logError("BLE profile speed command failed: %v", err)
		if callback := m.markBLEDisconnectedLocked(); callback != nil {
			go callback()
		}
		return false
	}
	next.Transport = types.DeviceTransportBLE
	next.SpeedUnit = speed.Unit
	if next.TargetRPM == 0 {
		next.TargetRPM = uint16(speedValueForFanData(speed))
	}
	m.applyBlackSharkCurveTargetDisplay(next)
	m.currentFanData.Store(next)

	if m.onFanDataUpdate != nil {
		go m.onFanDataUpdate(next)
	}

	m.logDebug("BLE profile speed set: %s", formatSpeedValueForLog(speed))
	return true
}
