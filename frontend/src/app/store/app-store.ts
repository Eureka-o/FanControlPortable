import { create } from 'zustand';
import {
  LatestRequestGate,
  appendTimelineEvent,
  cancelPendingTabChange as cancelTabChange,
  completePendingTabChange as completeTabChange,
  requestTabChange,
  resolveBridgeWarning,
  type AppTab,
  type TimelineEvent,
} from './app-store-logic';
import {
  reduceDeviceSnapshot,
  type DeviceSnapshotEvent,
  type DeviceSnapshotState,
  type DeviceStatusPayload,
} from './device-snapshot';
import { types } from '../../../wailsjs/go/models';
import { apiService, getConfigWriteGeneration } from '../services/api';
import {
	appendSampledHistoryPoint,
	createLiveHistoryPoint,
	clampHistoryRetentionHours,
	resolveHistoryRetentionHours,
	historyRetentionLimit,
	SESSION_HISTORY_LIMIT,
	SESSION_HISTORY_RETENTION_MS,
	trimHistoryPoints,
} from '../lib/temperature-history';
import type { TemperatureHistoryPoint } from '../lib/temperature-history';
import { i18n } from '../lib/i18n';
import { toast } from 'sonner';
import type { DeviceSettings } from '../types/app';

const getBridgeWarningMessage = () => i18n.t('store.bridgeWarning.default');

const getCoreServiceErrorMessage = (detail?: string) => {
  const trimmed = detail?.trim();
  if (
    trimmed?.includes(i18n.t('store.coreService.unavailable')) ||
    trimmed?.startsWith('核心服务不可用') ||
    trimmed?.startsWith('Core service is unavailable') ||
    trimmed?.startsWith('Core サービスを利用できません')
  ) {
    return trimmed;
  }
  return trimmed
    ? i18n.t('store.coreService.unavailableWithDetail', { detail: trimmed })
    : i18n.t('store.coreService.unavailable');
};

const isCoreServiceFailureDetail = (detail?: string) => {
  const normalized = detail?.toLowerCase() ?? '';
  return normalized.includes('core') ||
    normalized.includes('核心服务') ||
    normalized.includes('ipc') ||
    normalized.includes('服务器') ||
    normalized.includes('服务');
};

const optionalNumber = (value?: number) => value ?? 0;

const sensorListEquals = (
  left?: Array<{ key?: string; name?: string; value?: number }>,
  right?: Array<{ key?: string; name?: string; value?: number }>,
) => {
  if (left === right) return true;
  if (!Array.isArray(left) || !Array.isArray(right)) return !left && !right;
  if (left.length !== right.length) return false;
  for (let index = 0; index < left.length; index += 1) {
    const leftItem = left[index];
    const rightItem = right[index];
    if (
      leftItem.key !== rightItem.key ||
      leftItem.name !== rightItem.name ||
      optionalNumber(leftItem.value) !== optionalNumber(rightItem.value)
    ) {
      return false;
    }
  }
  return true;
};

const gpuDeviceListEquals = (left?: types.TemperatureGPUDevice[], right?: types.TemperatureGPUDevice[]) => {
  if (left === right) return true;
  if (!Array.isArray(left) || !Array.isArray(right)) return !left && !right;
  if (left.length !== right.length) return false;
  for (let index = 0; index < left.length; index += 1) {
    const leftItem = left[index];
    const rightItem = right[index];
    if (
      leftItem.key !== rightItem.key ||
      leftItem.name !== rightItem.name ||
      leftItem.vendor !== rightItem.vendor ||
      !sensorListEquals(leftItem.sensors, rightItem.sensors) ||
      !sensorListEquals(leftItem.powerSensors, rightItem.powerSensors)
    ) {
      return false;
    }
  }
  return true;
};

const flyDigiCapabilityEquals = (left?: types.FlyDigiRuntimeCapability | null, right?: types.FlyDigiRuntimeCapability | null) => {
  if (left === right) return true;
  if (!left || !right) return false;
  return left.available === right.available &&
    left.gearSettings === right.gearSettings &&
    left.maxGearCode === right.maxGearCode &&
    left.maxGearLabel === right.maxGearLabel &&
    left.maxGearIndex === right.maxGearIndex &&
    left.maxRpm === right.maxRpm &&
    left.selectedGearCode === right.selectedGearCode &&
    left.selectedGear === right.selectedGear &&
    left.source === right.source &&
    left.reason === right.reason;
};

