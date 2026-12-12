package deviceprofileexec

import (
	"context"
	"fmt"
	"strings"

	"github.com/Eureka-o/FanControlPortable/internal/deviceproto"
	"github.com/Eureka-o/FanControlPortable/internal/types"
	"tinygo.org/x/bluetooth"
)

func (e *BLEExecutor) readBRB03HeartbeatLocked(ctx context.Context) (*types.FanData, error) {
	opCtx, cancel := e.operationContext(ctx)
	defer cancel()
	var stream deviceproto.BlackSharkBRB03Framer
	for {
		body, err := e.client.ReadBLEFrame(opCtx)
		if err != nil {
			return nil, fmt.Errorf("BRB03 heartbeat: %w", err)
		}
		for _, frame := range stream.Append(body) {
			heartbeat, ok := deviceproto.ParseBlackSharkBRB03Heartbeat(frame)
			if !ok {
				continue
			}
			state := e.stateWithValues(int(heartbeat.RPM), 0, "实时转速")
			if heartbeat.PowerGood {
				state.CurrentMode = 1
			}
			state.Command = deviceproto.BlackSharkCmdStatusNotify
			state.Status = heartbeat.Status
			state.PhysicalRPM = int(heartbeat.RPM)
			state.PhysicalRPMValid = true
			e.lastState = cloneFanData(state)
			return state, nil
		}
	}
}

func verifyBRB03GAPName(device bluetooth.Device, expected string) error {
	gap, err := bluetooth.ParseUUID("00001800-0000-1000-8000-00805f9b34fb")
	if err != nil {
		return err
	}
	name, err := bluetooth.ParseUUID("00002a00-0000-1000-8000-00805f9b34fb")
	if err != nil {
		return err
	}
	services, err := device.DiscoverServices([]bluetooth.UUID{gap})
	if err != nil {
		return fmt.Errorf("discover BRB03 GAP service: %w", err)
	}
	for _, service := range services {
		chars, err := service.DiscoverCharacteristics([]bluetooth.UUID{name})
		if err != nil {
			return fmt.Errorf("discover BRB03 device name: %w", err)
		}
		for _, characteristic := range chars {
			var raw [248]byte
			n, err := characteristic.Read(raw[:])
			if err != nil {
				return fmt.Errorf("read BRB03 device name: %w", err)
			}
			if n > 0 && n <= len(raw) && strings.TrimRight(string(raw[:n]), "\x00") == expected {
				return nil
			}
		}
	}
	return fmt.Errorf("BLE GAP name did not match %q", expected)
}
