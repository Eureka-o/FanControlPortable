package driver

import (
	"context"
	"strings"
	"time"
)

const (
	RolePrimaryCooler       = "primary-cooler"
	RoleAuxiliaryController = "auxiliary-controller"
)

const (
	ControlUnitRPM         = "rpm"
	ControlUnitPercent1000 = "percent_1000"
	ControlUnitPercent     = "percent"
	ControlUnitGearOnly    = "gear_only"
)

const (
	TelemetryUnitRPM     = "rpm"
	TelemetryUnitPercent = "percent"
	TelemetryUnitNone    = "none"
)

const (
	TransportPriorityUSB     = 100
	TransportPriorityHID     = 80
	TransportPrioritySidecar = 70
	TransportPriorityBLE     = 50
	TransportPrioritySerial  = 40
	TransportPriorityWiFi    = 30
)

type PowerEventKind string

const (
	PowerEventSuspend  PowerEventKind = "suspend"
	PowerEventShutdown PowerEventKind = "shutdown"
	PowerEventLogoff   PowerEventKind = "logoff"
	PowerEventResume   PowerEventKind = "resume"
	PowerEventAppExit  PowerEventKind = "app_exit"
)

type EndpointSource int

const (
	EndpointSourceCompatProfile  EndpointSource = 1
	EndpointSourceBuiltinDriver  EndpointSource = 2
	EndpointSourceExternalPlugin EndpointSource = 3
	EndpointSourceUserPinned     EndpointSource = 4
)

// HIDMatchRule defines exact hardware matching criteria for HID endpoints.
type HIDMatchRule struct {
	VID       uint16 `json:"vid"`
	PID       uint16 `json:"pid"`
	UsagePage uint16 `json:"usagePage,omitempty"`
	Usage     uint16 `json:"usage,omitempty"`
}

// BLEMatchRule defines hardware matching criteria for BLE endpoints.
type BLEMatchRule struct {
	NamePrefixes           []string `json:"namePrefixes,omitempty"`
	ServiceUUIDs           []string `json:"serviceUuids,omitempty"`
	ManufacturerID         uint16   `json:"manufacturerId,omitempty"`
	ManufacturerDataPrefix []byte   `json:"manufacturerDataPrefix,omitempty"`
}

// USBMatchRule defines hardware matching criteria for native USB / WinUSB endpoints.
type USBMatchRule struct {
	VID             uint16 `json:"vid"`
	PID             uint16 `json:"pid"`
	InterfaceClass  uint8  `json:"interfaceClass,omitempty"`
	ProductContains string `json:"productContains,omitempty"`
}

// SerialMatchRule defines hardware matching criteria for dedicated USB-to-serial bridges.
// Generic bridges (e.g. generic CH340/CP2102 without unique product IDs) must not auto-probe.
type SerialMatchRule struct {
	VID             uint16 `json:"vid"`
	PID             uint16 `json:"pid"`
	ProductContains string `json:"productContains,omitempty"`
}

// MDNSMatchRule defines hardware matching criteria for LAN mDNS / DNS-SD discovery.
type MDNSMatchRule struct {
	ServiceType string            `json:"serviceType"`
	TXTContains map[string]string `json:"txtContains,omitempty"`
}

// HardwareMatchSpec describes how the host matches discovered hardware to a driver plugin.
type HardwareMatchSpec struct {
	HID        []HIDMatchRule    `json:"hid,omitempty"`
	ExcludeHID []HIDMatchRule    `json:"excludeHid,omitempty"`
	BLE        []BLEMatchRule    `json:"ble,omitempty"`
	USB        []USBMatchRule    `json:"usb,omitempty"`
	Serial     []SerialMatchRule `json:"serial,omitempty"`
	MDNS       []MDNSMatchRule   `json:"mdns,omitempty"`
}

