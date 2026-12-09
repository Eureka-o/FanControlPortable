'use client';

import type { ComponentType, DragEvent, ReactNode } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { m } from 'framer-motion';
import {
  Bluetooth,
  Boxes,
  CheckCircle2,
  Cpu,
  Download,
  FileInput,
  FolderArchive,
  FolderOpen,
  Loader2,
  Pencil,
  Plus,
  RadioTower,
  RefreshCw,
  Save,
  Search,
  Send,
  ShieldAlert,
  Store,
  Trash2,
  Usb,
  Wifi,
  Wrench,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { types } from '../../../wailsjs/go/models';
import { apiService } from '../services/api';
import type {
  DeviceDebugCommandResult,
  HardwareRecommendation,
  ManagedDeviceDriverInfo,
} from '../types/app';
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  NumberInput,
  ToggleSwitch,
} from './ui';
import MarketplacePanel from './settings/MarketplacePanel';
import DeviceProfileEditorDialog from './devices/DeviceProfileEditorDialog';
import {
  createDraftFromProfile,
  formatSpeedRange,
  getProfileDisplayName,
  getProfileIdentity,
  normalizeSpeedUnit,
  normalizeTransport,
  summarizeConnection,
  type DeviceTransport,
  type DeviceProfileDraft,
} from './devices/profile-utils';

interface AdvancedDevicesPanelProps {
  config: types.AppConfig;
  isConnected: boolean;
  runtimeDeviceProfile?: types.DeviceProfile | null;
  onConfigChange: (config: types.AppConfig) => void;
}

type DeviceManagementTab = 'my-devices' | 'discover' | 'diy';
type MyDevicesFilter = 'all' | 'native' | 'compat';

function getErrorMessage(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}

function transportIcon(transport?: string) {
  switch (normalizeTransport(transport)) {
    case 'ble':
      return Bluetooth;
    case 'serial':
      return Usb;
    case 'hid':
      return RadioTower;
    case 'usb':
      return Usb;
    default:
      return Wifi;
  }
}

function isManualCompatibilityTransport(transport?: string) {
  const normalized = normalizeTransport(transport);
  return normalized === 'wifi' || normalized === 'serial';
}

function activeIdsByTransportFromConfig(config: types.AppConfig): Record<string, string> {
  const raw = (config as any).activeDeviceProfileIdsByTransport;
  return raw && typeof raw === 'object' ? raw as Record<string, string> : {};
}

function activeIdsByTransportFromPayload(payload?: types.DeviceProfilesPayload | null): Record<string, string> {
  const raw = (payload as any)?.activeIdsByTransport;
  return raw && typeof raw === 'object' ? raw as Record<string, string> : {};
}

function isLikelyHexCommand(value: string) {
  const trimmed = value.trim();
  return trimmed.length > 0 && /^[0-9a-fA-FxX\s,;:\-]+$/.test(trimmed) && /[0-9a-fA-F]/.test(trimmed);
}

function profileDraftFromDebugResult({
  activeProfile,
  config,
  result,
  displayName,
  notes,
}: {
  activeProfile: types.DeviceProfile | null;
  config: types.AppConfig;
  result: DeviceDebugCommandResult;
  displayName: string;
  notes: string;
}): DeviceProfileDraft {
  const draft = createDraftFromProfile(activeProfile);
  const command = (result.rawHex || result.frameHex || result.inputHex || '').trim();
  const transport = normalizeTransport(result.transport || activeProfile?.transport || (config as any).deviceTransport);
  const speedUnit = normalizeSpeedUnit(activeProfile?.speedUnit);

  draft.displayName = displayName;
  draft.transport = transport;
  draft.speedUnit = speedUnit;
  draft.commandEncoding = isLikelyHexCommand(command) ? 'hex' : 'raw';
  draft.checksum = draft.checksum || 'none';
  draft.setSpeedCommand = command;
  draft.notes = [draft.notes, notes].filter(Boolean).join('\n');

  if (transport === 'wifi' && !draft.endpoint.trim()) {
    draft.endpoint = ((config as any).fanControlDeviceIp || '').trim();
  }
  return draft;
}