const fanDataEquals = (left: types.FanData | null, right: types.FanData | null) => {
  if (left === right) return true;
  if (!left || !right) return false;
  return left.reportId === right.reportId &&
    left.magicSync === right.magicSync &&
    left.command === right.command &&
    left.status === right.status &&
    left.gearSettings === right.gearSettings &&
    left.currentMode === right.currentMode &&
    left.reserved1 === right.reserved1 &&
    left.currentRpm === right.currentRpm &&
    left.targetRpm === right.targetRpm &&
    left.curveTargetRpm === right.curveTargetRpm &&
    left.maxGear === right.maxGear &&
    left.setGear === right.setGear &&
    left.workMode === right.workMode &&
    left.transport === right.transport &&
    left.speedUnit === right.speedUnit &&
    left.controlUnit === right.controlUnit &&
    left.telemetryUnit === right.telemetryUnit &&
    left.physicalRpm === right.physicalRpm &&
    left.physicalRpmValid === right.physicalRpmValid &&
    left.operationalState === right.operationalState &&
    Boolean(left.stallAlert) === Boolean(right.stallAlert) &&
    flyDigiCapabilityEquals(left.flyDigiCapability, right.flyDigiCapability);
};

const temperatureDataEquals = (left: types.TemperatureData | null, right: types.TemperatureData | null) => {
  if (left === right) return true;
  if (!left || !right) return false;
  return left.cpuTemp === right.cpuTemp &&
    left.gpuTemp === right.gpuTemp &&
    optionalNumber(left.cpuPowerWatts) === optionalNumber(right.cpuPowerWatts) &&
    optionalNumber(left.gpuPowerWatts) === optionalNumber(right.gpuPowerWatts) &&
    left.gpuReadState === right.gpuReadState &&
    left.maxTemp === right.maxTemp &&
    left.controlTemp === right.controlTemp &&
    left.controlSource === right.controlSource &&
    left.selectedGpuDevice === right.selectedGpuDevice &&
    left.cpuModel === right.cpuModel &&
    left.gpuModel === right.gpuModel &&
    left.bridgeOk === right.bridgeOk &&
    left.bridgeMessage === right.bridgeMessage &&
    left.telemetryFailureStage === right.telemetryFailureStage &&
    (left as types.TemperatureData & { telemetryState?: string }).telemetryState === (right as types.TemperatureData & { telemetryState?: string }).telemetryState &&
    sensorListEquals(left.cpuSensors, right.cpuSensors) &&
    sensorListEquals(left.gpuSensors, right.gpuSensors) &&
    sensorListEquals(left.cpuPowerSensors, right.cpuPowerSensors) &&
    sensorListEquals(left.gpuPowerSensors, right.gpuPowerSensors) &&
    gpuDeviceListEquals(left.gpuDevices, right.gpuDevices);
};

type ActiveTab = AppTab;
export type CurveFocusTarget = 'curve-editor' | 'history-details';

const deviceContextRequestGate = new LatestRequestGate();
const temperatureHistoryRequestGate = new LatestRequestGate();
let resyncInFlight = false;

interface AppStore {
  isConnected: boolean;
  deviceRuntimeState: string;
  deviceProductId: string | null;
  deviceModel: string | null;
  deviceSettings: DeviceSettings | null;
  runtimeDeviceProfile: types.DeviceProfile | null;
  runtimeDeviceCapabilities: types.DeviceCapabilities | null;
  config: types.AppConfig | null;
	fanData: types.FanData | null;
	monitorOnlyActive: boolean;
	monitorOnlySession: boolean;
	monitorOnlyBatteryAuto: boolean;
	onBattery: boolean;
  temperature: types.TemperatureData | null;
  legionFnQSupported: boolean;
  bridgeWarning: string | null;
  coreServiceError: string | null;
  isLoading: boolean;
  error: string | null;
  activeTab: ActiveTab;
  curveDraftDirty: boolean;
  pendingTab: ActiveTab | null;
  curveFocusTarget: CurveFocusTarget | null;
  sessionHistoryPoints: TemperatureHistoryPoint[];
	temperatureHistoryPoints: TemperatureHistoryPoint[];
	temperatureHistoryEnabled: boolean;
	temperatureHistoryRetentionHours: number;
	temperatureHistoryLoading: boolean;
  temperatureHistorySaving: boolean;
  temperatureHistoryInitialized: boolean;
  timelineEvents: TimelineEvent[];

