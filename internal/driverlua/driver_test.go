package driverlua

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/hidwin"
)

type fakeHIDDevice struct {
	mu           sync.Mutex
	info         hidwin.DeviceInfo
	written      [][]byte
	inputReports map[byte][]byte
	closed       bool
}

func (d *fakeHIDDevice) Info() hidwin.DeviceInfo { return d.info }
func (d *fakeHIDDevice) WriteInterrupt(report []byte, _ time.Time) (hidwin.WriteOutcome, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return hidwin.WriteFailedOrCancelled, hidwin.ErrDeviceClosed
	}
	cp := append([]byte(nil), report...)
	d.written = append(d.written, cp)
	return hidwin.WriteSucceeded, nil
}
func (d *fakeHIDDevice) SetOutputReport(report []byte, _ time.Time) error {
	_, err := d.WriteInterrupt(report, time.Time{})
	return err
}
func (d *fakeHIDDevice) WriteWithFallback(report []byte, deadline time.Time) error {
	_, err := d.WriteInterrupt(report, deadline)
	return err
}
func (d *fakeHIDDevice) ReadInterrupt(_ time.Time) ([]byte, error) {
	return nil, fmt.Errorf("not implemented")
}
func (d *fakeHIDDevice) GetInputReport(reportID byte, length int, _ time.Time) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, hidwin.ErrDeviceClosed
	}
	if rep, ok := d.inputReports[reportID]; ok {
		out := make([]byte, length)
		copy(out, rep)
		return out, nil
	}
	return nil, fmt.Errorf("report 0x%02x not found", reportID)
}
func (d *fakeHIDDevice) GetFeatureReport(_ byte, _ int, _ time.Time) ([]byte, error) {
	return nil, fmt.Errorf("not implemented")
}
func (d *fakeHIDDevice) SetFeatureReport(_ []byte, _ time.Time) error {
	return fmt.Errorf("not implemented")
}
func (d *fakeHIDDevice) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return nil
}

type fakeHIDProvider struct {
	devices map[string]*fakeHIDDevice
}

func (p *fakeHIDProvider) Enumerate(filter hidwin.Filter) ([]hidwin.DeviceInfo, error) {
	out := make([]hidwin.DeviceInfo, 0, len(p.devices))
	for _, dev := range p.devices {
		if dev.info.MatchesFilter(filter) {
			out = append(out, dev.info)
		}
	}
	return out, nil
}

func (p *fakeHIDProvider) OpenPath(path string) (hidwin.Device, error) {
	norm := hidwin.NormalizePath(path)
	if dev, ok := p.devices[norm]; ok {
		dev.mu.Lock()
		dev.closed = false
		dev.mu.Unlock()
		return dev, nil
	}
	return nil, fmt.Errorf("device not found: %s", path)
}

func TestSandboxBlocksUnsafeGlobalsAndCapabilities(t *testing.T) {
	src := `
local M = {}
function M.connect(ep, settings)
  assert(io == nil, "io must be nil")
  assert(os == nil, "os must be nil")
  assert(package == nil, "package must be nil")
  assert(debug == nil, "debug must be nil")
  assert(dofile == nil, "dofile must be nil")
  assert(loadfile == nil, "loadfile must be nil")
  assert(load == nil, "load must be nil")
  assert(loadstring == nil, "loadstring must be nil")
  assert(require == nil, "require must be nil")
  assert(string.dump == nil, "string.dump must be nil")
  assert(host.hid == nil, "hid must not be exposed without hid capability")
  assert(host.api_version == 1, "api version mismatch")
  return { displayName = "SafeTest" }
end
function M.set_target(v, u) return true end
return M
`
	drv, err := LoadSource(src, Options{
		Meta: driver.DriverMetadata{
			ID:        "test-safe",
			Transport: "wifi",
		},
	})
	if err != nil {
		t.Fatalf("LoadSource failed: %v", err)
	}
	defer drv.Close()

	res, err := drv.Connect(context.Background(), driver.DiscoveredEndpoint{Address: "127.0.0.1"}, nil)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if res.DisplayName != "SafeTest" {
		t.Fatalf("unexpected displayName %q", res.DisplayName)
	}
}

func TestInfiniteLoopAbortedByContextTimeout(t *testing.T) {
	src := `
local M = {}
function M.connect(ep, settings) return { displayName = "Loop" } end
function M.set_target(v, u)
  while true do end
end
return M
`
	drv, err := LoadSource(src, Options{Meta: driver.DriverMetadata{ID: "test-loop"}})
	if err != nil {
		t.Fatalf("LoadSource failed: %v", err)
	}
	defer drv.Close()

	if _, err := drv.Connect(context.Background(), driver.DiscoveredEndpoint{Address: "ep1"}, nil); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = drv.SetTargetSpeed(ctx, 500, driver.ControlUnitPercent1000)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error from infinite loop")
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("infinite loop took too long to abort: %v", elapsed)
	}
}

