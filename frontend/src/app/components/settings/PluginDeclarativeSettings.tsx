'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { apiService } from '../../services/api';
import type { PluginSettingField } from '../../types/app';
import { Button, NumberInput, Select, Slider, ToggleSwitch } from '../ui';

interface PluginDeclarativeSettingsProps {
  pluginId: string;
  fields: PluginSettingField[];
  scope?: 'plugin' | 'driver';
  endpoint?: string;
  instanceVersion?: number;
  initialValues?: Record<string, unknown>;
}

function resolveLocalized(fallback: string, map: Record<string, string> | undefined, lang: string): string {
  if (!map || typeof map !== 'object') return fallback;
  if (map[lang]) return map[lang];
  const prefix = lang.split('-')[0]?.toLowerCase();
  if (prefix) {
    for (const [k, v] of Object.entries(map)) {
      if (k.toLowerCase().startsWith(prefix) && v) return v;
    }
  }
  return fallback;
}

export default function PluginDeclarativeSettings({
  pluginId,
  fields,
  scope = 'plugin',
  endpoint = '',
  instanceVersion = 0,
  initialValues,
}: PluginDeclarativeSettingsProps) {
  const { t, i18n } = useTranslation();
  const [values, setValues] = useState<Record<string, unknown>>(initialValues ?? {});
  const valuesRef = useRef<Record<string, unknown>>(initialValues ?? {});
  const [loading, setLoading] = useState(!initialValues);
  const [saving, setSaving] = useState(false);
  const reqSeqRef = useRef(0);

  const updateValues = useCallback((updater: Record<string, unknown> | ((prev: Record<string, unknown>) => Record<string, unknown>)) => {
    setValues((prev) => {
      const next = typeof updater === 'function' ? updater(prev) : updater;
      valuesRef.current = next;
      return next;
    });
  }, []);

  useEffect(() => {
    let active = true;
    const seq = ++reqSeqRef.current;
    if (initialValues) {
      updateValues(initialValues);
      setLoading(false);
    } else {
      setLoading(true);
    }
    if (scope === 'driver') {
      setLoading(false);
      return () => {
        active = false;
      };
    }
    void apiService
      .getPluginSettings(pluginId)
      .then((res) => {
        if (active && reqSeqRef.current === seq) {
          updateValues(res);
        }
      })
      .catch(() => {})
      .finally(() => {
        if (active && reqSeqRef.current === seq) {
          setLoading(false);
        }
      });
    return () => {
      active = false;
    };
  }, [pluginId, scope, endpoint, instanceVersion, initialValues, updateValues]);

  const persistValues = useCallback(
    async (next: Record<string, unknown>) => {
      const seq = ++reqSeqRef.current;
      setSaving(true);
      try {
        if (scope === 'driver') {
          const res = await apiService.saveDeviceDriverSettings(pluginId, endpoint, instanceVersion, next);
          if (reqSeqRef.current !== seq) return;
          if (res.appliedToActiveDevice) {
            toast.success(
              t('controlPanel.plugins.settingsAppliedToDevice', {
                defaultValue: t('controlPanel.plugins.settingsSaved'),
              }),
            );
          } else {
            toast.success(
              t('controlPanel.plugins.settingsSavedAsDefault', {
                defaultValue: t('controlPanel.plugins.settingsSaved'),
              }),
            );
          }
        } else {
          await apiService.savePluginSettings(pluginId, next);
          if (reqSeqRef.current !== seq) return;
          toast.success(t('controlPanel.plugins.settingsSaved'));
        }
      } catch (error) {
        if (reqSeqRef.current !== seq) return;
        toast.error(
          t('controlPanel.alerts.settingsOperationFailed', {
            error: error instanceof Error ? error.message : String(error),
          }),
        );
      } finally {
        if (reqSeqRef.current === seq) {
          setSaving(false);
        }
      }
    },
    [pluginId, scope, endpoint, instanceVersion, t],
  );

  if (fields.length === 0) return null;
  const lang = i18n.language || 'zh-CN';

  return (
    <div className="mt-3 space-y-2.5 rounded-xl border border-border/70 bg-background/45 px-4 py-3">
      {fields.map((field) => {
        const currentValue = values[field.key] ?? field.default;
        const fieldTitle = resolveLocalized(field.title, field.titleI18n, lang);
        const fieldDesc = field.description
          ? resolveLocalized(field.description, field.descriptionI18n, lang)
          : '';

        if (field.type === 'boolean') {
          return (
            <div key={field.key} className="flex items-center justify-between gap-3">
              <div className="min-w-0">
                <div className="text-sm font-medium text-foreground">{fieldTitle}</div>
                {fieldDesc && (
                  <div className="text-xs text-muted-foreground">{fieldDesc}</div>
                )}
              </div>
              <ToggleSwitch
                enabled={Boolean(currentValue)}
                disabled={loading || saving}
                onChange={(checked) => {
                  const next = { ...valuesRef.current, [field.key]: checked };
                  updateValues(next);
                  void persistValues(next);
                }}
                size="sm"
                color="blue"
              />
            </div>
          );
        }

        if (field.type === 'select') {
          return (
            <div key={field.key} className="flex flex-wrap items-center justify-between gap-3">
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium text-foreground">{fieldTitle}</div>
                {fieldDesc && (
                  <div className="text-xs text-muted-foreground">{fieldDesc}</div>
                )}
              </div>
              <div className="w-44 shrink-0">
                <Select
                  value={String(currentValue ?? '')}
                  disabled={loading || saving}
                  options={(field.options || []).map((opt) => ({
                    value: opt.value,
                    label: resolveLocalized(opt.label, opt.labelI18n, lang),
                  }))}
                  size="sm"
                  onChange={(val) => {
                    const next = { ...valuesRef.current, [field.key]: String(val) };
                    updateValues(next);
                    void persistValues(next);
                  }}
                />
              </div>
            </div>
          );
        }

        if (field.type === 'slider') {
          const min = field.min ?? 0;
          const max = field.max ?? 100;
          const numeric = Number.isFinite(Number(currentValue)) ? Number(currentValue) : min;
          return (
            <div key={field.key} className="space-y-1.5">
              <div className="flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-sm font-medium text-foreground">{fieldTitle}</div>
                  {fieldDesc && (
                    <div className="text-xs text-muted-foreground">{fieldDesc}</div>
                  )}
                </div>
                <span className="text-xs font-semibold tabular-nums text-primary">{numeric}</span>
              </div>
              <Slider
                value={numeric}
                min={min}
                max={max}
                step={field.step ?? 1}
                showValue={false}
                disabled={loading || saving}
                onChange={(val) => {
                  updateValues((prev) => ({ ...prev, [field.key]: val }));
                }}
                onChangeEnd={() => {
                  void persistValues(valuesRef.current);
                }}
              />
            </div>
          );
        }

        if (field.type === 'number') {
          const numeric = Number.isFinite(Number(currentValue)) ? Number(currentValue) : (field.min ?? 0);
          return (
            <div key={field.key} className="flex flex-wrap items-center justify-between gap-3">
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium text-foreground">{fieldTitle}</div>
                {fieldDesc && (
                  <div className="text-xs text-muted-foreground">{fieldDesc}</div>
                )}
              </div>
              <div className="flex items-center gap-2">
                <NumberInput
                  value={numeric}
                  min={field.min}
                  max={field.max}
                  step={field.step ?? 1}
                  disabled={loading || saving}
                  className="w-28"
                  onChange={(val) => {
                    updateValues((prev) => ({ ...prev, [field.key]: val }));
                  }}
                />
                <Button
                  variant="outline"
                  size="sm"
                  loading={saving}
                  onClick={() => { void persistValues(valuesRef.current); }}
                >
                  {t('controlPanel.plugins.saveSettingsButton')}
                </Button>
              </div>
            </div>
          );
        }

        return (
          <div key={field.key} className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="text-sm font-medium text-foreground">{fieldTitle}</div>
              {fieldDesc && (
                <div className="text-xs text-muted-foreground">{fieldDesc}</div>
              )}
            </div>
            <div className="flex items-center gap-2">
              <input
                type="text"
                value={currentValue === undefined || currentValue === null ? '' : String(currentValue)}
                disabled={loading || saving}
                onChange={(e) => {
                  updateValues((prev) => ({ ...prev, [field.key]: e.target.value }));
                }}
                className="h-8 w-36 rounded-lg border border-border bg-card px-2.5 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/40"
              />
              <Button
                variant="outline"
                size="sm"
                loading={saving}
                onClick={() => { void persistValues(valuesRef.current); }}
              >
                {t('controlPanel.plugins.saveSettingsButton')}
              </Button>
            </div>
          </div>
        );
      })}
    </div>
  );
}