  setActiveTab: (tab: ActiveTab) => void;
  setCurveDraftDirty: (dirty: boolean) => void;
  completePendingTabChange: () => void;
  cancelPendingTabChange: () => void;
  openCurveTab: (target: CurveFocusTarget) => void;
  clearCurveFocusTarget: () => void;
  clearBridgeWarning: () => void;
  handleTemperaturePayload: (data: types.TemperatureData | null) => void;
  appendSessionHistoryPoint: (data: types.TemperatureData | null) => void;
  loadTemperatureHistory: (force?: boolean) => Promise<void>;
	setTemperatureHistoryEnabled: (enabled: boolean) => Promise<void>;
	setTemperatureHistoryRetentionHours: (hours: number) => Promise<void>;

  initializeApp: () => Promise<void>;
  resyncCore: () => Promise<void>;
  connectDevice: () => Promise<void>;
  disconnectDevice: () => Promise<void>;
  setConfig: (config: types.AppConfig) => void;
  refreshDeviceContext: () => Promise<DeviceStatusPayload | null>;

  startEventListeners: () => () => void;
}

export const selectTemperature = (state: AppStore) => state.temperature;
export const selectFanData = (state: AppStore) => state.fanData;
export const selectFanStallAlert = (state: AppStore) => Boolean(state.fanData?.stallAlert);
export const selectTemperatureHistoryPoints = (state: AppStore) => (
  state.temperatureHistoryEnabled ? state.temperatureHistoryPoints : state.sessionHistoryPoints
);

const deviceSnapshotStateFromStore = (state: AppStore): DeviceSnapshotState => {
	const snapshot: DeviceSnapshotState = {
		isConnected: state.isConnected,
		deviceRuntimeState: state.deviceRuntimeState,
		deviceProductId: state.deviceProductId,
		deviceModel: state.deviceModel,
		deviceSettings: state.deviceSettings,
		runtimeDeviceProfile: state.runtimeDeviceProfile,
		runtimeDeviceCapabilities: state.runtimeDeviceCapabilities,
		fanData: state.fanData,
	};
	if (state.monitorOnlyActive) snapshot.monitorOnlyActive = true;
	return snapshot;
};

const applyDeviceSnapshotEvent = (state: AppStore, event: DeviceSnapshotEvent): DeviceSnapshotState => (
  reduceDeviceSnapshot(deviceSnapshotStateFromStore(state), event)
);

