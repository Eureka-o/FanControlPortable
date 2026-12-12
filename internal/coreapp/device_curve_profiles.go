package coreapp

import (
	"reflect"
	"slices"
	"strings"

	"github.com/Eureka-o/FanControlPortable/internal/curveprofiles"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const deviceCurveScopeSeparator = "::"

// blackSharkHostSpeedCurveSuffix 把黑鲨「主机侧调速」曲线集与「设备侧跟随」的四档曲线集
// 分开存：前者一条主机曲线（通用 RPM 默认 17 点），后者每档 4 点写进设备自插值；
// 混存会出现"切到另一实现后曲线页还是旧形态"。后缀加在作用域键末尾 ⇒
// `isBlackSharkCurveScopeKey` 对它恒为 false，四档播种/迁移/判定不会误伤这一桶。
const blackSharkHostSpeedCurveSuffix = "#hostspeed"

// blackSharkHostSpeedCurveKey 把基础作用域键换成"当前变频实现方"对应的键。
//
// 只在黑鲨档案 + 主机侧调速时加后缀；其它设备、其它模式一律原样返回（一个字符都不改）。
func blackSharkHostSpeedCurveKey(base string, cfg types.AppConfig) string {
	base = strings.TrimSpace(base)
	if base == "" || !cfg.BlackSharkHostVariableSpeed {
		return base
	}
	if !isBlackSharkCurveScopeKey(base) {
		return base
	}
	return base + blackSharkHostSpeedCurveSuffix
}

func cloneManualGearRPMMap(input map[string]map[string]int) map[string]map[string]int {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]map[string]int, len(input))
	for gear, levels := range input {
		gear = strings.TrimSpace(gear)
		if gear == "" || len(levels) == 0 {
			continue
		}
		inner := make(map[string]int, len(levels))
		for level, rpm := range levels {
			if trimmed := strings.TrimSpace(level); trimmed != "" {
				inner[trimmed] = rpm
			}
		}
		if len(inner) > 0 {
			out[gear] = inner
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func manualGearValueRangeForUnit(unit string) (int, int) {
	if types.IsRPMSpeedUnit(unit) {
		return types.LegacyRPMManualGearMin, types.LegacyRPMManualGearMax
	}
	return types.ManualGearMinRPM, types.ManualGearMaxRPM
}

func manualGearRPMMapCompatibleWithUnit(input map[string]map[string]int, unit string) bool {
	if len(input) == 0 {
		return false
	}
	minValue, maxValue := manualGearValueRangeForUnit(unit)
	for _, gear := range types.ManualGearOrder {
		levels := input[gear]
		if levels == nil {
			return false
		}
		for _, level := range types.ManualLevelOrder {
			value, ok := levels[level]
			if !ok || value < minValue || value > maxValue {
				return false
			}
		}
	}
	return true
}

func normalizedManualGearRPMMapForUnit(input map[string]map[string]int, unit string) map[string]map[string]int {
	tmp := types.AppConfig{ManualGearRPM: cloneManualGearRPMMap(input)}
	types.NormalizeManualGearRPMForUnit(&tmp, unit)
	return cloneManualGearRPMMap(tmp.ManualGearRPM)
}

func manualGearRPMMapLooksDefaultForUnit(input map[string]map[string]int, unit string) bool {
	normalized := normalizedManualGearRPMMapForUnit(input, unit)
	defaults := normalizedManualGearRPMMapForUnit(types.CloneDefaultManualGearRPMForUnit(unit), unit)
	return reflect.DeepEqual(normalized, defaults)
}

func cloneDeviceFanCurveState(state types.DeviceFanCurveProfilesState) types.DeviceFanCurveProfilesState {
	return types.DeviceFanCurveProfilesState{
		Profiles:      curveprofiles.CloneProfiles(state.Profiles),
		ActiveID:      strings.TrimSpace(state.ActiveID),
		FanCurve:      curveprofiles.CloneCurve(state.FanCurve),
		ManualGearRPM: cloneManualGearRPMMap(state.ManualGearRPM),
	}
}

func cloneDeviceFanCurveStateMap(input map[string]types.DeviceFanCurveProfilesState) map[string]types.DeviceFanCurveProfilesState {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]types.DeviceFanCurveProfilesState, len(input))
	for key, state := range input {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			out[trimmed] = cloneDeviceFanCurveState(state)
		}
	}
	return out
}

