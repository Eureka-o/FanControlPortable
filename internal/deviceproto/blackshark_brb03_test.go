package deviceproto

import (
	"bytes"
	"testing"
)

var (
	brb03VersionReply   = []byte{0xA5, 0x09, 0x01, 0x31, 0x2E, 0x31, 0x2E, 0x32, 0xFD}
	brb03Heartbeat      = []byte{0xA5, 0x08, 0x06, 0x8E, 0x08, 0x00, 0x01, 0x4A}
	brb03FixedReply     = []byte{0xA5, 0x09, 0x25, 0x01, 0x00, 0x01, 0x40, 0x06, 0xF9}
	brb03CurveReply     = []byte{0xA5, 0x13, 0x25, 0x00, 0x01, 0x04, 0x14, 0xC2, 0x04, 0x40, 0x86, 0x0B, 0x57, 0xE8, 0x0B, 0x62, 0x1E, 0x0D, 0xAF}
	brb03SpeedWriteACK  = []byte{0xA5, 0x05, 0x24, 0x00, 0xE1}
	brb03LightEnableACK = []byte{0xA5, 0x05, 0x10, 0x00, 0xB0}
)

func TestParseBlackSharkBRB03FrameUsesDirectionalChecksum(t *testing.T) {
	for _, sample := range [][]byte{brb03VersionReply, brb03Heartbeat, brb03FixedReply, brb03CurveReply, brb03SpeedWriteACK, brb03LightEnableACK} {
		t.Run(Hex(sample), func(t *testing.T) {
			report := make([]byte, BlackSharkReportLength)
			copy(report[1:], sample)
			got, ok := ParseBlackSharkBRB03Frame(report)
			if !ok || !got.ChecksumOK || !bytes.Equal(got.Frame, sample) {
				t.Fatalf("parse padded reply: %+v, ok=%v", got, ok)
			}
			report[1+len(sample)-1] ^= 1
			if _, ok := ParseBlackSharkBRB03Frame(report); ok {
				t.Fatal("accepted corrupt checksum")
			}
		})
	}

	wrongSum := bytes.Clone(brb03VersionReply)
	wrongSum[len(wrongSum)-1] = BlackSharkChecksum(wrongSum[:len(wrongSum)-1])
	wrongCRC := bytes.Clone(brb03Heartbeat)
	wrongCRC[len(wrongCRC)-1] = BlackSharkRXChecksum(wrongCRC[:len(wrongCRC)-1])
	for _, sample := range [][]byte{
		wrongSum,
		wrongCRC,
		append([]byte{0x01}, brb03VersionReply...),
		brb03Heartbeat[:len(brb03Heartbeat)-1],
		{0xA5, 0x03, 0x01, 0xA9},
	} {
		if _, ok := ParseBlackSharkBRB03Frame(sample); ok {
			t.Errorf("accepted invalid frame % X", sample)
		}
	}
}

func TestBlackSharkBRB03Framer(t *testing.T) {
	var framer BlackSharkBRB03Framer
	for _, fragment := range [][]byte{{0, 0xA5}, {0x08, 0x06}, {0x8E}} {
		if got := framer.Append(fragment); len(got) != 0 {
			t.Fatalf("partial notification produced %+v", got)
		}
	}
	corrupt := bytes.Clone(brb03SpeedWriteACK)
	corrupt[len(corrupt)-1] ^= 1
	replyWithMagic := []byte{0xA5, 0x06, 0x29, 0xA5, 0x00}
	replyWithMagic = append(replyWithMagic, BlackSharkRXChecksum(replyWithMagic))
	got := framer.Append(bytes.Join([][]byte{
		brb03Heartbeat[4:],
		make([]byte, 56),
		{0xA5, 0x03, 0x00},
		corrupt,
		replyWithMagic,
		brb03VersionReply,
	}, nil))
	want := [][]byte{brb03Heartbeat, replyWithMagic, brb03VersionReply}
	if len(got) != len(want) {
		t.Fatalf("assembled %d frames, want %d", len(got), len(want))
	}
	for i, frame := range got {
		if !bytes.Equal(frame.Frame, want[i]) {
			t.Errorf("frame %d = % X, want % X", i, frame.Frame, want[i])
		}
	}

	framer.Append(brb03CurveReply[:3])
	framer.Reset()
	got = framer.Append(append(bytes.Clone(brb03CurveReply[3:]), brb03FixedReply...))
	if len(got) != 1 || !bytes.Equal(got[0].Frame, brb03FixedReply) {
		t.Fatalf("obsolete fragment contaminated the next frame: %+v", got)
	}
}

