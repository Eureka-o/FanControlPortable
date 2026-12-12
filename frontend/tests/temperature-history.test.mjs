import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import {
  CORE_HISTORY_LIMIT,
  HISTORY_SAMPLE_INTERVAL_MS,
  SESSION_HISTORY_LIMIT,
  SESSION_HISTORY_RETENTION_MS,
  clampHistoryRetentionHours,
  clipHistoryToRecentWindow,
  downsampleHistoryPoints,
  getHistoryWindowIndices,
  historyRetentionLimit,
  normalizeHistoryPoints,
  resolveHistoryRetentionHours,
} from '../src/app/lib/temperature-history.ts';
import { applyPowerSpoofToHistoryPoints, hasHistoryCpuPower } from '../src/app/lib/power-spoof.ts';

const powerPoint = (timestamp, cpuPowerWatts, gpuPowerWatts) => ({
  timestamp, cpuTemp: 60, gpuTemp: 55, fanRpm: 1500, cpuPowerWatts, gpuPowerWatts,
});

test('keeps the full rolling hour at the five-second core cadence', () => {
  const start = 1_800_000_000_000;
  const points = Array.from({ length: CORE_HISTORY_LIMIT + 1 }, (_, index) => ({
    timestamp: start + index * HISTORY_SAMPLE_INTERVAL_MS,
    cpuTemp: 60,
    gpuTemp: 0,
    fanRpm: 1500,
  }));

  const normalized = normalizeHistoryPoints(points);
  assert.equal(normalized.length, CORE_HISTORY_LIMIT);
  assert.equal(normalized.at(-1).timestamp - normalized[0].timestamp, 60 * 60 * 1000 - HISTORY_SAMPLE_INTERVAL_MS);
});

test('clamps selectable retention to the supported window', () => {
  assert.equal(clampHistoryRetentionHours(0), 1);
  assert.equal(clampHistoryRetentionHours(6.4), 6);
  assert.equal(clampHistoryRetentionHours(999), 24);
  assert.equal(historyRetentionLimit(3), CORE_HISTORY_LIMIT * 3);
});

test('keeps configured retention when history metadata is unavailable', () => {
  assert.equal(resolveHistoryRetentionHours(0, 6), 6);
  assert.equal(resolveHistoryRetentionHours(undefined, 12), 12);
  assert.equal(resolveHistoryRetentionHours(3, 12), 3);
});

test('keeps 5-minute session fallback and renders full retained homepage history at 600 points', () => {
  assert.equal(SESSION_HISTORY_RETENTION_MS, 5 * 60 * 1000);
  assert.equal(SESSION_HISTORY_LIMIT, 60);

  const statusSource = readFileSync(new URL('../src/app/components/DeviceStatus.tsx', import.meta.url), 'utf8');
  const panelStart = statusSource.indexOf('const TemperatureHistoryPanel = memo');
  const panelEnd = statusSource.indexOf('function resolveGpuReadMode');
  assert.ok(panelStart >= 0 && panelEnd > panelStart);
  const panelSource = statusSource.slice(panelStart, panelEnd);

  assert.match(panelSource, /applyPowerSpoofToHistoryPoints\(downsampleHistoryPoints\(retainedPoints,\s*600\), powerSpoofConfig\)/);
  assert.doesNotMatch(panelSource, /clipHistoryToRecentWindow/);
  assert.match(panelSource, /fanCurve\.history\.retention\.hours[\s\S]*?count:\s*retentionHours/);
  assert.match(statusSource, /retentionHours=\{historyRetentionHours\}/);
});