func mergeDeviceFanCurveStateMaps(base, overlay map[string]types.DeviceFanCurveProfilesState) map[string]types.DeviceFanCurveProfilesState {
	out := cloneDeviceFanCurveStateMap(base)
	if len(overlay) == 0 {
		return out
	}
	if out == nil {
		out = map[string]types.DeviceFanCurveProfilesState{}
	}
	for key, state := range overlay {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			out[trimmed] = cloneDeviceFanCurveState(state)
		}
	}
	return out
}

func deviceCurveScopeKey(cfg types.AppConfig) string {
	types.NormalizeDeviceProfileConfig(&cfg)
	profile := types.ActiveDeviceProfile(&cfg)
	transport := types.NormalizeDeviceTransport(profile.Transport)
	profileID := strings.TrimSpace(profile.ID)
	if profileID == "" {
		profileID = types.ActiveDeviceProfileIDForTransport(&cfg, transport)
	}
	if profileID == "" {
		profileID = transport
	}
	if profileID == "" {
		return ""
	}
	// 黑鲨主机侧调速用另一桶曲线（见 blackSharkHostSpeedCurveSuffix）。
	return blackSharkHostSpeedCurveKey(transport+deviceCurveScopeSeparator+profileID, cfg)
}

func deviceCurveScopeKeyForTransportProfileID(transport, profileID string) string {
	transport = types.NormalizeDeviceTransport(transport)
	profileID = strings.TrimSpace(profileID)
	if transport == "" || profileID == "" {
		return ""
	}
	return transport + deviceCurveScopeSeparator + profileID
}

func defaultDeviceFanCurveStateForUnit(unit string) types.DeviceFanCurveProfilesState {
	curve := types.GetDefaultFanCurve()
	if types.IsRPMSpeedUnit(unit) {
		curve = types.GetDefaultRPMFanCurve()
	}
	name := "default"
	defaults := types.GetDefaultConfig(false)
	if len(defaults.FanCurveProfiles) > 0 && strings.TrimSpace(defaults.FanCurveProfiles[0].Name) != "" {
		name = defaults.FanCurveProfiles[0].Name
	}
	return types.DeviceFanCurveProfilesState{
		Profiles: []types.FanCurveProfile{{
			ID:    "default",
			Name:  name,
			Curve: curveprofiles.CloneCurve(curve),
		}},
		ActiveID:      "default",
		FanCurve:      curveprofiles.CloneCurve(curve),
		ManualGearRPM: types.CloneDefaultManualGearRPMForUnit(unit),
	}
}

func captureDeviceFanCurveState(cfg types.AppConfig) types.DeviceFanCurveProfilesState {
	profiles := curveprofiles.CloneProfiles(cfg.FanCurveProfiles)
	activeID := strings.TrimSpace(cfg.ActiveFanCurveProfileID)
	curve := curveprofiles.CloneCurve(cfg.FanCurve)
	if idx := curveprofiles.FindIndex(profiles, activeID); idx >= 0 && len(curve) > 0 {
		profiles[idx].Curve = curveprofiles.CloneCurve(curve)
	}
	return types.DeviceFanCurveProfilesState{
		Profiles:      profiles,
		ActiveID:      activeID,
		FanCurve:      curve,
		ManualGearRPM: cloneManualGearRPMMap(cfg.ManualGearRPM),
	}
}

