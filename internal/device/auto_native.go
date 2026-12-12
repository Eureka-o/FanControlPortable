//go:build !legacydevice

package device

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/deviceprofileexec"
	"github.com/Eureka-o/FanControlPortable/internal/deviceprofiles"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const idleBLEScanCooldown = 15 * time.Minute

func shouldSkipIdleBLEAutoScan(sinceLastScan time.Duration) bool {
	return sinceLastScan >= 0 && sinceLastScan < idleBLEScanCooldown
}

func nativeBLEAutoConnectCandidateKey(profile types.DeviceProfile) string {
	return strings.TrimSpace(profile.ID) + "\x1f" + strings.ToLower(strings.TrimSpace(profile.Connection.Endpoint))
}

func filterNativeAutoConnectCandidatesForBLECooldown(candidates []types.DeviceProfile, failures map[string]time.Time, now time.Time) []types.DeviceProfile {
	if len(failures) == 0 {
		return candidates
	}
	filtered := make([]types.DeviceProfile, 0, len(candidates))
	for _, profile := range candidates {
		if types.NormalizeDeviceTransport(profile.Transport) == types.DeviceTransportBLE {
			if failedAt, ok := failures[nativeBLEAutoConnectCandidateKey(profile)]; ok && shouldSkipIdleBLEAutoScan(now.Sub(failedAt)) {
				continue
			}
		}
		filtered = append(filtered, profile)
	}
	return filtered
}

func shouldProbeBlackSharkUSB(previousProfile types.DeviceProfile) bool {
	return strings.TrimSpace(previousProfile.ID) == "" || isBlackSharkProfileID(previousProfile.ID)
}

func nativeBLEAutoConnectProfileFromScan(profile types.DeviceProfile, matches []types.BLEDeviceInfo, failures map[string]time.Time, now time.Time) (types.DeviceProfile, bool) {
	for _, device := range matches {
		candidate := profile
		candidate.Connection.Endpoint = device.Address
		if candidate.Connection.Endpoint == "" {
			continue
		}
		if failedAt, ok := failures[nativeBLEAutoConnectCandidateKey(candidate)]; ok && shouldSkipIdleBLEAutoScan(now.Sub(failedAt)) {
			continue
		}
		return candidate, true
	}
	return types.DeviceProfile{}, false
}

func (m *Manager) ScanNativeDevices() []map[string]string {
	return m.ScanNativeDevicesProfiles(nil)
}

func (m *Manager) ScanNativeDevicesProfiles(profiles []types.DeviceProfile) []map[string]string {
	devices := m.ScanNativeDevicesProfilesByTransport(profiles, types.DeviceTransportBLE)
	devices = append(devices, m.ScanNativeDevicesProfilesByTransport(profiles, types.DeviceTransportHID)...)
	devices = append(devices, m.ScanNativeDevicesProfilesByTransport(profiles, types.DeviceTransportUSB)...)
	return devices
}

func (m *Manager) ScanNativeDevicesProfilesByTransport(profiles []types.DeviceProfile, transport string) []map[string]string {
	return m.ScanNativeDevicesProfilesByTransportContext(context.Background(), profiles, transport)
}

func (m *Manager) ScanNativeDevicesProfilesByTransportContext(ctx context.Context, profiles []types.DeviceProfile, transport string) []map[string]string {
	candidates := nativeAutoConnectCandidates(profiles)
	switch types.NormalizeDeviceTransport(transport) {
	case types.DeviceTransportHID:
		return scanNativeHIDDevices(candidates)
	case types.DeviceTransportUSB:
		return scanNativeUSBDevices(candidates)
	case types.DeviceTransportBLE:
		devices, err := scanNativeBLEDevices(ctx, candidates)
		if err != nil {
			m.logWarn("BLE native scan failed: %v", err)
			return nil
		}
		return devices
	default:
		return nil
	}
}

// AutoConnectNative enumerates built-in FlyDigi native transports.
// BLE is attempted before HID for automatic native-device arbitration.
// WiFi and serial remain compatibility-mode transports.
func (m *Manager) AutoConnectNative() (bool, map[string]string) {
	return m.AutoConnectNativeProfiles(nil)
}

func (m *Manager) AutoConnectNativeProfiles(profiles []types.DeviceProfile) (bool, map[string]string) {
	return m.AutoConnectNativeProfilesContext(context.Background(), profiles)
}

