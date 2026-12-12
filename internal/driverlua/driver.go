package driverlua

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/driver"
	"github.com/Eureka-o/FanControlPortable/internal/hidwin"
	lua "github.com/yuin/gopher-lua"
)

const (
	maxScriptSourceBytes = 256 * 1024
	loadTimeout          = 1000 * time.Millisecond
	connectTimeout       = 2500 * time.Millisecond
	operationTimeout     = 800 * time.Millisecond
	powerEventTimeout    = 300 * time.Millisecond
	disconnectTimeout    = 500 * time.Millisecond

	maxSanitizedRPM     = 60000
	maxSanitizedStrLen  = 128
	maxRawStatusEntries = 32
)

// Options configures a sandboxed Lua device driver instance.
type Options struct {
	Meta         driver.DriverMetadata
	Capabilities []string
	HIDProvider  hidwin.Provider
	Logger       func(level, msg string)
	ScriptName   string
}

// LuaDriver adapts a sandboxed Lua module into driver.DeviceDriver under Core's
// Go arbitration (DeviceOwnershipArbiter, ControlWriteArbiter, StallDetector).
type LuaDriver struct {
	meta   driver.DriverMetadata
	env    *HostEnv
	mu     sync.Mutex
	L      *lua.LState
	module *lua.LTable
	closed bool
}

// LoadFile reads and compiles a Lua device driver from disk into a sandboxed VM.
func LoadFile(path string, opts Options) (*LuaDriver, error) {
	source, err := readDriverSource(path)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.ScriptName) == "" {
		opts.ScriptName = path
	}
	return LoadSource(source, opts)
}

// ValidateFile compiles a driver entry without running its module initialization.
func ValidateFile(path string) error {
	source, err := readDriverSource(path)
	if err != nil {
		return err
	}
	return ValidateSource(source, path)
}

// ValidateSource compiles a driver entry without opening or executing a file.
func ValidateSource(source, scriptName string) error {
	if len(source) > maxScriptSourceBytes {
		return fmt.Errorf("lua driver source exceeds max size (%d bytes)", maxScriptSourceBytes)
	}
	if strings.TrimSpace(scriptName) == "" {
		scriptName = "lua driver"
	}
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	if _, err := L.LoadString(source); err != nil {
		return fmt.Errorf("compile lua driver %s: %w", scriptName, err)
	}
	return nil
}

func readDriverSource(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat lua driver %s: %w", path, err)
	}
	if info.Size() > maxScriptSourceBytes {
		return "", fmt.Errorf("lua driver %s exceeds max size (%d bytes)", path, maxScriptSourceBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read lua driver %s: %w", path, err)
	}
	return string(raw), nil
}

// LoadSource compiles and evaluates a Lua device driver script in a strict sandbox.
// The script must return a module table exporting at least connect and set_target.
func LoadSource(source string, opts Options) (*LuaDriver, error) {
	if len(source) > maxScriptSourceBytes {
		return nil, fmt.Errorf("lua driver source exceeds max size (%d bytes)", maxScriptSourceBytes)
	}
	if strings.TrimSpace(opts.ScriptName) == "" {
		opts.ScriptName = opts.Meta.ID
	}
	env := newHostEnv(opts.Meta.ID, opts.Meta, opts.Capabilities, opts.HIDProvider, opts.Logger)
	L := newSandboxedState(env)

	loadCtx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	L.SetContext(loadCtx)
	fn, err := L.LoadString(source)
	if err != nil {
		cancel()
		L.Close()
		return nil, fmt.Errorf("compile lua driver %s: %w", opts.ScriptName, err)
	}
	err = L.CallByParam(lua.P{
		Fn:      fn,
		NRet:    1,
		Protect: true,
	})
	cancel()
	L.RemoveContext()
	if err != nil {
		env.CloseAllHandles()
		L.Close()
		return nil, fmt.Errorf("init lua driver %s: %w", opts.ScriptName, err)
	}

	ret := L.Get(-1)
	L.Pop(1)
	mod, ok := ret.(*lua.LTable)
	if !ok || mod == nil {
		env.CloseAllHandles()
		L.Close()
		return nil, fmt.Errorf("lua driver %s must return a module table", opts.ScriptName)
	}
	if _, ok := mod.RawGetString("connect").(*lua.LFunction); !ok {
		env.CloseAllHandles()
		L.Close()
		return nil, fmt.Errorf("lua driver %s missing required function connect", opts.ScriptName)
	}
	if _, ok := mod.RawGetString("set_target").(*lua.LFunction); !ok {
		env.CloseAllHandles()
		L.Close()
		return nil, fmt.Errorf("lua driver %s missing required function set_target", opts.ScriptName)
	}

	return &LuaDriver{
		meta:   opts.Meta,
		env:    env,
		L:      L,
		module: mod,
	}, nil
}