func normalizeDeviceFanCurveStateForUnit(cfg types.AppConfig, state types.DeviceFanCurveProfilesState, unit string) types.DeviceFanCurveProfilesState {
	tmp := cfg
	tmp.FanCurveProfiles = curveprofiles.CloneProfiles(state.Profiles)
	tmp.ActiveFanCurveProfileID = strings.TrimSpace(state.ActiveID)
	tmp.FanCurve = curveprofiles.CloneCurve(state.FanCurve)
	if state.ManualGearRPM != nil {
		tmp.ManualGearRPM = cloneManualGearRPMMap(state.ManualGearRPM)
	} else if !manualGearRPMMapCompatibleWithUnit(tmp.ManualGearRPM, unit) {
		tmp.ManualGearRPM = types.CloneDefaultManualGearRPMForUnit(unit)
	}
	if len(tmp.FanCurve) == 0 && len(tmp.FanCurveProfiles) > 0 {
		activeIdx := curveprofiles.FindIndex(tmp.FanCurveProfiles, tmp.ActiveFanCurveProfileID)
		if activeIdx < 0 {
			activeIdx = 0
			tmp.ActiveFanCurveProfileID = tmp.FanCurveProfiles[0].ID
		}
		tmp.FanCurve = curveprofiles.CloneCurve(tmp.FanCurveProfiles[activeIdx].Curve)
	}
	curveprofiles.NormalizeConfigForUnit(&tmp, unit)
	types.NormalizeManualGearRPMForUnit(&tmp, unit)
	return captureDeviceFanCurveState(tmp)
}

func normalizeDeviceFanCurveStateForConfig(cfg types.AppConfig, state types.DeviceFanCurveProfilesState) types.DeviceFanCurveProfilesState {
	return normalizeDeviceFanCurveStateForUnit(cfg, state, types.DeviceProfileSpeedUnit(&cfg))
}

func deviceFanCurveStateLooksDefaultForUnit(cfg types.AppConfig, state types.DeviceFanCurveProfilesState, unit string) bool {
	normalized := normalizeDeviceFanCurveStateForUnit(cfg, state, unit)
	defaultState := normalizeDeviceFanCurveStateForUnit(cfg, defaultDeviceFanCurveStateForUnit(unit), unit)
	manualGearDefault := state.ManualGearRPM == nil || manualGearRPMMapLooksDefaultForUnit(state.ManualGearRPM, unit)
	return len(normalized.Profiles) == 1 &&
		normalized.ActiveID == defaultState.ActiveID &&
		reflect.DeepEqual(normalized.FanCurve, defaultState.FanCurve) &&
		manualGearDefault
}

func deviceFanCurveStateCandidateKeysForProfile(profile types.DeviceProfile) []string {
	profile = types.NormalizeDeviceProfile(profile, "")
	transport := types.NormalizeDeviceTransport(profile.Transport)
	added := map[string]bool{}
	keys := make([]string, 0, 4)
	add := func(key string) {
		key = strings.TrimSpace(key)
		if key == "" || added[key] {
			return
		}
		added[key] = true
		keys = append(keys, key)
	}

	add(deviceCurveScopeKeyForProfile(profile))
	if id := types.FlyDigiProfileIDForModel(profile.Model); id != "" {
		add(deviceCurveScopeKeyForTransportProfileID(transport, id))
	}
	if types.IsNativeDeviceTransport(transport) {
		add(deviceCurveScopeKeyForTransportProfileID(transport, types.LegacyRPMProfileID))
	}
	return keys
}