func (m *Manager) AutoConnectNativeProfilesContext(ctx context.Context, profiles []types.DeviceProfile) (bool, map[string]string) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.autoNativeMu.Lock()
	defer m.autoNativeMu.Unlock()
	if ctx.Err() != nil {
		return false, nil
	}

	now := time.Now()
	m.mutex.Lock()
	wasConnected := m.isConnected
	previousProfile := m.activeProfile
	failures := make(map[string]time.Time, len(m.failedAutoBLEScans))
	for key, failedAt := range m.failedAutoBLEScans {
		if !shouldSkipIdleBLEAutoScan(now.Sub(failedAt)) {
			delete(m.failedAutoBLEScans, key)
			continue
		}
		failures[key] = failedAt
	}
	m.mutex.Unlock()

	if wasConnected {
		m.DisconnectSilently()
	}

	if ctx.Err() != nil {
		return false, nil
	}

	allCandidates := nativeAutoConnectCandidates(profiles, previousProfile)
	candidates := filterNativeAutoConnectCandidatesForBLECooldown(
		allCandidates,
		failures,
		now,
	)

	// An idle Black Shark may never advertise. Try USB and paired addresses
	// before waiting for the discovery window on startup or Black Shark reconnect.
	blackSharkUSBProbed := shouldProbeBlackSharkUSB(previousProfile)
	if blackSharkUSBProbed {
		if success, info := m.connectBlackSharkPreferredNative(ctx); success {
			return true, info
		}
		if ctx.Err() != nil {
			return false, nil
		}
	}

	var hidProbed bool
	var presentHIDProductIDs map[uint16]bool
	var bleDiscoveryDone bool
	var bleAdvertisements []types.BLEDeviceInfo
	for _, profile := range candidates {
		if ctx.Err() != nil {
			return false, nil
		}
		switch profile.Transport {
		case types.DeviceTransportHID:
			if !hidProbed {
				hidProbed = true
				presentHIDProductIDs = map[uint16]bool{}
				for _, candidate := range scanFlyDigiHIDDevices(flyDigiHIDProductIDsForProfile(types.LegacyRPMProfileID)) {
					presentHIDProductIDs[candidate.productID] = true
				}
			}
			hasMatchingHID := false
			for _, pid := range flyDigiHIDProductIDsForProfile(profile.ID) {
				if presentHIDProductIDs[pid] {
					hasMatchingHID = true
					break
				}
			}
			if !hasMatchingHID {
				continue
			}
			if success, info := m.connectNativeProfileContextIfDisconnected(ctx, profile); success {
				return true, info
			}
		case types.DeviceTransportUSB:
			if blackSharkUSBProbed && profile.Transport == types.DeviceTransportUSB && isBlackSharkProfileID(profile.ID) {
				continue
			}
			if success, info := m.connectNativeProfileContextIfDisconnected(ctx, profile); success {
				return true, info
			}
		case types.DeviceTransportBLE:
			key := nativeBLEAutoConnectCandidateKey(profile)
			bleProfile := profile
			if strings.TrimSpace(bleProfile.Connection.Endpoint) == "" {
				if !bleDiscoveryDone {
					bleDiscoveryDone = true
					var err error
					bleAdvertisements, err = m.scanNativeBLEAutoConnectCandidates(ctx, candidates)
					if ctx.Err() != nil {
						return false, nil
					}
					if err != nil {
						m.logWarn("BLE native auto-connect scan failed: %v", err)
					}
				}
				matches := deviceprofileexec.NormalizeAndMatchBLEDevices(bleAdvertisements, types.BLEScanParams{
					OnlyMatched: true,
					Profiles:    []types.DeviceProfile{profile},
				})
				if len(matches) > 0 {
					var found bool
					bleProfile, found = nativeBLEAutoConnectProfileFromScan(profile, matches, failures, now)
					if !found {
						// A cooling address does not invalidate discovery for its entire profile.
						continue
					}
					key = nativeBLEAutoConnectCandidateKey(bleProfile)
				}
			}
			if strings.TrimSpace(bleProfile.Connection.Endpoint) != "" {
				if success, info := m.connectNativeProfileContextIfDisconnected(ctx, bleProfile); success {
					return true, info
				}
			}
			if ctx.Err() != nil {
				return false, nil
			}
			m.mutex.Lock()
			if m.failedAutoBLEScans == nil {
				m.failedAutoBLEScans = make(map[string]time.Time)
			}
			m.failedAutoBLEScans[key] = time.Now()
			m.mutex.Unlock()
		}
	}
	if len(candidates) < len(allCandidates) {
		m.logDebug("failed automatic BLE candidates are cooling down; other native candidates remained eligible")
	}
	return false, nil
}