func (d *LuaDriver) Meta() driver.DriverMetadata {
	return d.meta
}

// Close forcibly releases all managed OS handles and destroys the Lua VM.
func (d *LuaDriver) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	if d.env != nil {
		d.env.CloseAllHandles()
	}
	if d.L != nil {
		d.L.Close()
		d.L = nil
		d.module = nil
	}
	return nil
}

func boundedCallContext(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if budget <= 0 {
		return context.WithCancel(parent)
	}
	if dl, ok := parent.Deadline(); ok {
		if time.Until(dl) <= budget {
			return context.WithCancel(parent)
		}
	}
	return context.WithTimeout(parent, budget)
}

func (d *LuaDriver) callLocked(ctx context.Context, budget time.Duration, method string, required bool, args ...lua.LValue) (lua.LValue, bool, error) {
	if d.closed || d.L == nil || d.module == nil {
		return lua.LNil, false, fmt.Errorf("lua driver %s is closed", d.meta.ID)
	}
	fnVal := d.module.RawGetString(method)
	fn, ok := fnVal.(*lua.LFunction)
	if !ok {
		if required {
			return lua.LNil, false, fmt.Errorf("lua driver %s missing function %s", d.meta.ID, method)
		}
		return lua.LNil, false, nil
	}

	callCtx, cancel := boundedCallContext(ctx, budget)
	defer cancel()
	d.L.SetContext(callCtx)
	defer d.L.RemoveContext()

	topBefore := d.L.GetTop()
	err := d.L.CallByParam(lua.P{
		Fn:      fn,
		NRet:    2,
		Protect: true,
	}, args...)
	if err != nil {
		d.L.SetTop(topBefore)
		return lua.LNil, true, fmt.Errorf("lua %s.%s failed: %w", d.meta.ID, method, err)
	}

	res1 := d.L.Get(topBefore + 1)
	res2 := d.L.Get(topBefore + 2)
	d.L.SetTop(topBefore)

	if res2 != lua.LNil {
		errText := strings.TrimSpace(res2.String())
		if errText != "" && errText != "false" {
			return lua.LNil, true, fmt.Errorf("lua %s.%s: %s", d.meta.ID, method, errText)
		}
	}
	if b, ok := res1.(lua.LBool); ok && !bool(b) {
		return lua.LNil, true, fmt.Errorf("lua %s.%s returned false", d.meta.ID, method)
	}
	return res1, true, nil
}

func (d *LuaDriver) Connect(ctx context.Context, target driver.DiscoveredEndpoint, settings map[string]any) (driver.ConnectResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.L == nil {
		return driver.ConnectResult{}, fmt.Errorf("lua driver %s is closed", d.meta.ID)
	}
	d.env.setAllowedEndpointPath(target.Address)

	epTbl := endpointToLuaTable(d.L, target)
	settingsTbl := mapToLuaTable(d.L, settings)

	ret, _, err := d.callLocked(ctx, connectTimeout, "connect", true, epTbl, settingsTbl)
	if err != nil {
		d.env.CloseAllHandles()
		return driver.ConnectResult{}, err
	}

	return d.sanitizeConnectResult(ret), nil
}

