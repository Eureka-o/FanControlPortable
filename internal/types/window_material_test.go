package types

import "testing"

func TestNormalizeWindowBlurMaterial(t *testing.T) {
	tests := map[string]string{
		"acrylic": "acrylic",
		"mica":    "mica",
		"tabbed":  "tabbed",
		"off":     "off",
		"on":      "mica",
		"auto":    "mica",
		"":        "mica",
		"unknown": "mica",
	}
	for input, want := range tests {
		if got := NormalizeWindowBlur(input); got != want {
			t.Errorf("NormalizeWindowBlur(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeBatteryMonitorOnlyMode(t *testing.T) {
	tests := map[string]string{
		"autostart": BatteryMonitorOnlyAutoStart,
		"STARTUP":   BatteryMonitorOnlyStartup,
		"off":       BatteryMonitorOnlyOff,
		"":          BatteryMonitorOnlyAutoStart,
		"invalid":   BatteryMonitorOnlyAutoStart,
	}
	for input, want := range tests {
		if got := NormalizeBatteryMonitorOnlyMode(input); got != want {
			t.Errorf("NormalizeBatteryMonitorOnlyMode(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDefaultConfigUsesMicaAndTemperatureRisePrediction(t *testing.T) {
	cfg := GetDefaultConfig(false)
	if cfg.WindowBlur != "mica" {
		t.Fatalf("WindowBlur = %q, want mica", cfg.WindowBlur)
	}
	if cfg.BatteryMonitorOnlyMode != BatteryMonitorOnlyAutoStart {
		t.Fatalf("BatteryMonitorOnlyMode = %q, want %q", cfg.BatteryMonitorOnlyMode, BatteryMonitorOnlyAutoStart)
	}
	if !cfg.SmartControl.TemperatureRisePrediction {
		t.Fatal("temperature rise prediction should default to enabled")
	}

	rpm := GetDefaultSmartControlConfigForUnit(GetDefaultRPMFanCurve(), FanSpeedUnitRPM)
	if !rpm.TemperatureRisePrediction {
		t.Fatal("RPM temperature rise prediction should default to enabled")
	}
}