export const useAppStore = create<AppStore>((set, get) => ({
  isConnected: false,
  deviceRuntimeState: 'disconnected',
  deviceProductId: null,
  deviceModel: null,
  deviceSettings: null,
  runtimeDeviceProfile: null,
  runtimeDeviceCapabilities: null,
  config: null,
	fanData: null,
	monitorOnlyActive: false,
	monitorOnlySession: false,
	monitorOnlyBatteryAuto: false,
	onBattery: false,
  temperature: null,
  legionFnQSupported: false,
  bridgeWarning: null,
  coreServiceError: null,
  isLoading: true,
  error: null,
  activeTab: 'status',
  curveDraftDirty: false,
  pendingTab: null,
  curveFocusTarget: null,
  sessionHistoryPoints: [],
	temperatureHistoryPoints: [],
	temperatureHistoryEnabled: false,
	temperatureHistoryRetentionHours: 1,
	temperatureHistoryLoading: false,
  temperatureHistorySaving: false,
  temperatureHistoryInitialized: false,
  timelineEvents: [],

  setActiveTab: (tab) => set((state) => ({
    ...requestTabChange(state, tab),
    curveFocusTarget: null,
  })),

  setCurveDraftDirty: (dirty) => set({ curveDraftDirty: dirty }),

  completePendingTabChange: () => set((state) => completeTabChange(state)),

  cancelPendingTabChange: () => set((state) => cancelTabChange(state)),

  openCurveTab: (target) => set({ activeTab: 'curve', curveFocusTarget: target }),

  clearCurveFocusTarget: () => set({ curveFocusTarget: null }),

  clearBridgeWarning: () => set({ bridgeWarning: null }),

  handleTemperaturePayload: (data) => {
    const current = get();
    const merged = data && current.temperature ? {
      ...data,
      cpuSensors: data.cpuSensors ?? current.temperature.cpuSensors,
      gpuSensors: data.gpuSensors ?? current.temperature.gpuSensors,
      cpuPowerSensors: data.cpuPowerSensors ?? current.temperature.cpuPowerSensors,
      gpuPowerSensors: data.gpuPowerSensors ?? current.temperature.gpuPowerSensors,
      gpuDevices: data.gpuDevices ?? current.temperature.gpuDevices,
    } as types.TemperatureData : data;
    const bridgeWarning = resolveBridgeWarning(merged, getBridgeWarningMessage());
    if (temperatureDataEquals(current.temperature, merged) && current.bridgeWarning === bridgeWarning) {
      return;
    }
    set({ temperature: merged, bridgeWarning });
  },

  appendSessionHistoryPoint: (data) => {
    if (!data) return;

    const point = createLiveHistoryPoint({
      updateTime: data.updateTime,
      cpuTemp: data.cpuTemp,
      gpuTemp: data.gpuReadState === 'notPolled' ? 0 : data.gpuTemp,
      cpuPowerWatts: data.cpuPowerWatts,
      gpuPowerWatts: data.gpuReadState === 'notPolled' ? 0 : data.gpuPowerWatts,
    }, Number(get().fanData?.currentRpm || 0));

    if (!point) return;

    set((state) => {
      const points = appendSampledHistoryPoint(state.sessionHistoryPoints, point, {
        retentionMs: SESSION_HISTORY_RETENTION_MS,
        limit: SESSION_HISTORY_LIMIT,
      });
      return points === state.sessionHistoryPoints ? state : { sessionHistoryPoints: points };
    });
  },

  loadTemperatureHistory: async (force = false) => {
    const state = get();
    if (!force && (state.temperatureHistoryInitialized || state.temperatureHistoryLoading)) {
      return;
    }

    const requestGeneration = temperatureHistoryRequestGate.begin();
    set({ temperatureHistoryLoading: true });
    try {
      const payload = await apiService.getTemperatureHistory();
      if (!temperatureHistoryRequestGate.isCurrent(requestGeneration)) {
        return;
      }

		const enabled = payload?.enabled !== false;
		const retentionHours = resolveHistoryRetentionHours(payload?.retentionHours, get().temperatureHistoryRetentionHours);
		set({
			temperatureHistoryEnabled: enabled,
			temperatureHistoryRetentionHours: retentionHours,
			temperatureHistoryPoints: enabled
				? trimHistoryPoints(
					(payload?.points || []) as TemperatureHistoryPoint[],
					retentionHours * 60 * 60 * 1000,
					historyRetentionLimit(retentionHours),
				)
				: [],
        temperatureHistoryInitialized: true,
      });
    } catch {
      if (!temperatureHistoryRequestGate.isCurrent(requestGeneration)) {
        return;
      }
    } finally {
      if (temperatureHistoryRequestGate.isCurrent(requestGeneration)) {
        set({ temperatureHistoryLoading: false });
      }
    }
  },

	setTemperatureHistoryEnabled: async (enabled) => {
    set({ temperatureHistorySaving: true });
    try {
      await apiService.setTemperatureHistoryEnabled(enabled);
      set({ temperatureHistoryEnabled: enabled });
      await get().loadTemperatureHistory(true);
    } catch (error) {
      console.error('设置温度历史失败:', error);
      const detail = error instanceof Error ? error.message : String(error);
      toast.error(i18n.t('fanCurve.history.saveEnabledFailed', { error: detail }));
    } finally {
      set({ temperatureHistorySaving: false });
		}
	},

	setTemperatureHistoryRetentionHours: async (hours) => {
		set({ temperatureHistorySaving: true });
		try {
			await apiService.setTemperatureHistoryRetentionHours(hours);
			set({ temperatureHistoryRetentionHours: clampHistoryRetentionHours(hours) });
			await get().loadTemperatureHistory(true);
		} catch (error) {
			console.error('设置温度历史保留时长失败:', error);
			const detail = error instanceof Error ? error.message : String(error);
			toast.error(i18n.t('fanCurve.history.retention.saveFailed', { error: detail }));
		} finally {
			set({ temperatureHistorySaving: false });
		}
	},

  initializeApp: async () => {
    try {
      set({ isLoading: true });

      const [appConfig, deviceStatus, debugInfo] = await Promise.all([
        apiService.getConfig(),
        apiService.getDeviceStatus() as Promise<DeviceStatusPayload>,
        apiService.getDebugInfo().catch(() => null),
      ]);
      const coreServiceError = deviceStatus.error ? getCoreServiceErrorMessage(deviceStatus.error) : null;

      set((state) => ({
        config: appConfig,
        temperatureHistoryEnabled: typeof appConfig.temperatureHistoryEnabled === 'boolean'
          ? appConfig.temperatureHistoryEnabled
          : state.temperatureHistoryEnabled,
        temperatureHistoryRetentionHours: clampHistoryRetentionHours(appConfig.temperatureHistoryRetentionHours),
        ...applyDeviceSnapshotEvent(state, { type: 'status', status: deviceStatus }),
        monitorOnlyActive: deviceStatus.monitorOnly === true,
        monitorOnlySession: deviceStatus.monitorOnlySession === true,
        monitorOnlyBatteryAuto: deviceStatus.monitorOnlyBatteryAuto === true,
        onBattery: deviceStatus.onBattery === true,
        legionFnQSupported: debugInfo?.legionFnQSupported === true,
        coreServiceError,
        error: coreServiceError,
      }));

      get().handleTemperaturePayload(deviceStatus.temperature || null);
      void get().loadTemperatureHistory();
    } catch (error) {
      console.error('初始化失败:', error);
      const detail = error instanceof Error ? error.message : undefined;
      const coreServiceError = isCoreServiceFailureDetail(detail) ? getCoreServiceErrorMessage(detail) : null;
      set({ error: coreServiceError || i18n.t('store.errors.initializeApp'), coreServiceError });
    } finally {
      set({ isLoading: false });
    }
  },

  resyncCore: async () => {
    if (resyncInFlight) return;
    resyncInFlight = true;
    try {
      const [, debugInfo] = await Promise.all([
        get().refreshDeviceContext(),
        apiService.getDebugInfo().catch(() => null),
        get().loadTemperatureHistory(true).catch(() => undefined),
      ]);
      set({ legionFnQSupported: debugInfo?.legionFnQSupported === true });
    } finally {
      resyncInFlight = false;
    }
  },

  connectDevice: async () => {
    try {
      set({ deviceRuntimeState: 'discovering' });
      await apiService.connectDevice();
      await get().refreshDeviceContext();
    } catch (error) {
      console.error('连接失败:', error);
      set((state) => ({
        ...applyDeviceSnapshotEvent(state, { type: 'disconnected' }),
        error: i18n.t('store.errors.connectDevice'),
      }));
    }
  },

  disconnectDevice: async () => {
    deviceContextRequestGate.invalidate();
    try {
      await apiService.disconnectDevice();
      set((state) => ({
        ...applyDeviceSnapshotEvent(state, { type: 'disconnected' }),
        timelineEvents: state.monitorOnlyActive
          ? state.timelineEvents
          : appendTimelineEvent(state.timelineEvents, { timestamp: Date.now(), type: 'disconnect' }),
      }));
    } catch (error) {
      console.error('断开连接失败:', error);
    }
  },

  setConfig: (config) => set((state) => {
    const previousProfileId = ((state.config as any)?.activeFanCurveProfileId || '') as string;
    const nextProfileId = ((config as any)?.activeFanCurveProfileId || '') as string;
    const nextHistoryEnabled = (config as any)?.temperatureHistoryEnabled;
    const nextRetentionHours = Number((config as any)?.temperatureHistoryRetentionHours);
    return {
      config,
      ...(typeof nextHistoryEnabled === 'boolean' ? { temperatureHistoryEnabled: nextHistoryEnabled } : {}),
      ...(Number.isFinite(nextRetentionHours) && nextRetentionHours > 0
        ? { temperatureHistoryRetentionHours: clampHistoryRetentionHours(nextRetentionHours) }
        : {}),
      timelineEvents: previousProfileId && nextProfileId && previousProfileId !== nextProfileId
        ? appendTimelineEvent(state.timelineEvents, { timestamp: Date.now(), type: 'profile' })
        : state.timelineEvents,
    };
  }),

  refreshDeviceContext: async () => {
    const requestGeneration = deviceContextRequestGate.begin();
    const configGeneration = getConfigWriteGeneration();
    try {
      const [appConfig, status] = await Promise.all([
        apiService.getConfig().catch(() => null),
        apiService.getDeviceStatus() as Promise<DeviceStatusPayload>,
      ]);
      if (!deviceContextRequestGate.isCurrent(requestGeneration)) {
        return status;
      }
      const coreServiceError = status?.error ? getCoreServiceErrorMessage(status.error) : null;
      set((state) => ({
        config: appConfig && configGeneration === getConfigWriteGeneration()
          ? types.AppConfig.createFrom(appConfig)
          : state.config,
        ...applyDeviceSnapshotEvent(state, { type: 'status', status }),
        monitorOnlyActive: status?.monitorOnly === true,
        monitorOnlySession: status?.monitorOnlySession === true,
        monitorOnlyBatteryAuto: status?.monitorOnlyBatteryAuto === true,
        onBattery: status?.onBattery === true,
        coreServiceError,
        error: coreServiceError,
      }));
      if (status?.temperature) {
        get().handleTemperaturePayload(status.temperature);
      }
      return status;
    } catch (error) {
      if (!deviceContextRequestGate.isCurrent(requestGeneration)) {
        return null;
      }
      const detail = error instanceof Error ? error.message : undefined;
      const coreServiceError = isCoreServiceFailureDetail(detail) ? getCoreServiceErrorMessage(detail) : null;
      set({ error: coreServiceError || i18n.t('store.errors.connectDevice'), coreServiceError });
      return null;
    }
  },

  startEventListeners: () => {
    const unsubscribers: Array<() => void> = [];

    unsubscribers.push(
      apiService.onCoreServiceError((message) => {
        deviceContextRequestGate.invalidate();
        const coreServiceError = getCoreServiceErrorMessage(message);
        set((state) => ({
          ...applyDeviceSnapshotEvent(state, { type: 'core-error' }),
          coreServiceError,
          error: coreServiceError,
        }));
      })
    );

    unsubscribers.push(
      apiService.onCoreServiceOK(() => {
        const recovering = get().coreServiceError !== null;
        set((state) => ({
          coreServiceError: null,
          error: state.coreServiceError && state.error === state.coreServiceError ? null : state.error,
        }));
        if (recovering) {
          void get().resyncCore();
        }
      })
    );

    unsubscribers.push(
      apiService.onCoreResynced(() => {
        void get().resyncCore();
      })
    );

    unsubscribers.push(
      apiService.onPowerStatusUpdate((payload) => {
        const nextOnBattery = payload?.onBattery === true;
        set((state) => (state.onBattery === nextOnBattery ? state : { onBattery: nextOnBattery }));
      })
    );

    unsubscribers.push(
      apiService.onDeviceConnected((deviceInfo) => {
        console.log('设备已连接:', deviceInfo);
        const info = deviceInfo;
        const connectedDeviceName = [
          info.deviceName,
          info.deviceProfile?.displayName,
          info.deviceProfile?.model,
          info.model,
        ].map((value) => (typeof value === 'string' ? value.trim() : '')).find(Boolean);
        set((state) => ({
          ...applyDeviceSnapshotEvent(state, { type: 'connected', status: info }),
          coreServiceError: null,
          error: null,
          timelineEvents: state.monitorOnlyActive
            ? state.timelineEvents
            : appendTimelineEvent(state.timelineEvents, { timestamp: Date.now(), type: 'reconnect' }),
        }));
        if (connectedDeviceName) {
          toast.success(i18n.t('store.device.connectedTitle'), {
            description: i18n.t('store.device.connectedDescription', { device: connectedDeviceName }),
            duration: 2200,
          });
        }
        void get().refreshDeviceContext();
      })
    );

    unsubscribers.push(
      apiService.onDeviceDisconnected(() => {
        deviceContextRequestGate.invalidate();
        console.log('设备已断开');
        set((state) => ({
          ...applyDeviceSnapshotEvent(state, { type: 'disconnected' }),
          timelineEvents: state.monitorOnlyActive
            ? state.timelineEvents
            : appendTimelineEvent(state.timelineEvents, { timestamp: Date.now(), type: 'disconnect' }),
        }));
      })
    );

    unsubscribers.push(
      apiService.onDeviceSettingsUpdate((settings) => {
		if (!get().isConnected) return;
        set((state) => applyDeviceSnapshotEvent(state, { type: 'settings', settings }));
        void get().refreshDeviceContext();
      })
    );

    unsubscribers.push(
      apiService.onDeviceError((errorMsg) => {
        console.error('设备错误:', errorMsg);
        set({ error: errorMsg });
      })
    );

    let pendingFanData: types.FanData | null = null;
    let hasPendingFanData = false;
    let pendingTemp: types.TemperatureData | null = null;
    let hasPendingTemp = false;
    let flushFrame: number | null = null;
    let flushDisposed = false;

    const flushTelemetry = () => {
      flushFrame = null;
      if (flushDisposed) return;

      const nextFanData = hasPendingFanData ? pendingFanData : null;
      const shouldApplyFan = hasPendingFanData;
      const nextTemp = hasPendingTemp ? pendingTemp : null;
      const shouldApplyTemp = hasPendingTemp;
      hasPendingFanData = false;
      pendingFanData = null;
      hasPendingTemp = false;
      pendingTemp = null;

      if (!shouldApplyFan && !shouldApplyTemp) {
        return;
      }

      set((state) => {
        let patch: Partial<AppStore> | null = null;

        if (shouldApplyFan && nextFanData && state.isConnected && !fanDataEquals(state.fanData, nextFanData)) {
          patch = {
            ...applyDeviceSnapshotEvent(state, { type: 'fan-data', fanData: nextFanData }),
          };
        }

        if (shouldApplyTemp) {
          const merged = nextTemp && state.temperature ? {
            ...nextTemp,
            cpuSensors: nextTemp.cpuSensors ?? state.temperature.cpuSensors,
            gpuSensors: nextTemp.gpuSensors ?? state.temperature.gpuSensors,
            cpuPowerSensors: nextTemp.cpuPowerSensors ?? state.temperature.cpuPowerSensors,
            gpuPowerSensors: nextTemp.gpuPowerSensors ?? state.temperature.gpuPowerSensors,
            gpuDevices: nextTemp.gpuDevices ?? state.temperature.gpuDevices,
          } as types.TemperatureData : nextTemp;
          const bridgeWarning = resolveBridgeWarning(merged, getBridgeWarningMessage());
          if (!temperatureDataEquals(state.temperature, merged) || state.bridgeWarning !== bridgeWarning) {
            patch = {
              ...(patch || {}),
              temperature: merged,
              bridgeWarning,
            };
          }

          if (nextTemp) {
            const fanRpm = Number((patch?.fanData ?? state.fanData)?.currentRpm || 0);
            const point = createLiveHistoryPoint({
              updateTime: nextTemp.updateTime,
              cpuTemp: nextTemp.cpuTemp,
              gpuTemp: nextTemp.gpuReadState === 'notPolled' ? 0 : nextTemp.gpuTemp,
              cpuPowerWatts: nextTemp.cpuPowerWatts,
              gpuPowerWatts: nextTemp.gpuReadState === 'notPolled' ? 0 : nextTemp.gpuPowerWatts,
            }, fanRpm);
            if (point) {
              const points = appendSampledHistoryPoint(state.sessionHistoryPoints, point, {
                retentionMs: SESSION_HISTORY_RETENTION_MS,
                limit: SESSION_HISTORY_LIMIT,
              });
              if (points !== state.sessionHistoryPoints) {
                patch = {
                  ...(patch || {}),
                  sessionHistoryPoints: points,
                };
              }
            }
          }
        }

        return patch ?? state;
      });
    };

    const scheduleTelemetryFlush = () => {
      if (flushFrame !== null) return;
      if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
        flushFrame = window.requestAnimationFrame(flushTelemetry);
      } else {
        flushFrame = 1;
        queueMicrotask(flushTelemetry);
      }
    };

    unsubscribers.push(
      apiService.onFanDataUpdate((data) => {
        pendingFanData = data;
        hasPendingFanData = true;
        scheduleTelemetryFlush();
      })
    );

    unsubscribers.push(
      apiService.onTemperatureUpdate((data) => {
        pendingTemp = data;
        hasPendingTemp = true;
        scheduleTelemetryFlush();
      })
    );

    unsubscribers.push(
      apiService.onTemperatureHistoryUpdate((point) => {
				if (typeof document !== 'undefined' && document.hidden) return;
				if (!get().temperatureHistoryEnabled) return;
				set((state) => {
					const points = appendSampledHistoryPoint(
						state.temperatureHistoryPoints,
						point as TemperatureHistoryPoint,
						{
							retentionMs: state.temperatureHistoryRetentionHours * 60 * 60 * 1000,
							limit: historyRetentionLimit(state.temperatureHistoryRetentionHours),
						},
					);
          return points === state.temperatureHistoryPoints ? state : { temperatureHistoryPoints: points };
        });
      })
    );

    unsubscribers.push(
      apiService.onConfigUpdate((updatedConfig) => {
        get().setConfig(updatedConfig);
      })
    );

    unsubscribers.push(
      apiService.onSystemResume((payload) => {
        const timestamp = Number(payload?.timestamp || 0) || Date.now();
        set((state) => ({
          timelineEvents: appendTimelineEvent(state.timelineEvents, { timestamp, type: 'resume' }),
        }));
      })
    );

    unsubscribers.push(
      apiService.onHotkeyTriggered((payload) => {
        const message = typeof payload?.message === 'string' ? payload.message : '';
        if (!message) return;
        const ok = payload?.success !== false;
        if (ok) {
          toast.success(i18n.t('store.hotkey.successTitle'), { description: message, duration: 2600 });
        } else {
          toast.error(i18n.t('store.hotkey.failureTitle'), { description: message, duration: 3200 });
        }
      })
    );

    unsubscribers.push(
      apiService.onLegionPowerModeUpdate((payload) => {
        const mode = typeof payload?.mode === 'string' ? payload.mode : '';
        if (!mode) return;
        const modeLabel: Record<string, string> = {
          Quiet: i18n.t('store.legionModes.Quiet'),
          Balance: i18n.t('store.legionModes.Balance'),
          Performance: i18n.t('store.legionModes.Performance'),
          Extreme: i18n.t('store.legionModes.Extreme'),
          GodMode: i18n.t('store.legionModes.GodMode'),
        };
        toast.success(i18n.t('store.legionFnQ.modeChangedTitle'), {
          description: i18n.t('store.legionFnQ.modeDescription', { mode: modeLabel[mode] || mode }),
          duration: 2600,
        });
      })
    );

    unsubscribers.push(
      apiService.onLegionFnQSupportUpdate((payload) => {
        set({ legionFnQSupported: payload?.supported === true });
      })
    );

    return () => {
      flushDisposed = true;
      if (flushFrame !== null && typeof window !== 'undefined' && typeof window.cancelAnimationFrame === 'function') {
        window.cancelAnimationFrame(flushFrame);
      }
      flushFrame = null;
      unsubscribers.forEach((unsubscribe) => unsubscribe());
    };
  },
}));
