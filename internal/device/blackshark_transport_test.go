//go:build !legacydevice

package device

import (
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func TestBlackSharkPairedBLENameMustMatchRequestedProfile(t *testing.T) {
	tests := []struct {
		name   string
		filter string
		want   bool
	}{
		{name: "BS BRB03 Cooler", filter: "BS BRB03 Cooler", want: true},
		{name: "BS BRB02 Cooler", filter: "BS BRB03 Cooler"},
		{name: "BS BRB03 Cooler", filter: "BS BRB02 Cooler"},
		{name: "BS BRB02 Cooler", filter: "BS BRB02 Cooler", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name+"/"+tt.filter, func(t *testing.T) {
			if got := pairedBLENameMatches(tt.name, tt.filter); got != tt.want {
				t.Fatalf("pairedBLENameMatches(%q, %q) = %v, want %v", tt.name, tt.filter, got, tt.want)
			}
		})
	}
}

func TestBlackSharkUSBNativeDeviceInfoUsesUSBTransport(t *testing.T) {
	profile := types.BlackSharkBRB02USBProfile()
	info := nativeUSBDeviceInfo(profile, "libusb:vid_e2b7&pid_7001")
	if info["transport"] != types.DeviceTransportUSB {
		t.Fatalf("transport = %q, want %q", info["transport"], types.DeviceTransportUSB)
	}
	if info["profileId"] != types.BlackSharkBRB02USBProfileID {
		t.Fatalf("profileId = %q, want %q", info["profileId"], types.BlackSharkBRB02USBProfileID)
	}
}
