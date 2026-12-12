package deviceproto

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

const (
	BlackSharkBRB03MinRPM = 1200
	BlackSharkBRB03MaxRPM = 4000

	blackSharkBRB03MaxFrameLength = BlackSharkReportLength
)

// ParseBlackSharkBRB03Frame parses one device reply, possibly padded to a USB report.
func ParseBlackSharkBRB03Frame(data []byte) (BlackSharkFrame, bool) {
	if len(data) >= 2 && data[0] == 0 && data[1] == BlackSharkMagic {
		data = data[1:]
	}
	if len(data) < 4 || data[0] != BlackSharkMagic {
		return BlackSharkFrame{}, false
	}
	frameLen := int(data[1])
	if frameLen < 4 || frameLen > blackSharkBRB03MaxFrameLength || frameLen > len(data) {
		return BlackSharkFrame{}, false
	}
	cmd := data[2]
	checksum := data[frameLen-1]
	rule := BlackSharkChecksumRuleCRC16
	if cmd == BlackSharkCmdStatusNotify {
		rule = BlackSharkChecksumRuleSum
	}
	if !BlackSharkChecksumMatches(data[:frameLen-1], checksum, rule) {
		return BlackSharkFrame{}, false
	}
	frame := bytes.Clone(data[:frameLen])
	return BlackSharkFrame{
		Length:           byte(frameLen),
		Command:          cmd,
		Payload:          frame[3 : frameLen-1 : frameLen-1],
		Checksum:         checksum,
		ChecksumOK:       true,
		ChecksumExpected: rule,
		ChecksumMatched:  rule,
		Frame:            frame,
	}, true
}

// BlackSharkBRB03Framer assembles USB reports or BLE notifications for one session.
// The caller serializes Append and Reset.
type BlackSharkBRB03Framer struct {
	pending [blackSharkBRB03MaxFrameLength]byte
	size    int
}

// Reset discards a partially received frame at a session or request boundary.
func (f *BlackSharkBRB03Framer) Reset() {
	f.size = 0
}

// Append collects the complete, checksum-valid frames in the chunk.
func (f *BlackSharkBRB03Framer) Append(data []byte) []BlackSharkFrame {
	var frames []BlackSharkFrame
	for len(data) > 0 {
		if f.size == 0 {
			start := bytes.IndexByte(data, BlackSharkMagic)
			if start < 0 {
				break
			}
			f.pending[0] = data[start]
			f.size = 1
			data = data[start+1:]
			if len(data) == 0 {
				break
			}
		}
		if f.size == 1 {
			length := int(data[0])
			if length < 4 || length > len(f.pending) {
				f.Reset()
				continue
			}
			f.pending[1] = data[0]
			f.size = 2
			data = data[1:]
		}
		frameLen := int(f.pending[1])
		n := copy(f.pending[f.size:frameLen], data)
		f.size += n
		data = data[n:]
		if f.size == frameLen {
			if frame, ok := ParseBlackSharkBRB03Frame(f.pending[:frameLen]); ok {
				frames = append(frames, frame)
			}
			f.Reset()
		}
	}
	return frames
}

// BlackSharkBRB03Heartbeat is the measured speed and supply status in a 0x06 push.
type BlackSharkBRB03Heartbeat struct {
	RPM       uint16
	PowerGood bool
	Status    byte
}

func ParseBlackSharkBRB03Heartbeat(frame BlackSharkFrame) (BlackSharkBRB03Heartbeat, bool) {
	payload := frame.Payload
	if frame.Command != BlackSharkCmdStatusNotify || len(payload) != 4 || payload[2] > 1 {
		return BlackSharkBRB03Heartbeat{}, false
	}
	return BlackSharkBRB03Heartbeat{
		RPM:       binary.LittleEndian.Uint16(payload[:2]),
		PowerGood: payload[2] == 1,
		Status:    payload[3],
	}, true
}

// ParseBlackSharkBRB03CoolingConfig accepts fixed gear 4 replies from physical gear changes.
func ParseBlackSharkBRB03CoolingConfig(frame BlackSharkFrame) (BlackSharkGearConfig, bool) {
	if frame.Command != BlackSharkCmdGetStatus && frame.Command != BlackSharkCmdGetAnyCoolingConfig {
		return BlackSharkGearConfig{}, false
	}
	config, ok := DecodeBlackSharkGearConfig(frame.Payload)
	if !ok || config.Source > BlackSharkCoolingSourceGPU || config.Gear < 1 || config.Gear > BlackSharkGearCount {
		return BlackSharkGearConfig{}, false
	}
	switch {
	case len(frame.Payload) == 5 && config.Form == BlackSharkFormValue:
		return config, true
	case len(frame.Payload) == 15 && config.Form == BlackSharkFormCurve && config.Gear == BlackSharkGearCount:
		return config, true
	default:
		return BlackSharkGearConfig{}, false
	}
}

// EncodeBlackSharkBRB03CoolingConfig encodes validated 0x24 settings with native RPM values.
func EncodeBlackSharkBRB03CoolingConfig(config BlackSharkGearConfig) ([]byte, error) {
	if config.Source > BlackSharkCoolingSourceGPU {
		return nil, fmt.Errorf("BRB03 cooling source must be CPU or GPU")
	}
	switch config.Form {
	case BlackSharkFormValue:
		if config.Gear < 1 || config.Gear >= BlackSharkGearCount {
			return nil, fmt.Errorf("BRB03 fixed speed requires gear 1 through 3")
		}
		if config.Value < BlackSharkBRB03MinRPM || config.Value > BlackSharkBRB03MaxRPM {
			return nil, fmt.Errorf("BRB03 fixed speed must be %d–%d RPM", BlackSharkBRB03MinRPM, BlackSharkBRB03MaxRPM)
		}
	case BlackSharkFormCurve:
		if config.Gear != BlackSharkGearCount {
			return nil, fmt.Errorf("BRB03 curves require gear 4")
		}
		for i, point := range config.Curve {
			if point.TempC > 110 || point.RPM < BlackSharkBRB03MinRPM || point.RPM > BlackSharkBRB03MaxRPM {
				return nil, fmt.Errorf("BRB03 curve point %d must be 0–110 °C and %d–%d RPM", i+1, BlackSharkBRB03MinRPM, BlackSharkBRB03MaxRPM)
			}
			if i > 0 && (point.TempC <= config.Curve[i-1].TempC || point.RPM < config.Curve[i-1].RPM) {
				return nil, fmt.Errorf("BRB03 curve temperatures must increase and speeds must not decrease")
			}
		}
	}
	return config.Encode()
}

// BuildBlackSharkBRB03TemperaturePayload builds the 0x07 TLV for measured temperatures.
// A zero reading is unavailable. Omitting the tag preserves the device's previous reading.
func BuildBlackSharkBRB03TemperaturePayload(cpuC, gpuC int) []byte {
	var entries [2]BlackSharkSystemInfoEntry
	valid := entries[:0]
	for id, value := range [2]int{cpuC, gpuC} {
		// The firmware reads only the low byte of each temperature slot.
		if value > 0 && value <= 0xff {
			valid = append(valid, BlackSharkSystemInfoEntry{ID: byte(id), Value: uint16(value)})
		}
	}
	return BuildBlackSharkSystemInfoPayload(valid)
}