func TestHIDHandleAutoClosedOnDisconnectAndUnauthorizedPathBlocked(t *testing.T) {
	allowedPath := `\\?\hid#vid_4348&pid_f500#1`
	keyboardPath := `\\?\hid#vid_046d&pid_c52b#kbd`
	allowedDev := &fakeHIDDevice{
		info: hidwin.DeviceInfo{
			Path:               allowedPath,
			VID:                0x4348,
			PID:                0xF500,
			UsagePage:          0xFF00,
			Usage:              0x0001,
			InputReportByteLen: 64,
		},
	}
	kbdDev := &fakeHIDDevice{
		info: hidwin.DeviceInfo{
			Path:      keyboardPath,
			VID:       0x046D,
			PID:       0xC52B,
			UsagePage: 0x0001,
			Usage:     0x0006,
		},
	}
	prov := &fakeHIDProvider{
		devices: map[string]*fakeHIDDevice{
			hidwin.NormalizePath(allowedPath):  allowedDev,
			hidwin.NormalizePath(keyboardPath): kbdDev,
		},
	}

	src := `
local M = {}
local h = nil
function M.connect(ep, settings)
  local bad, berr = host.hid.open([[\\?\hid#vid_046d&pid_c52b#kbd]])
  assert(bad == nil and berr ~= nil, "must block unrelated HID device")
  local id, err = host.hid.open(ep.address)
  if not id then return nil, err end
  h = id
  return { displayName = "LeakTest" }
end
-- Intentionally omit M.disconnect() so host must close leaked HID handle.
function M.set_target(v, u) return true end
return M
`
	drv, err := LoadSource(src, Options{
		Meta: driver.DriverMetadata{
			ID:        "test-hid-guard",
			Transport: "hid",
			HardwareMatch: driver.HardwareMatchSpec{
				HID: []driver.HIDMatchRule{{VID: 0x4348, PID: 0xF500, UsagePage: 0xFF00, Usage: 0x0001}},
			},
		},
		Capabilities: []string{"hid"},
		HIDProvider:  prov,
	})
	if err != nil {
		t.Fatalf("LoadSource failed: %v", err)
	}

	if _, err := drv.Connect(context.Background(), driver.DiscoveredEndpoint{Address: allowedPath}, nil); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if drv.env.openHandleCount() != 1 {
		t.Fatalf("expected 1 open HID handle, got %d", drv.env.openHandleCount())
	}
	if err := drv.Disconnect(context.Background()); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if !allowedDev.closed {
		t.Fatal("expected host to forcibly close leaked HID handle on Disconnect")
	}
	if drv.env.openHandleCount() != 0 {
		t.Fatalf("expected 0 open handles after Disconnect, got %d", drv.env.openHandleCount())
	}
}

func TestTelemetrySanitizationClampsOutOfRangeRPMAndUnits(t *testing.T) {
	src := `
local M = {}
function M.connect(ep, settings)
  return {
    displayName = "Dirty",
    controlUnit = "nonsense_unit",
    telemetryUnit = "bad_unit",
  }
end
function M.set_target(v, u) return true end
function M.poll_telemetry()
  return {
    currentRpm = 999999,
    physicalRpmValid = true,
    firmwareVersion = string.rep("A", 300),
  }
end
return M
`
	drv, err := LoadSource(src, Options{
		Meta: driver.DriverMetadata{
			ID:            "test-dirty",
			ControlUnit:   driver.ControlUnitPercent1000,
			TelemetryUnit: driver.TelemetryUnitRPM,
		},
	})
	if err != nil {
		t.Fatalf("LoadSource failed: %v", err)
	}
	defer drv.Close()

	res, err := drv.Connect(context.Background(), driver.DiscoveredEndpoint{Address: "ep"}, nil)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if res.ControlUnit != driver.ControlUnitPercent1000 || res.TelemetryUnit != driver.TelemetryUnitRPM {
		t.Fatalf("expected fallback units, got control=%q telemetry=%q", res.ControlUnit, res.TelemetryUnit)
	}

	frame, err := drv.PollTelemetry(context.Background())
	if err != nil {
		t.Fatalf("PollTelemetry failed: %v", err)
	}
	if frame.PhysicalRPMValid || frame.CurrentRPM != 0 {
		t.Fatalf("expected out-of-range RPM to be rejected, got %+v", frame)
	}
	if len(frame.FirmwareVersion) != maxSanitizedStrLen {
		t.Fatalf("expected firmware string clamped to %d, got %d", maxSanitizedStrLen, len(frame.FirmwareVersion))
	}
}

func TestBytesHelpersAndChecksum(t *testing.T) {
	src := `
local M = {}
function M.connect(ep, settings)
  local b = host.bytes.zeros(10)
  b[1] = 0x01
  local lo, hi = host.bytes.split_u16le(500)
  assert(host.bytes.u16le(lo, hi) == 500, "u16le roundtrip failed")
  b[2] = lo
  b[3] = hi
  b[4] = 0x5A
  b[5] = host.bytes.bor(0x01, 0x02)
  b[6] = 0x01
  b[7] = host.bytes.sum8(b, 1, 6)
  assert(b[7] == ((0x01 + lo + hi + 0x5A + 0x03 + 0x01) % 256), "sum8 mismatch")
  assert(host.bytes.band(0xFF, 0x0F) == 0x0F, "band mismatch")
  assert(host.bytes.bxor(0xAA, 0xFF) == 0x55, "bxor mismatch")
  assert(host.bytes.lshift(1, 8) == 256, "lshift mismatch")
  assert(host.bytes.rshift(256, 8) == 1, "rshift mismatch")
  local crc = host.bytes.crc16_modbus({0x01, 0x03, 0x00, 0x00, 0x00, 0x0A}, 1, 6)
  assert(crc == 0xCDC5, "modbus crc mismatch: " .. tostring(crc))
  return { displayName = "BytesOK" }
end
function M.set_target(v, u) return true end
return M
`
	drv, err := LoadSource(src, Options{Meta: driver.DriverMetadata{ID: "test-bytes"}})
	if err != nil {
		t.Fatalf("LoadSource failed: %v", err)
	}
	defer drv.Close()

	res, err := drv.Connect(context.Background(), driver.DiscoveredEndpoint{Address: "ep"}, nil)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if !strings.EqualFold(res.DisplayName, "BytesOK") {
		t.Fatalf("unexpected displayName: %q", res.DisplayName)
	}
}