func (d *LuaDriver) Disconnect(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var callErr error
	if !d.closed && d.L != nil && d.module != nil {
		_, _, callErr = d.callLocked(ctx, disconnectTimeout, "disconnect", false)
	}
	// Always force-close all managed OS handles and destroy the VM on disconnect so
	// broken or timed-out scripts can never leak a locked USB/HID device handle.
	d.closed = true
	if d.env != nil {
		d.env.CloseAllHandles()
	}
	if d.L != nil {
		d.L.Close()
		d.L = nil
		d.module = nil
	}
	return callErr
}

func (d *LuaDriver) SetTargetSpeed(ctx context.Context, value int, unit string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, _, err := d.callLocked(ctx, operationTimeout, "set_target", true, lua.LNumber(value), lua.LString(unit))
	return err
}

func (d *LuaDriver) SendKeepalive(ctx context.Context, currentTarget int, unit string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, called, err := d.callLocked(ctx, operationTimeout, "keepalive", false, lua.LNumber(currentTarget), lua.LString(unit))
	if called {
		return err
	}
	_, _, err = d.callLocked(ctx, operationTimeout, "set_target", true, lua.LNumber(currentTarget), lua.LString(unit))
	return err
}

func (d *LuaDriver) PollTelemetry(ctx context.Context) (*driver.TelemetryFrame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ret, called, err := d.callLocked(ctx, operationTimeout, "poll_telemetry", false)
	if err != nil {
		return nil, err
	}
	if !called || ret == lua.LNil {
		return nil, fmt.Errorf("lua driver %s does not expose telemetry", d.meta.ID)
	}
	tbl, ok := ret.(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("lua driver %s poll_telemetry must return a table", d.meta.ID)
	}
	return d.sanitizeTelemetry(tbl), nil
}

func (d *LuaDriver) ApplySettings(ctx context.Context, settings map[string]any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.L == nil {
		return fmt.Errorf("lua driver %s is closed", d.meta.ID)
	}
	settingsTbl := mapToLuaTable(d.L, settings)
	_, _, err := d.callLocked(ctx, operationTimeout, "apply_settings", false, settingsTbl)
	return err
}

func (d *LuaDriver) OnPowerEvent(ctx context.Context, ev driver.PowerEventKind) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	budget := powerEventTimeout
	if ev == driver.PowerEventResume {
		budget = operationTimeout
	}
	_, _, err := d.callLocked(ctx, budget, "on_power_event", false, lua.LString(string(ev)))
	return err
}

func (d *LuaDriver) HealthCheck(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, called, err := d.callLocked(ctx, operationTimeout, "health_check", false)
	if called {
		return err
	}
	ret, pollCalled, pollErr := d.callLocked(ctx, operationTimeout, "poll_telemetry", false)
	if pollErr != nil {
		return pollErr
	}
	if pollCalled && ret == lua.LNil {
		return fmt.Errorf("lua driver %s telemetry unavailable", d.meta.ID)
	}
	return nil
}

