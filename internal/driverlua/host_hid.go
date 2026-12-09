package driverlua

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/hidwin"
	lua "github.com/yuin/gopher-lua"
)

const (
	maxManagedHIDHandles = 4
	defaultHIDIOTimeout  = 600 * time.Millisecond
)

func init() {
	RegisterCapabilityModule("hid", bindHIDModule)
}

// HostEnv owns the per-driver capability grants, allowed endpoint scope, logger,
// and managed OS resource handle table so every handle is guaranteed to be closed
// when a driver disconnects, faults, or hot-unloads.
type HostEnv struct {
	driverID     string
	meta         driver.DriverMetadata
	capabilities map[string]bool
	hidProvider  hidwin.Provider
	logger       func(level, msg string)

	mu            sync.Mutex
	allowedPath   string
	nextHandleID  int
	hidHandles    map[int]hidwin.Device
	lastLogMinute int64
	logCountInMin int
}

func newHostEnv(driverID string, meta driver.DriverMetadata, capabilities []string, provider hidwin.Provider, logger func(level, msg string)) *HostEnv {
	caps := make(map[string]bool, len(capabilities)+1)
	for _, c := range capabilities {
		key := strings.ToLower(strings.TrimSpace(c))
		if key != "" {
			caps[key] = true
		}
	}
	// Grant the declared transport capability implicitly if transport matches a registered module.
	if t := strings.ToLower(strings.TrimSpace(meta.Transport)); t != "" {
		if _, ok := getCapabilityBinder(t); ok {
			caps[t] = true
		}
	}
	if provider == nil {
		provider = hidwin.NewProvider()
	}
	return &HostEnv{
		driverID:     driverID,
		meta:         meta,
		capabilities: caps,
		hidProvider:  provider,
		logger:       logger,
		nextHandleID: 1,
		hidHandles:   make(map[int]hidwin.Device),
	}
}

func (e *HostEnv) setAllowedEndpointPath(path string) {
	e.mu.Lock()
	e.allowedPath = hidwin.NormalizePath(path)
	e.mu.Unlock()
}

func (e *HostEnv) isAllowedHIDPath(path string) bool {
	norm := hidwin.NormalizePath(path)
	if norm == "" {
		return false
	}
	e.mu.Lock()
	allowed := e.allowedPath
	e.mu.Unlock()
	if allowed != "" && norm == allowed {
		return true
	}
	// If the script passes another path, verify it against the driver's own HID hardware match rules
	// so a script driver can never open an unrelated keyboard, mouse, or security key.
	if len(e.meta.HardwareMatch.HID) == 0 || e.hidProvider == nil {
		return false
	}
	devs, err := e.hidProvider.Enumerate(hidwin.Filter{})
	if err != nil {
		return false
	}
	for _, d := range devs {
		if hidwin.NormalizePath(d.Path) != norm {
			continue
		}
		return e.meta.HardwareMatch.MatchesHID(d.VID, d.PID, d.UsagePage, d.Usage)
	}
	return false
}

func (e *HostEnv) registerHIDDevice(dev hidwin.Device) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.hidHandles) >= maxManagedHIDHandles {
		return 0, fmt.Errorf("too many open HID handles (max %d)", maxManagedHIDHandles)
	}
	id := e.nextHandleID
	e.nextHandleID++
	e.hidHandles[id] = dev
	return id, nil
}

func (e *HostEnv) getHIDDevice(handleID int) (hidwin.Device, bool) {
	e.mu.Lock()
	dev, ok := e.hidHandles[handleID]
	e.mu.Unlock()
	return dev, ok
}

func (e *HostEnv) closeHIDHandle(handleID int) error {
	e.mu.Lock()
	dev, ok := e.hidHandles[handleID]
	if ok {
		delete(e.hidHandles, handleID)
	}
	e.mu.Unlock()
	if !ok || dev == nil {
		return nil
	}
	return dev.Close()
}

