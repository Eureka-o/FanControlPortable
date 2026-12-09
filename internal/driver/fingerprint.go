package driver

import (
	"strings"
	"sync"
)

// HardwareFingerprintEntry maps a known hardware signature to a driver plugin recommendation.
type HardwareFingerprintEntry struct {
	PluginID      string            `json:"pluginId"`
	Name          string            `json:"name"`
	DeviceFamily  string            `json:"deviceFamily"`
	Transport     string            `json:"transport"`
	Role          string            `json:"role"`
	Version       string            `json:"version,omitempty"`
	DownloadSize  int64             `json:"downloadSize,omitempty"`
	HardwareMatch HardwareMatchSpec `json:"hardwareMatch"`
}

// HardwareRecommendation represents an installed-hardware match that currently has no enabled driver.
type HardwareRecommendation struct {
	PluginID     string `json:"pluginId"`
	Name         string `json:"name"`
	DeviceFamily string `json:"deviceFamily"`
	Transport    string `json:"transport"`
	EndpointID   string `json:"endpointId"`
	VID          uint16 `json:"vid,omitempty"`
	PID          uint16 `json:"pid,omitempty"`
	UsagePage    uint16 `json:"usagePage,omitempty"`
	Usage        uint16 `json:"usage,omitempty"`
	DownloadSize int64  `json:"downloadSize,omitempty"`
	Source       string `json:"source"` // "builtin-index" | "catalog"
}

// HardwareFingerprintIndex maintains the built-in offline index merged with remote catalog updates.
type HardwareFingerprintIndex struct {
	mu      sync.RWMutex
	builtin []HardwareFingerprintEntry
	remote  []HardwareFingerprintEntry
}

func NewHardwareFingerprintIndex(builtin []HardwareFingerprintEntry) *HardwareFingerprintIndex {
	cp := make([]HardwareFingerprintEntry, len(builtin))
	copy(cp, builtin)
	return &HardwareFingerprintIndex{builtin: cp}
}

// BuiltinHardwareFingerprints returns the offline baseline fingerprint list shipped with Core.
func BuiltinHardwareFingerprints() []HardwareFingerprintEntry {
	return []HardwareFingerprintEntry{
		{
			PluginID:     "driver-hkc-f50pro",
			Name:         "HKC F50 Pro",
			DeviceFamily: "hkc-f50pro",
			Transport:    "hid",
			Role:         RolePrimaryCooler,
			DownloadSize: 4096,
			HardwareMatch: HardwareMatchSpec{
				HID: []HIDMatchRule{
					{VID: 0x4348, PID: 0xF500, UsagePage: 0xFF00, Usage: 0x0001},
				},
				ExcludeHID: []HIDMatchRule{
					{VID: 0x4348, PID: 0xF501},
				},
			},
		},
	}
}

func (idx *HardwareFingerprintIndex) UpdateRemote(entries []HardwareFingerprintEntry) {
	cp := make([]HardwareFingerprintEntry, len(entries))
	copy(cp, entries)
	idx.mu.Lock()
	idx.remote = cp
	idx.mu.Unlock()
}

// MatchHID finds the first matching recommendation for a discovered HID endpoint.
// Remote catalog entries take precedence over built-in offline entries.
func (idx *HardwareFingerprintIndex) MatchHID(
	endpointID string,
	vid, pid, usagePage, usage uint16,
	installedPluginIDs map[string]bool,
) (HardwareRecommendation, bool) {
	idx.mu.RLock()
	remote := idx.remote
	builtin := idx.builtin
	idx.mu.RUnlock()

	if rec, ok := matchHIDList(remote, "catalog", endpointID, vid, pid, usagePage, usage, installedPluginIDs); ok {
		return rec, true
	}
	return matchHIDList(builtin, "builtin-index", endpointID, vid, pid, usagePage, usage, installedPluginIDs)
}

// MatchBLE finds the first matching recommendation for a discovered BLE advertisement.
// Remote catalog entries take precedence over built-in offline entries.
func (idx *HardwareFingerprintIndex) MatchBLE(
	endpointID string,
	name string,
	serviceUUIDs []string,
	manufacturerID uint16,
	manufacturerData []byte,
	installedPluginIDs map[string]bool,
) (HardwareRecommendation, bool) {
	idx.mu.RLock()
	remote := idx.remote
	builtin := idx.builtin
	idx.mu.RUnlock()

	if rec, ok := matchBLEList(remote, "catalog", endpointID, name, serviceUUIDs, manufacturerID, manufacturerData, installedPluginIDs); ok {
		return rec, true
	}
	return matchBLEList(builtin, "builtin-index", endpointID, name, serviceUUIDs, manufacturerID, manufacturerData, installedPluginIDs)
}

func matchBLEList(
	entries []HardwareFingerprintEntry,
	source string,
	endpointID string,
	name string,
	serviceUUIDs []string,
	manufacturerID uint16,
	manufacturerData []byte,
	installedPluginIDs map[string]bool,
) (HardwareRecommendation, bool) {
	for _, entry := range entries {
		id := strings.TrimSpace(entry.PluginID)
		if id == "" || installedPluginIDs[id] {
			continue
		}
		if entry.HardwareMatch.MatchesBLE(name, serviceUUIDs, manufacturerID, manufacturerData) {
			return HardwareRecommendation{
				PluginID:     id,
				Name:         entry.Name,
				DeviceFamily: entry.DeviceFamily,
				Transport:    entry.Transport,
				EndpointID:   NormalizeEndpointID(endpointID),
				DownloadSize: entry.DownloadSize,
				Source:       source,
			}, true
		}
	}
	return HardwareRecommendation{}, false
}

func matchHIDList(
	entries []HardwareFingerprintEntry,
	source string,
	endpointID string,
	vid, pid, usagePage, usage uint16,
	installedPluginIDs map[string]bool,
) (HardwareRecommendation, bool) {
	for _, entry := range entries {
		id := strings.TrimSpace(entry.PluginID)
		if id == "" || installedPluginIDs[id] {
			continue
		}
		if entry.HardwareMatch.MatchesHID(vid, pid, usagePage, usage) {
			return HardwareRecommendation{
				PluginID:     id,
				Name:         entry.Name,
				DeviceFamily: entry.DeviceFamily,
				Transport:    entry.Transport,
				EndpointID:   NormalizeEndpointID(endpointID),
				VID:          vid,
				PID:          pid,
				UsagePage:    usagePage,
				Usage:        usage,
				DownloadSize: entry.DownloadSize,
				Source:       source,
			}, true
		}
	}
	return HardwareRecommendation{}, false
}
