//go:build !legacydevice && windows

package device

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/deviceprofileexec"
	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"github.com/Eureka-o/FanControlPortable/internal/types"
	"golang.org/x/sys/windows"
)

func TestBlackSharkLibUSBMissingDLL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "libusb-1.0.dll")
	dll := windows.NewLazyDLL(path)
	previousDLL, previousInit := libusbDLL, libusbInitProc
	libusbDLL, libusbInitProc = dll, dll.NewProc("libusb_init")
	t.Cleanup(func() {
		libusbDLL, libusbInitProc = previousDLL, previousInit
	})
	dev, err := openBlackSharkUSBDevice()
	if dev != nil || err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("missing DLL error must identify %q, got %v", path, err)
	}
}

func TestBlackSharkLibUSBMissingSymbol(t *testing.T) {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	const missing = "libusb_bulk_transfer"
	err := loadBlackSharkLibUSB(dll, dll.NewProc("GetCurrentProcessId"), dll.NewProc(missing))
	if err == nil || !strings.Contains(err.Error(), dll.Name) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("missing symbol error must identify DLL and symbol, got %v", err)
	}
}

func TestBlackSharkLibUSBSymbolsAvailable(t *testing.T) {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	if err := loadBlackSharkLibUSB(dll, dll.NewProc("GetCurrentProcessId"), dll.NewProc("GetLastError")); err != nil {
		t.Fatalf("available library symbols failed validation: %v", err)
	}
}

func TestBlackSharkUSBTransportContract(t *testing.T) {
	if blackSharkUSBOutEndpoint != 0x01 || blackSharkUSBInEndpoint != 0x81 {
		t.Fatalf("unexpected endpoints: out=0x%02X in=0x%02X", blackSharkUSBOutEndpoint, blackSharkUSBInEndpoint)
	}
	if blackSharkHIDReportLen != 65 {
		t.Fatalf("unexpected report length: %d", blackSharkHIDReportLen)
	}
	if types.BlackSharkHIDVendorID != 0xE2B7 || types.BlackSharkBRB02HIDProductID != 0x7001 {
		t.Fatalf("unexpected black shark USB identity: VID=0x%04X PID=0x%04X", types.BlackSharkHIDVendorID, types.BlackSharkBRB02HIDProductID)
	}
	short := make([]byte, blackSharkHIDReportLen-1)
	if err := (&blackSharkUSBDevice{}).writeReport(short, 10); err == nil {
		t.Fatal("short report was accepted")
	}
}

func TestBRB03LibUSBDescriptorSelection(t *testing.T) {
	endpoints := []libusbEndpointDescriptor{
		{address: 0x84, attributes: 3},
		{address: 0x02, attributes: 3},
	}
	settings := []libusbInterfaceDescriptor{
		{number: 2, alternate: 1, endpointCount: 2, endpoints: &endpoints[0]},
		{number: 2, endpointCount: 2, endpoints: &endpoints[0]},
	}
	intf := libusbInterface{settings: &settings[0], settingCount: int32(len(settings))}
	got, err := selectBRB03USBPipes([]libusbInterface{intf})
	if want := (blackSharkUSBPipes{number: 2, in: 0x84, out: 0x02}); err != nil || got != want {
		t.Fatalf("interrupt interface = %+v, %v; want %+v", got, err, want)
	}
	if _, err := selectBRB03USBPipes([]libusbInterface{intf, intf}); err == nil {
		t.Fatal("ambiguous interrupt interfaces were accepted")
	}
	endpoints[1].attributes = 2
	if _, err := selectBRB03USBPipes([]libusbInterface{intf}); err == nil {
		t.Fatal("bulk endpoint was accepted")
	}
	endpoints[1].attributes = 3
	endpoints[1].address = 0x82
	if _, err := selectBRB03USBPipes([]libusbInterface{intf}); err == nil {
		t.Fatal("interface without an OUT endpoint was accepted")
	}
}

func TestBRB03USBReportLength(t *testing.T) {
	if n, err := blackSharkUSBTransferLength(true, 0x84, 8, 65); err != nil || n != 8 {
		t.Fatalf("short BRB03 input = %d, %v", n, err)
	}
	if _, err := blackSharkUSBTransferLength(false, 0x02, 64, 65); err == nil {
		t.Fatal("short USB output was accepted")
	}
	dev := &blackSharkUSBDevice{productID: types.BlackSharkBRB03HIDProductID}
	report := make([]byte, 65)
	report[1] = 0xA5
	if err := dev.writeReport(report, 400); err == nil || !strings.Contains(err.Error(), "start with A5") {
		t.Fatalf("BRB03 output with a report ID was accepted: %v", err)
	}
}