// CloseAllHandles forcibly closes every OS resource opened by the Lua script.
func (e *HostEnv) CloseAllHandles() {
	if e == nil {
		return
	}
	e.mu.Lock()
	devs := make([]hidwin.Device, 0, len(e.hidHandles))
	for id, dev := range e.hidHandles {
		if dev != nil {
			devs = append(devs, dev)
		}
		delete(e.hidHandles, id)
	}
	e.mu.Unlock()
	for _, dev := range devs {
		_ = dev.Close()
	}
}

func (e *HostEnv) openHandleCount() int {
	e.mu.Lock()
	n := len(e.hidHandles)
	e.mu.Unlock()
	return n
}

func (e *HostEnv) log(level, msg string) {
	if e == nil || e.logger == nil {
		return
	}
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	if len(trimmed) > maxLogMessageLen {
		trimmed = trimmed[:maxLogMessageLen] + "..."
	}
	nowMin := time.Now().Unix() / 60
	e.mu.Lock()
	if nowMin != e.lastLogMinute {
		e.lastLogMinute = nowMin
		e.logCountInMin = 0
	}
	e.logCountInMin++
	allowed := e.logCountInMin <= 120
	e.mu.Unlock()
	if !allowed {
		return
	}
	e.logger(level, trimmed)
}

func effectiveIODeadline(ctx context.Context, timeoutMs int) time.Time {
	now := time.Now()
	d := defaultHIDIOTimeout
	if timeoutMs > 0 {
		d = time.Duration(timeoutMs) * time.Millisecond
		if d > 3*time.Second {
			d = 3 * time.Second
		}
	}
	target := now.Add(d)
	if ctx != nil {
		if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(target) {
			return ctxDL
		}
	}
	return target
}