func selectDeviceFanCurveStateForProfile(cfg types.AppConfig, profile types.DeviceProfile, unit string) (types.DeviceFanCurveProfilesState, bool) {
	if cfg.FanCurveProfilesByDevice == nil {
		return types.DeviceFanCurveProfilesState{}, false
	}

	var exact types.DeviceFanCurveProfilesState
	hasExact := false
	for i, key := range deviceFanCurveStateCandidateKeysForProfile(profile) {
		state, ok := cfg.FanCurveProfilesByDevice[key]
		if !ok || len(state.Profiles) == 0 {
			continue
		}
		if i == 0 {
			exact = state
			hasExact = true
			if !deviceFanCurveStateLooksDefaultForUnit(cfg, state, unit) {
				return state, true
			}
			continue
		}
		if !deviceFanCurveStateLooksDefaultForUnit(cfg, state, unit) {
			return state, true
		}
	}
	if hasExact {
		return exact, true
	}

	transport := types.NormalizeDeviceTransport(profile.Transport)
	if types.IsNativeDeviceTransport(transport) {
		return types.DeviceFanCurveProfilesState{}, false
	}
	for key, state := range cfg.FanCurveProfilesByDevice {
		if len(state.Profiles) == 0 || !strings.HasPrefix(strings.TrimSpace(key), transport+deviceCurveScopeSeparator) {
			continue
		}
		if !deviceFanCurveStateLooksDefaultForUnit(cfg, state, unit) {
			return state, true
		}
	}
	return types.DeviceFanCurveProfilesState{}, false
}

func hasOtherDeviceFanCurveState(cfg types.AppConfig, profile types.DeviceProfile, currentKey string) bool {
	candidates := deviceFanCurveStateCandidateKeysForProfile(profile)
	for key, state := range cfg.FanCurveProfilesByDevice {
		key = strings.TrimSpace(key)
		if len(state.Profiles) > 0 && key != currentKey && !slices.Contains(candidates, key) {
			return true
		}
	}
	return false
}

func storeDeviceFanCurveStateForKeyAndUnit(cfg *types.AppConfig, key string, source types.AppConfig, unit string) bool {
	if cfg == nil || strings.TrimSpace(key) == "" {
		return false
	}
	if cfg.FanCurveProfilesByDevice == nil {
		cfg.FanCurveProfilesByDevice = map[string]types.DeviceFanCurveProfilesState{}
	}
	normalized := normalizeDeviceFanCurveStateForUnit(source, captureDeviceFanCurveState(source), unit)
	key = strings.TrimSpace(key)
	if reflect.DeepEqual(cfg.FanCurveProfilesByDevice[key], normalized) {
		return false
	}
	cfg.FanCurveProfilesByDevice[key] = normalized
	return true
}

func storeDeviceFanCurveStateForKey(cfg *types.AppConfig, key string, source types.AppConfig) bool {
	return storeDeviceFanCurveStateForKeyAndUnit(cfg, key, source, types.DeviceProfileSpeedUnit(&source))
}

func storeActiveDeviceFanCurveState(cfg *types.AppConfig) bool {
	if cfg == nil {
		return false
	}
	return storeDeviceFanCurveStateForKey(cfg, deviceCurveScopeKey(*cfg), *cfg)
}

func applyDeviceFanCurveStateForUnit(cfg *types.AppConfig, state types.DeviceFanCurveProfilesState, unit string) bool {
	if cfg == nil {
		return false
	}
	state = normalizeDeviceFanCurveStateForUnit(*cfg, state, unit)
	changed := false
	if !reflect.DeepEqual(cfg.FanCurveProfiles, state.Profiles) {
		cfg.FanCurveProfiles = curveprofiles.CloneProfiles(state.Profiles)
		changed = true
	}
	if cfg.ActiveFanCurveProfileID != state.ActiveID {
		cfg.ActiveFanCurveProfileID = state.ActiveID
		changed = true
	}
	if !reflect.DeepEqual(cfg.FanCurve, state.FanCurve) {
		cfg.FanCurve = curveprofiles.CloneCurve(state.FanCurve)
		changed = true
	}
	if state.ManualGearRPM != nil && !reflect.DeepEqual(cfg.ManualGearRPM, state.ManualGearRPM) {
		cfg.ManualGearRPM = cloneManualGearRPMMap(state.ManualGearRPM)
		changed = true
	}
	return changed
}

func applyDeviceFanCurveState(cfg *types.AppConfig, state types.DeviceFanCurveProfilesState) bool {
	return applyDeviceFanCurveStateForUnit(cfg, state, types.DeviceProfileSpeedUnit(cfg))
}

