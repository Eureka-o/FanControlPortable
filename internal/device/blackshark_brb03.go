package device

import (
	"bytes"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const brb03HeartbeatTimeout = 5 * time.Second

func (m *Manager) IsBRB03Active() bool {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return m.isConnected && types.IsBlackSharkBRB03ProfileID(m.activeProfile.ID)
}

func (m *Manager) handleBRB03RX(generation uint64, transport string, raw []byte, resp chan deviceproto.BlackSharkFrame) bool {
	m.link.brb03RXMu.Lock()
	defer m.link.brb03RXMu.Unlock()
	if m.connectionGen.Load() != generation {
		return false
	}
	if m.link.brb03RXGen != generation {
		m.link.brb03RX.Reset()
		m.link.brb03RXGen = generation
		m.link.brb03RXGeneration.Store(generation)
	}
	m.recordDebugFrame("rx", transport, raw)
	heartbeat := false
	for _, frame := range m.link.brb03RX.Append(raw) {
		if status, ok := deviceproto.ParseBlackSharkBRB03Heartbeat(frame); ok {
			m.link.brb03Heartbeat.Store(time.Now().UnixNano())
			heartbeat = true
			m.publishBRB03Heartbeat(generation, transport, status)
			continue
		}
		if frame.Command == deviceproto.BlackSharkCmdGetStatus {
			if config, ok := deviceproto.ParseBlackSharkBRB03CoolingConfig(frame); ok {
				m.publishBRB03Cooling(generation, transport, config)
			}
		}
		if resp != nil && m.link.awaitCmd.Load() == uint32(frame.Command) {
			select {
			case resp <- frame:
			default:
			}
		}
	}
	return heartbeat
}

func blackSharkUSBProductID(profileID string) uint16 {
	if types.IsBlackSharkBRB03ProfileID(profileID) {
		return types.BlackSharkBRB03HIDProductID
	}
	return types.BlackSharkBRB02HIDProductID
}

func blackSharkNativeProfiles(profileID string) (usb, ble types.DeviceProfile, ok bool) {
	switch {
	case types.IsBlackSharkBRB03ProfileID(profileID):
		return types.BlackSharkBRB03USBProfile(), types.BlackSharkBRB03Profile(), true
	case types.IsBlackSharkDeviceProfileID(profileID):
		return types.BlackSharkBRB02USBProfile(), types.BlackSharkBRB02Profile(), true
	default:
		return types.DeviceProfile{}, types.DeviceProfile{}, false
	}
}

func (m *Manager) publishBRB03Heartbeat(generation uint64, transport string, heartbeat deviceproto.BlackSharkBRB03Heartbeat) {
	m.updateBRB03FanData(generation, transport, func(data *types.FanData) {
		data.Command = deviceproto.BlackSharkCmdStatusNotify
		data.Status = heartbeat.Status
		data.CurrentMode = 0
		if heartbeat.PowerGood {
			data.CurrentMode = 1
		}
		data.CurrentRPM = heartbeat.RPM
		data.PhysicalRPM = int(heartbeat.RPM)
		data.PhysicalRPMValid = true
	})
}

func (m *Manager) publishBRB03Cooling(generation uint64, transport string, cfg deviceproto.BlackSharkGearConfig) {
	m.updateBRB03FanData(generation, transport, func(data *types.FanData) {
		data.GearSettings = cfg.Gear
		data.CurveTargetRPM = 0
		data.TargetRPM = cfg.Value
		data.WorkMode = "固定转速"
		if cfg.Form == deviceproto.BlackSharkFormCurve {
			data.WorkMode = "曲线跟随"
		}
	})
}

func (m *Manager) updateBRB03FanData(generation uint64, transport string, update func(*types.FanData)) {
	for m.connectionGen.Load() == generation {
		prev := m.currentFanData.Load()
		next := types.FanData{Transport: transport, SpeedUnit: types.FanSpeedUnitRPM, WorkMode: "实时转速"}
		if prev != nil && prev.Transport == transport {
			next = *prev
		}
		update(&next)
		if prev != nil && *prev == next {
			return
		}
		if m.currentFanData.CompareAndSwap(prev, &next) {
			if m.connectionGen.Load() != generation {
				m.currentFanData.CompareAndSwap(&next, nil)
				return
			}
			if callback := m.onFanDataUpdate; callback != nil {
				callback(&next)
			}
			return
		}
	}
}

func (m *Manager) brb03HeartbeatFresh() bool {
	t := m.link.brb03Heartbeat.Load()
	return t != 0 && time.Since(time.Unix(0, t)) < brb03HeartbeatTimeout
}

func (m *Manager) brb03CommandAllowedLocked(cmd byte, payload []byte) bool {
	if generation := m.connectionGen.Load(); generation == m.link.brb03FailedGen.Load() && generation != 0 {
		return false
	}
	switch cmd {
	case 0x01, 0x03, 0x09, 0x0A, 0x13, 0x21, 0x23, 0x25:
		return len(payload) == 0
	case 0x02:
		return len(payload) == 2 && payload[0] <= 1 && payload[1] <= 1
	case 0x07:
		return (len(payload) == 4 || len(payload) == 7) && len(payload) == 1+3*int(payload[0])
	case 0x10:
		return len(payload) == 2 && payload[0] == 0 && payload[1] <= 1
	case 0x11:
		return len(payload) == 1 && payload[0] == 0
	case 0x12:
		return len(payload) == 8 && payload[0]&0x0F >= 1 && payload[0]&0x0F <= 8
	case 0x14:
		return len(payload) == 1 && payload[0] >= 1 && payload[0] <= 8
	case 0x20, 0x22:
		return len(payload) == 1 && payload[0] <= 1
	case 0x24:
		cfg, ok := deviceproto.ParseBlackSharkBRB03CoolingConfig(deviceproto.BlackSharkFrame{Command: 0x25, Payload: payload})
		if !ok {
			return false
		}
		_, err := deviceproto.EncodeBlackSharkBRB03CoolingConfig(cfg)
		return err == nil
	case 0x26:
		return len(payload) == 2 && ((payload[0] == 0 && payload[1] >= 1 && payload[1] <= 4) ||
			(payload[0] == 1 && payload[1] == 4))
	default:
		return false
	}
}

func (m *Manager) setBRB03FixedSpeedLocked(gear byte, rpm int) bool {
	current, ok := m.blackSharkReadCoolingConfigLocked()
	if !ok {
		return false
	}
	if gear == 0 {
		gear = current.Gear
		if gear == 4 {
			gear = 1
		}
	}
	if gear > 3 {
		return false
	}
	return m.writeBRB03CoolingLocked(deviceproto.BlackSharkGearConfig{
		Source: current.Source,
		Form:   deviceproto.BlackSharkFormValue,
		Gear:   gear,
		Value:  uint16(max(deviceproto.BlackSharkBRB03MinRPM, min(deviceproto.BlackSharkBRB03MaxRPM, rpm))),
	})
}

func (m *Manager) writeBRB03CoolingLocked(want deviceproto.BlackSharkGearConfig) bool {
	payload, err := deviceproto.EncodeBlackSharkBRB03CoolingConfig(want)
	if err != nil || !m.blackSharkWriteAndAwaitAckLocked(deviceproto.BlackSharkCmdSetSpeed, payload...) {
		return false
	}
	got, ok := m.blackSharkReadCoolingConfigLocked()
	if !ok || got != want {
		m.logWarn("BRB03 cooling readback mismatch: expected source %d, form %d, gear %d", want.Source, want.Form, want.Gear)
		return false
	}
	return true
}

func brb03RGBModeMeta(mode *types.BlackSharkRgbMode) {
	mode.ColorControls = types.BlackSharkRgbColorControlsView{}
	mode.NeedsHostData = deviceproto.BlackSharkRgbEffectNeedsHostData[mode.Index]
	mode.BrightnessRange = types.ValueRangeView{Min: 0, Max: 100}
	mode.SpeedRange = types.ValueRangeView{}
	switch mode.Index {
	case 2:
		mode.SpeedRange = types.ValueRangeView{Min: 5000, Max: 15000}
	case 3:
		mode.SpeedRange = types.ValueRangeView{Min: 1000, Max: 5000}
	case 5:
		mode.SpeedRange = types.ValueRangeView{Min: 450, Max: 1050}
	case 8:
		mode.SpeedRange = types.ValueRangeView{Min: 250, Max: 750}
	}
	mode.SpeedDisabled = mode.SpeedRange.Max == 0
	if mode.Index == 3 || mode.Index == 5 {
		mode.ColorControls = types.BlackSharkRgbColorControlsView{SingleColor: true, Hue: string(deviceproto.BlackSharkHueWhenSingleColor)}
	} else if mode.Index == 4 {
		mode.ColorControls.Hue = string(deviceproto.BlackSharkHueAlways)
	}
}

func (m *Manager) editBRB03RGBLocked(idx int, current deviceproto.BlackSharkRgbEffects, edit BlackSharkRgbModeEdit) (types.BlackSharkRgbMode, bool) {
	if idx == 6 || idx == 7 {
		return types.BlackSharkRgbMode{}, false
	}
	mode := types.BlackSharkRgbMode{Index: idx}
	brb03RGBModeMeta(&mode)
	speed, brightness := current.Speed(), current.Brightness()
	if edit.Speed >= 0 && !mode.SpeedDisabled {
		speed = max(mode.SpeedRange.Min, min(mode.SpeedRange.Max, edit.Speed))
	}
	if edit.Brightness >= 0 {
		brightness = min(100, edit.Brightness)
	}
	target := current.WithSpeedBrightness(speed, brightness)
	if mode.ColorControls.Hue != "" {
		if edit.HasStatic {
			target = target.WithStaticColor(edit.StaticColor)
		}
		if edit.Hue >= 0 {
			r, g, b := deviceproto.BlackSharkHueToColor(edit.Hue)
			target = target.WithColor(r, g, b)
		}
		if idx == 4 || edit.Hue >= 0 && !edit.HasStatic {
			target = target.WithStaticColor(true)
		}
	}
	payload := target.EncodeBlackSharkRgbEffects()
	if !m.blackSharkWriteAndAwaitAckLocked(deviceproto.BlackSharkCmdSetLighting, payload...) {
		return types.BlackSharkRgbMode{}, false
	}
	frame, ok := m.blackSharkQueryLocked(deviceproto.BlackSharkCmdGetLighting, nil)
	if !ok || !bytes.Equal(frame.Payload, payload) {
		return types.BlackSharkRgbMode{}, false
	}
	view, ok := m.blackSharkRgbModeFromFrameLocked(frame)
	view.Current = ok
	return view, ok
}
