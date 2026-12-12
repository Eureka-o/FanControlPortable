'use client';

import React, { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import dynamic from 'next/dynamic';
import { ArrowDown, ArrowUp, GripVertical, History, Settings2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import clsx from 'clsx';
import { useHistoryPowerSpoofConfig, useTemperatureHistory } from '../hooks/useTemperatureHistory';
import { HISTORY_SERIES_ORDER, HISTORY_TIMELINE_EVENT_ORDER, useHistoryDisplayPreferences } from '../hooks/useHistoryDisplayPreferences';
import { useLocale } from '../lib/i18n';
import { fanSpeedUnitLabel, getFanSpeedTicks, type FanSpeedUnit } from '../lib/fan-speed';
import { applyPowerSpoofToHistoryPoints } from '../lib/power-spoof';
import { downsampleHistoryPoints, getHistoryWindowIndices, HISTORY_RETENTION_HOUR_OPTIONS, type HistorySeriesKey, type TemperatureHistoryPoint } from '../lib/temperature-history';
import { useAppStore } from '../store/app-store';
import { Button, Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, Select, ToggleSwitch } from './ui/index';
import { DEFAULT_CURVE_TEMPERATURE_RANGE, FAN_CURVE_TEMP_STEP, TIMELINE_EVENT_COLORS, formatPowerValue, formatSpeedValue, normalizeSpeedValue } from './fan-curve-chart-shared';
import type { HistorySeriesMeta, HistoryStatisticsData, HistoryStatisticsMarker } from './fan-curve-charts';

const MIN_VALID_POWER_WATTS = 0.05;

function getAvailableTotalPowerWatts(point: TemperatureHistoryPoint) {
  const rawCpu = Number(point.cpuPowerWatts || 0);
  const rawGpu = Number(point.gpuPowerWatts || 0);
  const cpu = Number.isFinite(rawCpu) && rawCpu >= MIN_VALID_POWER_WATTS ? rawCpu : 0;
  const gpu = Number.isFinite(rawGpu) && rawGpu >= MIN_VALID_POWER_WATTS ? rawGpu : 0;
  const total = cpu + gpu;
  return total >= MIN_VALID_POWER_WATTS ? Math.round(total * 10) / 10 : undefined;
}

const CPU_TEMP_STROKE = 'var(--chart-cpu-temperature)';
const GPU_TEMP_STROKE = 'var(--chart-gpu-temperature)';
const FAN_SPEED_STROKE = 'var(--chart-fan-speed)';
const CPU_POWER_STROKE = 'var(--chart-cpu-power)';
const GPU_POWER_STROKE = 'var(--chart-gpu-power)';
const TOTAL_POWER_STROKE = 'var(--chart-primary)';

const HISTORY_SERIES_DATA_KEY: Record<HistorySeriesKey, 'cpuTemp' | 'gpuTemp' | 'fanRpm' | 'cpuPowerWatts' | 'gpuPowerWatts' | 'totalPowerWatts'> = {
  cpu: 'cpuTemp',
  gpu: 'gpuTemp',
  fan: 'fanRpm',
  cpuPower: 'cpuPowerWatts',
  gpuPower: 'gpuPowerWatts',
  totalPower: 'totalPowerWatts',
};

const HISTORY_SERIES_AXIS: Record<HistorySeriesKey, 'temp' | 'fan' | 'power'> = {
  cpu: 'temp',
  gpu: 'temp',
  fan: 'fan',
  cpuPower: 'power',
  gpuPower: 'power',
  totalPower: 'power',
};

function formatHistoryDateTime(timestamp: number, locale: string) {
  return new Date(timestamp).toLocaleTimeString(locale, {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

const HistoryThermalChart = dynamic(() => import('./fan-curve-charts').then((mod) => mod.HistoryThermalChart), { ssr: false, loading: () => null });
const HistoryPowerChart = dynamic(() => import('./fan-curve-charts').then((mod) => mod.HistoryPowerChart), { ssr: false, loading: () => null });

const EMPTY_HISTORY_POINTS: TemperatureHistoryPoint[] = [];
const DEFAULT_HISTORY_SPEED_RANGE = { min: 0, max: 100, ticks: getFanSpeedTicks(0, 100) };
const HISTORY_DISPLAY_MAX_POINTS = 600;

interface FanCurveHistoryProps {
  isConnected?: boolean;
  fanData?: { telemetryUnit?: string; physicalRpmValid?: boolean } | null;
  speedUnit?: FanSpeedUnit;
  speedRange?: { min: number; max: number; ticks: number[] };
  temperatureRange?: { min: number; max: number; ticks: number[] };
  sectionRef?: React.RefObject<HTMLElement | null>;
  onDisplayDialogOpenChange?: (open: boolean) => void;
}

export const FanCurveHistory = memo(function FanCurveHistory({
  isConnected = false,
  fanData,
  speedUnit = 'percent',
  speedRange = DEFAULT_HISTORY_SPEED_RANGE,
  temperatureRange = DEFAULT_CURVE_TEMPERATURE_RANGE,
  sectionRef,
  onDisplayDialogOpenChange,
}: FanCurveHistoryProps) {
  const { t } = useTranslation();
  const { locale } = useLocale();
  const monitorOnlyActive = useAppStore((state) => state.monitorOnlyActive);
  const timelineEvents = useAppStore((state) => state.timelineEvents);
  const powerSpoofConfig = useHistoryPowerSpoofConfig();
  const storeFanTelemetryUnit = useAppStore((state) => monitorOnlyActive ? '' : state.fanData?.telemetryUnit ?? '');
  const storeFanPhysicalValid = useAppStore((state) => !monitorOnlyActive && Boolean(state.fanData?.physicalRpmValid));
  const localSectionRef = useRef<HTMLElement>(null);
  const historyDetailsRef = sectionRef ?? localSectionRef;

  const [historyDisplayDialogOpen, setHistoryDisplayDialogOpen] = useState(false);
  const changeHistoryDisplayDialog = (open: boolean) => {
    setHistoryDisplayDialogOpen(open);
    onDisplayDialogOpenChange?.(open);
  };
  const [historyChartsReady, setHistoryChartsReady] = useState(false);
  const [historyZoomDomain, setHistoryZoomDomain] = useState<[number, number] | null>(null);
  const [historyZoomSelect, setHistoryZoomSelect] = useState<{ start: number; end: number } | null>(null);
  const [draggedHistorySeries, setDraggedHistorySeries] = useState<HistorySeriesKey | null>(null);
  const {
    orderedSeries,
    seriesVisibility: historySeriesVisibility,
    homeSeriesVisibility,
    toggleSeriesVisible,
    toggleHomeSeriesVisible,
    moveSeries,
    reorderSeries,
    resetPreferences: resetHistoryDisplayPreferences,
    showStatistics: historyShowStatistics,
    setShowStatistics: setHistoryShowStatistics,
    splitTooltipByChart: historySplitTooltipByChart,
    setSplitTooltipByChart: setHistorySplitTooltipByChart,
    showTimelineEvents: historyShowTimelineEvents,
    setShowTimelineEvents: setHistoryShowTimelineEvents,
    timelineEventVisibility: historyTimelineEventVisibility,
    toggleTimelineEventVisible,
  } = useHistoryDisplayPreferences();
  const historySeriesItemRefs = useRef<Partial<Record<HistorySeriesKey, HTMLDivElement>>>({});
  const historySeriesDragRef = useRef<{ key: HistorySeriesKey; target?: HistorySeriesKey; placement?: 'before' | 'after' } | null>(null);
  const historySeriesDragCleanupRef = useRef<(() => void) | null>(null);

  const isSplitDomainHistoryTelemetry = useMemo(() => {
    if (speedUnit !== 'percent') return false;
    const rawTelemetry = (fanData?.telemetryUnit || storeFanTelemetryUnit).trim().toLowerCase();
    return rawTelemetry === 'rpm' || Boolean(fanData?.physicalRpmValid) || storeFanPhysicalValid;
  }, [fanData?.physicalRpmValid, fanData?.telemetryUnit, speedUnit, storeFanPhysicalValid, storeFanTelemetryUnit]);
  const historyFanUnit: FanSpeedUnit = isSplitDomainHistoryTelemetry ? 'rpm' : speedUnit;
  const historyFanUnitSuffix = fanSpeedUnitLabel(historyFanUnit);

  const {
    points: temperatureHistory,
    enabled: temperatureHistoryEnabled,
    saving: temperatureHistorySaving,
    setEnabled: setTemperatureHistoryEnabled,
    retentionHours: historyRetentionHours,
    setRetentionHours: setHistoryRetentionHours,
  } = useTemperatureHistory();

  const historyFanSpeedRange = useMemo(() => {
    if (monitorOnlyActive || !isSplitDomainHistoryTelemetry) {
      return speedRange;
    }
    let maxObserved = 0;
    for (const pt of temperatureHistory) {
      const val = Number(pt.fanRpm || 0);
      if (Number.isFinite(val) && val > maxObserved) {
        maxObserved = val;
      }
    }
    const maxRpm = Math.max(4000, Math.ceil(maxObserved / 500) * 500);
    return {
      min: 0,
      max: maxRpm,
      ticks: getFanSpeedTicks(0, maxRpm),
    };
  }, [isSplitDomainHistoryTelemetry, monitorOnlyActive, speedRange, temperatureHistory]);

  useEffect(() => {
    setHistoryZoomSelect(null);
    setHistoryZoomDomain(null);
  }, [isConnected, temperatureHistoryEnabled]);

  useEffect(() => {
    if (historyChartsReady) return;
    if (typeof IntersectionObserver === 'undefined') {
      setHistoryChartsReady(true);
      return;
    }
    if (!historyDetailsRef.current) return;

    const observer = new IntersectionObserver(([entry]) => {
      if (!entry?.isIntersecting) return;
      setHistoryChartsReady(true);
      observer.disconnect();
    }, { rootMargin: '360px 0px' });
    observer.observe(historyDetailsRef.current);
    return () => observer.disconnect();
  }, [historyChartsReady, historyDetailsRef]);

  // 首帧后趁空闲预取 recharts 图表分包（fan-curve-charts），用户打开曲线页/历史图前把 chunk 拉热，
  // dynamic 挂载零等待；失败静默吞掉（各图表的 loading 兜底为 null，不影响页面其余部分）。
  useEffect(() => {
    const prefetchFanCurveCharts = () => {
      void import('./fan-curve-charts').catch(() => {});
    };
    if (typeof window.requestIdleCallback === 'function') {
      const idleId = window.requestIdleCallback(prefetchFanCurveCharts, { timeout: 1500 });
      return () => window.cancelIdleCallback(idleId);
    }
    const timer = window.setTimeout(prefetchFanCurveCharts, 1500);
    return () => window.clearTimeout(timer);
  }, []);

  const historySummaryPoints = useMemo(
    () => applyPowerSpoofToHistoryPoints(downsampleHistoryPoints(temperatureHistory, HISTORY_DISPLAY_MAX_POINTS), powerSpoofConfig),
    [powerSpoofConfig, temperatureHistory],
  );

  const historySummary = useMemo(() => {
    let cpuPeak = 0;
    let gpuPeak = 0;
    let fanPeak = 0;
    let cpuPowerPeak = 0;
    let gpuPowerPeak = 0;
    let cpuSum = 0;
    let gpuSum = 0;
    let fanSum = 0;
    let cpuPowerSum = 0;
    let gpuPowerSum = 0;
    let cpuCount = 0;
    let gpuCount = 0;
    let fanCount = 0;
    let cpuPowerCount = 0;
    let gpuPowerCount = 0;

    for (const point of historySummaryPoints) {
      if (point.cpuTemp > 0) {
        cpuPeak = Math.max(cpuPeak, point.cpuTemp);
        cpuSum += point.cpuTemp;
        cpuCount += 1;
      }
      if (point.gpuTemp > 0) {
        gpuPeak = Math.max(gpuPeak, point.gpuTemp);
        gpuSum += point.gpuTemp;
        gpuCount += 1;
      }
      const rawFan = Number(point.fanRpm || 0);
      if (rawFan > 0) {
        const fan = normalizeSpeedValue(rawFan, historyFanSpeedRange.min, historyFanSpeedRange.max);
        fanPeak = Math.max(fanPeak, fan);
        fanSum += fan;
        fanCount += 1;
      }
      const cpuPower = Number(point.cpuPowerWatts || 0);
      if (Number.isFinite(cpuPower) && cpuPower >= MIN_VALID_POWER_WATTS) {
        cpuPowerPeak = Math.max(cpuPowerPeak, cpuPower);
        cpuPowerSum += cpuPower;
        cpuPowerCount += 1;
      }
      const gpuPower = Number(point.gpuPowerWatts || 0);
      if (Number.isFinite(gpuPower) && gpuPower >= MIN_VALID_POWER_WATTS) {
        gpuPowerPeak = Math.max(gpuPowerPeak, gpuPower);
        gpuPowerSum += gpuPower;
        gpuPowerCount += 1;
      }
    }
    const average = (sum: number, count: number) => count > 0 ? Math.round(sum / count) : 0;

    return {
      cpuPeak: Number(formatSpeedValue(cpuPeak)),
      cpuAverage: average(cpuSum, cpuCount),
      gpuPeak: Number(formatSpeedValue(gpuPeak)),
      gpuAverage: average(gpuSum, gpuCount),
      fanPeak,
      fanAverage: average(fanSum, fanCount),
      cpuPowerPeak,
      cpuPowerAverage: average(cpuPowerSum, cpuPowerCount),
      gpuPowerPeak,
      gpuPowerAverage: average(gpuPowerSum, gpuPowerCount),
    };
  }, [historyFanSpeedRange.max, historyFanSpeedRange.min, historySummaryPoints]);

  const historyDisplayPoints = useMemo(() => {
    if (!historyChartsReady) return EMPTY_HISTORY_POINTS;
    if (!historyZoomDomain) return historySummaryPoints;
    const [start, end] = getHistoryWindowIndices(temperatureHistory, ...historyZoomDomain);
    if (end - start < 2) return historySummaryPoints;
    const samples = downsampleHistoryPoints(temperatureHistory, HISTORY_DISPLAY_MAX_POINTS, start, end);
    return applyPowerSpoofToHistoryPoints(samples, powerSpoofConfig);
  }, [historyChartsReady, historySummaryPoints, historyZoomDomain, powerSpoofConfig, temperatureHistory]);

  const historyChartStats = useMemo(() => {
    let maxPower = 0;
    const data = historyDisplayPoints.map((point) => {
      const rawCpuPowerWatts = Number(point.cpuPowerWatts || 0);
      const rawGpuPowerWatts = Number(point.gpuPowerWatts || 0);
      const cpuPowerWatts = Number.isFinite(rawCpuPowerWatts) && rawCpuPowerWatts >= MIN_VALID_POWER_WATTS ? rawCpuPowerWatts : 0;
      const gpuPowerWatts = Number.isFinite(rawGpuPowerWatts) && rawGpuPowerWatts >= MIN_VALID_POWER_WATTS ? rawGpuPowerWatts : 0;
      const totalPowerWatts = getAvailableTotalPowerWatts(point);
      if (historySeriesVisibility.cpuPower) {
        maxPower = Math.max(maxPower, cpuPowerWatts);
      }
      if (historySeriesVisibility.gpuPower) {
        maxPower = Math.max(maxPower, gpuPowerWatts);
      }
      if (historySeriesVisibility.totalPower) {
        maxPower = Math.max(maxPower, totalPowerWatts || 0);
      }
      const rawFanRpm = Number(point.fanRpm || 0);
      return {
        ...point,
        cpuTemp: point.cpuTemp > 0 ? point.cpuTemp : undefined,
        gpuTemp: point.gpuTemp > 0 ? point.gpuTemp : undefined,
        fanRpm: rawFanRpm > 0 ? normalizeSpeedValue(rawFanRpm, historyFanSpeedRange.min, historyFanSpeedRange.max) : undefined,
        cpuPowerWatts: cpuPowerWatts >= MIN_VALID_POWER_WATTS ? Math.round(cpuPowerWatts * 10) / 10 : undefined,
        gpuPowerWatts: gpuPowerWatts >= MIN_VALID_POWER_WATTS ? Math.round(gpuPowerWatts * 10) / 10 : undefined,
        totalPowerWatts,
      };
    });

    const powerMax = maxPower > 0 ? Math.max(20, Math.ceil((maxPower + 10) / 10) * 10) : 20;

    return {
      data,
      powerMax,
      hasPower: maxPower > 0,
    };
  }, [historyDisplayPoints, historyFanSpeedRange.max, historyFanSpeedRange.min, historySeriesVisibility.cpuPower, historySeriesVisibility.gpuPower, historySeriesVisibility.totalPower]);
  const zoomedHistoryChartData = historyChartStats.data;
  const historyPowerMax = historyChartStats.powerMax;
  const historyHasPower = historyChartStats.hasPower;
  const historySeriesMeta = useMemo<HistorySeriesMeta[]>(() => {
    const meta: Record<HistorySeriesKey, HistorySeriesMeta> = {
      cpu: { key: 'cpu', label: t('fanCurve.history.series.cpu'), color: CPU_TEMP_STROKE, dataKey: HISTORY_SERIES_DATA_KEY.cpu, axisId: HISTORY_SERIES_AXIS.cpu },
      gpu: { key: 'gpu', label: t('fanCurve.history.series.gpu'), color: GPU_TEMP_STROKE, dataKey: HISTORY_SERIES_DATA_KEY.gpu, axisId: HISTORY_SERIES_AXIS.gpu },
      fan: { key: 'fan', label: t('fanCurve.history.series.fan'), color: FAN_SPEED_STROKE, dataKey: HISTORY_SERIES_DATA_KEY.fan, axisId: HISTORY_SERIES_AXIS.fan },
      cpuPower: { key: 'cpuPower', label: t('fanCurve.history.series.cpuPower'), color: CPU_POWER_STROKE, dataKey: HISTORY_SERIES_DATA_KEY.cpuPower, axisId: HISTORY_SERIES_AXIS.cpuPower },
      gpuPower: { key: 'gpuPower', label: t('fanCurve.history.series.gpuPower'), color: GPU_POWER_STROKE, dataKey: HISTORY_SERIES_DATA_KEY.gpuPower, axisId: HISTORY_SERIES_AXIS.gpuPower },
      totalPower: { key: 'totalPower', label: t('fanCurve.history.series.totalPower'), color: TOTAL_POWER_STROKE, dataKey: HISTORY_SERIES_DATA_KEY.totalPower, axisId: HISTORY_SERIES_AXIS.totalPower },
    };
    return orderedSeries
      .filter((key) => !(monitorOnlyActive && key === 'fan'))
      .map((key) => meta[key])
      .filter(Boolean);
  }, [locale, monitorOnlyActive, orderedSeries, t]);
  // 图表子组件只收“当前可见”的系列数组：可见性切换才变化，遥测节拍保持引用稳定。
  const visibleThermalSeries = useMemo(
    () => historySeriesMeta.filter((series) => series.axisId !== 'power' && historySeriesVisibility[series.key]),
    [historySeriesMeta, historySeriesVisibility],
  );
  const visiblePowerSeries = useMemo(
    () => historySeriesMeta.filter((series) => series.axisId === 'power' && historySeriesVisibility[series.key]),
    [historySeriesMeta, historySeriesVisibility],
  );
  const historyStatistics = useMemo<HistoryStatisticsData>(() => {
    const values: Partial<Record<HistorySeriesKey, { min: number; max: number; average: number; minTimestamps: number[]; maxTimestamps: number[] }>> = {};
    const seriesWithData = historySeriesMeta.filter((series) => {
      if (!historySeriesVisibility[series.key]) {
        return false;
      }
      let count = 0;
      let sum = 0;
      let min = Number.POSITIVE_INFINITY;
      let max = Number.NEGATIVE_INFINITY;
      let minTimestamps: number[] = [];
      let maxTimestamps: number[] = [];
      for (const point of zoomedHistoryChartData) {
        const value = Number(point[series.dataKey] ?? 0);
        if (!Number.isFinite(value) || value <= 0) {
          continue;
        }
        count += 1;
        sum += value;
        if (value < min) {
          min = value;
          minTimestamps = [point.timestamp];
        } else if (value === min) {
          minTimestamps.push(point.timestamp);
        }
        if (value > max) {
          max = value;
          maxTimestamps = [point.timestamp];
        } else if (value === max) {
          maxTimestamps.push(point.timestamp);
        }
      }
      if (count === 0) {
        return false;
      }
      values[series.key] = {
        min,
        max,
        average: Math.round((sum / count) * 10) / 10,
        minTimestamps,
        maxTimestamps,
      };
      return true;
    });

    return {
      values,
      thermalSeries: seriesWithData.filter((series) => series.axisId !== 'power'),
      powerSeries: seriesWithData.filter((series) => series.axisId === 'power'),
    };
  }, [historySeriesMeta, historySeriesVisibility, zoomedHistoryChartData]);
  const historyRightTimestamp = zoomedHistoryChartData[zoomedHistoryChartData.length - 1]?.timestamp ?? 0;
  // 统计标线（max/min/average）改为返回纯数据描述符：ReferenceLine/ReferenceDot 元素由
  // fan-curve-charts 创建，主包因此不需要任何 recharts 运行时引用。
  // 判定门槛、取值、格式化、key 规则与原先完全一致；label 文案在这里算好随描述符传下去。
  const renderHistoryStatistics = useCallback((series: HistorySeriesMeta | undefined, yAxisId: 'temp' | 'fan' | 'power', showStatisticsForSingleSeries = true): HistoryStatisticsMarker[] | null => {
    if (!historyShowStatistics || !showStatisticsForSingleSeries || !series) {
      return null;
    }
    const statistics = historyStatistics.values[series.key];
    if (!statistics) {
      return null;
    }
    const formatValue = (value: number) => series.axisId === 'power'
      ? formatPowerValue(value)
      : formatSpeedValue(value);
    const entries = [
      { key: 'max', value: statistics.max, timestamps: statistics.maxTimestamps, color: 'var(--chart-stat-max)', opacity: 0.9 },
      { key: 'min', value: statistics.min, timestamps: statistics.minTimestamps, color: 'var(--chart-stat-min)', opacity: 0.72 },
      { key: 'average', value: statistics.average, timestamps: [], color: 'var(--chart-stat-average)', opacity: 0.82 },
    ] as const;
    return entries.flatMap(({ key, value, timestamps, color, opacity }) => {
      const leftmostTimestamp = timestamps[0] ?? 0;
      const emphasizedTimestamps = timestamps.slice(0, 1);
      return [
        {
          kind: 'line',
          key: `${series.key}-${key}`,
          yAxisId,
          y: key === 'average' ? value : undefined,
          segment: key === 'average' ? undefined : [
            { x: leftmostTimestamp, y: value },
            { x: historyRightTimestamp, y: value },
          ],
          stroke: color,
          strokeOpacity: opacity,
          statKey: key,
          labelText: `${t(`fanCurve.history.statistics.${key}`)} ${formatValue(value)}`,
        } satisfies HistoryStatisticsMarker,
        ...emphasizedTimestamps.map((timestamp) => ({
          kind: 'dot',
          key: `${series.key}-${key}-point-${timestamp}`,
          yAxisId,
          x: timestamp,
          y: value,
          fill: color,
        } satisfies HistoryStatisticsMarker)),
      ];
    });
  }, [historyRightTimestamp, historyShowStatistics, historyStatistics.values, t]);
  const handleHistoryZoomMouseDown = useCallback((state: { activeLabel?: string | number } | null) => {
    if (state?.activeLabel == null) {
      return;
    }
    const timestamp = Number(state.activeLabel);
    if (!Number.isFinite(timestamp)) {
      return;
    }
    setHistoryZoomSelect({ start: timestamp, end: timestamp });
  }, []);
  const handleHistoryZoomMouseMove = useCallback((state: { activeLabel?: string | number } | null) => {
    if (state?.activeLabel == null) {
      return;
    }
    const timestamp = Number(state.activeLabel);
    if (!Number.isFinite(timestamp)) {
      return;
    }
    setHistoryZoomSelect((current) => current ? { ...current, end: timestamp } : current);
  }, []);
  const handleHistoryZoomMouseUp = useCallback(() => {
    setHistoryZoomSelect((selection) => {
      if (selection) {
        const from = Math.min(selection.start, selection.end);
        const to = Math.max(selection.start, selection.end);
        // 采样数按原始全窗数据计（与显示切片无关），保证小范围缩放的判定不变。
        const [start, end] = getHistoryWindowIndices(temperatureHistory, from, to);
        if (end - start >= 2) {
          setHistoryZoomDomain([from, to]);
        }
      }
      return null;
    });
  }, [temperatureHistory]);
  const resetHistoryZoom = useCallback(() => {
    setHistoryZoomSelect(null);
    setHistoryZoomDomain(null);
  }, []);
  const historyZoomSelectionBounds = useMemo(
    () => (historyZoomSelect && historyZoomSelect.start !== historyZoomSelect.end
      ? [Math.min(historyZoomSelect.start, historyZoomSelect.end), Math.max(historyZoomSelect.start, historyZoomSelect.end)] as const
      : null),
    [historyZoomSelect],
  );
  // 温度副轴只显示每 4 格一个刻度；useMemo 稳住数组引用，避免子组件 memo 失效。
  const historyTempTicks = useMemo(
    () => temperatureRange.ticks.filter((value) => value === temperatureRange.max || (value - temperatureRange.min) % (FAN_CURVE_TEMP_STEP * 4) === 0),
    [temperatureRange],
  );
  const visibleTimelineEvents = useMemo(() => {
    const firstTimestamp = zoomedHistoryChartData[0]?.timestamp ?? 0;
    const lastTimestamp = zoomedHistoryChartData[zoomedHistoryChartData.length - 1]?.timestamp ?? firstTimestamp;
    if (!historyShowTimelineEvents || !firstTimestamp) return [];
    return timelineEvents.filter((event) => (
      !(monitorOnlyActive && (event.type === 'disconnect' || event.type === 'reconnect'))
      &&
      historyTimelineEventVisibility[event.type]
      && event.timestamp >= firstTimestamp
      && event.timestamp <= lastTimestamp
    )).slice(-12);
  }, [historyShowTimelineEvents, historyTimelineEventVisibility, monitorOnlyActive, timelineEvents, zoomedHistoryChartData]);
  const historyTimelineAxisId = monitorOnlyActive ? 'temp' : 'fan';
  const historyTimeDomain = useMemo<[number, number]>(() => {
    const firstTimestamp = zoomedHistoryChartData[0]?.timestamp ?? 0;
    const lastSampleTimestamp = zoomedHistoryChartData[zoomedHistoryChartData.length - 1]?.timestamp ?? firstTimestamp;
    const lastEventTimestamp = visibleTimelineEvents[visibleTimelineEvents.length - 1]?.timestamp ?? firstTimestamp;
    return [firstTimestamp, Math.max(firstTimestamp + 1, lastSampleTimestamp, lastEventTimestamp)];
  }, [visibleTimelineEvents, zoomedHistoryChartData]);
  const timelineEventLayout = useMemo(() => {
    const [firstTimestamp, lastTimestamp] = historyTimeDomain;
    const range = Math.max(1, lastTimestamp - firstTimestamp);
    const minGap = range * 0.07;
    const rowLastTimestamps: number[] = [];
    return visibleTimelineEvents.map((event) => {
      let row = rowLastTimestamps.findIndex((timestamp) => event.timestamp - timestamp >= minGap);
      if (row === -1) {
        row = rowLastTimestamps.length < 4
          ? rowLastTimestamps.length
          : rowLastTimestamps.reduce((best, timestamp, index) => (timestamp < rowLastTimestamps[best] ? index : best), 0);
      }
      rowLastTimestamps[row] = event.timestamp;
      return { event, row, anchorEnd: (event.timestamp - firstTimestamp) / range > 0.55 };
    });
  }, [historyTimeDomain, visibleTimelineEvents]);

  const showHistoryPowerChart = historyHasPower && (historySeriesVisibility.cpuPower || historySeriesVisibility.gpuPower || historySeriesVisibility.totalPower);

  const renderHistoryTooltip = useCallback(({ active, label, payload }: any, chartScope?: 'thermal' | 'power') => {
    const point = payload?.[0]?.payload;
    if (!active || !point) {
      return null;
    }

    const rows = historySeriesMeta.flatMap((series) => {
      if (!historySeriesVisibility[series.key]) {
        return [];
      }
      if (historySplitTooltipByChart && chartScope) {
        if (chartScope === 'thermal' && series.axisId === 'power') {
          return [];
        }
        if (chartScope === 'power' && series.axisId !== 'power') {
          return [];
        }
      }
      const numericValue = Number(formatSpeedValue(Number(point[series.dataKey] ?? 0)));
      if (!Number.isFinite(numericValue) || numericValue <= 0) {
        return [];
      }
      const value = series.key === 'fan'
        ? `${formatSpeedValue(numericValue)}${historyFanUnitSuffix}`
        : series.axisId === 'power'
          ? `${formatPowerValue(numericValue)} W`
          : `${numericValue} °C`;
      return [{ key: series.key, label: series.label, value, color: series.color }];
    });

    if (rows.length === 0) {
      return null;
    }

    return (
      <div
        className="rounded-lg border px-3 py-2 text-sm shadow-lg"
        style={{
          backgroundColor: 'var(--chart-tooltip-bg)',
          borderColor: 'var(--chart-tooltip-border)',
          boxShadow: 'var(--chart-tooltip-shadow)',
          color: 'var(--chart-tooltip-text)',
        }}
      >
        <div className="mb-2 font-semibold">{formatHistoryDateTime(Number(label), locale)}</div>
        <div className="space-y-1.5">
          {rows.map((row) => (
            <div key={row.key} className="flex items-center gap-2">
              <span className="h-2 w-2 rounded-full" style={{ backgroundColor: row.color }} />
              <span>{row.label}：{row.value}</span>
            </div>
          ))}
        </div>
      </div>
    );
  }, [historyFanUnitSuffix, historySeriesMeta, historySeriesVisibility, historySplitTooltipByChart, locale]);

  const renderThermalHistoryTooltip = useCallback(
    (props: any) => renderHistoryTooltip(props, 'thermal'),
    [renderHistoryTooltip],
  );
  const renderPowerHistoryTooltip = useCallback(
    (props: any) => renderHistoryTooltip(props, 'power'),
    [renderHistoryTooltip],
  );

  const handleHistorySeriesPointerDown = useCallback((event: React.PointerEvent<HTMLButtonElement>, key: HistorySeriesKey) => {
    if (event.pointerType === 'mouse' && event.button !== 0) {
      return;
    }

    historySeriesDragCleanupRef.current?.();
    event.preventDefault();
    event.stopPropagation();
    setDraggedHistorySeries(key);
    historySeriesDragRef.current = { key };

    // Avoid native HTML drag previews in WebView2; they repaint translucent shadows and feel jumpy.
    const handlePointerMove = (moveEvent: PointerEvent) => {
      const dragState = historySeriesDragRef.current;
      if (!dragState) {
        return;
      }

      for (const series of historySeriesMeta) {
        if (series.key === dragState.key) {
          continue;
        }

        const element = historySeriesItemRefs.current[series.key];
        if (!element) {
          continue;
        }

        const rect = element.getBoundingClientRect();
        if (moveEvent.clientY < rect.top || moveEvent.clientY > rect.bottom) {
          continue;
        }

        const placement = moveEvent.clientY > rect.top + rect.height / 2 ? 'after' : 'before';
        if (dragState.target === series.key && dragState.placement === placement) {
          return;
        }

        historySeriesDragRef.current = { key: dragState.key, target: series.key, placement };
        reorderSeries(dragState.key, series.key, placement);
        return;
      }
    };

    const cleanup = () => {
      window.removeEventListener('pointermove', handlePointerMove);
      window.removeEventListener('pointerup', handlePointerEnd);
      window.removeEventListener('pointercancel', handlePointerEnd);
      if (historySeriesDragCleanupRef.current === cleanup) {
        historySeriesDragCleanupRef.current = null;
      }
    };

    const handlePointerEnd = () => {
      historySeriesDragRef.current = null;
      setDraggedHistorySeries(null);
      cleanup();
    };

    window.addEventListener('pointermove', handlePointerMove);
    window.addEventListener('pointerup', handlePointerEnd);
    window.addEventListener('pointercancel', handlePointerEnd);
    historySeriesDragCleanupRef.current = cleanup;
  }, [historySeriesMeta, reorderSeries]);

  useEffect(() => () => historySeriesDragCleanupRef.current?.(), []);

  return (
    <section ref={historyDetailsRef} data-theme-card="curve-history" className="rounded-2xl border border-border/70 bg-card p-4 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <History className="h-4 w-4 text-primary" />
          <div>
            <div className="text-sm font-medium text-foreground">
              {monitorOnlyActive ? t('deviceStatus.monitorOnly.historyTitle') : t('fanCurve.history.detailsTitle')}
            </div>
            <div className="text-xs text-muted-foreground">
              {monitorOnlyActive ? t('deviceStatus.monitorOnly.historyDescription') : t('fanCurve.history.detailsDescription')}
            </div>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2.5">
          <div className="flex items-center gap-2">
            <span className="text-xs text-muted-foreground">{t('fanCurve.history.retention.label')}</span>
            <Select
              value={historyRetentionHours}
              onChange={(value) => { void setHistoryRetentionHours(Number(value)); }}
              disabled={temperatureHistorySaving || !temperatureHistoryEnabled}
              size="sm"
              className="min-w-28"
              triggerClassName="h-8 rounded-lg px-3 text-xs"
              options={HISTORY_RETENTION_HOUR_OPTIONS.map((hours) => ({
                value: hours,
                label: t('fanCurve.history.retention.hours', { count: hours }),
              }))}
            />
          </div>
          <ToggleSwitch
            enabled={temperatureHistoryEnabled}
            onChange={setTemperatureHistoryEnabled}
            loading={temperatureHistorySaving}
            label={temperatureHistorySaving ? t('fanCurve.history.saving') : t('fanCurve.history.backgroundRecording')}
            size="sm"
            color="blue"
          />
          {temperatureHistory.length > 0 && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              icon={<Settings2 className="h-3.5 w-3.5" />}
              className="h-8 rounded-lg px-2.5 text-xs"
              onClick={() => changeHistoryDisplayDialog(true)}
            >
              {t('fanCurve.history.displaySettings')}
            </Button>
          )}
        </div>
      </div>

      {temperatureHistory.length === 0 ? (
        <div className="rounded-xl border border-dashed border-border/70 bg-background/35 px-4 py-8 text-center text-sm text-muted-foreground">
          {temperatureHistoryEnabled ? t('fanCurve.history.emptyEnabled') : t('fanCurve.history.emptyDisabled')}
        </div>
      ) : (
        <>
          <div className={clsx('grid grid-cols-2 gap-3', monitorOnlyActive ? 'md:grid-cols-4' : 'md:grid-cols-5')}>
            {[
              [t('fanCurve.history.summary.cpuPeak'), historySummary.cpuPeak ? `${historySummary.cpuPeak}°C` : '--', historySummary.cpuAverage ? t('fanCurve.history.summary.averageTemperature', { value: historySummary.cpuAverage }) : t('fanCurve.history.summary.noCpuTemperature')],
              [t('fanCurve.history.summary.gpuPeak'), historySummary.gpuPeak ? `${historySummary.gpuPeak}°C` : '--', historySummary.gpuAverage ? t('fanCurve.history.summary.averageTemperature', { value: historySummary.gpuAverage }) : t('fanCurve.history.summary.noGpuTemperature')],
              ...(!monitorOnlyActive
                ? [[t('fanCurve.history.summary.fanPeak'), historySummary.fanPeak ? `${formatSpeedValue(historySummary.fanPeak)}${historyFanUnitSuffix}` : '--', historySummary.fanAverage ? t('fanCurve.history.summary.averageFan', { value: formatSpeedValue(historySummary.fanAverage), unit: historyFanUnitSuffix }) : t('fanCurve.history.summary.noFanData')]]
                : []),
              [t('fanCurve.history.summary.cpuPowerPeak'), historySummary.cpuPowerPeak ? `${formatPowerValue(historySummary.cpuPowerPeak)} W` : '-- W', historySummary.cpuPowerAverage ? t('fanCurve.history.summary.averagePower', { value: formatPowerValue(historySummary.cpuPowerAverage) }) : t('fanCurve.history.summary.noPowerData')],
              [t('fanCurve.history.summary.gpuPowerPeak'), historySummary.gpuPowerPeak ? `${formatPowerValue(historySummary.gpuPowerPeak)} W` : '-- W', historySummary.gpuPowerAverage ? t('fanCurve.history.summary.averagePower', { value: formatPowerValue(historySummary.gpuPowerAverage) }) : t('fanCurve.history.summary.noPowerData')],
            ].map(([label, value, hint]) => (
              <div key={label} data-theme-card="curve-history-summary" className="min-w-0 rounded-xl border border-border/70 bg-background/35 p-3">
                <div className="truncate text-[11px] text-muted-foreground">{label}</div>
                <div className="mt-1 truncate font-mono text-sm font-semibold tabular-nums text-foreground">{value}</div>
                <div className="mt-1 truncate text-[11px] text-muted-foreground">{hint}</div>
              </div>
            ))}
          </div>

          <div data-theme-card="curve-history-chart" className="rounded-xl border border-border/70 bg-background/35 p-3 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex min-w-0 flex-wrap items-center gap-2">
                        <div className="text-xs font-medium text-muted-foreground">{t('fanCurve.history.recentTrend')}</div>
                {historyZoomSelectionBounds ? (
                  <span className="rounded-full border border-primary/45 bg-primary/12 px-2 py-0.5 text-[11px] font-medium text-primary">
                    {t('fanCurve.history.zoomSelecting', {
                      from: formatHistoryDateTime(historyZoomSelectionBounds[0], locale),
                      to: formatHistoryDateTime(historyZoomSelectionBounds[1], locale),
                    })}
                  </span>
                ) : historyZoomDomain ? (
                  <button
                    type="button"
                    onClick={resetHistoryZoom}
                    className="cursor-pointer rounded-full border border-border/70 bg-card px-2 py-0.5 text-[11px] text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/25"
                  >
                    {t('fanCurve.history.resetZoom')}
                  </button>
                ) : (
                          <span className="text-[11px] text-muted-foreground/60">{t('fanCurve.history.zoomHint')}</span>
                        )}
              </div>
              <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                {historySeriesMeta.map((series) => (
                  <button
                    key={series.key}
                    type="button"
                    onClick={() => toggleSeriesVisible(series.key)}
                    className={clsx(
                      'inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] transition-colors',
                      historySeriesVisibility[series.key]
                        ? 'border-border bg-card text-foreground'
                        : 'border-border/60 bg-transparent text-muted-foreground/65',
                    )}
                  >
                    <span className="h-2 w-2 rounded-full" style={{ backgroundColor: series.color }} />
                    {series.label}
                  </button>
                ))}
              </div>
            </div>

            {historyChartsReady ? (
              zoomedHistoryChartData.length < 2 ? (
                <div className="flex h-64 items-center justify-center text-sm text-muted-foreground">{t('fanCurve.history.waitingMoreSamples')}</div>
              ) : (
                <>
                <div data-history-chart="thermal-fan" className="h-72 cursor-crosshair select-none">
                  <HistoryThermalChart
                    data={zoomedHistoryChartData}
                    timeDomain={historyTimeDomain}
                    monitorOnlyActive={monitorOnlyActive}
                    speedRange={historyFanSpeedRange}
                    temperatureRange={temperatureRange}
                    temperatureTicks={historyTempTicks}
                    visibleThermalSeries={visibleThermalSeries}
                    timelineLayout={timelineEventLayout}
                    historyTimelineAxisId={historyTimelineAxisId}
                    historyStatistics={historyStatistics}
                    renderStatistics={renderHistoryStatistics}
                    zoomSelectionBounds={historyZoomSelectionBounds}
                    tooltipContent={renderThermalHistoryTooltip}
                    speedUnitSuffix={historyFanUnitSuffix}
                    onMouseDown={handleHistoryZoomMouseDown}
                    onMouseMove={handleHistoryZoomMouseMove}
                    onMouseUp={handleHistoryZoomMouseUp}
                    onDoubleClick={resetHistoryZoom}
                  />
                </div>

                {showHistoryPowerChart && (
                  <div data-history-chart="power" className="border-t border-border/60 pt-3">
                    <div className="mb-2 text-xs font-medium text-muted-foreground">{t('fanCurve.history.powerTrend')}</div>
                    <div className="h-48 cursor-crosshair select-none">
                      <HistoryPowerChart
                        data={zoomedHistoryChartData}
                        timeDomain={historyTimeDomain}
                        monitorOnlyActive={monitorOnlyActive}
                        powerMax={historyPowerMax}
                        visiblePowerSeries={visiblePowerSeries}
                        historyStatistics={historyStatistics}
                        renderStatistics={renderHistoryStatistics}
                        zoomSelectionBounds={historyZoomSelectionBounds}
                        tooltipContent={renderPowerHistoryTooltip}
                        onMouseDown={handleHistoryZoomMouseDown}
                        onMouseMove={handleHistoryZoomMouseMove}
                        onMouseUp={handleHistoryZoomMouseUp}
                        onDoubleClick={resetHistoryZoom}
                      />
                    </div>
                  </div>
                )}
                </>
              )
            ) : null}
          </div>
          <Dialog open={historyDisplayDialogOpen} onOpenChange={changeHistoryDisplayDialog}>
            <DialogContent data-theme-ui="history-display-dialog" className="max-w-4xl will-change-auto">
              <DialogHeader>
                <DialogTitle>{t('fanCurve.history.displaySettings')}</DialogTitle>
                <DialogDescription>{t('fanCurve.history.displaySettingsDescription')}</DialogDescription>
              </DialogHeader>
              <div className="grid gap-5 lg:grid-cols-2">
                <div className="space-y-3">
                  <div>
                    <div className="text-sm font-semibold text-foreground">{t('fanCurve.history.detailDisplayTitle')}</div>
                    <div className="mt-1 text-xs text-muted-foreground">{t('fanCurve.history.detailDisplayDescription')}</div>
                  </div>
                  <div className="flex items-center justify-between gap-3 rounded-xl border border-border/70 bg-background/45 px-3 py-2">
                    <div className="min-w-0">
                      <div className="text-sm font-medium text-foreground">{t('fanCurve.history.statistics.enabled')}</div>
                      <div className="text-[11px] text-muted-foreground">{t('fanCurve.history.statistics.description')}</div>
                    </div>
                    <ToggleSwitch
                      enabled={historyShowStatistics}
                      onChange={() => setHistoryShowStatistics(!historyShowStatistics)}
                      size="sm"
                      color="blue"
                      srLabel={t('fanCurve.history.statistics.enabled')}
                    />
                  </div>
                  <div
                    data-theme-ui="history-split-tooltip-toggle"
                    className="flex items-center justify-between gap-3 rounded-xl border border-border/70 bg-background/45 px-3 py-2"
                  >
                    <div className="min-w-0">
                      <div className="text-sm font-medium text-foreground">{t('fanCurve.history.splitTooltip.title')}</div>
                      <div className="text-[11px] text-muted-foreground">{t('fanCurve.history.splitTooltip.description')}</div>
                    </div>
                    <ToggleSwitch
                      enabled={historySplitTooltipByChart}
                      onChange={() => setHistorySplitTooltipByChart(!historySplitTooltipByChart)}
                      size="sm"
                      color="blue"
                      srLabel={t('fanCurve.history.splitTooltip.title')}
                    />
                  </div>
                  <div className="space-y-2">
                    {historySeriesMeta.map((series, index) => (
                      <div
                        key={series.key}
                        ref={(element) => {
                          if (element) {
                            historySeriesItemRefs.current[series.key] = element;
                          } else {
                            delete historySeriesItemRefs.current[series.key];
                          }
                        }}
                        data-theme-ui="history-display-row"
                        className={clsx(
                          'flex select-none items-center gap-2 rounded-xl border border-border/70 bg-background/45 px-3 py-2 transition-[background-color,border-color] duration-150',
                          draggedHistorySeries === series.key && 'border-primary/45 bg-primary/10',
                        )}
                      >
                        <button
                          type="button"
                          className={clsx(
                            'inline-flex h-7 w-6 shrink-0 touch-none items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/25',
                            draggedHistorySeries === series.key && 'cursor-grabbing bg-primary/10 text-primary',
                          )}
                          onPointerDown={(event) => handleHistorySeriesPointerDown(event, series.key)}
                          aria-label={series.label}
                        >
                          <GripVertical className="h-4 w-4" />
                        </button>
                        <span className="h-2.5 w-2.5 shrink-0 rounded-full" style={{ backgroundColor: series.color }} />
                        <div className="min-w-0 flex-1 text-sm font-medium text-foreground">{series.label}</div>
                        <div className="flex shrink-0 items-center gap-1">
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            icon={<ArrowUp className="h-3.5 w-3.5" />}
                            className="h-7 w-7 px-0"
                            disabled={index === 0}
                            aria-label={t('fanCurve.history.moveUp')}
                            onClick={() => moveSeries(series.key, -1)}
                          />
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            icon={<ArrowDown className="h-3.5 w-3.5" />}
                            className="h-7 w-7 px-0"
                            disabled={index === historySeriesMeta.length - 1}
                            aria-label={t('fanCurve.history.moveDown')}
                            onClick={() => moveSeries(series.key, 1)}
                          />
                        </div>
                        <ToggleSwitch
                          enabled={historySeriesVisibility[series.key]}
                          onChange={() => toggleSeriesVisible(series.key)}
                          size="sm"
                          color="blue"
                          srLabel={series.label}
                        />
                      </div>
                    ))}
                  </div>
                </div>
                <div className="space-y-3 border-t border-border/70 pt-5 lg:border-l lg:border-t-0 lg:pl-5 lg:pt-0">
                  <div>
                    <div className="text-sm font-semibold text-foreground">{t('fanCurve.history.homeDisplayTitle')}</div>
                    <div className="mt-1 text-xs text-muted-foreground">{t('fanCurve.history.homeDisplayDescription')}</div>
                  </div>
                  <div className="space-y-2">
                    {HISTORY_SERIES_ORDER.map((seriesKey) => historySeriesMeta.find((series) => series.key === seriesKey)).filter(Boolean).map((series) => series && (
                      <div
                        key={series.key}
                        data-theme-ui="home-history-display-row"
                        className="flex items-center gap-3 rounded-xl border border-border/70 bg-background/45 px-3 py-2"
                      >
                        <span className="h-2.5 w-2.5 shrink-0 rounded-full" style={{ backgroundColor: series.color }} />
                        <div className="min-w-0 flex-1 text-sm font-medium text-foreground">{series.label}</div>
                        <ToggleSwitch
                          enabled={homeSeriesVisibility[series.key]}
                          onChange={() => toggleHomeSeriesVisible(series.key)}
                          size="sm"
                          color="blue"
                          srLabel={series.label}
                        />
                      </div>
                    ))}
                  </div>
                  <div data-history-timeline-settings className="space-y-2 border-t border-border/70 pt-3">
                    <div className="flex items-center justify-between gap-3">
                      <div className="min-w-0">
                        <div className="text-sm font-medium text-foreground">{t('fanCurve.history.timelineEvents.title')}</div>
                        <div className="text-[11px] text-muted-foreground">{t('fanCurve.history.timelineEvents.description')}</div>
                      </div>
                      <ToggleSwitch
                        enabled={historyShowTimelineEvents}
                        onChange={() => setHistoryShowTimelineEvents(!historyShowTimelineEvents)}
                        size="sm"
                        color="blue"
                        srLabel={t('fanCurve.history.timelineEvents.title')}
                      />
                    </div>
                    <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                      {HISTORY_TIMELINE_EVENT_ORDER.map((eventType) => (
                        <div key={eventType} className="flex items-center gap-2 rounded-lg bg-background/35 px-2.5 py-1.5">
                          <span className="h-2.5 w-2.5 shrink-0 rounded-full" style={{ backgroundColor: TIMELINE_EVENT_COLORS[eventType] }} />
                          <span className="min-w-0 flex-1 truncate text-xs text-foreground">{t(`fanCurve.history.events.${eventType}`)}</span>
                          <ToggleSwitch
                            enabled={historyTimelineEventVisibility[eventType]}
                            onChange={() => toggleTimelineEventVisible(eventType)}
                            size="sm"
                            color="blue"
                            srLabel={t(`fanCurve.history.events.${eventType}`)}
                          />
                        </div>
                      ))}
                    </div>
                  </div>
                </div>
              </div>
              <DialogFooter>
                <Button type="button" variant="outline" onClick={resetHistoryDisplayPreferences}>
                  {t('fanCurve.history.resetDisplaySettings')}
                </Button>
                <Button type="button" onClick={() => changeHistoryDisplayDialog(false)}>
                  {t('common.actions.close')}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        </>
      )}
    </section>
  );
});

export function MonitorOnlyHistory() {
  return (
    <div data-theme-section="curve-page" data-page-reveal="cards-delayed" className="relative space-y-4">
      <FanCurveHistory />
    </div>
  );
}