func loadDeviceFanCurveStateForProfile(cfg *types.AppConfig, profile types.DeviceProfile, unit string, useCurrentIfMissing bool) bool {
	if cfg == nil {
		return false
	}
	baseKey := deviceCurveScopeKeyForProfile(profile)
	if baseKey == "" {
		return false
	}
	if cfg.FanCurveProfilesByDevice == nil {
		cfg.FanCurveProfilesByDevice = map[string]types.DeviceFanCurveProfilesState{}
	}

	key := blackSharkHostSpeedCurveKey(baseKey, *cfg)
	// Once another device owns scoped state, the root fields may be its active
	// settings. Only installations with no unrelated state can use them for migration.
	allowLegacyFallback := !types.IsNativeDeviceTransport(profile.Transport) || !hasOtherDeviceFanCurveState(*cfg, profile, key)
	// 黑鲨主机侧调速：这一桶是**单方案**的主机曲线（默认 17 点），没有四档可迁移，
	// 也不能走下面的「继承当前曲线」——那会把设备侧那 4 点方案搬进主机曲线集。
	// 桶里已有就地用它（用户的编辑在），没有就播种通用 RPM 默认曲线。
	if key != baseKey {
		return loadDeviceFanCurveStateForKeyWithFallback(cfg, key, unit, false, allowLegacyFallback)
	}

	// 黑鲨「四档 = 四个曲线方案」的一次性迁移必须在这里跑：
	// 下面的 selectDeviceFanCurveStateForProfile 选到已有 state 时会提前 return，
	// 到不了 loadDeviceFanCurveStateForKey，迁移若只挂在那边就永远不会执行。
	upgraded := upgradeBlackSharkGearProfiles(cfg, key, unit)

	if state, ok := selectDeviceFanCurveStateForProfile(*cfg, profile, unit); ok {
		if !allowLegacyFallback && state.ManualGearRPM == nil {
			state.ManualGearRPM = types.CloneDefaultManualGearRPMForUnit(unit)
		}
		changed := applyDeviceFanCurveStateForUnit(cfg, state, unit)
		changed = storeDeviceFanCurveStateForKeyAndUnit(cfg, key, *cfg, unit) || changed
		// 迁移也改了配置 ⇒ 必须并进返回值，否则调用方不落盘（重启后又变回去）。
		return changed || upgraded
	}
	return loadDeviceFanCurveStateForKeyWithFallback(cfg, key, unit, useCurrentIfMissing, allowLegacyFallback) || upgraded
}

func loadDeviceFanCurveStateForKey(cfg *types.AppConfig, key string, unit string, useCurrentIfMissing bool) bool {
	return loadDeviceFanCurveStateForKeyWithFallback(cfg, key, unit, useCurrentIfMissing, true)
}