// DriverMetadata declares static driver capabilities and arbitration metadata.
type DriverMetadata struct {
	ID                  string
	DisplayName         string
	DeviceFamily        string
	Transport           string // usb | hid | ble | serial | wifi | sidecar
	TransportPriority   int
	Role                string // primary-cooler | auxiliary-controller
	ControlUnit         string // rpm | percent_1000 | percent | gear_only
	TelemetryUnit       string // rpm | percent | none
	HostControlsSpeed   bool
	SupportsZeroTarget  bool
	MinActiveTarget     int
	MaxTarget           int
	KeepaliveInterval   time.Duration
	TelemetryPoll       time.Duration
	StallDetectDuration time.Duration
	HardwareMatch       HardwareMatchSpec
}

// DiscoveredEndpoint identifies one concrete physical endpoint discovered by the host.
// ID must be a stable physical identity (e.g. normalized HID instance path, BLE MAC, COM port, IP),
// never just a profile ID.
type DiscoveredEndpoint struct {
	ID                string
	DriverID          string
	ProfileID         string
	DeviceFamily      string
	Transport         string
	TransportPriority int
	DisplayName       string
	Address           string
	VID               uint16
	PID               uint16
	UsagePage         uint16
	Usage             uint16
	Version           uint16
	Source            EndpointSource
	Metadata          map[string]string
}

// ConnectResult reports negotiated runtime properties from a driver connection.
type ConnectResult struct {
	DisplayName             string
	FirmwareVersion         string
	ControlUnit             string
	TelemetryUnit           string
	HostControlsSpeed       bool
	SupportsZeroTarget      bool
	MinActiveTarget         int
	MaxTarget               int
	DeviceSettingsAvailable bool
	InitialTelemetry        *TelemetryFrame
	RawMeta                 map[string]any
}

// TelemetryFrame separates physical speed feedback from control targets.
type TelemetryFrame struct {
	CurrentRPM       int
	PhysicalRPMValid bool
	TargetValue      int
	ControlUnit      string
	FirmwareVersion  string
	HostControlled   bool
	RawStatus        map[string]any
	ObservedAt       time.Time
}

// DeviceDriver is the unified control-semantics contract for built-in native and external Sidecar drivers.
type DeviceDriver interface {
	Meta() DriverMetadata
	Connect(ctx context.Context, target DiscoveredEndpoint, settings map[string]any) (ConnectResult, error)
	Disconnect(ctx context.Context) error
	SetTargetSpeed(ctx context.Context, value int, unit string) error
	SendKeepalive(ctx context.Context, currentTarget int, unit string) error
	PollTelemetry(ctx context.Context) (*TelemetryFrame, error)
	ApplySettings(ctx context.Context, settings map[string]any) error
	OnPowerEvent(ctx context.Context, ev PowerEventKind) error
	HealthCheck(ctx context.Context) error
}

// SettingOption describes one selectable choice for a declarative "select" driver setting.
type SettingOption struct {
	Label     string            `json:"label"`
	LabelI18n map[string]string `json:"labelI18n,omitempty"`
	Value     string            `json:"value"`
}

// SettingField declares a driver-specific configuration item rendered in Device Feature Settings.
type SettingField struct {
	Key             string            `json:"key"`
	Title           string            `json:"title"`
	TitleI18n       map[string]string `json:"titleI18n,omitempty"`
	Description     string            `json:"description,omitempty"`
	DescriptionI18n map[string]string `json:"descriptionI18n,omitempty"`
	Type            string            `json:"type"` // boolean | string | number | select | slider
	Default         any               `json:"default,omitempty"`
	Options         []SettingOption   `json:"options,omitempty"`
	Min             *float64          `json:"min,omitempty"`
	Max             *float64          `json:"max,omitempty"`
	Step            *float64          `json:"step,omitempty"`
}