func (d *LuaDriver) sanitizeConnectResult(v lua.LValue) driver.ConnectResult {
	res := driver.ConnectResult{
		DisplayName:             clampString(d.meta.DisplayName, maxSanitizedStrLen),
		ControlUnit:             sanitizeControlUnit(d.meta.ControlUnit, driver.ControlUnitPercent),
		TelemetryUnit:           sanitizeTelemetryUnit(d.meta.TelemetryUnit, driver.TelemetryUnitRPM),
		HostControlsSpeed:       d.meta.HostControlsSpeed,
		SupportsZeroTarget:      d.meta.SupportsZeroTarget,
		MinActiveTarget:         max(0, d.meta.MinActiveTarget),
		MaxTarget:               max(0, d.meta.MaxTarget),
		DeviceSettingsAvailable: true,
	}
	tbl, ok := v.(*lua.LTable)
	if !ok || tbl == nil {
		return res
	}
	if s := readLuaString(tbl, "displayName"); s != "" {
		res.DisplayName = clampString(s, maxSanitizedStrLen)
	}
	if s := readLuaString(tbl, "firmwareVersion"); s != "" {
		res.FirmwareVersion = clampString(s, maxSanitizedStrLen)
	}
	if s := readLuaString(tbl, "controlUnit"); s != "" {
		res.ControlUnit = sanitizeControlUnit(s, res.ControlUnit)
	}
	if s := readLuaString(tbl, "telemetryUnit"); s != "" {
		res.TelemetryUnit = sanitizeTelemetryUnit(s, res.TelemetryUnit)
	}
	if b, has := readLuaBool(tbl, "hostControlsSpeed"); has {
		res.HostControlsSpeed = b
	}
	if b, has := readLuaBool(tbl, "supportsZeroTarget"); has {
		res.SupportsZeroTarget = b
	}
	if n, has := readLuaInt(tbl, "minActiveTarget"); has && n >= 0 && n <= maxSanitizedRPM {
		res.MinActiveTarget = n
	}
	if n, has := readLuaInt(tbl, "maxTarget"); has && n >= 0 && n <= maxSanitizedRPM {
		res.MaxTarget = n
	}
	if initTbl, ok := tbl.RawGetString("initialTelemetry").(*lua.LTable); ok && initTbl != nil {
		res.InitialTelemetry = d.sanitizeTelemetry(initTbl)
		if res.FirmwareVersion == "" && res.InitialTelemetry.FirmwareVersion != "" {
			res.FirmwareVersion = res.InitialTelemetry.FirmwareVersion
		}
	}
	return res
}

func (d *LuaDriver) sanitizeTelemetry(tbl *lua.LTable) *driver.TelemetryFrame {
	frame := &driver.TelemetryFrame{
		ControlUnit:    sanitizeControlUnit(d.meta.ControlUnit, driver.ControlUnitPercent),
		HostControlled: d.meta.HostControlsSpeed,
		ObservedAt:     time.Now(),
	}
	if tbl == nil {
		return frame
	}
	if unit := readLuaString(tbl, "controlUnit"); unit != "" {
		frame.ControlUnit = sanitizeControlUnit(unit, frame.ControlUnit)
	}
	if fw := readLuaString(tbl, "firmwareVersion"); fw != "" {
		frame.FirmwareVersion = clampString(fw, maxSanitizedStrLen)
	}
	if hc, has := readLuaBool(tbl, "hostControlled"); has {
		frame.HostControlled = hc
	}
	if tv, has := readLuaInt(tbl, "targetValue"); has && tv >= 0 && tv <= maxSanitizedRPM {
		frame.TargetValue = tv
	}
	rpmValid, hasValid := readLuaBool(tbl, "physicalRpmValid")
	rpm, hasRPM := readLuaInt(tbl, "currentRpm")
	if hasRPM {
		if rpm < 0 || rpm > maxSanitizedRPM {
			d.env.log("warn", fmt.Sprintf("ignoring out-of-range telemetry RPM %d", rpm))
			frame.CurrentRPM = 0
			frame.PhysicalRPMValid = false
		} else {
			frame.CurrentRPM = rpm
			if hasValid {
				frame.PhysicalRPMValid = rpmValid
			} else {
				frame.PhysicalRPMValid = true
			}
		}
	} else if hasValid {
		frame.PhysicalRPMValid = rpmValid
	}
	if rawTbl, ok := tbl.RawGetString("rawStatus").(*lua.LTable); ok && rawTbl != nil {
		frame.RawStatus = luaTableToFlatMap(rawTbl)
	}
	return frame
}

func sanitizeControlUnit(unit, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case driver.ControlUnitRPM:
		return driver.ControlUnitRPM
	case driver.ControlUnitPercent1000:
		return driver.ControlUnitPercent1000
	case driver.ControlUnitPercent:
		return driver.ControlUnitPercent
	case driver.ControlUnitGearOnly:
		return driver.ControlUnitGearOnly
	default:
		return fallback
	}
}