func TestParseBlackSharkBRB03Heartbeat(t *testing.T) {
	frame, _ := ParseBlackSharkBRB03Frame(brb03Heartbeat)
	got, ok := ParseBlackSharkBRB03Heartbeat(frame)
	want := BlackSharkBRB03Heartbeat{RPM: 2190, PowerGood: false, Status: 1}
	if !ok || got != want {
		t.Fatalf("heartbeat = %+v, %v; want %+v", got, ok, want)
	}
	frame.Payload[2] = 1
	if got, ok := ParseBlackSharkBRB03Heartbeat(frame); !ok || !got.PowerGood {
		t.Fatalf("sufficient power = %+v, %v", got, ok)
	}
	frame.Payload[2] = 2
	if _, ok := ParseBlackSharkBRB03Heartbeat(frame); ok {
		t.Fatal("accepted an undefined power flag")
	}
	frame.Payload = frame.Payload[:3]
	if _, ok := ParseBlackSharkBRB03Heartbeat(frame); ok {
		t.Fatal("accepted a BRB02-shaped status")
	}
}

func TestBlackSharkBRB03CoolingConfig(t *testing.T) {
	fixed, _ := ParseBlackSharkBRB03Frame(brb03FixedReply)
	curve, _ := ParseBlackSharkBRB03Frame(brb03CurveReply)

	tests := []struct {
		name    string
		frame   BlackSharkFrame
		want    BlackSharkGearConfig
		writeOK bool
	}{
		{"fixed", fixed, BlackSharkGearConfig{Source: 1, Form: 0, Gear: 1, Value: 1600}, true},
		{"curve", curve, BlackSharkGearConfig{
			Source: 0, Form: 1, Gear: 4,
			Curve: [BlackSharkCurvePointCount]BlackSharkCurvePoint{{20, 1218}, {64, 2950}, {87, 3048}, {98, 3358}},
		}, true},
		{"physical gear 4 falls back to fixed", BlackSharkFrame{Command: 0x25, Payload: []byte{0, 0, 4, 0xCE, 0x0D}},
			BlackSharkGearConfig{Source: 0, Form: 0, Gear: 4, Value: 3534}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, ok := ParseBlackSharkBRB03CoolingConfig(tt.frame)
			if !ok || config != tt.want {
				t.Fatalf("cooling config = %+v, %v; want %+v", config, ok, tt.want)
			}
			payload, err := EncodeBlackSharkBRB03CoolingConfig(config)
			if tt.writeOK && (err != nil || !bytes.Equal(payload, tt.frame.Payload)) {
				t.Fatalf("write payload = % X, %v; want % X", payload, err, tt.frame.Payload)
			}
			if !tt.writeOK && (err == nil || payload != nil) {
				t.Fatalf("encoded a read-only setting: % X, %v", payload, err)
			}
		})
	}

	for _, tc := range []struct {
		index int
		value byte
	}{{0, 2}, {1, 0}, {2, 3}} {
		bad := curve
		bad.Payload = bytes.Clone(curve.Payload)
		bad.Payload[tc.index] = tc.value
		if _, ok := ParseBlackSharkBRB03CoolingConfig(bad); ok {
			t.Errorf("accepted invalid curve reply % X", bad.Payload)
		}
	}
	config, _ := ParseBlackSharkBRB03CoolingConfig(curve)
	config.Curve[1].RPM = 1200
	if _, err := EncodeBlackSharkBRB03CoolingConfig(config); err == nil {
		t.Error("allowed a descending RPM curve")
	}
	config, _ = ParseBlackSharkBRB03CoolingConfig(curve)
	config.Curve[1].TempC = config.Curve[0].TempC
	if _, err := EncodeBlackSharkBRB03CoolingConfig(config); err == nil {
		t.Error("allowed duplicate curve temperatures")
	}
}

func TestBuildBlackSharkBRB03TemperaturePayload(t *testing.T) {
	for _, tt := range []struct {
		cpu, gpu int
		want     []byte
	}{
		{80, 63, []byte{2, 0, 80, 0, 1, 63, 0}},
		{80, 0, []byte{1, 0, 80, 0}},
		{-1, 63, []byte{1, 1, 63, 0}},
		{112, 256, []byte{1, 0, 112, 0}},
		{0, 0, nil},
		{999, -1, nil},
	} {
		got := BuildBlackSharkBRB03TemperaturePayload(tt.cpu, tt.gpu)
		if !bytes.Equal(got, tt.want) {
			t.Errorf("temperature payload(%d, %d) = % X, want % X", tt.cpu, tt.gpu, got, tt.want)
		}
	}
	dual := BuildBlackSharkBRB03TemperaturePayload(80, 63)
	want := []byte{0xA5, 0x0B, 0x07, 0x02, 0x00, 0x50, 0x00, 0x01, 0x3F, 0x00, 0x49}
	if got := BuildBlackSharkFrame(BlackSharkCmdHostInfo, dual...); !bytes.Equal(got, want) {
		t.Errorf("dual-temperature frame = % X, want % X", got, want)
	}
}
