import type { types } from '../../../wailsjs/go/models';
import type { TemperatureHistoryPoint } from './temperature-history';

type PowerSpoofConfig = Pick<types.AppConfig,
  'cpuPowerSpoofPercent' | 'cpuPowerSpoofOffsetWatts' | 'gpuPowerSpoofPercent' | 'gpuPowerSpoofOffsetWatts'
>;

function spoofPower(value: number | undefined, percent: number, offset: number) {
  if (!Number.isFinite(value) || Number(value) <= 0) return value;
  const next = Number(value) * percent / 100 + offset;
  return Number.isFinite(next) ? Math.max(0, next) : value;
}

function spoofPowerSensors(sensors: types.PowerSensor[] | undefined, percent: number, offset: number) {
  return Array.isArray(sensors)
    ? sensors.map((sensor) => ({ ...sensor, value: spoofPower(sensor.value, percent, offset) ?? sensor.value }))
    : sensors;
}

function powerSpoofPair(config: PowerSpoofConfig | undefined, kind: 'cpu' | 'gpu') {
  const percentValue = kind === 'cpu' ? config?.cpuPowerSpoofPercent : config?.gpuPowerSpoofPercent;
  const offsetValue = kind === 'cpu' ? config?.cpuPowerSpoofOffsetWatts : config?.gpuPowerSpoofOffsetWatts;
  return {
    percent: Number.isFinite(Number(percentValue)) ? Number(percentValue) : 100,
    offset: Number.isFinite(Number(offsetValue)) ? Number(offsetValue) : 0,
  };
}

export function applyPowerSpoofToTemperature(
  temperature: types.TemperatureData | null,
  config: types.AppConfig,
) {
  if (!temperature || !config.powerSpoofEnabled) return temperature;
  const cpu = powerSpoofPair(config, 'cpu');
  const gpu = powerSpoofPair(config, 'gpu');
  return {
    ...temperature,
    cpuPowerWatts: spoofPower(temperature.cpuPowerWatts, cpu.percent, cpu.offset),
    gpuPowerWatts: spoofPower(temperature.gpuPowerWatts, gpu.percent, gpu.offset),
    cpuPowerSensors: spoofPowerSensors(temperature.cpuPowerSensors, cpu.percent, cpu.offset),
    gpuPowerSensors: spoofPowerSensors(temperature.gpuPowerSensors, gpu.percent, gpu.offset),
    gpuDevices: Array.isArray(temperature.gpuDevices)
      ? temperature.gpuDevices.map((device) => ({
        ...device,
        powerSensors: spoofPowerSensors(device.powerSensors, gpu.percent, gpu.offset),
      }))
      : temperature.gpuDevices,
  } as types.TemperatureData;
}

export function applyPowerSpoofToHistoryPoints(
  points: TemperatureHistoryPoint[],
  config: PowerSpoofConfig | undefined,
) {
  if (!config) return points;
  const cpu = powerSpoofPair(config, 'cpu');
  const gpu = powerSpoofPair(config, 'gpu');
  return points.map((point) => ({
    ...point,
    cpuPowerWatts: spoofPower(point.cpuPowerWatts, cpu.percent, cpu.offset),
    gpuPowerWatts: spoofPower(point.gpuPowerWatts, gpu.percent, gpu.offset),
  }));
}

export function hasHistoryCpuPower(
  points: TemperatureHistoryPoint[],
  config: PowerSpoofConfig | undefined,
  minimumWatts: number,
) {
  const cpu = powerSpoofPair(config, 'cpu');
  for (let index = points.length - 1; index >= 0; index--) {
    const raw = points[index].cpuPowerWatts;
    const power = config ? spoofPower(raw, cpu.percent, cpu.offset) : raw;
    if (Number(power || 0) >= minimumWatts) return true;
  }
  return false;
}