func (m *Manager) connectBlackSharkPreferredNative(ctx context.Context) (bool, map[string]string) {
	for _, profile := range []types.DeviceProfile{types.BlackSharkBRB02USBProfile(), types.BlackSharkBRB03USBProfile()} {
		if connected, info := m.connectNativeProfileContextIfDisconnected(ctx, profile); connected {
			return true, info
		}
	}
	for _, profile := range []types.DeviceProfile{types.BlackSharkBRB03Profile(), types.BlackSharkBRB02Profile()} {
		if connected, info := m.connectPairedBlackSharkBLE(ctx, profile); connected {
			return true, info
		}
	}
	return false, nil
}

// ConnectKnownBlackSharkNative retries only the previously connected model.
func (m *Manager) ConnectKnownBlackSharkNative(ctx context.Context, preferred types.DeviceProfile) (bool, map[string]string) {
	return m.connectKnownBlackSharkNative(ctx, preferred, m.connectNativeProfileContextIfDisconnected, m.connectPairedBlackSharkBLE)
}

func (m *Manager) connectKnownBlackSharkNative(
	ctx context.Context,
	preferred types.DeviceProfile,
	connect, connectPaired func(context.Context, types.DeviceProfile) (bool, map[string]string),
) (bool, map[string]string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false, nil
	}
	usb, ble, ok := blackSharkNativeProfiles(preferred.ID)
	if !ok {
		return false, nil
	}
	if connected, info := connect(ctx, usb); connected {
		return true, info
	}
	if ctx.Err() != nil {
		return false, nil
	}
	if preferred.ID == ble.ID && types.NormalizeDeviceTransport(preferred.Transport) == types.DeviceTransportBLE {
		ble.Connection.Endpoint = strings.TrimSpace(preferred.Connection.Endpoint)
	}
	if ble.Connection.Endpoint == "" {
		m.mutex.RLock()
		ble.Connection.Endpoint = m.blackSharkBLEEndpoints[ble.ID]
		m.mutex.RUnlock()
	}
	if ble.Connection.Endpoint == "" {
		return connectPaired(ctx, ble)
	}
	return connect(ctx, ble)
}

func (m *Manager) connectNativeProfileContextIfDisconnected(ctx context.Context, profile types.DeviceProfile) (bool, map[string]string) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, nil
		}
	}
	profile, err := deviceprofiles.PrepareRuntimeProfile(profile, "")
	if err != nil || !types.IsNativeDeviceTransport(profile.Transport) || isLegacyBlackSharkHIDProfileID(profile.ID) {
		return false, nil
	}
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return false, nil
	}
	if m.isConnected {
		return true, m.connectedInfoLocked()
	}
	previousProfile := m.activeProfile
	previousEndpoint := m.wifiEndpoint
	var connected bool
	defer func() {
		if !connected {
			m.configureProfileLocked(previousProfile, previousEndpoint)
		}
	}()
	m.configureProfileLocked(profile, previousEndpoint)
	var info map[string]string
	switch profile.Transport {
	case types.DeviceTransportHID:
		connected, info = m.connectLegacyHIDLocked()
	case types.DeviceTransportUSB:
		connected, info = m.connectBlackSharkUSBLocked()
	case types.DeviceTransportBLE:
		connected, info = m.connectBLEWithContextLocked(ctx)
	}
	return connected, info
}

func (m *Manager) ConnectNativeProfile(profile types.DeviceProfile) (bool, map[string]string) {
	return m.ConnectNativeProfileContext(context.Background(), profile)
}

