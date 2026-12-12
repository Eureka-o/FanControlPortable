package coreapp

import (
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func TestBlackSharkCurveActivationSeparatesBRB03FromPro(t *testing.T) {
	for _, test := range []struct {
		name      string
		profileID string
		gear      int
		automatic bool
		want      bool
	}{
		{name: "BRB03 smart curve", profileID: types.BlackSharkBRB03ProfileID, gear: deviceproto.BlackSharkGearCount, automatic: true, want: true},
		{name: "BRB03 only supported gear", profileID: types.BlackSharkBRB03USBProfileID, gear: deviceproto.BlackSharkGearCount - 1, automatic: true},
		{name: "BRB03 requires automatic mode", profileID: types.BlackSharkBRB03ProfileID, gear: deviceproto.BlackSharkGearCount},
		{name: "BRB02 manual gear", profileID: types.BlackSharkBRB02ProfileID, gear: 2, want: true},
		{name: "unrelated device", profileID: types.FlyDigiBS1ProfileID, gear: deviceproto.BlackSharkGearCount},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := canActivateBlackSharkCurveProfile(test.profileID, test.gear, test.automatic); got != test.want {
				t.Fatalf("canActivateBlackSharkCurveProfile(%q, %d, %v) = %v, want %v", test.profileID, test.gear, test.automatic, got, test.want)
			}
		})
	}
}
