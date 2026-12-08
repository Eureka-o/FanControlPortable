//go:build windows

package powernotify

import (
	"testing"
	"unsafe"
)

func TestPowerStatusStructLayouts(t *testing.T) {
	if got := unsafe.Sizeof(systemPowerStatus{}); got != 12 {
		t.Fatalf("sizeof(systemPowerStatus) = %d, want 12", got)
	}
	if got := unsafe.Sizeof(processPowerThrottlingState{}); got != 12 {
		t.Fatalf("sizeof(processPowerThrottlingState) = %d, want 12", got)
	}
	if got := unsafe.Sizeof(powerBroadcastSetting{}); got != 24 {
		t.Fatalf("sizeof(powerBroadcastSetting) = %d, want 24", got)
	}
	if got := unsafe.Offsetof(powerBroadcastSetting{}.Data); got != 20 {
		t.Fatalf("offsetof(powerBroadcastSetting.Data) = %d, want 20", got)
	}
}

func TestBuildProcessEcoQoSStates(t *testing.T) {
	fullOn, fallbackOn := buildProcessEcoQoSStates(true)
	wantFullMask := uint32(processPowerThrottlingExecSpeed | processPowerThrottlingIgnoreTimer)
	if fullOn.Version != processPowerThrottlingVersion || fullOn.ControlMask != wantFullMask || fullOn.StateMask != wantFullMask {
		t.Fatalf("fullOn = %+v, want mask 0x%x", fullOn, wantFullMask)
	}
	if fallbackOn.ControlMask != processPowerThrottlingExecSpeed || fallbackOn.StateMask != processPowerThrottlingExecSpeed {
		t.Fatalf("fallbackOn = %+v, want exec speed mask", fallbackOn)
	}

	fullOff, fallbackOff := buildProcessEcoQoSStates(false)
	if fullOff.ControlMask != wantFullMask || fullOff.StateMask != 0 {
		t.Fatalf("fullOff = %+v, want ControlMask=0x%x StateMask=0", fullOff, wantFullMask)
	}
	if fallbackOff.ControlMask != processPowerThrottlingExecSpeed || fallbackOff.StateMask != 0 {
		t.Fatalf("fallbackOff = %+v, want ControlMask=0x%x StateMask=0", fallbackOff, processPowerThrottlingExecSpeed)
	}
}

func TestParseACDCSetting(t *testing.T) {
	if onBat, ok := parseACDCSetting(nil); ok || onBat {
		t.Fatalf("nil setting = (%v, %v), want (false, false)", onBat, ok)
	}
	cases := []struct {
		name      string
		setting   powerBroadcastSetting
		wantBat   bool
		wantValid bool
	}{
		{
			name:      "AC online",
			setting:   powerBroadcastSetting{PowerSetting: guidACDCPowerSource, DataLength: 4, Data: powerConditionAC},
			wantBat:   false,
			wantValid: true,
		},
		{
			name:      "DC battery",
			setting:   powerBroadcastSetting{PowerSetting: guidACDCPowerSource, DataLength: 4, Data: powerConditionDC},
			wantBat:   true,
			wantValid: true,
		},
		{
			name:      "Hot UPS battery",
			setting:   powerBroadcastSetting{PowerSetting: guidACDCPowerSource, DataLength: 4, Data: powerConditionHot},
			wantBat:   true,
			wantValid: true,
		},
		{
			name:      "short payload rejected",
			setting:   powerBroadcastSetting{PowerSetting: guidACDCPowerSource, DataLength: 2, Data: powerConditionDC},
			wantBat:   false,
			wantValid: false,
		},
		{
			name:      "unrelated GUID rejected",
			setting:   powerBroadcastSetting{DataLength: 4, Data: powerConditionDC},
			wantBat:   false,
			wantValid: false,
		},
		{
			name:      "unknown power condition rejected",
			setting:   powerBroadcastSetting{PowerSetting: guidACDCPowerSource, DataLength: 4, Data: 99},
			wantBat:   false,
			wantValid: false,
		},
	}
	for _, tc := range cases {
		gotBat, gotValid := parseACDCSetting(&tc.setting)
		if gotBat != tc.wantBat || gotValid != tc.wantValid {
			t.Fatalf("%s: parseACDCSetting() = (%v, %v), want (%v, %v)", tc.name, gotBat, gotValid, tc.wantBat, tc.wantValid)
		}
	}
}

func TestIsBatteryPowerStatus(t *testing.T) {
	cases := []struct {
		name   string
		status systemPowerStatus
		want   bool
	}{
		{name: "running on battery", status: systemPowerStatus{ACLineStatus: 0, BatteryFlag: 1}, want: true},
		{name: "running on AC", status: systemPowerStatus{ACLineStatus: 1, BatteryFlag: 8}, want: false},
		{name: "desktop without battery", status: systemPowerStatus{ACLineStatus: 0, BatteryFlag: 128}, want: false},
		{name: "unknown AC status", status: systemPowerStatus{ACLineStatus: 255, BatteryFlag: 1}, want: false},
	}
	for _, tc := range cases {
		if got := isBatteryPowerStatus(tc.status); got != tc.want {
			t.Fatalf("%s: isBatteryPowerStatus() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPowerStatusAndEcoQoSSmoke(t *testing.T) {
	_ = IsOnBatteryPower()
	if !SetProcessEcoQoS(true) {
		t.Fatal("SetProcessEcoQoS(true) returned false on Windows")
	}
	if !SetProcessEcoQoS(false) {
		t.Fatal("SetProcessEcoQoS(false) returned false on Windows")
	}
	stop, err := RegisterPowerSourceNotifications(func(bool) {})
	if err != nil {
		t.Fatalf("RegisterPowerSourceNotifications failed: %v", err)
	}
	stop()
	stop()
}
