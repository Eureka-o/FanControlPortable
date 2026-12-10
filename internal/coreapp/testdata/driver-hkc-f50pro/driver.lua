-- Integration fixture for the HKC HID and Lua Host API contract used by Core.
local M = {}
local handle
local last_pwm
local smart_start_stop
local shutdown_delay
local delay_gears = { ["10"] = 0, ["30"] = 1, ["60"] = 2 }

local function send(pwm, flags, event, delay_gear)
  local lo, hi = host.bytes.split_u16le(pwm)
  local frame = host.bytes.zeros(64)
  frame[1], frame[2], frame[3], frame[4] = 0x01, lo, hi, 0x5A
  frame[5], frame[6], frame[8], frame[9] = flags, event, 0xA5, delay_gear
  frame[7] = host.bytes.sum8(frame, 2, 6)
  frame[10] = host.bytes.sum8(frame, 2, 9)
  return host.hid.set_output_report(handle, frame, 700)
end

function M.poll_telemetry()
  local report, err = host.hid.get_input_report(handle, 0x02, 64, 500)
  if not report then
    return nil, err
  end
  return {
    currentRpm = host.bytes.u16le(report[2], report[3]),
    physicalRpmValid = true,
    firmwareVersion = string.format("BL %d.%d / APP %d.%d", report[5], report[4], report[7], report[6]),
  }
end

function M.connect(endpoint, settings)
  local err
  handle, err = host.hid.open(endpoint.address)
  if not handle then
    return nil, err
  end
  M.apply_settings(settings)
  local telemetry, read_err = M.poll_telemetry()
  if not telemetry then
    return nil, read_err
  end
  return {
    displayName = "HKC F50 Pro",
    firmwareVersion = telemetry.firmwareVersion,
    initialTelemetry = telemetry,
  }
end

function M.set_target(value, unit)
  assert(unit == "percent_1000", "expected PWM in tenths of a percent")
  local pwm = value > 0 and math.min(math.max(value, 200), 1000) or 0
  local ok, err = send(pwm, smart_start_stop and 1 or 0, 0, 0)
  if ok then
    last_pwm = pwm
  end
  return ok, err
end

M.keepalive = M.set_target

function M.apply_settings(settings)
  smart_start_stop = settings.smartStartStop
  shutdown_delay = delay_gears[settings.delayOffSec]
  if last_pwm ~= nil then
    return send(last_pwm, smart_start_stop and 1 or 0, 0, 0)
  end
  return true
end

function M.on_power_event(event)
  if event == "resume" then
    if last_pwm == nil then
      return true
    end
    return send(last_pwm, smart_start_stop and 1 or 0, 3, 0)
  elseif event == "shutdown" then
    local flags = (smart_start_stop and 1 or 0) + (shutdown_delay and 2 or 0)
    return send(last_pwm or 0, flags, 1, shutdown_delay or 0)
  end
  return true
end

function M.disconnect()
  return host.hid.close(handle)
end

return M
