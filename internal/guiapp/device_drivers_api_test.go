package guiapp

import (
	"errors"
	"strings"
	"testing"

	"github.com/Eureka-o/FanControlPortable/internal/ipc"
)

func TestDecodeDeviceDriverIPCResult(t *testing.T) {
	transportErr := errors.New("core unavailable")
	for _, tc := range []struct {
		name      string
		response  *ipc.Response
		err       error
		connected bool
		wantError string
	}{
		{"connected", &ipc.Response{Success: true, Data: []byte("true")}, nil, true, ""},
		{"disconnected", &ipc.Response{Success: true, Data: []byte("false")}, nil, false, ""},
		{"transport error", nil, transportErr, false, transportErr.Error()},
		{"core rejection", &ipc.Response{Error: "reload rejected"}, nil, false, "reload rejected"},
		{"missing response", nil, nil, false, "核心未返回"},
		{"null response data", &ipc.Response{Success: true, Data: []byte("null")}, nil, false, "空的设备驱动状态"},
		{"invalid response data", &ipc.Response{Success: true, Data: []byte("[]")}, nil, false, "解析设备驱动 IPC 结果失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeDeviceDriverIPCResult(tc.response, tc.err)
			if got != tc.connected {
				t.Errorf("connected = %t; want %t", got, tc.connected)
			}
			if tc.wantError == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("error = %v; want %q", err, tc.wantError)
			}
		})
	}
}

func TestDriverPackageShouldAutoEnable(t *testing.T) {
	for _, tc := range []struct {
		name                string
		installing          bool
		previouslyInstalled bool
		previouslyDisabled  bool
		want                bool
	}{
		{name: "fresh install enables", installing: true, want: true},
		{name: "enabled driver update stays enabled", installing: true, previouslyInstalled: true, want: true},
		{name: "disabled driver update stays disabled", installing: true, previouslyInstalled: true, previouslyDisabled: true, want: false},
		{name: "uninstall never enables", installing: false, previouslyInstalled: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := driverPackageShouldAutoEnable(tc.installing, tc.previouslyInstalled, tc.previouslyDisabled); got != tc.want {
				t.Fatalf("driverPackageShouldAutoEnable() = %t; want %t", got, tc.want)
			}
		})
	}
}