func loadDeviceFanCurveStateForKeyWithFallback(cfg *types.AppConfig, key string, unit string, useCurrentIfMissing, allowLegacyFallback bool) bool {
	if cfg == nil {
		return false
	}
	if key == "" {
		return false
	}
	if cfg.FanCurveProfilesByDevice == nil {
		cfg.FanCurveProfilesByDevice = map[string]types.DeviceFanCurveProfilesState{}
	}

	if state, ok := cfg.FanCurveProfilesByDevice[key]; ok && len(state.Profiles) > 0 {
		// 迁移走同一个 upgradeBlackSharkGearProfiles（单所有者），不在这里再写一遍判据。
		if upgradeBlackSharkGearProfiles(cfg, key, unit) {
			state = cfg.FanCurveProfilesByDevice[key]
		}
		if !allowLegacyFallback && state.ManualGearRPM == nil {
			state.ManualGearRPM = types.CloneDefaultManualGearRPMForUnit(unit)
		}
		changed := applyDeviceFanCurveStateForUnit(cfg, state, unit)
		changed = storeDeviceFanCurveStateForKeyAndUnit(cfg, key, *cfg, unit) || changed
		return changed
	}

	// 黑鲨：默认状态 = 官方四档散热模式（四个曲线方案，各 4 点设备原生曲线）。
	// 必须排在 useCurrentIfMissing（继承当前曲线）之前判断：黑鲨的曲线本就是四档方案，
	// 交给「继承当前曲线」会得到错误的单方案默认值。
	state, blackSharkSeeded := blackSharkDefaultFanCurveState(key)
	if !blackSharkSeeded {
		state = defaultDeviceFanCurveStateForUnit(unit)
		if allowLegacyFallback && useCurrentIfMissing && (len(cfg.FanCurveProfiles) > 0 || len(cfg.FanCurve) > 0) {
			state = captureDeviceFanCurveState(*cfg)
		} else if allowLegacyFallback && manualGearRPMMapCompatibleWithUnit(cfg.ManualGearRPM, unit) && !manualGearRPMMapLooksDefaultForUnit(cfg.ManualGearRPM, unit) {
			state.ManualGearRPM = cloneManualGearRPMMap(cfg.ManualGearRPM)
		}
	}
	changed := applyDeviceFanCurveStateForUnit(cfg, state, unit)
	changed = storeDeviceFanCurveStateForKeyAndUnit(cfg, key, *cfg, unit) || changed
	return changed
}

// hasBlackSharkGearProfile 报告一组曲线方案里是否已经有四档方案（判据 = ID 前缀）。
func hasBlackSharkGearProfile(profiles []types.FanCurveProfile) bool {
	for _, profile := range profiles {
		if _, ok := types.BlackSharkGearForCurveProfileID(profile.ID); ok {
			return true
		}
	}
	return false
}

func loadActiveDeviceFanCurveState(cfg *types.AppConfig, useCurrentIfMissing bool) bool {
	if cfg == nil {
		return false
	}
	return loadDeviceFanCurveStateForKey(cfg, deviceCurveScopeKey(*cfg), types.DeviceProfileSpeedUnit(cfg), useCurrentIfMissing)
}

func runtimeCurveUseCurrentIfMissing(cfg *types.AppConfig, unit string, requested bool) bool {
	if !requested {
		return false
	}
	return types.NormalizeFanSpeedUnit(types.DeviceProfileSpeedUnit(cfg)) == types.NormalizeFanSpeedUnit(unit)
}

func (a *CoreApp) loadActiveRuntimeDeviceFanCurveState(cfg *types.AppConfig, unit string, useCurrentIfMissing bool) bool {
	if cfg == nil {
		return false
	}
	if profile, ok := a.connectedRuntimeDeviceProfile(); ok {
		return loadDeviceFanCurveStateForProfile(cfg, profile, unit, runtimeCurveUseCurrentIfMissing(cfg, unit, useCurrentIfMissing))
	}
	return loadDeviceFanCurveStateForKey(cfg, a.activeDeviceCurveScopeKey(*cfg), unit, useCurrentIfMissing)
}

func syncDeviceFanCurveStateForStartup(cfg *types.AppConfig) bool {
	return loadActiveDeviceFanCurveState(cfg, true)
}

func prepareDeviceFanCurveStateForUpdate(cfg *types.AppConfig, oldCfg types.AppConfig) bool {
	if cfg == nil {
		return false
	}
	changed := false
	cfg.FanCurveProfilesByDevice = mergeDeviceFanCurveStateMaps(oldCfg.FanCurveProfilesByDevice, cfg.FanCurveProfilesByDevice)
	oldKey := deviceCurveScopeKey(oldCfg)
	newKey := deviceCurveScopeKey(*cfg)
	if oldKey != "" {
		changed = storeDeviceFanCurveStateForKey(cfg, oldKey, oldCfg) || changed
	}
	if newKey != "" && newKey != oldKey {
		changed = loadActiveDeviceFanCurveState(cfg, false) || changed
	}
	return changed
}