func (m *Manager) ConnectNativeProfileContext(ctx context.Context, profile types.DeviceProfile) (connected bool, info map[string]string) {
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	profile, err = deviceprofiles.PrepareRuntimeProfile(profile, "")
	if err != nil {
		m.logWarn("native device profile rejected: %v", err)
		return false, nil
	}
	if isLegacyBlackSharkHIDProfileID(profile.ID) {
		m.logWarn("legacy Black Shark HID profile is no longer supported")
		return false, nil
	}
	if !types.IsNativeDeviceTransport(profile.Transport) {
		return false, nil
	}
	if profile.Transport == types.DeviceTransportBLE && strings.TrimSpace(profile.Connection.Endpoint) == "" {
		devices, err := m.scanNativeBLEDevices(ctx, []types.DeviceProfile{profile})
		if err != nil || len(devices) == 0 {
			return false, nil
		}
		profile.Connection.Endpoint = strings.TrimSpace(devices[0]["endpoint"])
		if profile.Connection.Endpoint == "" {
			return false, nil
		}
	}

	m.mutex.RLock()
	wasConnected := m.isConnected
	m.mutex.RUnlock()

	if wasConnected {
		m.DisconnectSilently()
	}

	m.mutex.Lock()
	defer m.mutex.Unlock()

	previousProfile := m.activeProfile
	previousEndpoint := m.wifiEndpoint
	if ctx.Err() != nil {
		return false, nil
	}
	defer func() {
		if !connected {
			m.configureProfileLocked(previousProfile, previousEndpoint)
		}
	}()
	m.configureProfileLocked(profile, previousEndpoint)
	switch profile.Transport {
	case types.DeviceTransportHID:
		if success, info := m.connectLegacyHIDLocked(); success {
			return true, info
		}
	case types.DeviceTransportUSB:
		if success, info := m.connectBlackSharkUSBLocked(); success {
			return true, info
		}
	case types.DeviceTransportBLE:
		if success, info := m.connectBLEWithContextLocked(ctx); success {
			return true, info
		}
	}
	return false, nil
}

func nativeAutoConnectCandidates(profiles []types.DeviceProfile, preferred ...types.DeviceProfile) []types.DeviceProfile {
	seen := map[string]bool{}
	preferredBLEProfiles := make([]types.DeviceProfile, 0, len(preferred))
	preferredUSBProfiles := make([]types.DeviceProfile, 0, len(preferred))
	preferredHIDProfiles := make([]types.DeviceProfile, 0, len(preferred))
	usbProfiles := make([]types.DeviceProfile, 0)
	hidProfiles := make([]types.DeviceProfile, 0)
	bleProfiles := make([]types.DeviceProfile, 0)

	add := func(target *[]types.DeviceProfile, profile types.DeviceProfile) {
		if isLegacyBlackSharkHIDProfileID(profile.ID) {
			return
		}
		var err error
		profile, err = deviceprofiles.PrepareRuntimeProfile(profile, "")
		if err != nil {
			return
		}
		if !types.IsNativeDeviceTransport(profile.Transport) {
			return
		}
		key := profile.ID
		if key == "" {
			key = profile.Transport + ":" + profile.DisplayName + ":" + profile.Connection.Endpoint + ":" + profile.Connection.BLEServiceUUID
		}
		if seen[key] {
			return
		}
		seen[key] = true
		*target = append(*target, profile)
	}

	for _, profile := range preferred {
		switch types.NormalizeDeviceTransport(profile.Transport) {
		case types.DeviceTransportBLE:
			add(&preferredBLEProfiles, profile)
		case types.DeviceTransportUSB:
			add(&preferredUSBProfiles, profile)
		default:
			add(&preferredHIDProfiles, profile)
		}
	}
	for _, profile := range profiles {
		if profile.BuiltIn && deviceprofiles.IsBuiltInProfileID(profile.ID) {
			continue
		}
		switch types.NormalizeDeviceTransport(profile.Transport) {
		case types.DeviceTransportHID:
			add(&hidProfiles, profile)
		case types.DeviceTransportUSB:
			add(&usbProfiles, profile)
		default:
			add(&bleProfiles, profile)
		}
	}
	add(&usbProfiles, types.BlackSharkBRB02USBProfile())
	add(&usbProfiles, types.BlackSharkBRB03USBProfile())
	add(&hidProfiles, types.LegacyRPMProfileForTransport(types.DeviceTransportHID))
	add(&bleProfiles, types.FlyDigiBS1Profile())
	add(&bleProfiles, types.BlackSharkBRB02Profile())
	add(&bleProfiles, types.BlackSharkBRB03Profile())

	// Keep the previous profile preferred only inside its transport group.
	result := make([]types.DeviceProfile, 0, len(preferred)+len(profiles)+5)
	result = append(result, preferredBLEProfiles...)
	result = append(result, bleProfiles...)
	result = append(result, preferredUSBProfiles...)
	result = append(result, usbProfiles...)
	result = append(result, preferredHIDProfiles...)
	return append(result, hidProfiles...)
}