func bindHIDModule(L *lua.LState, env *HostEnv) *lua.LTable {
	mod := L.NewTable()
	L.SetFuncs(mod, map[string]lua.LGFunction{
		"open": func(L *lua.LState) int {
			path := strings.TrimSpace(L.CheckString(1))
			if !env.isAllowedHIDPath(path) {
				L.Push(lua.LNil)
				L.Push(lua.LString("HID endpoint path is not permitted for this driver"))
				return 2
			}
			dev, err := env.hidProvider.OpenPath(path)
			if err != nil {
				L.Push(lua.LNil)
				L.Push(lua.LString(err.Error()))
				return 2
			}
			id, regErr := env.registerHIDDevice(dev)
			if regErr != nil {
				_ = dev.Close()
				L.Push(lua.LNil)
				L.Push(lua.LString(regErr.Error()))
				return 2
			}
			L.Push(lua.LNumber(id))
			L.Push(lua.LNil)
			return 2
		},
		"info": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LNil)
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			info := dev.Info()
			tbl := L.NewTable()
			tbl.RawSetString("path", lua.LString(info.Path))
			tbl.RawSetString("vid", lua.LNumber(info.VID))
			tbl.RawSetString("pid", lua.LNumber(info.PID))
			tbl.RawSetString("version", lua.LNumber(info.Version))
			tbl.RawSetString("usagePage", lua.LNumber(info.UsagePage))
			tbl.RawSetString("usage", lua.LNumber(info.Usage))
			tbl.RawSetString("inputReportLen", lua.LNumber(info.InputReportByteLen))
			tbl.RawSetString("outputReportLen", lua.LNumber(info.OutputReportByteLen))
			tbl.RawSetString("featureReportLen", lua.LNumber(info.FeatureReportByteLen))
			tbl.RawSetString("manufacturer", lua.LString(info.Manufacturer))
			tbl.RawSetString("product", lua.LString(info.Product))
			L.Push(tbl)
			L.Push(lua.LNil)
			return 2
		},
		"write_with_fallback": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			tbl := L.CheckTable(2)
			timeoutMs := L.OptInt(3, 0)
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			frame, err := luaTableToBytes(tbl)
			if err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			if err := dev.WriteWithFallback(frame, effectiveIODeadline(L.Context(), timeoutMs)); err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(lua.LBool(true))
			L.Push(lua.LNil)
			return 2
		},
		"write_interrupt": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			tbl := L.CheckTable(2)
			timeoutMs := L.OptInt(3, 0)
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LString("failed"))
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			frame, err := luaTableToBytes(tbl)
			if err != nil {
				L.Push(lua.LString("failed"))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			outcome, werr := dev.WriteInterrupt(frame, effectiveIODeadline(L.Context(), timeoutMs))
			outcomeStr := "failed"
			switch outcome {
			case hidwin.WriteSucceeded:
				outcomeStr = "succeeded"
			case hidwin.WriteUnknown:
				outcomeStr = "unknown"
			}
			L.Push(lua.LString(outcomeStr))
			if werr != nil {
				L.Push(lua.LString(werr.Error()))
			} else {
				L.Push(lua.LNil)
			}
			return 2
		},
		"set_output_report": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			tbl := L.CheckTable(2)
			timeoutMs := L.OptInt(3, 0)
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			frame, err := luaTableToBytes(tbl)
			if err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			if err := dev.SetOutputReport(frame, effectiveIODeadline(L.Context(), timeoutMs)); err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(lua.LBool(true))
			L.Push(lua.LNil)
			return 2
		},
		"get_input_report": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			reportID := byte(L.CheckInt(2) & 0xFF)
			length := L.CheckInt(3)
			timeoutMs := L.OptInt(4, 0)
			if length <= 0 || length > maxByteBufferLen {
				L.Push(lua.LNil)
				L.Push(lua.LString("invalid report length"))
				return 2
			}
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LNil)
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			rep, err := dev.GetInputReport(reportID, length, effectiveIODeadline(L.Context(), timeoutMs))
			if err != nil {
				L.Push(lua.LNil)
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(bytesToLuaTable(L, rep))
			L.Push(lua.LNil)
			return 2
		},
		"read_interrupt": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			timeoutMs := L.OptInt(2, 0)
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LNil)
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			rep, err := dev.ReadInterrupt(effectiveIODeadline(L.Context(), timeoutMs))
			if err != nil {
				L.Push(lua.LNil)
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(bytesToLuaTable(L, rep))
			L.Push(lua.LNil)
			return 2
		},
		"get_feature_report": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			reportID := byte(L.CheckInt(2) & 0xFF)
			length := L.CheckInt(3)
			timeoutMs := L.OptInt(4, 0)
			if length <= 0 || length > maxByteBufferLen {
				L.Push(lua.LNil)
				L.Push(lua.LString("invalid report length"))
				return 2
			}
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LNil)
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			rep, err := dev.GetFeatureReport(reportID, length, effectiveIODeadline(L.Context(), timeoutMs))
			if err != nil {
				L.Push(lua.LNil)
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(bytesToLuaTable(L, rep))
			L.Push(lua.LNil)
			return 2
		},
		"set_feature_report": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			tbl := L.CheckTable(2)
			timeoutMs := L.OptInt(3, 0)
			dev, ok := env.getHIDDevice(handleID)
			if !ok || dev == nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString("invalid HID handle"))
				return 2
			}
			frame, err := luaTableToBytes(tbl)
			if err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			if err := dev.SetFeatureReport(frame, effectiveIODeadline(L.Context(), timeoutMs)); err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(lua.LBool(true))
			L.Push(lua.LNil)
			return 2
		},
		"close": func(L *lua.LState) int {
			handleID := L.CheckInt(1)
			if err := env.closeHIDHandle(handleID); err != nil {
				L.Push(lua.LBool(false))
				L.Push(lua.LString(err.Error()))
				return 2
			}
			L.Push(lua.LBool(true))
			L.Push(lua.LNil)
			return 2
		},
	})
	return mod
}