// DefaultTransportPriority returns the standard priority for a transport name.
func DefaultTransportPriority(transport string) int {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "usb":
		return TransportPriorityUSB
	case "hid":
		return TransportPriorityHID
	case "sidecar":
		return TransportPrioritySidecar
	case "ble":
		return TransportPriorityBLE
	case "serial":
		return TransportPrioritySerial
	case "wifi":
		return TransportPriorityWiFi
	default:
		return 0
	}
}

// IsFastTransport reports whether enumeration/connection is local and sub-second (USB/HID/Serial/Sidecar).
func IsFastTransport(transport string) bool {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "usb", "hid", "serial", "sidecar":
		return true
	default:
		return false
	}
}

// NormalizeEndpointID canonicalizes physical endpoint IDs so duplicate checks and cooldowns match consistently.
func NormalizeEndpointID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// MatchesHID reports whether a discovered HID endpoint satisfies the match spec and is not excluded.
func (s HardwareMatchSpec) MatchesHID(vid, pid, usagePage, usage uint16) bool {
	for _, ex := range s.ExcludeHID {
		if hidRuleMatches(ex, vid, pid, usagePage, usage) {
			return false
		}
	}
	for _, inc := range s.HID {
		if hidRuleMatches(inc, vid, pid, usagePage, usage) {
			return true
		}
	}
	return false
}

func hidRuleMatches(rule HIDMatchRule, vid, pid, usagePage, usage uint16) bool {
	if rule.VID != 0 && rule.VID != vid {
		return false
	}
	if rule.PID != 0 && rule.PID != pid {
		return false
	}
	if rule.UsagePage != 0 && rule.UsagePage != usagePage {
		return false
	}
	if rule.Usage != 0 && rule.Usage != usage {
		return false
	}
	return rule.VID != 0 || rule.PID != 0 || rule.UsagePage != 0 || rule.Usage != 0
}

// MatchesBLE reports whether a discovered BLE advertisement satisfies any BLE match rule.
func (s HardwareMatchSpec) MatchesBLE(name string, serviceUUIDs []string, manufacturerID uint16, manufacturerData []byte) bool {
	for _, rule := range s.BLE {
		if bleRuleMatches(rule, name, serviceUUIDs, manufacturerID, manufacturerData) {
			return true
		}
	}
	return false
}

func bleRuleMatches(rule BLEMatchRule, name string, serviceUUIDs []string, manufacturerID uint16, manufacturerData []byte) bool {
	hasConstraint := len(rule.NamePrefixes) > 0 || len(rule.ServiceUUIDs) > 0 || rule.ManufacturerID != 0 || len(rule.ManufacturerDataPrefix) > 0
	if !hasConstraint {
		return false
	}
	if len(rule.NamePrefixes) > 0 {
		matchedName := false
		lowerName := strings.ToLower(strings.TrimSpace(name))
		for _, prefix := range rule.NamePrefixes {
			p := strings.ToLower(strings.TrimSpace(prefix))
			if p != "" && strings.HasPrefix(lowerName, p) {
				matchedName = true
				break
			}
		}
		if !matchedName {
			return false
		}
	}
	if len(rule.ServiceUUIDs) > 0 {
		present := make(map[string]bool, len(serviceUUIDs))
		for _, u := range serviceUUIDs {
			present[strings.ToLower(strings.TrimSpace(u))] = true
		}
		matchedUUID := false
		for _, want := range rule.ServiceUUIDs {
			if present[strings.ToLower(strings.TrimSpace(want))] {
				matchedUUID = true
				break
			}
		}
		if !matchedUUID {
			return false
		}
	}
	if rule.ManufacturerID != 0 && rule.ManufacturerID != manufacturerID {
		return false
	}
	if len(rule.ManufacturerDataPrefix) > 0 {
		if len(manufacturerData) < len(rule.ManufacturerDataPrefix) {
			return false
		}
		for i, b := range rule.ManufacturerDataPrefix {
			if manufacturerData[i] != b {
				return false
			}
		}
	}
	return true
}