func TestBlackSharkUSBTakeoverMatchesModelAndReusesOpenedHandle(t *testing.T) {
	for _, target := range []struct {
		ble types.DeviceProfile
		usb types.DeviceProfile
		pid uint16
	}{
		{types.BlackSharkBRB02Profile(), types.BlackSharkBRB02USBProfile(), types.BlackSharkBRB02HIDProductID},
		{types.BlackSharkBRB03Profile(), types.BlackSharkBRB03USBProfile(), types.BlackSharkBRB03HIDProductID},
	} {
		t.Run(target.ble.ID, func(t *testing.T) {
			m := NewManager(nil)
			m.ConfigureProfile(target.ble, "")
			m.isConnected = true
			m.deviceType = types.DeviceTransportBLE
			gen := m.BlackSharkBLEConnectionGeneration()
			dev := &flyDigiHIDDevice{productID: target.pid, path: "simulated-usb"}
			openCalls := 0
			open := func(productID uint16) (*flyDigiHIDDevice, error) {
				openCalls++
				if productID != target.pid || !m.IsConnected() || m.GetDeviceType() != types.DeviceTransportBLE {
					t.Fatalf("open PID 0x%04X, want matching PID 0x%04X with BLE still connected", productID, target.pid)
				}
				return dev, nil
			}
			attach := func(profile types.DeviceProfile, opened *flyDigiHIDDevice) (bool, map[string]string) {
				if profile.ID != target.usb.ID || opened != dev || m.isConnected {
					t.Fatalf("attach profile %q with opened handle %v, BLE connected %v", profile.ID, opened == dev, m.isConnected)
				}
				m.productID = opened.productID
				m.isConnected = true
				m.deviceType = types.DeviceTransportUSB
				return true, nativeUSBDeviceInfo(profile, opened.path)
			}
			allowed := func() bool { return true }
			replacement, info := m.takeOverBlackSharkUSB(gen, allowed, open, attach)
			if replacement == 0 || replacement == gen || info["profileId"] != target.usb.ID || m.ActiveProfile().ID != target.usb.ID {
				t.Fatalf("replacement generation = %d, profile = %q, active = %q", replacement, info["profileId"], m.ActiveProfile().ID)
			}
			if stale, _ := m.takeOverBlackSharkUSB(gen, allowed, open, attach); stale != 0 || openCalls != 1 {
				t.Fatalf("stale event replacement generation = %d, open calls = %d, want zero and one open", stale, openCalls)
			}
		})
	}
}

func TestBlackSharkUSBTakeoverPreservesBLEIfModelAbsentOrGenerationChanges(t *testing.T) {
	for _, changedDuringOpen := range []bool{false, true} {
		name := "opposite USB model only"
		if changedDuringOpen {
			name = "connection replaced while opening"
		}
		t.Run(name, func(t *testing.T) {
			m := NewManager(nil)
			m.ConfigureProfile(types.BlackSharkBRB03Profile(), "")
			m.isConnected = true
			m.deviceType = types.DeviceTransportBLE
			originalGen := m.BlackSharkBLEConnectionGeneration()
			open := func(productID uint16) (*flyDigiHIDDevice, error) {
				if productID != types.BlackSharkBRB03HIDProductID {
					t.Fatalf("open PID = 0x%04X, want BRB03 only", productID)
				}
				if changedDuringOpen {
					m.connectionGen.Add(1)
					return &flyDigiHIDDevice{productID: productID}, nil
				}
				return nil, errors.New("only BRB02 is present")
			}
			attach := func(types.DeviceProfile, *flyDigiHIDDevice) (bool, map[string]string) {
				t.Fatal("takeover should not adopt the opened USB device")
				return false, nil
			}
			if replacement, _ := m.takeOverBlackSharkUSB(originalGen, func() bool { return true }, open, attach); replacement != 0 {
				t.Fatal("takeover disconnected an active BLE link")
			}
			if !m.IsConnected() || m.GetDeviceType() != types.DeviceTransportBLE {
				t.Fatal("active BLE connection was lost")
			}
		})
	}
}

func TestBlackSharkUSBTakeoverRestoresOriginalBLEAfterUSBReadinessFailure(t *testing.T) {
	m := NewManager(nil)
	profile := types.BlackSharkBRB02Profile()
	profile.Connection.Endpoint = "AA:00:00:00:00:02"
	m.bleConnector = deviceprofileexec.BLEConnectorFunc(func(_ context.Context, connecting types.DeviceProfile) (deviceprofileexec.BLEClient, error) {
		if connecting.ID != profile.ID || connecting.Connection.Endpoint != profile.Connection.Endpoint {
			t.Fatalf("unexpected BLE fallback: profile %q, address %q", connecting.ID, connecting.Connection.Endpoint)
		}
		return &managerFakeBLEClient{reads: [][]byte{
			deviceproto.BuildBlackSharkFrame(deviceproto.BlackSharkCmdGetStatus, 0, 0, 0, 0xAC, 0x08),
		}}, nil
	})
	m.ConfigureProfile(profile, "")
	m.isConnected = true
	m.deviceType = types.DeviceTransportBLE
	t.Cleanup(m.DisconnectSilently)

	openCalls := 0
	open := func(pid uint16) (*flyDigiHIDDevice, error) {
		openCalls++
		return &flyDigiHIDDevice{productID: pid}, nil
	}
	attach := func(types.DeviceProfile, *flyDigiHIDDevice) (bool, map[string]string) {
		return false, nil
	}
	gen := m.BlackSharkBLEConnectionGeneration()
	replacement, info := m.takeOverBlackSharkUSB(gen, func() bool { return true }, open, attach)
	if replacement == 0 || replacement == gen || openCalls != 1 || !m.IsConnected() ||
		info["profileId"] != profile.ID || info["endpoint"] != profile.Connection.Endpoint {
		t.Fatalf("replacement generation = %d, USB opens = %d, returned connection = %#v", replacement, openCalls, info)
	}
}
