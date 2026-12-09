package driverlua

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	lua "github.com/yuin/gopher-lua"
)

const (
	// HostAPIVersion is the Lua driver host API version exposed to scripts via host.api_version.
	HostAPIVersion = 1

	maxByteBufferLen = 4096
	maxSleepDuration = 2 * time.Second
	maxLogMessageLen = 512
)

// CapabilityBinder creates and returns a Lua module table bound to a specific capability
// (e.g. "hid", and future "ble", "serial", "wifi").
type CapabilityBinder func(L *lua.LState, env *HostEnv) *lua.LTable

var (
	capRegistryMu sync.RWMutex
	capRegistry   = map[string]CapabilityBinder{}
)

// RegisterCapabilityModule registers a transport/capability module factory under a lowercase name.
// Built-in modules such as "hid" register themselves during package init, and future transports
// can plug into the same slot registry without rewriting the Lua runtime core.
func RegisterCapabilityModule(name string, binder CapabilityBinder) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || binder == nil {
		return
	}
	capRegistryMu.Lock()
	capRegistry[key] = binder
	capRegistryMu.Unlock()
}

// RegisteredCapabilities returns all registered capability module names.
func RegisteredCapabilities() []string {
	capRegistryMu.RLock()
	defer capRegistryMu.RUnlock()
	out := make([]string, 0, len(capRegistry))
	for k := range capRegistry {
		out = append(out, k)
	}
	return out
}

func getCapabilityBinder(name string) (CapabilityBinder, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	capRegistryMu.RLock()
	b, ok := capRegistry[key]
	capRegistryMu.RUnlock()
	return b, ok
}

// newSandboxedState builds a strictly locked-down Lua 5.1 VM with no filesystem, OS, process,
// network, debug, or dynamic-code-loading access.
func newSandboxedState(env *HostEnv) *lua.LState {
	L := lua.NewState(lua.Options{
		SkipOpenLibs:        true,
		CallStackSize:       64,
		RegistrySize:        1024,
		RegistryMaxSize:     4096,
		IncludeGoStackTrace: false,
	})

	// Open base/table/string/math and immediately strip unsafe functions.
	lua.OpenBase(L)
	lua.OpenTable(L)
	lua.OpenString(L)
	lua.OpenMath(L)

	unsafeGlobals := []string{
		"dofile",
		"loadfile",
		"load",
		"loadstring",
		"module",
		"require",
		"collectgarbage",
		"getfenv",
		"setfenv",
		"newproxy",
		"_printregs",
	}
	for _, name := range unsafeGlobals {
		L.SetGlobal(name, lua.LNil)
	}

	if strTbl, ok := L.GetGlobal("string").(*lua.LTable); ok {
		strTbl.RawSetString("dump", lua.LNil)
	}

	// Replace print(...) with host logger so script logs stay structured and bounded.
	L.SetGlobal("print", L.NewFunction(func(L *lua.LState) int {
		n := L.GetTop()
		parts := make([]string, 0, n)
		for i := 1; i <= n; i++ {
			parts = append(parts, L.ToStringMeta(L.Get(i)).String())
		}
		env.log("info", strings.Join(parts, " "))
		return 0
	}))

	// Bind the host table: universal pure helpers + capability-gated transport modules.
	hostTbl := L.NewTable()
	hostTbl.RawSetString("api_version", lua.LNumber(HostAPIVersion))
	hostTbl.RawSetString("log", L.NewFunction(func(L *lua.LState) int {
		level := strings.ToLower(strings.TrimSpace(L.OptString(1, "info")))
		msg := L.OptString(2, "")
		if level != "debug" && level != "info" && level != "warn" && level != "error" {
			level = "info"
		}
		env.log(level, msg)
		return 0
	}))
	hostTbl.RawSetString("now_ms", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LNumber(time.Now().UnixMilli()))
		return 1
	}))
	hostTbl.RawSetString("sleep_ms", L.NewFunction(func(L *lua.LState) int {
		ms := L.OptInt(1, 0)
		if ms <= 0 {
			return 0
		}
		d := time.Duration(ms) * time.Millisecond
		if d > maxSleepDuration {
			d = maxSleepDuration
		}
		ctx := L.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			L.RaiseError("sleep cancelled: %v", ctx.Err())
		case <-timer.C:
		}
		return 0
	}))
	hostTbl.RawSetString("bytes", buildBytesModule(L))

	for capName := range env.capabilities {
		if binder, ok := getCapabilityBinder(capName); ok {
			if mod := binder(L, env); mod != nil {
				hostTbl.RawSetString(capName, mod)
			}
		}
	}

	L.SetGlobal("host", hostTbl)
	return L
}

