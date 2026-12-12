package coreapp

import (
	"strings"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/curveprofiles"
	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func isBRB03CurveScope(key string) bool {
	if i := strings.LastIndex(key, deviceCurveScopeSeparator); i >= 0 {
		key = key[i+len(deviceCurveScopeSeparator):]
	}
	return types.IsBlackSharkBRB03ProfileID(key)
}

func brb03DefaultCurveState() types.DeviceFanCurveProfilesState {
	// First-use profile, based on the four-point curve read back in the handoff.
	curve := []types.FanCurvePoint{
		{Temperature: 20, RPM: 1218},
		{Temperature: 64, RPM: 2950},
		{Temperature: 87, RPM: 3048},
		{Temperature: 98, RPM: 3358},
	}
	id := types.BlackSharkGearCurveProfileID(4)
	table := types.CloneDefaultManualGearRPMForUnit(types.FanSpeedUnitRPM)
	for i, rpm := range []int{1512, 2756, 3534, 3534} {
		for _, level := range types.ManualLevelOrder {
			table[types.ManualGearOrder[i]][level] = rpm
		}
	}
	return types.DeviceFanCurveProfilesState{
		Profiles:      []types.FanCurveProfile{{ID: id, Name: "智享", Curve: curve}},
		ActiveID:      id,
		FanCurve:      curveprofiles.CloneCurve(curve),
		ManualGearRPM: table,
	}
}

func brb03CurvePoints(curve []types.FanCurvePoint) ([deviceproto.BlackSharkCurvePointCount]deviceproto.BlackSharkCurvePoint, bool) {
	var points [deviceproto.BlackSharkCurvePointCount]deviceproto.BlackSharkCurvePoint
	if len(curve) != len(points) {
		return points, false
	}
	for i, point := range curve {
		if point.Temperature < 0 || point.Temperature > 110 ||
			point.RPM < deviceproto.BlackSharkBRB03MinRPM || point.RPM > deviceproto.BlackSharkBRB03MaxRPM {
			return points, false
		}
		points[i] = deviceproto.BlackSharkCurvePoint{TempC: uint8(point.Temperature), RPM: uint16(point.RPM)}
	}
	_, err := deviceproto.EncodeBlackSharkBRB03CoolingConfig(deviceproto.BlackSharkGearConfig{
		Form: deviceproto.BlackSharkFormCurve, Gear: 4, Curve: points,
	})
	return points, err == nil
}

func (a *CoreApp) brb03TemperatureEntries() []deviceproto.BlackSharkSystemInfoEntry {
	a.mutex.RLock()
	temp := a.currentTemp
	a.mutex.RUnlock()
	if temp.UpdateTime <= 0 || time.Since(time.UnixMilli(temp.UpdateTime)) > brb03TemperatureMaxAge ||
		temp.TelemetryState == types.TelemetryStateUnavailable {
		return nil
	}
	entries := make([]deviceproto.BlackSharkSystemInfoEntry, 0, 2)
	if temp.CPUTemp > 0 && temp.CPUTemp <= 110 {
		entries = append(entries, deviceproto.BlackSharkSystemInfoEntry{ID: deviceproto.BlackSharkSysInfoCPUTemp, Value: uint16(temp.CPUTemp)})
	}
	if temp.GPUReadState == types.GPUReadStateActive && temp.GPUTemp > 0 && temp.GPUTemp <= 110 {
		entries = append(entries, deviceproto.BlackSharkSystemInfoEntry{ID: deviceproto.BlackSharkSysInfoGPUTemp, Value: uint16(temp.GPUTemp)})
	}
	return entries
}

const brb03TemperatureMaxAge = 5 * time.Second