func scanNativeHIDDevices(profiles []types.DeviceProfile) []map[string]string {
	devices := make([]map[string]string, 0)
	seenPaths := map[string]bool{}
	var allCandidates []flyDigiHIDCandidate
	scanned := false
	for _, profile := range profiles {
		if isLegacyBlackSharkHIDProfileID(profile.ID) {
			continue
		}
		profile = types.NormalizeDeviceProfile(profile, "")
		if profile.Transport != types.DeviceTransportHID {
			continue
		}
		if !scanned {
			allCandidates = scanFlyDigiHIDDevices(flyDigiHIDProductIDsForProfile(types.LegacyRPMProfileID))
			scanned = true
		}
		wantedPIDs := map[uint16]bool{}
		for _, pid := range flyDigiHIDProductIDsForProfile(profile.ID) {
			wantedPIDs[pid] = true
		}
		for _, candidate := range allCandidates {
			if !wantedPIDs[candidate.productID] {
				continue
			}
			path := strings.TrimSpace(candidate.path)
			if path == "" || seenPaths[path] {
				continue
			}
			seenPaths[path] = true
			devices = append(devices, nativeHIDDeviceInfo(profile, candidate.productID, path))
		}
	}
	return devices
}

func scanNativeUSBDevices(profiles []types.DeviceProfile) []map[string]string {
	devices := make([]map[string]string, 0, 2)
	seen := make(map[uint16]bool)
	profiles = append(append([]types.DeviceProfile(nil), profiles...), types.BlackSharkBRB02USBProfile(), types.BlackSharkBRB03USBProfile())
	for _, profile := range profiles {
		profile = types.NormalizeDeviceProfile(profile, "")
		if profile.Transport != types.DeviceTransportUSB || !isBlackSharkProfileID(profile.ID) {
			continue
		}
		product := blackSharkUSBProductID(profile.ID)
		if seen[product] {
			continue
		}
		seen[product] = true
		if path, err := scanBlackSharkUSBDeviceForProduct(product); err == nil {
			devices = append(devices, nativeUSBDeviceInfo(profile, path))
		}
	}
	return devices
}

func nativeUSBDeviceInfo(profile types.DeviceProfile, path string) map[string]string {
	return map[string]string{
		"manufacturer": types.BlackSharkBRB02Vendor,
		"product":      profile.DisplayName,
		"model":        profile.Model,
		"transport":    types.DeviceTransportUSB,
		"endpoint":     path,
		"serial":       path,
		"productId":    fmt.Sprintf("0x%04X", blackSharkUSBProductID(profile.ID)),
		"profileId":    profile.ID,
	}
}

func scanNativeBLEDevices(ctx context.Context, profiles []types.DeviceProfile) ([]map[string]string, error) {
	return scanNativeBLEDevicesWithScanner(ctx, profiles, deviceprofileexec.DefaultBLEScanner{})
}

func (m *Manager) scanNativeBLEDevices(ctx context.Context, profiles []types.DeviceProfile) ([]map[string]string, error) {
	return scanNativeBLEDevicesWithScanner(ctx, profiles, m.nativeBLEScanner())
}

func (m *Manager) nativeBLEScanner() deviceprofileexec.BLEScanner {
	scanner := m.bleScanner
	if scanner == nil {
		scanner = deviceprofileexec.DefaultBLEScanner{}
	}
	return scanner
}

func (m *Manager) scanNativeBLEAutoConnectCandidates(ctx context.Context, candidates []types.DeviceProfile) ([]types.BLEDeviceInfo, error) {
	profiles := make([]types.DeviceProfile, 0, len(candidates))
	for _, profile := range candidates {
		if profile.Transport == types.DeviceTransportBLE && strings.TrimSpace(profile.Connection.Endpoint) == "" {
			profiles = append(profiles, profile)
		}
	}
	// The first advertisement may belong to a lower-priority profile or a cooling endpoint.
	return deviceprofileexec.ScanBLEDevicesWithScanner(ctx, m.nativeBLEScanner(), types.BLEScanParams{Profiles: profiles})
}

