package types

import (
	"strings"

	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
)

const (
	BlackSharkBRB03ProfileID           = "builtin.blackshark.brb03.ble.rpm"
	BlackSharkBRB03USBProfileID        = "builtin.blackshark.brb03.usb.rpm"
	BlackSharkBRB03DisplayName         = "黑鲨（Black Shark）风神"
	BlackSharkBRB03HIDProductID uint16 = 0x7002
)

func IsBlackSharkBRB03ProfileID(profileID string) bool {
	switch strings.TrimSpace(profileID) {
	case BlackSharkBRB03ProfileID, BlackSharkBRB03USBProfileID:
		return true
	default:
		return false
	}
}

func BlackSharkBRB03Profile() DeviceProfile {
	profile := blackSharkBRB03Profile(BlackSharkBRB03ProfileID, DeviceTransportBLE)
	profile.Notes = "Black Shark BRB03 Cooler over BLE."
	profile.Connection = DeviceConnectionSettings{
		BLENameFilter:           "BS BRB03 Cooler",
		BLEServiceUUID:          "ae30",
		BLEWriteCharacteristic:  "ae10",
		BLENotifyCharacteristic: "ae04",
		BLEWriteWithResponse:    true,
		MinSendIntervalMs:       blackSharkBLEMinSendIntervalMs,
	}
	return profile
}

func BlackSharkBRB03USBProfile() DeviceProfile {
	profile := blackSharkBRB03Profile(BlackSharkBRB03USBProfileID, DeviceTransportUSB)
	profile.Notes = "Black Shark BRB03 Cooler over WinUSB/libusb; VID 0xE2B7, PID 0x7002."
	return profile
}

func blackSharkBRB03Profile(profileID, transport string) DeviceProfile {
	speedRange := DeviceSpeedRange{
		Min:  deviceproto.BlackSharkBRB03MinRPM,
		Max:  deviceproto.BlackSharkBRB03MaxRPM,
		Step: 1,
	}
	return DeviceProfile{
		ID:          profileID,
		DisplayName: BlackSharkBRB03DisplayName,
		Vendor:      BlackSharkBRB02Vendor,
		Model:       BlackSharkBRB03DisplayName,
		BuiltIn:     true,
		Transport:   transport,
		SpeedUnit:   FanSpeedUnitRPM,
		SpeedRange:  speedRange,
		DisplayFeatures: []string{
			DeviceDisplayFeatureReadState,
			DeviceDisplayFeatureSetSpeed,
			DeviceDisplayFeatureCustomSpeed,
		},
		Capabilities: DeviceCapabilities{
			ProfileID:           profileID,
			DisplayName:         BlackSharkBRB03DisplayName,
			Transport:           transport,
			SpeedUnit:           FanSpeedUnitRPM,
			SpeedRange:          speedRange,
			SupportsReadState:   true,
			SupportsSetSpeed:    true,
			SupportsCustomSpeed: true,
		},
	}
}