func sanitizeTelemetryUnit(unit, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case driver.TelemetryUnitRPM:
		return driver.TelemetryUnitRPM
	case driver.TelemetryUnitPercent:
		return driver.TelemetryUnitPercent
	case driver.TelemetryUnitNone:
		return driver.TelemetryUnitNone
	default:
		return fallback
	}
}

func clampString(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) > maxLen {
		return trimmed[:maxLen]
	}
	return trimmed
}

func readLuaString(tbl *lua.LTable, key string) string {
	v := tbl.RawGetString(key)
	if s, ok := v.(lua.LString); ok {
		return strings.TrimSpace(string(s))
	}
	return ""
}

func readLuaBool(tbl *lua.LTable, key string) (bool, bool) {
	v := tbl.RawGetString(key)
	if b, ok := v.(lua.LBool); ok {
		return bool(b), true
	}
	return false, false
}

func readLuaInt(tbl *lua.LTable, key string) (int, bool) {
	v := tbl.RawGetString(key)
	if n, ok := v.(lua.LNumber); ok {
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return int(math.Round(f)), true
	}
	return 0, false
}

func endpointToLuaTable(L *lua.LState, ep driver.DiscoveredEndpoint) *lua.LTable {
	tbl := L.NewTable()
	tbl.RawSetString("id", lua.LString(ep.ID))
	tbl.RawSetString("driverId", lua.LString(ep.DriverID))
	tbl.RawSetString("deviceFamily", lua.LString(ep.DeviceFamily))
	tbl.RawSetString("transport", lua.LString(ep.Transport))
	tbl.RawSetString("displayName", lua.LString(ep.DisplayName))
	tbl.RawSetString("address", lua.LString(ep.Address))
	tbl.RawSetString("vid", lua.LNumber(ep.VID))
	tbl.RawSetString("pid", lua.LNumber(ep.PID))
	tbl.RawSetString("usagePage", lua.LNumber(ep.UsagePage))
	tbl.RawSetString("usage", lua.LNumber(ep.Usage))
	tbl.RawSetString("version", lua.LNumber(ep.Version))
	if len(ep.Metadata) > 0 {
		metaTbl := L.NewTable()
		for k, v := range ep.Metadata {
			metaTbl.RawSetString(k, lua.LString(v))
		}
		tbl.RawSetString("metadata", metaTbl)
	}
	return tbl
}

func mapToLuaTable(L *lua.LState, m map[string]any) *lua.LTable {
	tbl := L.NewTable()
	for k, v := range m {
		tbl.RawSetString(k, goValueToLua(L, v))
	}
	return tbl
}

func goValueToLua(L *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(x)
	case string:
		return lua.LString(x)
	case int:
		return lua.LNumber(x)
	case int64:
		return lua.LNumber(x)
	case float64:
		return lua.LNumber(x)
	case float32:
		return lua.LNumber(x)
	case map[string]any:
		return mapToLuaTable(L, x)
	case []any:
		arr := L.CreateTable(len(x), 0)
		for i, item := range x {
			arr.RawSetInt(i+1, goValueToLua(L, item))
		}
		return arr
	default:
		return lua.LString(fmt.Sprint(x))
	}
}

func luaTableToFlatMap(tbl *lua.LTable) map[string]any {
	out := make(map[string]any)
	count := 0
	tbl.ForEach(func(k, v lua.LValue) {
		if count >= maxRawStatusEntries {
			return
		}
		key, ok := k.(lua.LString)
		if !ok {
			return
		}
		switch val := v.(type) {
		case lua.LBool:
			out[string(key)] = bool(val)
			count++
		case lua.LNumber:
			f := float64(val)
			if !math.IsNaN(f) && !math.IsInf(f, 0) {
				out[string(key)] = f
				count++
			}
		case lua.LString:
			out[string(key)] = clampString(string(val), maxSanitizedStrLen)
			count++
		}
	})
	return out
}