function Section({
  title,
  description,
  icon: Icon,
  children,
  action,
}: {
  title: string;
  description?: string;
  icon: ComponentType<{ className?: string }>;
  children: ReactNode;
  action?: ReactNode;
}) {
  return (
    <section data-theme-ui="setting-section" className="rounded-[20px] border border-border/75 bg-card shadow-sm">
      <div data-theme-ui="setting-section-header" className="flex flex-col gap-3 border-b border-border/55 px-5 py-4 sm:flex-row sm:items-start sm:justify-between">
        <div className="flex min-w-0 gap-3">
          <div data-theme-ui="setting-section-icon" className="flex h-7 w-7 shrink-0 items-center justify-center rounded-[9px] bg-muted/70 text-primary">
            <Icon className="h-4 w-4 shrink-0" />
          </div>
          <div className="min-w-0">
            <h2 className="text-base font-semibold tracking-[-0.015em] text-foreground">{title}</h2>
            {description && <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">{description}</p>}
          </div>
        </div>
        {action && <div className="flex shrink-0 flex-wrap gap-2">{action}</div>}
      </div>
      <div className="divide-y divide-border/45">{children}</div>
    </section>
  );
}

function EmptyState({ children }: { children: ReactNode }) {
  return (
    <div className="px-4 py-8 text-center text-sm text-muted-foreground">
      {children}
    </div>
  );
}

function CapabilityPills({ profile }: { profile: types.DeviceProfile }) {
  const { t } = useTranslation();
  const caps = profile.capabilities;
  // displayFeatures 由档案直接给出「这张卡片要展示什么」，是通用能力位之外的第二条来源。
  const displayFeatureKeys: Record<string, string> = {
    readState: 'advancedDevices.capabilities.read',
    setSpeed: 'advancedDevices.capabilities.setSpeed',
    manualGears: 'fanCurve.manualGear.title',
    customSpeed: 'controlPanel.fan.customSpeedTitle',
    gearLight: 'advancedDevices.capabilities.gearLight',
    lighting: 'advancedDevices.capabilities.lighting',
    brightness: 'advancedDevices.capabilities.brightness',
    powerOnStart: 'advancedDevices.capabilities.powerOnStart',
    smartStartStop: 'advancedDevices.capabilities.smartStartStop',
  };
  const declaredLabels: string[] = (Array.isArray((profile as any)?.displayFeatures)
    ? ((profile as any).displayFeatures as string[])
    : []
  )
    // 未知 id 不显示，不猜文案（与 Go 侧 IsKnownDeviceDisplayFeature 同口径）。
    .map((id) => displayFeatureKeys[id])
    .filter(Boolean)
    .map((key) => t(key));

  const items = [
    caps?.supportsReadState ? t('advancedDevices.capabilities.read') : '',
    caps?.supportsSetSpeed ? t('advancedDevices.capabilities.setSpeed') : '',
    caps?.supportsManualGears ? t('fanCurve.manualGear.title') : '',
    caps?.supportsCustomSpeed ? t('controlPanel.fan.customSpeedTitle') : '',
    caps?.supportsDebugFrames ? t('advancedDevices.capabilities.debugFrames') : '',
    caps?.supportsRawCommands ? t('advancedDevices.capabilities.raw') : '',
    (caps as any)?.supportsGearLight ? t('advancedDevices.capabilities.gearLight') : '',
    caps?.supportsLighting ? t('advancedDevices.capabilities.lighting') : '',
    ((caps as any)?.supportsBrightness || caps?.supportsLighting) ? t('advancedDevices.capabilities.brightness') : '',
    caps?.supportsPowerOnStart ? t('advancedDevices.capabilities.powerOnStart') : '',
    caps?.supportsSmartStartStop ? t('advancedDevices.capabilities.smartStartStop') : '',
    (caps as any)?.supportsScreen ? t('advancedDevices.capabilities.screen') : '',
    ...declaredLabels,
  ]
    .filter(Boolean)
    // 去重：某项可能同时来自能力位与 displayFeatures。
    .filter((item, index, all) => all.indexOf(item) === index);

  if (items.length === 0) {
    return <span className="text-xs text-muted-foreground">{t('advancedDevices.capabilities.none')}</span>;
  }

  return (
    <div className="flex flex-wrap gap-1.5">
      {items.map((item) => (
        <span key={item} className="rounded-full border border-border/70 bg-muted/45 px-2 py-0.5 text-[11px] text-muted-foreground">
          {item}
        </span>
      ))}
    </div>
  );
}

function ProfileRow({
  profile,
  connected = false,
  active,
  selectable = true,
  onSelect,
  onEdit,
  onDelete,
}: {
  profile: types.DeviceProfile;
  connected?: boolean;
  active?: boolean;
  selectable?: boolean;
  onSelect?: (profileID: string) => void;
  onEdit?: (profile: types.DeviceProfile) => void;
  onDelete?: (profile: types.DeviceProfile) => void;
}) {
  const { t } = useTranslation();
  const Icon = transportIcon(profile.transport);
  const identity = getProfileIdentity(profile);
  const displayName = getProfileDisplayName(profile, t('advancedDevices.status.unnamedDevice'));
  const isManualCompat = isManualCompatibilityTransport(profile.transport);

  return (
    <div data-theme-ui="setting-row" className="flex flex-col gap-3 px-5 py-4 transition-colors duration-200 hover:bg-muted/25 lg:flex-row lg:items-center lg:justify-between">
      <div className="flex min-w-0 gap-3.5">
        <div data-theme-ui="setting-row-icon" className="flex h-10 w-10 shrink-0 items-center justify-center rounded-[11px] border border-border/70 bg-background text-muted-foreground">
          <Icon className="h-4.5 w-4.5" />
        </div>
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <div className="truncate text-[15px] font-semibold tracking-[-0.01em] text-foreground">{displayName}</div>
            {connected && <Badge variant="success">{t('advancedDevices.status.connected')}</Badge>}
            {active && isManualCompat && <Badge variant="info">{t('advancedDevices.status.active')}</Badge>}
            {!isManualCompat && !connected && (
              <Badge variant="default">{t('advancedDevices.status.autoReady')}</Badge>
            )}
            {profile.builtIn
              ? <Badge variant="info">{t('advancedDevices.status.builtin')}</Badge>
              : <Badge>{t('advancedDevices.status.user')}</Badge>}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
            <span>{t(`advancedDevices.transport.${normalizeTransport(profile.transport)}`)}</span>
            <span>{formatSpeedRange(profile)}</span>
            {identity && <span className="truncate">{identity}</span>}
          </div>
          <div className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">{summarizeConnection(profile)}</div>
          <div className="mt-2">
            <CapabilityPills profile={profile} />
          </div>
        </div>
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-2 lg:justify-end">
        {selectable && (
          <Button
            variant={active ? 'secondary' : 'outline'}
            size="sm"
            onClick={() => onSelect?.(profile.id)}
            disabled={active}
            icon={<CheckCircle2 className="h-3.5 w-3.5" />}
          >
            {active ? t('advancedDevices.status.active') : t('advancedDevices.actions.setActive')}
          </Button>
        )}
        {onEdit && !profile.builtIn && (
          <Button
            variant="outline"
            size="sm"
            onClick={() => onEdit(profile)}
            icon={<Pencil className="h-3.5 w-3.5" />}
          >
            {t('advancedDevices.actions.editDevice')}
          </Button>
        )}
        {onDelete && !profile.builtIn && (
          <Button
            variant="danger"
            size="sm"
            onClick={() => onDelete(profile)}
            icon={<Trash2 className="h-3.5 w-3.5" />}
          >
            {t('common.actions.delete')}
          </Button>
        )}
      </div>
    </div>
  );
}

function DriverRow({
  driverItem,
  toggling,
  connecting,
  highlighted,
  onToggle,
  onConnect,
  onUninstall,
}: {
  driverItem: ManagedDeviceDriverInfo;
  toggling: boolean;
  connecting?: boolean;
  highlighted?: boolean;
  onToggle: (driverID: string, enabled: boolean) => void;
  onConnect?: (driverID: string) => void;
  onUninstall?: (driverItem: ManagedDeviceDriverInfo) => void;
}) {
  const { t } = useTranslation();
  const Icon = transportIcon(driverItem.transport || 'hid');
  const capLabels: Record<string, string> = {
    read: t('advancedDevices.capabilities.read'),
    setSpeed: t('advancedDevices.capabilities.setSpeed'),
    smartStartStop: t('advancedDevices.capabilities.smartStartStop'),
    shutdownDelay: t('advancedDevices.capabilities.shutdownDelay'),
  };
  const pills = (driverItem.capabilities || []).map((c) => capLabels[c] || c).filter(Boolean);
  const controlLabel = driverItem.controlUnit === 'percent_1000'
    ? '0.1% PWM'
    : driverItem.controlUnit === 'rpm'
      ? 'RPM'
      : driverItem.controlUnit || '';
  const telemetryLabel = driverItem.telemetryUnit === 'rpm' ? 'RPM' : '';

  return (
    <div
      data-theme-ui="setting-row"
      className={`flex flex-col gap-3 px-5 py-4 transition-colors duration-200 hover:bg-muted/25 lg:flex-row lg:items-center lg:justify-between ${
        highlighted ? 'bg-primary/8 ring-1 ring-inset ring-primary/35' : ''
      }`}
    >
      <div className="flex min-w-0 gap-3.5">
        <div data-theme-ui="setting-row-icon" className="flex h-10 w-10 shrink-0 items-center justify-center rounded-[11px] border border-border/70 bg-background text-muted-foreground">
          <Icon className="h-4.5 w-4.5" />
        </div>
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <div className="truncate text-[15px] font-semibold tracking-[-0.01em] text-foreground">
              {driverItem.name || driverItem.id}
            </div>
            {driverItem.connected && <Badge variant="success">{t('advancedDevices.status.connected')}</Badge>}
            {!driverItem.connected && driverItem.enabled && driverItem.supported && (
              <Badge variant="default">{t('advancedDevices.status.autoReady')}</Badge>
            )}
            {!driverItem.enabled && (
              <Badge variant="warning">{t('advancedDevices.status.disabled')}</Badge>
            )}
            <Badge variant={driverItem.source === 'external-driver' ? 'default' : 'info'}>
              {driverItem.source === 'external-driver'
                ? t('advancedDevices.status.externalDriver')
                : t('advancedDevices.status.builtinDriver')}
            </Badge>
            {driverItem.version && (
              <span className="font-mono text-[11px] text-muted-foreground">v{driverItem.version}</span>
            )}
            {driverItem.firmwareVersion && (
              <span className="rounded-md bg-muted/70 px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                {driverItem.firmwareVersion}
              </span>
            )}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
            <span>{t(`advancedDevices.transport.${normalizeTransport(driverItem.transport)}`)}</span>
            {driverItem.vendor && <span>{driverItem.vendor}</span>}
            {controlLabel && <span>{telemetryLabel ? `${controlLabel} / ${telemetryLabel}` : controlLabel}</span>}
          </div>
          {driverItem.description && (
            <div className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">{driverItem.description}</div>
          )}
          {driverItem.reason && (
            <div className="mt-1 text-xs text-amber-600 dark:text-amber-400">{driverItem.reason}</div>
          )}
          {pills.length > 0 && (
            <div className="mt-2 flex flex-wrap gap-1.5">
              {pills.map((item) => (
                <span key={item} className="rounded-full border border-border/70 bg-muted/45 px-2 py-0.5 text-[11px] text-muted-foreground">
                  {item}
                </span>
              ))}
            </div>
          )}
        </div>
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-3 lg:justify-end">
        {!driverItem.connected && driverItem.enabled && driverItem.supported && onConnect && (
          <Button
            variant="outline"
            size="sm"
            loading={Boolean(connecting)}
            onClick={() => onConnect(driverItem.id)}
          >
            {t('advancedDevices.actions.connectDriver')}
          </Button>
        )}
        {driverItem.canUninstall && onUninstall && (
          <Button
            variant="danger"
            size="sm"
            onClick={() => onUninstall(driverItem)}
            icon={<Trash2 className="h-3.5 w-3.5" />}
          >
            {t('advancedDevices.actions.uninstallDriver')}
          </Button>
        )}
        {driverItem.canDisable && (
          <ToggleSwitch
            enabled={driverItem.enabled}
            disabled={toggling || !driverItem.supported}
            onChange={(checked) => onToggle(driverItem.id, checked)}
            size="sm"
            color="blue"
          />
        )}
      </div>
    </div>
  );
}

function GuardedEntry({
  onFirstConfirm,
}: {
  onFirstConfirm: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div data-page-reveal="cards" className="mx-auto flex min-h-[58vh] max-w-2xl items-center justify-center px-3 py-10">
      <m.div
        data-theme-card="advanced-gate"
        initial={{ opacity: 0, y: 12, scale: 0.985 }}
        animate={{ opacity: 1, y: 0, scale: 1 }}
        transition={{ duration: 0.24, ease: [0.22, 1, 0.36, 1] }}
        className="flex w-full flex-col items-center rounded-[20px] border border-border/75 bg-card px-7 py-9 text-center shadow-sm"
      >
        <m.div
          initial={{ opacity: 0, scale: 0.88 }}
          animate={{ opacity: 1, scale: 1 }}
          transition={{ duration: 0.22, delay: 0.06, ease: 'easeOut' }}
          data-theme-ui="setting-row-icon"
          className="mb-5 flex h-14 w-14 items-center justify-center rounded-2xl border border-border/75 bg-muted/50 text-amber-600 dark:text-amber-300"
        >
          <ShieldAlert className="h-7 w-7" />
        </m.div>
        <h1 className="text-2xl font-semibold tracking-[-0.02em] text-foreground">{t('advancedDevices.gate.title')}</h1>
        <p className="mt-3 max-w-xl text-sm leading-7 text-muted-foreground">{t('advancedDevices.gate.description')}</p>
        <div
          data-theme-ui="setting-subcard"
          className="mt-5 rounded-2xl border border-border/70 border-l-2 border-l-amber-500/70 bg-muted/35 px-4 py-3 text-left text-sm leading-6 text-foreground/90"
        >
          <div className="font-semibold text-foreground">{t('advancedDevices.gate.warningTitle')}</div>
          <div className="mt-1 text-xs leading-6 text-muted-foreground">{t('advancedDevices.gate.warningBody')}</div>
        </div>
        <Button className="mt-6" onClick={onFirstConfirm} icon={<ShieldAlert className="h-4 w-4" />}>
          {t('advancedDevices.gate.primary')}
        </Button>
      </m.div>
    </div>
  );
}

function ImportDevicePanel({
  importCode,
  busy,
  onImportCodeChange,
  onImport,
  onImportFile,
}: {
  importCode: string;
  busy: boolean;
  onImportCodeChange: (value: string) => void;
  onImport: () => void;
  onImportFile: (file: File) => void;
}) {
  const { t } = useTranslation();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [dragActive, setDragActive] = useState(false);

  const handleFileList = (files: FileList | null) => {
    const file = files?.[0];
    if (file) {
      onImportFile(file);
    }
  };

  const handleDrop = (event: DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    setDragActive(false);
    handleFileList(event.dataTransfer.files);
  };

  return (
    <div>
      <div className="space-y-3 px-4 py-4">
        <div className="flex items-center justify-between gap-2">
          <div className="text-sm font-medium text-foreground">{t('advancedDevices.importExport.importTitle')}</div>
          <div className="flex flex-wrap justify-end gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => fileInputRef.current?.click()}
              disabled={busy}
              icon={<FileInput className="h-3.5 w-3.5" />}
            >
              {t('advancedDevices.importExport.chooseFile')}
            </Button>
            <Button variant="secondary" size="sm" onClick={onImport} loading={busy} icon={<FileInput className="h-3.5 w-3.5" />}>
              {t('common.actions.import')}
            </Button>
          </div>
        </div>
        <input
          ref={fileInputRef}
          type="file"
          accept=".fcdp,.txt,.json,application/json,text/plain"
          className="hidden"
          onChange={(event) => {
            handleFileList(event.target.files);
            event.target.value = '';
          }}
        />
        <div
          role="button"
          tabIndex={0}
          onClick={() => fileInputRef.current?.click()}
          onKeyDown={(event) => {
            if (event.key === 'Enter' || event.key === ' ') {
              event.preventDefault();
              fileInputRef.current?.click();
            }
          }}
          onDragOver={(event) => {
            event.preventDefault();
            setDragActive(true);
          }}
          onDragLeave={() => setDragActive(false)}
          onDrop={handleDrop}
          className={`rounded-xl border border-dashed px-3 py-3 text-sm transition-colors ${
            dragActive
              ? 'border-primary bg-primary/10 text-primary'
              : 'border-border bg-muted/25 text-muted-foreground hover:border-primary/45 hover:bg-muted/45'
          }`}
        >
          <div className="font-medium text-foreground">{t('advancedDevices.importExport.dropTitle')}</div>
          <div className="mt-1 text-xs leading-relaxed">{t('advancedDevices.importExport.dropHint')}</div>
        </div>
        <textarea
          value={importCode}
          onChange={(event) => onImportCodeChange(event.target.value)}
          rows={5}
          className="w-full resize-none rounded-lg border border-border bg-background px-3 py-2 font-mono text-xs leading-relaxed outline-none ring-offset-background transition-colors focus-visible:ring-2 focus-visible:ring-ring"
          placeholder={t('advancedDevices.importExport.importPlaceholder')}
        />
      </div>
    </div>
  );
}

function DebugProfilePanel({
  isConnected,
  activeProfile,
  config,
  onSaveDraft,
}: {
  isConnected: boolean;
  activeProfile: types.DeviceProfile | null;
  config: types.AppConfig;
  onSaveDraft: (draft: DeviceProfileDraft) => void;
}) {
  const { t } = useTranslation();
  const [rawCommand, setRawCommand] = useState('27');
  const [waitMs, setWaitMs] = useState(800);
  const [result, setResult] = useState<DeviceDebugCommandResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [pendingCommand, setPendingCommand] = useState<{ command: string; waitMs: number } | null>(null);

  const closeConfirm = () => {
    if (loading) return;
    setConfirmOpen(false);
    setPendingCommand(null);
  };

  const requestCommandSend = () => {
    const command = rawCommand.trim();
    if (!command) {
      toast.warning(t('advancedDevices.validation.rawCommandRequired'));
      return;
    }
    if (!isConnected) {
      toast.warning(t('advancedDevices.debug.notConnected'));
      return;
    }
    setPendingCommand({ command, waitMs });
    setConfirmOpen(true);
  };

  const sendCommand = async () => {
    const command = pendingCommand?.command ?? rawCommand.trim();
    const commandWaitMs = pendingCommand?.waitMs ?? waitMs;
    if (!command) {
      toast.warning(t('advancedDevices.validation.rawCommandRequired'));
      return;
    }
    setLoading(true);
    try {
      const response = await apiService.sendDeviceDebugCommand(command, commandWaitMs);
      setResult(response);
      toast.success(t('advancedDevices.toast.debugSent'));
      setConfirmOpen(false);
      setPendingCommand(null);
    } catch (error) {
      toast.error(t('advancedDevices.toast.debugFailed', { error: getErrorMessage(error) }));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="space-y-4 px-4 py-4">
      <div className="rounded-xl border border-amber-300/40 bg-amber-500/10 px-3 py-2 text-xs leading-6 text-amber-900 dark:border-amber-700/40 dark:text-amber-100">
        {t('advancedDevices.debug.warning')}
      </div>
      <div className="grid grid-cols-1 gap-3 lg:grid-cols-[1fr_140px_auto] lg:items-end">
        <label className="space-y-1.5">
          <span className="text-xs font-medium text-muted-foreground">{t('advancedDevices.fields.rawCommand')}</span>
          <input
            value={rawCommand}
            onChange={(event) => setRawCommand(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Enter') requestCommandSend();
            }}
            className="h-10 w-full rounded-md border border-input bg-background px-3 font-mono text-xs text-foreground outline-none ring-offset-background transition-colors focus-visible:ring-2 focus-visible:ring-ring"
            placeholder="27 or 5A A5 27 02 29"
          />
        </label>
        <NumberInput
          value={waitMs}
          onChange={setWaitMs}
          min={0}
          max={5000}
          step={50}
          label={t('advancedDevices.fields.waitMs')}
        />
        <Button
          onClick={requestCommandSend}
          loading={loading}
          disabled={!isConnected}
          icon={<Send className="h-4 w-4" />}
        >
          {t('advancedDevices.actions.send')}
        </Button>
      </div>
      {!isConnected && (
        <div className="text-xs text-muted-foreground">{t('advancedDevices.debug.notConnected')}</div>
      )}
      <div className="min-h-32 max-h-72 overflow-auto rounded-xl border border-border bg-background p-3">
        {result ? (
          <pre className="min-w-max whitespace-pre font-mono text-xs leading-5 text-foreground/90">{JSON.stringify(result, null, 2)}</pre>
        ) : (
          <div className="flex h-24 items-center justify-center text-sm text-muted-foreground">
            {t('advancedDevices.debug.resultPlaceholder')}
          </div>
        )}
      </div>
      {result && (
        <div className="flex flex-col gap-2 rounded-xl border border-border bg-muted/25 px-3 py-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="text-xs leading-6 text-muted-foreground">
            {t('advancedDevices.debug.saveProfileHint')}
          </div>
          <Button
            variant="outline"
            size="sm"
            icon={<Save className="h-3.5 w-3.5" />}
            onClick={() => {
              toast.dismiss();
              const transport = normalizeTransport(result.transport || activeProfile?.transport || (config as any).deviceTransport);
              if (!isManualCompatibilityTransport(transport)) {
                toast.info(t('advancedDevices.toast.nativeAutoManaged'));
                return;
              }
              const baseName = activeProfile
                ? getProfileDisplayName(activeProfile, t(`advancedDevices.transport.${transport}`))
                : t(`advancedDevices.transport.${transport}`);
              onSaveDraft(profileDraftFromDebugResult({
                activeProfile,
                config,
                result,
                displayName: t('advancedDevices.debug.profileName', { name: baseName }),
                notes: t('advancedDevices.debug.profileNotes', {
                  command: result.inputHex || result.rawHex,
                  waitMs: result.waitMs,
                }),
              }));
            }}
          >
            {t('advancedDevices.actions.saveDebugProfile')}
          </Button>
        </div>
      )}
      <Dialog
        open={confirmOpen}
        onOpenChange={(open) => {
          if (open) {
            setConfirmOpen(true);
          } else {
            closeConfirm();
          }
        }}
      >
        <DialogContent className="max-h-[calc(100vh-2rem)] w-[calc(100vw-2rem)] max-w-lg overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ShieldAlert className="h-5 w-5 text-amber-600" />
              {t('advancedDevices.debug.confirmTitle')}
            </DialogTitle>
            <DialogDescription>{t('advancedDevices.debug.confirmDescription')}</DialogDescription>
          </DialogHeader>
          <div className="space-y-3 rounded-lg border border-border bg-muted/35 p-3 text-sm">
            <div className="space-y-1">
              <div className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                {t('advancedDevices.debug.confirmCommand')}
              </div>
              <pre className="max-h-28 overflow-auto rounded-md bg-background px-3 py-2 font-mono text-xs text-foreground">{pendingCommand?.command ?? ''}</pre>
            </div>
            <div className="flex items-center justify-between gap-4 text-xs text-muted-foreground">
              <span>{t('advancedDevices.debug.confirmWait')}</span>
              <span className="font-mono text-foreground">{pendingCommand?.waitMs ?? waitMs} ms</span>
            </div>
          </div>
          <DialogFooter>
            <Button variant="secondary" onClick={closeConfirm}>
              {t('common.actions.cancel')}
            </Button>
            <Button
              variant="danger"
              loading={loading}
              onClick={() => void sendCommand()}
              icon={<Send className="h-4 w-4" />}
            >
              {t('advancedDevices.debug.confirmSend')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function DeleteDeviceDialog({
  profile,
  busy,
  onOpenChange,
  onConfirm,
}: {
  profile: types.DeviceProfile | null;
  busy: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation();
  const Icon = transportIcon(profile?.transport);
  const displayName = profile ? getProfileDisplayName(profile, t('advancedDevices.status.unnamedDevice')) : '';

  return (
    <Dialog open={Boolean(profile)} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Trash2 className="h-5 w-5 text-destructive" />
            {t('advancedDevices.dialog.deleteTitle')}
          </DialogTitle>
          <DialogDescription>{t('advancedDevices.dialog.deleteDescription')}</DialogDescription>
        </DialogHeader>

        {profile && (
          <div className="space-y-3">
            <div className="flex gap-3 rounded-xl border border-border bg-muted/35 p-3">
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border border-border/70 bg-background text-muted-foreground">
                <Icon className="h-4.5 w-4.5" />
              </div>
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold text-foreground">{displayName}</div>
                <div className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted-foreground">
                  <span>{t(`advancedDevices.transport.${normalizeTransport(profile.transport)}`)}</span>
                  <span>{formatSpeedRange(profile)}</span>
                </div>
                <div className="mt-1 truncate text-xs text-muted-foreground">{summarizeConnection(profile)}</div>
              </div>
            </div>
            <div className="rounded-xl border border-destructive/25 bg-destructive/5 px-3 py-2 text-xs leading-6 text-destructive">
              {t('advancedDevices.dialog.deleteWarning')}
            </div>
          </div>
        )}

        <DialogFooter>
          <Button variant="secondary" onClick={() => onOpenChange(false)} disabled={busy}>
            {t('common.actions.cancel')}
          </Button>
          <Button
            variant="danger"
            loading={busy}
            onClick={onConfirm}
            icon={<Trash2 className="h-4 w-4" />}
          >
            {t('advancedDevices.dialog.deleteAction')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function AdvancedDevicesPanel({
  config,
  isConnected,
  runtimeDeviceProfile,
  onConfigChange,
}: AdvancedDevicesPanelProps) {
  const { t } = useTranslation();
  const [activeSubTab, setActiveSubTab] = useState<DeviceManagementTab>('my-devices');
  const [deviceFilter, setDeviceFilter] = useState<MyDevicesFilter>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [diyUnlocked, setDiyUnlocked] = useState(false);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [importingDriverZip, setImportingDriverZip] = useState(false);
  const [togglingDriverMap, setTogglingDriverMap] = useState<Record<string, boolean>>({});
  const [connectingDriverId, setConnectingDriverId] = useState<string | null>(null);
  const [installingRecId, setInstallingRecId] = useState<string | null>(null);
  const [profiles, setProfiles] = useState<types.DeviceProfile[]>([]);
  const [deviceDrivers, setDeviceDrivers] = useState<ManagedDeviceDriverInfo[]>([]);
  const [hardwareRecommendations, setHardwareRecommendations] = useState<HardwareRecommendation[]>([]);
  const [activeId, setActiveId] = useState((config as any).activeDeviceProfileId || '');
  const [activeIdsByTransport, setActiveIdsByTransport] = useState<Record<string, string>>(
    () => activeIdsByTransportFromConfig(config),
  );
  const [addOpen, setAddOpen] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [editProfileDraft, setEditProfileDraft] = useState<DeviceProfileDraft | null>(null);
  const [debugProfileOpen, setDebugProfileOpen] = useState(false);
  const [debugProfileDraft, setDebugProfileDraft] = useState<DeviceProfileDraft | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<types.DeviceProfile | null>(null);
  const [uninstallDriverTarget, setUninstallDriverTarget] = useState<ManagedDeviceDriverInfo | null>(null);
  const [removeDriverData, setRemoveDriverData] = useState(false);
  const [uninstallingDriver, setUninstallingDriver] = useState(false);
  const [driverMarketRefreshNonce, setDriverMarketRefreshNonce] = useState(0);
  const [highlightedDriverId, setHighlightedDriverId] = useState<string | null>(null);
  const [importCode, setImportCode] = useState('');

  useEffect(() => {
    if (!highlightedDriverId) return;
    const timer = window.setTimeout(() => setHighlightedDriverId(null), 2200);
    return () => window.clearTimeout(timer);
  }, [highlightedDriverId]);

  const activeProfile = useMemo(
    () => profiles.find((profile) => profile.id === activeId) || profiles[0] || null,
    [activeId, profiles],
  );
  const exportableUserProfiles = useMemo(
    () => profiles.filter((profile) => !profile.builtIn),
    [profiles],
  );
  const nativeProfiles = useMemo(
    () => profiles.filter((profile) => !isManualCompatibilityTransport(profile.transport)),
    [profiles],
  );
  const compatProfiles = useMemo(
    () => profiles.filter((profile) => isManualCompatibilityTransport(profile.transport)),
    [profiles],
  );
  const normalizedQuery = searchQuery.trim().toLowerCase();
  const filteredDrivers = useMemo(() => {
    if (!normalizedQuery) return deviceDrivers;
    return deviceDrivers.filter((item) =>
      [item.name, item.id, item.vendor, item.description, item.transport, item.deviceFamily]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
        .includes(normalizedQuery),
    );
  }, [deviceDrivers, normalizedQuery]);
  const filteredNativeProfiles = useMemo(() => {
    if (!normalizedQuery) return nativeProfiles;
    return nativeProfiles.filter((p) =>
      [p.displayName, p.model, p.vendor, p.id, p.transport, summarizeConnection(p)]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
        .includes(normalizedQuery),
    );
  }, [nativeProfiles, normalizedQuery]);
  const filteredCompatProfiles = useMemo(() => {
    if (!normalizedQuery) return compatProfiles;
    return compatProfiles.filter((p) =>
      [p.displayName, p.model, p.vendor, p.id, p.transport, summarizeConnection(p)]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
        .includes(normalizedQuery),
    );
  }, [compatProfiles, normalizedQuery]);

  const connectedDisplayName = useMemo(() => {
    if (!isConnected) return '';
    const activeDriver = deviceDrivers.find((d) => d.connected);
    if (activeDriver) return activeDriver.name || activeDriver.id;
    if (runtimeDeviceProfile) {
      return getProfileDisplayName(runtimeDeviceProfile, t('advancedDevices.status.unnamedDevice'));
    }
    return '';
  }, [deviceDrivers, isConnected, runtimeDeviceProfile, t]);

  const refreshConfig = useCallback(async () => {
    try {
      const latest = await apiService.getConfig();
      onConfigChange(types.AppConfig.createFrom(latest));
    } catch {
      /* Config events also update the store; this is only an eager refresh. */
    }
  }, [onConfigChange]);

  const loadProfiles = useCallback(async () => {
    setLoading(true);
    try {
      const [payload, drivers, recs] = await Promise.all([
        apiService.getDeviceProfiles(),
        apiService.getDeviceDrivers().catch(() => [] as ManagedDeviceDriverInfo[]),
        apiService.getHardwareRecommendations().catch(() => [] as HardwareRecommendation[]),
      ]);
      const nextProfiles = Array.isArray(payload?.profiles) ? payload.profiles : [];
      setProfiles(nextProfiles);
      setDeviceDrivers(Array.isArray(drivers) ? drivers : []);
      setHardwareRecommendations(Array.isArray(recs) ? recs : []);
      setActiveId(payload?.activeId || nextProfiles[0]?.id || '');
      setActiveIdsByTransport(activeIdsByTransportFromPayload(payload));
    } catch (error) {
      toast.error(t('advancedDevices.toast.loadFailed', { error: getErrorMessage(error) }));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadProfiles();
    const unsubRecs = apiService.onHardwareRecommendationsUpdate((recs) => {
      setHardwareRecommendations(Array.isArray(recs) ? recs : []);
    });
    return () => {
      unsubRecs();
    };
  }, [loadProfiles, isConnected]);

  useEffect(() => {
    const configActiveId = ((config as any).activeDeviceProfileId || '') as string;
    if (configActiveId) {
      setActiveId(configActiveId);
    }
    setActiveIdsByTransport(activeIdsByTransportFromConfig(config));
  }, [config]);

  const handleToggleDriver = useCallback(async (driverID: string, enabled: boolean) => {
    setTogglingDriverMap((prev) => ({ ...prev, [driverID]: true }));
    try {
      const updated = await apiService.setDeviceDriverEnabled(driverID, enabled);
      setDeviceDrivers(updated);
      await refreshConfig();
      toast.success(
        enabled
          ? t('advancedDevices.toast.driverEnabled')
          : t('advancedDevices.toast.driverDisabled'),
      );
    } catch (error) {
      toast.error(t('advancedDevices.toast.driverToggleFailed', { error: getErrorMessage(error) }));
    } finally {
      setTogglingDriverMap((prev) => ({ ...prev, [driverID]: false }));
    }
  }, [refreshConfig, t]);

  const handleConnectDriver = useCallback(async (driverID: string) => {
    setConnectingDriverId(driverID);
    try {
      await apiService.connectDeviceDriver(driverID);
      toast.success(t('advancedDevices.toast.driverConnected'));
      await loadProfiles();
    } catch (error) {
      toast.error(t('advancedDevices.toast.driverConnectFailed', { error: getErrorMessage(error) }));
    } finally {
      setConnectingDriverId(null);
    }
  }, [loadProfiles, t]);

  const handleInstallRecommendedDriver = useCallback(async (rec: HardwareRecommendation) => {
    setInstallingRecId(rec.pluginId);
    try {
      const res = await apiService.installMarketplaceDriver(rec.pluginId, '', '');
      if (!res) return;
      if (res.activeDeviceBusy) {
        toast.info(t('advancedDevices.toast.driverInstalledBusy', { name: res.name || rec.name }), {
          action: {
            label: t('advancedDevices.actions.switchNow'),
            onClick: () => { void handleConnectDriver(res.id); },
          },
        });
      } else {
        toast.success(t('advancedDevices.toast.driverInstalled', { name: res.name || rec.name }));
      }
      await loadProfiles();
      setDriverMarketRefreshNonce((n) => n + 1);
    } catch (error) {
      toast.error(t('advancedDevices.toast.driverInstallFailed', { error: getErrorMessage(error) }));
    } finally {
      setInstallingRecId(null);
    }
  }, [handleConnectDriver, loadProfiles, t]);

  const handleImportDriverZip = useCallback(async () => {
    setImportingDriverZip(true);
    try {
      const res = await apiService.importDeviceDriverPackage('');
      if (!res) return;
      if (res.activeDeviceBusy) {
        toast.info(t('advancedDevices.toast.driverInstalledBusy', { name: res.name || res.id }), {
          action: {
            label: t('advancedDevices.actions.switchNow'),
            onClick: () => { void handleConnectDriver(res.id); },
          },
        });
      } else {
        toast.success(t('advancedDevices.toast.driverInstalled', { name: res.name || res.id }));
      }
      await loadProfiles();
      setDriverMarketRefreshNonce((n) => n + 1);
    } catch (error) {
      toast.error(t('advancedDevices.toast.driverInstallFailed', { error: getErrorMessage(error) }));
    } finally {
      setImportingDriverZip(false);
    }
  }, [handleConnectDriver, loadProfiles, t]);

  const handleConfirmUninstallDriver = useCallback(async () => {
    if (!uninstallDriverTarget) return;
    setUninstallingDriver(true);
    try {
      await apiService.uninstallDeviceDriver(uninstallDriverTarget.id, removeDriverData);
      toast.success(t('advancedDevices.toast.driverUninstalled', { name: uninstallDriverTarget.name }));
      setUninstallDriverTarget(null);
      setRemoveDriverData(false);
      await loadProfiles();
      setDriverMarketRefreshNonce((n) => n + 1);
    } catch (error) {
      toast.error(t('advancedDevices.toast.driverUninstallFailed', { error: getErrorMessage(error) }));
    } finally {
      setUninstallingDriver(false);
    }
  }, [loadProfiles, removeDriverData, t, uninstallDriverTarget]);

  const handleSelectProfile = async (profileID: string) => {
    if (!profileID || profileID === activeId) return;
    const current = profiles.find((profile) => profile.id === profileID);
    if (current && !isManualCompatibilityTransport(current.transport)) {
      toast.info(t('advancedDevices.toast.nativeAutoManaged'));
      return;
    }
    setBusy(true);
    try {
      const profile = await apiService.setActiveDeviceProfile(profileID);
      setActiveId(profile.id);
      setActiveIdsByTransport((prev) => ({
        ...prev,
        [normalizeTransport(profile.transport)]: profile.id,
      }));
      await refreshConfig();
      await loadProfiles();
      toast.success(t('advancedDevices.toast.profileActivated'));
    } catch (error) {
      toast.error(t('advancedDevices.toast.activeFailed', { error: getErrorMessage(error) }));
    } finally {
      setBusy(false);
    }
  };

  const handleSaveProfile = async (profile: types.DeviceProfile, setActive: boolean) => {
    const shouldSetActive = setActive && isManualCompatibilityTransport(profile.transport);
    const saved = await apiService.saveDeviceProfile(profile, shouldSetActive);
    if (shouldSetActive) {
      setActiveId(saved.id);
      setActiveIdsByTransport((prev) => ({
        ...prev,
        [normalizeTransport(saved.transport)]: saved.id,
      }));
    }
    await refreshConfig();
    await loadProfiles();
    toast.success(t('advancedDevices.toast.saved'));
  };

  const handleSaveDebugDraft = (draft: DeviceProfileDraft) => {
    setDebugProfileDraft(draft);
    setDebugProfileOpen(true);
  };

  const handleEditProfile = (profile: types.DeviceProfile) => {
    setEditProfileDraft(createDraftFromProfile(profile));
    setEditOpen(true);
  };

  const requestDeleteProfile = (profile: types.DeviceProfile) => {
    setDeleteTarget(profile);
  };

  const confirmDeleteProfile = async () => {
    if (!deleteTarget?.id) return;
    setBusy(true);
    try {
      await apiService.deleteDeviceProfile(deleteTarget.id);
      await refreshConfig();
      await loadProfiles();
      setDeleteTarget(null);
      toast.success(t('advancedDevices.toast.deleted'));
    } catch (error) {
      toast.error(t('advancedDevices.toast.deleteFailed', { error: getErrorMessage(error) }));
    } finally {
      setBusy(false);
    }
  };

  const handleBatchExport = async () => {
    setBusy(true);
    try {
      const path = await apiService.exportDeviceProfilesToFile();
      if (path) {
        toast.success(t('advancedDevices.toast.exportDownloaded'));
      }
    } catch (error) {
      toast.error(t('advancedDevices.toast.exportFailed', { error: getErrorMessage(error) }));
    } finally {
      setBusy(false);
    }
  };

  const handleImport = async (code?: string, rethrow = false) => {
    const source = (code ?? importCode).trim();
    if (!source) {
      toast.warning(t('advancedDevices.toast.importMissing'));
      return;
    }
    setBusy(true);
    try {
      await apiService.importDeviceProfiles(source);
      setImportCode('');
      await refreshConfig();
      await loadProfiles();
      toast.success(t('advancedDevices.toast.imported'));
    } catch (error) {
      toast.error(t('advancedDevices.toast.importFailed', { error: getErrorMessage(error) }));
      if (rethrow) {
        throw error;
      }
    } finally {
      setBusy(false);
    }
  };

  const handleImportFile = async (file: File) => {
    setBusy(true);
    try {
      const code = await file.text();
      setImportCode(code);
      await handleImport(code);
    } catch (error) {
      toast.error(t('advancedDevices.toast.importFileFailed', { error: getErrorMessage(error) }));
    } finally {
      setBusy(false);
    }
  };

  const nativeTotalCount = deviceDrivers.length + nativeProfiles.length;
  const compatTotalCount = compatProfiles.length;
  const allTotalCount = nativeTotalCount + compatTotalCount;
  const subTabs: Array<{ id: DeviceManagementTab; label: string; icon: ComponentType<{ className?: string }> }> = [
    { id: 'my-devices', label: t('advancedDevices.tabs.myDevices'), icon: Boxes },
    { id: 'discover', label: t('advancedDevices.tabs.discover'), icon: Store },
    { id: 'diy', label: t('advancedDevices.tabs.diy'), icon: Wrench },
  ];

  return (
    <div data-page-reveal="cards" className="space-y-4">
      <div className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-2xl font-semibold tracking-normal text-foreground">{t('advancedDevices.title')}</h1>
            {isConnected && connectedDisplayName ? (
              <Badge variant="success">
                {t('advancedDevices.status.connectedBadge', { device: connectedDisplayName })}
              </Badge>
            ) : (
              <Badge variant="default">{t('advancedDevices.status.disconnected')}</Badge>
            )}
          </div>
          <p className="mt-1 max-w-3xl text-sm leading-6 text-muted-foreground">{t('advancedDevices.subtitle')}</p>
        </div>
        <div className="flex shrink-0 flex-wrap gap-2">
          <Button
            variant="secondary"
            onClick={() => {
              void loadProfiles();
              if (activeSubTab === 'discover') {
                setDriverMarketRefreshNonce((n) => n + 1);
              }
            }}
            loading={loading}
            icon={<RefreshCw className="h-4 w-4" />}
          >
            {t('common.actions.refresh')}
          </Button>
          <Button
            variant="outline"
            onClick={() => void handleImportDriverZip()}
            loading={importingDriverZip}
            icon={<FolderArchive className="h-4 w-4" />}
          >
            {t('advancedDevices.actions.importDriverZip')}
          </Button>
        </div>
      </div>

      {hardwareRecommendations.length > 0 && (
        <div className="rounded-[20px] border border-primary/35 bg-primary/5 px-5 py-4 shadow-sm">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0 flex-1 space-y-0.5">
              <div className="text-sm font-semibold text-foreground">
                {t('advancedDevices.hardwareRecommendation.title', {
                  device: hardwareRecommendations.map((r) => r.name).join(' / '),
                })}
              </div>
              <div className="text-xs text-muted-foreground">
                {t('advancedDevices.hardwareRecommendation.description')}
              </div>
            </div>
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              <Button
                size="sm"
                icon={<Download className="h-3.5 w-3.5" />}
                loading={installingRecId === hardwareRecommendations[0].pluginId}
                disabled={Boolean(installingRecId) || importingDriverZip}
                onClick={() => { void handleInstallRecommendedDriver(hardwareRecommendations[0]); }}
              >
                {t('advancedDevices.hardwareRecommendation.installNow')}
              </Button>
              <Button
                size="sm"
                variant="outline"
                icon={<FolderArchive className="h-3.5 w-3.5" />}
                loading={importingDriverZip}
                onClick={() => { void handleImportDriverZip(); }}
              >
                {t('advancedDevices.actions.importDriverZip')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                icon={<Store className="h-3.5 w-3.5" />}
                onClick={() => {
                  setActiveSubTab('discover');
                  setDriverMarketRefreshNonce((n) => n + 1);
                }}
              >
                {t('advancedDevices.hardwareRecommendation.action')}
              </Button>
            </div>
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 border-b border-border/60 pb-3">
        {subTabs.map((tab) => {
          const TabIcon = tab.icon;
          const active = activeSubTab === tab.id;
          return (
            <button
              key={tab.id}
              type="button"
              onClick={() => {
                setActiveSubTab(tab.id);
                if (tab.id === 'discover') {
                  setDriverMarketRefreshNonce((n) => n + 1);
                } else if (tab.id === 'my-devices') {
                  void loadProfiles();
                }
              }}
              className={`inline-flex cursor-pointer items-center gap-2 rounded-xl border px-3.5 py-2 text-sm font-medium transition-colors ${
                active
                  ? 'border-primary/45 bg-primary/10 text-primary'
                  : 'border-border/70 bg-card text-muted-foreground hover:border-border hover:text-foreground'
              }`}
            >
              <TabIcon className="h-4 w-4 shrink-0" />
              <span>{tab.label}</span>
            </button>
          );
        })}
      </div>

      {busy && (
        <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/45 px-3 py-2 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" />
          {t('advancedDevices.status.working')}
        </div>
      )}

      {activeSubTab === 'my-devices' && (
        <div className="space-y-4">
          <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex flex-wrap items-center gap-1.5">
              {(
                [
                  { id: 'all' as const, label: t('advancedDevices.filters.all', { count: allTotalCount }) },
                  { id: 'native' as const, label: t('advancedDevices.filters.native', { count: nativeTotalCount }) },
                  { id: 'compat' as const, label: t('advancedDevices.filters.compat', { count: compatTotalCount }) },
                ]
              ).map((pill) => (
                <button
                  key={pill.id}
                  type="button"
                  onClick={() => setDeviceFilter(pill.id)}
                  className={`cursor-pointer rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                    deviceFilter === pill.id
                      ? 'border-primary/45 bg-primary/10 text-primary'
                      : 'border-border/70 bg-card text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {pill.label}
                </button>
              ))}
            </div>
            <div className="relative w-full sm:w-64">
              <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t('advancedDevices.searchPlaceholder')}
                className="h-8 w-full rounded-xl border border-border/75 bg-background pr-3 pl-8 text-xs text-foreground outline-none placeholder:text-muted-foreground focus:border-primary/50"
              />
            </div>
          </div>

          {(deviceFilter === 'all' || deviceFilter === 'native') && (
            <Section
              title={t('advancedDevices.sections.nativeDevices')}
              description={t('advancedDevices.sections.nativeDevicesHint')}
              icon={Cpu}
            >
              {filteredDrivers.length === 0 && filteredNativeProfiles.length === 0 ? (
                <EmptyState>{t('advancedDevices.sections.emptyNative')}</EmptyState>
              ) : (
                <>
                  {filteredDrivers.map((drv) => (
                    <DriverRow
                      key={drv.id}
                      driverItem={drv}
                      toggling={Boolean(togglingDriverMap[drv.id])}
                      connecting={connectingDriverId === drv.id}
                      highlighted={highlightedDriverId === drv.id}
                      onToggle={(id, checked) => { void handleToggleDriver(id, checked); }}
                      onConnect={(id) => { void handleConnectDriver(id); }}
                      onUninstall={(item) => {
                        setRemoveDriverData(false);
                        setUninstallDriverTarget(item);
                      }}
                    />
                  ))}
                  {filteredNativeProfiles.map((profile) => (
                    <ProfileRow
                      key={profile.id}
                      profile={profile}
                      connected={Boolean(isConnected && runtimeDeviceProfile?.id === profile.id)}
                      selectable={false}
                      onEdit={handleEditProfile}
                      onDelete={requestDeleteProfile}
                    />
                  ))}
                </>
              )}
            </Section>
          )}

          {(deviceFilter === 'all' || deviceFilter === 'compat') && (
            <Section
              title={t('advancedDevices.sections.compatDevices')}
              description={t('advancedDevices.sections.compatDevicesHint')}
              icon={Boxes}
              action={(
                <>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => void handleBatchExport()}
                    loading={busy}
                    disabled={exportableUserProfiles.length === 0}
                    icon={<Download className="h-3.5 w-3.5" />}
                  >
                    {t('advancedDevices.actions.batchExport')}
                  </Button>
                  <Button
                    size="sm"
                    onClick={() => setAddOpen(true)}
                    icon={<Plus className="h-3.5 w-3.5" />}
                  >
                    {t('advancedDevices.actions.addDevice')}
                  </Button>
                </>
              )}
            >
              {filteredCompatProfiles.length > 0 ? (
                filteredCompatProfiles.map((profile) => (
                  <ProfileRow
                    key={profile.id}
                    profile={profile}
                    connected={Boolean(isConnected && runtimeDeviceProfile?.id === profile.id)}
                    active={profile.id === (activeIdsByTransport[normalizeTransport(profile.transport)] || activeId)}
                    selectable
                    onSelect={handleSelectProfile}
                    onEdit={handleEditProfile}
                    onDelete={requestDeleteProfile}
                  />
                ))
              ) : (
                <EmptyState>{t('advancedDevices.sections.emptyUser')}</EmptyState>
              )}
            </Section>
          )}
        </div>
      )}

      {activeSubTab === 'discover' && (
        <div className="space-y-4">
          <MarketplacePanel
            mode="drivers"
            config={config}
            onConfigChange={onConfigChange}
            refreshNonce={driverMarketRefreshNonce}
            onPluginsChanged={async () => {
              await loadProfiles();
            }}
            onManageInstalled={(driverID) => {
              setActiveSubTab('my-devices');
              setDeviceFilter('all');
              setSearchQuery('');
              setHighlightedDriverId(driverID);
              void loadProfiles();
            }}
          />
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-[20px] border border-border/75 bg-card px-5 py-3.5 text-xs text-muted-foreground shadow-sm">
            <span>{t('advancedDevices.driversStore.localDirHint')}</span>
            <Button
              size="sm"
              variant="outline"
              icon={<FolderOpen className="h-3.5 w-3.5" />}
              onClick={() => { void apiService.openDriversFolder(); }}
            >
              {t('advancedDevices.actions.openDriversFolder')}
            </Button>
          </div>
        </div>
      )}

      {activeSubTab === 'diy' && (
        !diyUnlocked ? (
          <GuardedEntry onFirstConfirm={() => setDiyUnlocked(true)} />
        ) : (
          <div className="space-y-4">
            <Section
              title={t('advancedDevices.sections.importDevices')}
              description={t('advancedDevices.importExport.description')}
              icon={FileInput}
              action={(
                <Button size="sm" onClick={() => setAddOpen(true)} icon={<Plus className="h-3.5 w-3.5" />}>
                  {t('advancedDevices.actions.addDevice')}
                </Button>
              )}
            >
              <ImportDevicePanel
                importCode={importCode}
                busy={busy}
                onImportCodeChange={setImportCode}
                onImport={() => void handleImport()}
                onImportFile={(file) => void handleImportFile(file)}
              />
            </Section>

            <Section
              title={t('advancedDevices.sections.debug')}
              description={t('advancedDevices.sections.debugHint')}
              icon={ShieldAlert}
            >
              <DebugProfilePanel
                isConnected={isConnected}
                activeProfile={activeProfile}
                config={config}
                onSaveDraft={handleSaveDebugDraft}
              />
            </Section>
          </div>
        )
      )}

      <DeviceProfileEditorDialog
        open={addOpen}
        supportedProfiles={[]}
        onOpenChange={setAddOpen}
        onSave={handleSaveProfile}
      />

      <DeviceProfileEditorDialog
        open={editOpen}
        supportedProfiles={[]}
        initialDraft={editProfileDraft}
        onOpenChange={(open) => {
          setEditOpen(open);
          if (!open) {
            setEditProfileDraft(null);
          }
        }}
        onSave={handleSaveProfile}
      />

      <DeviceProfileEditorDialog
        open={debugProfileOpen}
        supportedProfiles={[]}
        initialDraft={debugProfileDraft}
        onOpenChange={(open) => {
          setDebugProfileOpen(open);
          if (!open) {
            setDebugProfileDraft(null);
          }
        }}
        onSave={handleSaveProfile}
      />

      <DeleteDeviceDialog
        profile={deleteTarget}
        busy={busy}
        onOpenChange={(open) => {
          if (!open && !busy) {
            setDeleteTarget(null);
          }
        }}
        onConfirm={() => void confirmDeleteProfile()}
      />

      <Dialog
        open={Boolean(uninstallDriverTarget)}
        onOpenChange={(open) => {
          if (!uninstallingDriver && !open) {
            setUninstallDriverTarget(null);
          }
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {uninstallDriverTarget
                ? t('advancedDevices.dialog.uninstallDriverTitle', { name: uninstallDriverTarget.name })
                : ''}
            </DialogTitle>
            <DialogDescription>
              {t('advancedDevices.dialog.uninstallDriverDescription')}
            </DialogDescription>
          </DialogHeader>
          <label className="flex cursor-pointer items-center gap-2 text-sm text-foreground">
            <input
              type="checkbox"
              checked={removeDriverData}
              onChange={(e) => setRemoveDriverData(e.target.checked)}
              className="h-4 w-4 rounded border-border"
            />
            <span>{t('advancedDevices.dialog.removeDriverDataOption')}</span>
          </label>
          <DialogFooter>
            <Button
              variant="secondary"
              onClick={() => setUninstallDriverTarget(null)}
              disabled={uninstallingDriver}
            >
              {t('common.actions.cancel')}
            </Button>
            <Button
              variant="danger"
              loading={uninstallingDriver}
              onClick={() => { void handleConfirmUninstallDriver(); }}
            >
              {t('advancedDevices.actions.uninstallDriver')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