func scanNativeBLEDevicesWithScanner(ctx context.Context, profiles []types.DeviceProfile, scanner deviceprofileexec.BLEScanner) ([]map[string]string, error) {
	bleProfiles := make([]types.DeviceProfile, 0)
	for _, profile := range profiles {
		profile = types.NormalizeDeviceProfile(profile, "")
		if profile.Transport == types.DeviceTransportBLE {
			bleProfiles = append(bleProfiles, profile)
		}
	}
	if len(bleProfiles) == 0 {
		return nil, nil
	}
	bleDevices, err := deviceprofileexec.ScanBLEDevicesWithScanner(ctx, scanner, types.BLEScanParams{
		OnlyMatched: true,
		Profiles:    bleProfiles,
	})
	if err != nil {
		return nil, err
	}
	devices := make([]map[string]string, 0, len(bleDevices))
	for _, device := range bleDevices {
		if !device.Matched {
			continue
		}
		devices = append(devices, nativeBLEDeviceInfo(device, bleProfiles))
	}
	return devices, nil
}

func nativeHIDDeviceInfo(profile types.DeviceProfile, productID uint16, path string) map[string]string {
	model := flyDigiHIDModelName(productID)
	profileID := profile.ID
	if profileID == types.LegacyRPMProfileID {
		if id := types.FlyDigiProfileIDForHIDProductID(productID); id != "" {
			profileID = id
		}
	}
	product := nativeProfileDisplayName(profile, model)
	if profile.ID == types.LegacyRPMProfileID && model != "" {
		product = "FlyDigi " + model
	}
	manufacturer := strings.TrimSpace(profile.Vendor)
	if manufacturer == "" {
		manufacturer = "FlyDigi"
	}
	return map[string]string{
		"manufacturer": manufacturer,
		"product":      product,
		"model":        model,
		"transport":    types.DeviceTransportHID,
		"endpoint":     path,
		"serial":       path,
		"productId":    formatHIDProductID(productID),
		"profileId":    profileID,
	}
}

func nativeBLEDeviceInfo(device types.BLEDeviceInfo, profiles []types.DeviceProfile) map[string]string {
	profile, _ := nativeProfileByID(profiles, device.MatchedProfileID)
	displayName := nativeProfileDisplayName(profile, device.Name)
	manufacturer := strings.TrimSpace(profile.Vendor)
	if manufacturer == "" {
		manufacturer = "BLE"
	}
	model := strings.TrimSpace(profile.Model)
	if model == "" {
		model = strings.TrimSpace(device.Name)
	}
	info := map[string]string{
		"manufacturer": manufacturer,
		"product":      displayName,
		"model":        model,
		"transport":    types.DeviceTransportBLE,
		"endpoint":     strings.TrimSpace(device.Address),
		"serial":       strings.TrimSpace(device.Address),
		"profileId":    strings.TrimSpace(device.MatchedProfileID),
	}
	if strings.TrimSpace(device.Name) != "" {
		info["name"] = strings.TrimSpace(device.Name)
	}
	if device.MatchedProfileDisplayName != "" {
		info["profileName"] = device.MatchedProfileDisplayName
	}
	return info
}

func nativeProfileByID(profiles []types.DeviceProfile, id string) (types.DeviceProfile, bool) {
	id = strings.TrimSpace(id)
	for _, profile := range profiles {
		if strings.TrimSpace(profile.ID) == id && id != "" {
			return types.NormalizeDeviceProfile(profile, ""), true
		}
	}
	return types.DeviceProfile{}, false
}

func nativeProfileDisplayName(profile types.DeviceProfile, fallback string) string {
	if displayName := strings.TrimSpace(profile.DisplayName); displayName != "" {
		return displayName
	}
	if model := strings.TrimSpace(profile.Model); model != "" {
		return model
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return fallback
	}
	return strings.TrimSpace(profile.ID)
}

func formatHIDProductID(productID uint16) string {
	return fmt.Sprintf("0x%04X", productID)
}

// IdleBLEScanCooldown is retained for callers that display the legacy setting.
func IdleBLEScanCooldown() time.Duration { return idleBLEScanCooldown }

// SeedLastAutoBLEScanAt accepts the legacy global timestamp but it no longer
// participates in per-profile BLE failure backoff.
func (m *Manager) SeedLastAutoBLEScanAt(at time.Time) {
	if m == nil || at.IsZero() {
		return
	}
	m.mutex.Lock()
	if at.After(m.lastAutoBLEScanAt) {
		m.lastAutoBLEScanAt = at
	}
	m.mutex.Unlock()
}

func (m *Manager) LastAutoBLEScanAt() time.Time {
	if m == nil {
		return time.Time{}
	}
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return m.lastAutoBLEScanAt
}
