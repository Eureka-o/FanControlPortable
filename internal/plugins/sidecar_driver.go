package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
)

const (
	sidecarDriverConnectTimeout   = 10 * time.Second
	sidecarDriverControlTimeout   = 1500 * time.Millisecond
	sidecarDriverTelemetryTimeout = 2 * time.Second
	sidecarDriverSettingsTimeout  = 2 * time.Second
	sidecarDriverHealthTimeout    = time.Second
)

// SidecarDriverBridge adapts a SidecarRunner declaring a DriverManifestSpec into driver.DeviceDriver.
type SidecarDriverBridge struct {
	meta   driver.DriverMetadata
	runner *SidecarRunner
}

func NewSidecarDriverBridge(manifest Manifest, runner *SidecarRunner) *SidecarDriverBridge {
	return &SidecarDriverBridge{
		meta:   manifest.ToDriverMetadata(),
		runner: runner,
	}
}

func (b *SidecarDriverBridge) Meta() driver.DriverMetadata {
	return b.meta
}

func (b *SidecarDriverBridge) invokeJSON(ctx context.Context, method string, req any, resp any) error {
	if b == nil || b.runner == nil {
		return fmt.Errorf("sidecar driver runner unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, b.operationTimeout(method))
	defer cancel()

	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	out, err := b.runner.invokeDriverOperation(ctx, method, raw)
	if err != nil {
		return err
	}
	if resp != nil && len(out) > 0 {
		return json.Unmarshal(out, resp)
	}
	return nil
}

func (b *SidecarDriverBridge) operationTimeout(method string) time.Duration {
	switch method {
	case "driver.connect":
		return sidecarDriverConnectTimeout
	case "driver.setTarget", "driver.disconnect":
		return sidecarDriverControlTimeout
	case "driver.keepalive":
		timeout := time.Second
		if b != nil && b.meta.KeepaliveInterval > 0 {
			timeout = min(timeout, b.meta.KeepaliveInterval)
		}
		return timeout
	case "driver.pollTelemetry":
		return sidecarDriverTelemetryTimeout
	case "driver.applySettings", "driver.onPowerEvent":
		return sidecarDriverSettingsTimeout
	case "driver.healthCheck":
		return sidecarDriverHealthTimeout
	default:
		return sidecarDriverConnectTimeout
	}
}

func (b *SidecarDriverBridge) Connect(ctx context.Context, target driver.DiscoveredEndpoint, settings map[string]any) (driver.ConnectResult, error) {
	var out struct {
		DisplayName        string `json:"displayName"`
		FirmwareVersion    string `json:"firmwareVersion"`
		ControlUnit        string `json:"controlUnit"`
		TelemetryUnit      string `json:"telemetryUnit"`
		HostControlsSpeed  *bool  `json:"hostControlsSpeed"`
		SupportsZeroTarget bool   `json:"supportsZeroTarget"`
		MinActiveTarget    int    `json:"minActiveTarget"`
		MaxTarget          int    `json:"maxTarget"`
	}
	err := b.invokeJSON(ctx, "driver.connect", map[string]any{
		"endpoint": target,
		"settings": settings,
	}, &out)
	if err != nil {
		return driver.ConnectResult{}, err
	}
	res := driver.ConnectResult{
		DisplayName:             out.DisplayName,
		FirmwareVersion:         out.FirmwareVersion,
		ControlUnit:             out.ControlUnit,
		TelemetryUnit:           out.TelemetryUnit,
		HostControlsSpeed:       b.meta.HostControlsSpeed,
		SupportsZeroTarget:      out.SupportsZeroTarget || b.meta.SupportsZeroTarget,
		MinActiveTarget:         out.MinActiveTarget,
		MaxTarget:               out.MaxTarget,
		DeviceSettingsAvailable: true,
	}
	if out.HostControlsSpeed != nil {
		res.HostControlsSpeed = *out.HostControlsSpeed
	}
	return res, nil
}

func (b *SidecarDriverBridge) Disconnect(ctx context.Context) error {
	return b.invokeJSON(ctx, "driver.disconnect", map[string]any{}, nil)
}

func (b *SidecarDriverBridge) SetTargetSpeed(ctx context.Context, value int, unit string) error {
	return b.invokeJSON(ctx, "driver.setTarget", map[string]any{
		"value": value,
		"unit":  unit,
	}, nil)
}

func (b *SidecarDriverBridge) SendKeepalive(ctx context.Context, currentTarget int, unit string) error {
	return b.invokeJSON(ctx, "driver.keepalive", map[string]any{
		"currentTarget": currentTarget,
		"unit":          unit,
	}, nil)
}

func (b *SidecarDriverBridge) PollTelemetry(ctx context.Context) (*driver.TelemetryFrame, error) {
	var out struct {
		CurrentRPM       int            `json:"currentRpm"`
		PhysicalRPMValid bool           `json:"physicalRpmValid"`
		TargetValue      int            `json:"targetValue"`
		ControlUnit      string         `json:"controlUnit"`
		FirmwareVersion  string         `json:"firmwareVersion"`
		HostControlled   *bool          `json:"hostControlled"`
		RawStatus        map[string]any `json:"rawStatus"`
	}
	if err := b.invokeJSON(ctx, "driver.pollTelemetry", map[string]any{}, &out); err != nil {
		return nil, err
	}
	hostControlled := true
	if out.HostControlled != nil {
		hostControlled = *out.HostControlled
	}
	return &driver.TelemetryFrame{
		CurrentRPM:       out.CurrentRPM,
		PhysicalRPMValid: out.PhysicalRPMValid,
		TargetValue:      out.TargetValue,
		ControlUnit:      out.ControlUnit,
		FirmwareVersion:  out.FirmwareVersion,
		HostControlled:   hostControlled,
		RawStatus:        out.RawStatus,
		ObservedAt:       time.Now(),
	}, nil
}

func (b *SidecarDriverBridge) ApplySettings(ctx context.Context, settings map[string]any) error {
	return b.invokeJSON(ctx, "driver.applySettings", map[string]any{
		"settings": settings,
	}, nil)
}

func (b *SidecarDriverBridge) OnPowerEvent(ctx context.Context, ev driver.PowerEventKind) error {
	return b.invokeJSON(ctx, "driver.onPowerEvent", map[string]any{
		"event": string(ev),
	}, nil)
}

func (b *SidecarDriverBridge) HealthCheck(ctx context.Context) error {
	return b.invokeJSON(ctx, "driver.healthCheck", map[string]any{}, nil)
}