func buildBytesModule(L *lua.LState) *lua.LTable {
	mod := L.NewTable()
	L.SetFuncs(mod, map[string]lua.LGFunction{
		"zeros": func(L *lua.LState) int {
			n := L.CheckInt(1)
			if n < 0 {
				n = 0
			}
			if n > maxByteBufferLen {
				L.ArgError(1, fmt.Sprintf("length exceeds max %d", maxByteBufferLen))
				return 0
			}
			tbl := L.CreateTable(n, 0)
			for i := 1; i <= n; i++ {
				tbl.RawSetInt(i, lua.LNumber(0))
			}
			L.Push(tbl)
			return 1
		},
		"band": func(L *lua.LState) int {
			a := uint32(L.CheckInt64(1))
			b := uint32(L.CheckInt64(2))
			L.Push(lua.LNumber(a & b))
			return 1
		},
		"bor": func(L *lua.LState) int {
			a := uint32(L.CheckInt64(1))
			b := uint32(L.CheckInt64(2))
			L.Push(lua.LNumber(a | b))
			return 1
		},
		"bxor": func(L *lua.LState) int {
			a := uint32(L.CheckInt64(1))
			b := uint32(L.CheckInt64(2))
			L.Push(lua.LNumber(a ^ b))
			return 1
		},
		"bnot": func(L *lua.LState) int {
			a := uint32(L.CheckInt64(1))
			L.Push(lua.LNumber(^a))
			return 1
		},
		"lshift": func(L *lua.LState) int {
			a := uint32(L.CheckInt64(1))
			n := uint(L.CheckInt(2))
			if n >= 32 {
				L.Push(lua.LNumber(0))
				return 1
			}
			L.Push(lua.LNumber(a << n))
			return 1
		},
		"rshift": func(L *lua.LState) int {
			a := uint32(L.CheckInt64(1))
			n := uint(L.CheckInt(2))
			if n >= 32 {
				L.Push(lua.LNumber(0))
				return 1
			}
			L.Push(lua.LNumber(a >> n))
			return 1
		},
		"u16le": func(L *lua.LState) int {
			lo := uint16(L.CheckInt(1) & 0xFF)
			hi := uint16(L.CheckInt(2) & 0xFF)
			L.Push(lua.LNumber(lo | (hi << 8)))
			return 1
		},
		"u16be": func(L *lua.LState) int {
			hi := uint16(L.CheckInt(1) & 0xFF)
			lo := uint16(L.CheckInt(2) & 0xFF)
			L.Push(lua.LNumber(lo | (hi << 8)))
			return 1
		},
		"split_u16le": func(L *lua.LState) int {
			v := uint16(L.CheckInt(1) & 0xFFFF)
			L.Push(lua.LNumber(v & 0xFF))
			L.Push(lua.LNumber((v >> 8) & 0xFF))
			return 2
		},
		"split_u16be": func(L *lua.LState) int {
			v := uint16(L.CheckInt(1) & 0xFFFF)
			L.Push(lua.LNumber((v >> 8) & 0xFF))
			L.Push(lua.LNumber(v & 0xFF))
			return 2
		},
		"sum8": func(L *lua.LState) int {
			tbl := L.CheckTable(1)
			startIdx := L.OptInt(2, 1)
			endIdx := L.OptInt(3, tbl.Len())
			if startIdx < 1 {
				startIdx = 1
			}
			var sum byte
			for i := startIdx; i <= endIdx; i++ {
				if num, ok := tbl.RawGetInt(i).(lua.LNumber); ok {
					sum += byte(int(num) & 0xFF)
				}
			}
			L.Push(lua.LNumber(sum))
			return 1
		},
		"xor8": func(L *lua.LState) int {
			tbl := L.CheckTable(1)
			startIdx := L.OptInt(2, 1)
			endIdx := L.OptInt(3, tbl.Len())
			if startIdx < 1 {
				startIdx = 1
			}
			var acc byte
			for i := startIdx; i <= endIdx; i++ {
				if num, ok := tbl.RawGetInt(i).(lua.LNumber); ok {
					acc ^= byte(int(num) & 0xFF)
				}
			}
			L.Push(lua.LNumber(acc))
			return 1
		},
		"crc16_modbus": func(L *lua.LState) int {
			tbl := L.CheckTable(1)
			startIdx := L.OptInt(2, 1)
			endIdx := L.OptInt(3, tbl.Len())
			if startIdx < 1 {
				startIdx = 1
			}
			crc := uint16(0xFFFF)
			for i := startIdx; i <= endIdx; i++ {
				var b byte
				if num, ok := tbl.RawGetInt(i).(lua.LNumber); ok {
					b = byte(int(num) & 0xFF)
				}
				crc ^= uint16(b)
				for bit := 0; bit < 8; bit++ {
					if crc&1 != 0 {
						crc = (crc >> 1) ^ 0xA001
					} else {
						crc >>= 1
					}
				}
			}
			L.Push(lua.LNumber(crc))
			return 1
		},
	})
	return mod
}

func luaTableToBytes(tbl *lua.LTable) ([]byte, error) {
	if tbl == nil {
		return nil, fmt.Errorf("byte table is nil")
	}
	n := tbl.Len()
	if n <= 0 {
		return nil, fmt.Errorf("byte table is empty")
	}
	if n > maxByteBufferLen {
		return nil, fmt.Errorf("byte table length %d exceeds max %d", n, maxByteBufferLen)
	}
	out := make([]byte, n)
	for i := 1; i <= n; i++ {
		v := tbl.RawGetInt(i)
		num, ok := v.(lua.LNumber)
		if !ok {
			return nil, fmt.Errorf("byte table element at index %d is not a number", i)
		}
		out[i-1] = byte(int(num) & 0xFF)
	}
	return out, nil
}

func bytesToLuaTable(L *lua.LState, data []byte) *lua.LTable {
	tbl := L.CreateTable(len(data), 0)
	for i, b := range data {
		tbl.RawSetInt(i+1, lua.LNumber(b))
	}
	return tbl
}