test('binary history windows include both timestamp bounds and retain the prior sampling stride', () => {
  const points = [0, 5, 5, 10, 15, 20, 20, 25].map((time, index) => powerPoint(time, index + 1));
  const [start, end] = getHistoryWindowIndices(points, 5, 20);
  assert.deepEqual([start, end], [1, 7]);
  assert.deepEqual(
    downsampleHistoryPoints(points, 3, start, end),
    downsampleHistoryPoints(points.filter(({ timestamp }) => timestamp >= 5 && timestamp <= 20), 3),
  );
  assert.deepEqual(getHistoryWindowIndices(points, 5, 5), [1, 3]);
  assert.deepEqual(getHistoryWindowIndices(points, 26, 30), [8, 8]);
  assert.deepEqual(getHistoryWindowIndices(points, -5, -1), [0, 0]);
  assert.deepEqual(getHistoryWindowIndices([], 5, 20), [0, 0]);
  assert.equal(downsampleHistoryPoints(points, 100), points);
});

test('power spoofing after history windowing and sampling gives the same displayed samples', () => {
  const points = Object.freeze([
    Object.freeze(powerPoint(0, 2, 40)),
    Object.freeze(powerPoint(5, 0)),
    Object.freeze(powerPoint(10, 20, 5)),
    Object.freeze(powerPoint(15, 10, 1)),
    Object.freeze(powerPoint(20, 4, 8)),
  ]);
  const spoof = {
    cpuPowerSpoofPercent: 150, cpuPowerSpoofOffsetWatts: -4,
    gpuPowerSpoofPercent: 50, gpuPowerSpoofOffsetWatts: 2,
  };
  const select = (history) => downsampleHistoryPoints(clipHistoryToRecentWindow(history, 15), 2);
  const display = applyPowerSpoofToHistoryPoints(select(points), spoof);
  assert.deepEqual(display, select(applyPowerSpoofToHistoryPoints(points, spoof)));
  assert.deepEqual(display.map(({ cpuPowerWatts, gpuPowerWatts }) => [cpuPowerWatts, gpuPowerWatts]), [
    [0, undefined], [11, 2.5], [2, 6],
  ]);
  assert.equal(points[3].cpuPowerWatts, 10);
  assert.equal(applyPowerSpoofToHistoryPoints(points, undefined), points);
});

test('monitor availability uses transformed watts across the entire retained history', () => {
  const points = [powerPoint(0, 0.04), powerPoint(65_000, 0), powerPoint(125_000)];
  const spoof = { cpuPowerSpoofPercent: 200, cpuPowerSpoofOffsetWatts: 0 };
  const latestMinute = clipHistoryToRecentWindow(points, 60_000);
  assert.equal(hasHistoryCpuPower(latestMinute, spoof, 0.05), false);
  assert.equal(hasHistoryCpuPower(points, spoof, 0.05), true);
  assert.equal(hasHistoryCpuPower(points, undefined, 0.05), false);
  assert.equal(hasHistoryCpuPower(points, { ...spoof, cpuPowerSpoofOffsetWatts: -1 }, 0.05), false);
});

test('hydrates and syncs persisted temperatureHistoryEnabled without locking init on error', () => {
  const storeSource = readFileSync(new URL('../src/app/store/app-store.ts', import.meta.url), 'utf8');
  assert.match(storeSource, /initializeApp:[\s\S]*?temperatureHistoryEnabled:\s*typeof appConfig\.temperatureHistoryEnabled === 'boolean'/);
  assert.match(storeSource, /setConfig:[\s\S]*?temperatureHistoryEnabled/);
  assert.match(storeSource, /resyncCore:[\s\S]*?loadTemperatureHistory\(true\)/);

  const loadStart = storeSource.indexOf('loadTemperatureHistory: async');
  const loadCatchStart = storeSource.indexOf('} catch {', loadStart);
  const loadFinallyStart = storeSource.indexOf('} finally {', loadCatchStart);
  assert.ok(loadStart >= 0 && loadCatchStart > loadStart && loadFinallyStart > loadCatchStart);
  const loadCatch = storeSource.slice(loadCatchStart, loadFinallyStart);
  assert.doesNotMatch(loadCatch, /temperatureHistoryEnabled:\s*false/);
  assert.doesNotMatch(loadCatch, /temperatureHistoryInitialized:\s*true/);
});
