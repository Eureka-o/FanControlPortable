//go:build !legacydevice && windows

package device

import (
	"fmt"
	"unsafe"
)

// These structs mirror libusb's parsed descriptor ABI, including native pointer alignment.
type libusbConfigDescriptor struct {
	length, descriptorType byte
	totalLength            uint16
	interfaceCount         byte
	configurationValue     byte
	configurationIndex     byte
	attributes             byte
	maxPower               byte
	interfaces             *libusbInterface
	extra                  *byte
	extraLength            int32
}

type libusbInterface struct {
	settings     *libusbInterfaceDescriptor
	settingCount int32
}

type libusbInterfaceDescriptor struct {
	length, descriptorType byte
	number, alternate      byte
	endpointCount          byte
	class, subclass        byte
	protocol, index        byte
	endpoints              *libusbEndpointDescriptor
	extra                  *byte
	extraLength            int32
}

type libusbEndpointDescriptor struct {
	length, descriptorType byte
	address, attributes    byte
	maxPacketSize          uint16
	interval, refresh      byte
	synchAddress           byte
	extra                  *byte
	extraLength            int32
}

type blackSharkUSBPipes struct {
	number byte
	in     byte
	out    byte
}

func findBRB03USBPipes(handle uintptr) (blackSharkUSBPipes, error) {
	device, _, _ := libusbGetDeviceProc.Call(handle)
	if device == 0 {
		return blackSharkUSBPipes{}, fmt.Errorf("BRB03 USB device unavailable")
	}
	var config *libusbConfigDescriptor
	r, _, _ := libusbGetActiveConfigProc.Call(device, uintptr(unsafe.Pointer(&config)))
	if int32(r) != 0 || config == nil {
		return blackSharkUSBPipes{}, fmt.Errorf("read BRB03 active USB configuration: %d", int32(r))
	}
	defer libusbFreeConfigProc.Call(uintptr(unsafe.Pointer(config)))
	if config.interfaces == nil {
		return blackSharkUSBPipes{}, fmt.Errorf("BRB03 active USB configuration has no interfaces")
	}
	return selectBRB03USBPipes(unsafe.Slice(config.interfaces, int(config.interfaceCount)))
}

func selectBRB03USBPipes(interfaces []libusbInterface) (blackSharkUSBPipes, error) {
	var selected blackSharkUSBPipes
	for _, intf := range interfaces {
		if intf.settings == nil || intf.settingCount <= 0 {
			continue
		}
		for _, setting := range unsafe.Slice(intf.settings, int(intf.settingCount)) {
			if setting.alternate != 0 || setting.endpointCount != 2 || setting.endpoints == nil {
				continue
			}
			pipes := blackSharkUSBPipes{number: setting.number}
			for _, endpoint := range unsafe.Slice(setting.endpoints, 2) {
				if endpoint.attributes&3 != 3 || endpoint.address&0x0F == 0 {
					continue
				}
				if endpoint.address&0x80 != 0 {
					pipes.in = endpoint.address
				} else {
					pipes.out = endpoint.address
				}
			}
			if pipes.in == 0 || pipes.out == 0 {
				continue
			}
			if selected.in != 0 {
				return blackSharkUSBPipes{}, fmt.Errorf("BRB03 USB has multiple matching interrupt interfaces")
			}
			selected = pipes
		}
	}
	if selected.in == 0 {
		return blackSharkUSBPipes{}, fmt.Errorf("BRB03 USB has no alternate-0 interface with an interrupt IN/OUT pair")
	}
	return selected, nil
}
