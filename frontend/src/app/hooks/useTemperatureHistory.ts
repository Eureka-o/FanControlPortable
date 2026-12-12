'use client';

import { useShallow } from 'zustand/react/shallow';
import { selectTemperatureHistoryPoints, useAppStore } from '../store/app-store';

export function useTemperatureHistory() {
  const points = useAppStore(selectTemperatureHistoryPoints);
  const enabled = useAppStore((state) => state.temperatureHistoryEnabled);
  const retentionHours = useAppStore((state) => state.temperatureHistoryRetentionHours);
  const loading = useAppStore((state) => state.temperatureHistoryLoading);
  const saving = useAppStore((state) => state.temperatureHistorySaving);
  const loadTemperatureHistory = useAppStore((state) => state.loadTemperatureHistory);
  const setEnabled = useAppStore((state) => state.setTemperatureHistoryEnabled);
  const setRetentionHours = useAppStore((state) => state.setTemperatureHistoryRetentionHours);
  return {
    points,
    enabled,
    retentionHours,
    loading,
    saving,
    setEnabled,
    setRetentionHours,
    source: enabled ? 'core' as const : 'session' as const,
    reload: () => loadTemperatureHistory(true),
  };
}

export function useHistoryPowerSpoofConfig() {
  return useAppStore(useShallow(({ config }) => (
    config?.powerSpoofEnabled ? {
      cpuPowerSpoofPercent: config.cpuPowerSpoofPercent,
      cpuPowerSpoofOffsetWatts: config.cpuPowerSpoofOffsetWatts,
      gpuPowerSpoofPercent: config.gpuPowerSpoofPercent,
      gpuPowerSpoofOffsetWatts: config.gpuPowerSpoofOffsetWatts,
    } : undefined
  )));
}
