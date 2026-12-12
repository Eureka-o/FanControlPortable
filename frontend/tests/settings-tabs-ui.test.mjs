import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const source = readFileSync(new URL('../src/app/components/ControlPanel.tsx', import.meta.url), 'utf8');
const appShellSource = readFileSync(new URL('../src/app/components/AppShell.tsx', import.meta.url), 'utf8');
const fanCurveSource = readFileSync(new URL('../src/app/components/FanCurve.tsx', import.meta.url), 'utf8');
const fanCurveHistorySource = readFileSync(new URL('../src/app/components/FanCurveHistory.tsx', import.meta.url), 'utf8');
const fanControlSource = readFileSync(new URL('../src/app/components/settings/FanControlSection.tsx', import.meta.url), 'utf8');
const deviceFeatureSource = readFileSync(new URL('../src/app/components/settings/DeviceFeaturePanel.tsx', import.meta.url), 'utf8');
const systemSettingsSource = readFileSync(new URL('../src/app/components/settings/SystemSettingsSection.tsx', import.meta.url), 'utf8');
const styles = readFileSync(new URL('../src/app/globals.css', import.meta.url), 'utf8');

test('lazily mounts settings sections once behind an accessible segmented control', () => {
  assert.match(source, /type SettingsTab = 'device' \| 'fan' \| 'system' \| 'plugins'/);
  assert.match(source, /data-theme-ui="settings-tabs"/);
  assert.match(source, /role="tablist"/);
  assert.match(source, /const \[mountedSettingsTabs, setMountedSettingsTabs\]/);
  assert.match(source, /settingsTabs\.filter\(\(\{ id \}\) => mountedSettingsTabs\[id\]\)/);
  assert.match(source, /id=\{`settings-panel-\$\{id\}`\}/);
  assert.match(source, /aria-hidden=\{activeSettingsTab !== id\}/);
  assert.doesNotMatch(source, /\shidden=\{activeSettingsTab !==/);
});

test('keeps settings tab depth without adding a second dock active painter', () => {
  assert.match(source, /data-theme-ui="settings-tab"/);
  assert.match(source, /text-primary/);
  assert.match(source, /text-sidebar-foreground\/62 hover:bg-sidebar-accent hover:text-sidebar-foreground/);
  assert.match(styles, /\.glacier-shell \[data-theme-ui="settings-tab"\]\[aria-selected="true"\]/);
  assert.doesNotMatch(styles, /\[data-theme-ui="sidebar-item"\]\[aria-selected="true"\],\s*\.glacier-shell \[data-theme-ui="settings-tab"\]\[aria-selected="true"\]/);
  assert.match(styles, /\[data-theme-ui="settings-tab"\]:not\(\[aria-selected="true"\]\):hover/);
});

test('uses slightly faster page transitions without changing card reveal timing', () => {
  assert.match(appShellSource, /center:[\s\S]*?duration: 0\.18/);
  assert.match(appShellSource, /exit: \(direction: number\)[\s\S]*?duration: 0\.15/);
  assert.match(styles, /glacier-page-card-fade 0\.285s/);
});

test('uses a directional horizontal cross-slide transition for settings sections', () => {
  assert.match(source, /SETTINGS_TAB_ORDER/);
  assert.match(source, /SETTINGS_PANEL_ENTER_DURATION = 0\.36/);
  assert.match(source, /SETTINGS_PANEL_ENTER_DELAY = 0\.04/);
  assert.match(source, /SETTINGS_PANEL_EXIT_DURATION = 0\.18/);
  assert.match(source, /SETTINGS_PANEL_SLIDE_OFFSET = 20/);
  assert.match(source, /SETTINGS_PANEL_EXIT_OFFSET = 12/);
  assert.match(source, /SETTINGS_PANEL_EASE.*= \[0\.32, 0\.72, 0, 1\]/);
  assert.match(source, /SETTINGS_PANEL_EXIT_EASE.*= \[0\.4, 0, 0\.2, 1\]/);
  assert.match(source, /active:\s*\(direction: number\)[\s\S]*?opacity:\s*1[\s\S]*?x:\s*reduceMotion \? 0 : \[direction \* SETTINGS_PANEL_SLIDE_OFFSET, 0\][\s\S]*?duration:\s*reduceMotion \? 0 : SETTINGS_PANEL_ENTER_DURATION/);
  assert.match(source, /exiting:\s*\(direction: number\)[\s\S]*?opacity:\s*0[\s\S]*?x:\s*reduceMotion \? 0 : direction \* -SETTINGS_PANEL_EXIT_OFFSET[\s\S]*?duration:\s*reduceMotion \? 0 : SETTINGS_PANEL_EXIT_DURATION/);
  assert.match(source, /hidden:\s*\{[\s\S]*?opacity:\s*0[\s\S]*?x:\s*0[\s\S]*?duration:\s*0/);
  assert.match(source, /custom=\{settingsTabDirection\}/);
  assert.match(source, /initial=\{id === 'device' \? false : \{ opacity: 0, x: reduceMotion \? 0 : settingsTabDirection \* SETTINGS_PANEL_SLIDE_OFFSET \}\}/);
  assert.match(source, /ease: SETTINGS_PANEL_EASE/);
  assert.match(source, /ease: SETTINGS_PANEL_EXIT_EASE/);
  assert.match(source, /duration-\[360ms\] ease-\[cubic-bezier\(0\.32,0\.72,0,1\)\]/);
  assert.match(source, /transition-colors duration-300/);
  assert.match(source, /data-theme-ui="settings-panels"/);
  assert.match(source, /will-change-\[opacity,transform\]/);
  assert.doesNotMatch(source, /settings-panel-switch|AnimatePresence mode="wait"/);
  assert.doesNotMatch(styles, /glacier-settings-panel-rise|settings-panel-switch/);
});

test('keeps the active settings panel in layout while switching sections', () => {
  assert.doesNotMatch(source, /transitionEnd:\s*\{\s*display:\s*'none'\s*\}/);
  assert.doesNotMatch(source, /active:\s*\{[\s\S]*?display:\s*'block'/);
  assert.match(source, /active \? 'relative' : 'pointer-events-none absolute inset-x-0 top-0'/);
});

test('omits curve-owned learning and temperature history controls from settings', () => {
  assert.doesNotMatch(fanControlSource, /controlPanel\.fan\.learningTitle/);
  assert.doesNotMatch(fanControlSource, /controlPanel\.fan\.temperatureHistoryTitle/);
  assert.doesNotMatch(fanControlSource, /getTemperatureHistory\(\)/);
  assert.doesNotMatch(fanControlSource, /setTemperatureHistoryEnabled\(/);
});

test('keeps manual gear controls on the curve page instead of settings', () => {
  assert.doesNotMatch(fanControlSource, /controlPanel\.fan\.manualGearTitle/);
  assert.doesNotMatch(fanControlSource, /handleManualGearApply/);
  assert.match(fanCurveSource, /isConnected && supportsManualGears/);
});

test('keeps curve profile management exclusively on the curve page', () => {
  assert.doesNotMatch(fanControlSource, /FanCurveProfileSelect/);
  assert.doesNotMatch(fanControlSource, /getFanCurveProfiles|setActiveFanCurveProfile/);
  assert.match(fanCurveSource, /setActiveFanCurveProfile/);
});

test('keeps connection and compatibility controls in the device section', () => {
  assert.match(source, /<DeviceFeaturePanel[\s\S]*?<DeviceConnectionSection/);
  assert.match(deviceFeatureSource, /children\?: ReactNode/);
  assert.doesNotMatch(systemSettingsSource, /DeviceConnectionSection/);
});

test('reports user-triggered settings failures', () => {
  assert.match(fanControlSource, /settingsOperationFailed/);
  assert.match(systemSettingsSource, /settingsOperationFailed/);
  assert.match(systemSettingsSource, /toast\.error/);
});

test('confirms monitor-only activation before restarting the app', () => {
  assert.match(systemSettingsSource, /monitorOnlyDialogOpen/);
  assert.match(systemSettingsSource, /monitorOnlyDialogWarning/);
  assert.match(systemSettingsSource, /apiService\.restartCore\(false\)/);
});

test('keeps the initial settings reveal ordered while section switches stay below the tabs', () => {
  assert.match(source, /data-theme-section="settings-page" data-page-reveal="cards"/);
  const overview = source.indexOf('data-theme-card="settings-overview"');
  const tabs = source.indexOf('data-theme-ui="settings-tabs"');
  const panels = source.indexOf('data-theme-ui="settings-panels"');
  const debugPanel = source.indexOf('<DeviceDebugPanel');
  assert.ok(overview >= 0 && overview < tabs);
  assert.ok(tabs >= 0 && tabs < panels);
  assert.ok(panels >= 0 && panels < debugPanel);
});

test('uses existing telemetry and theme hooks without waking an idle GPU', () => {
  assert.match(source, /temperature\?\.cpuPowerWatts/);
  assert.match(source, /temperature\?\.gpuPowerWatts/);
  assert.match(source, /gpuNotPolled/);
  assert.match(source, /data-theme-card="settings-overview-temperature"/);
  assert.match(source, /data-theme-card="settings-overview-device"/);
  assert.doesNotMatch(source, /data-theme-card="settings-overview-speed"/);
});

test('balances both overview cards and protects long device names', () => {
  assert.match(source, /data-theme-card="settings-overview-temperature" className="grid min-h-\[8\.5rem\] grid-rows-2/);
  assert.match(source, /data-theme-card="settings-overview-device" className="grid min-h-\[8\.5rem\] grid-rows-2/);
  assert.match(source, /title=\{overviewConnectionName\}/);
  assert.match(source, /line-clamp-2 break-words text-sm font-semibold leading-snug/);
  assert.doesNotMatch(source, /className="mt-auto grid grid-cols-2/);
});

test('unifies settings section grouping, typography hierarchy, power spoof button, and device-scoped panels', () => {
  const layoutSource = readFileSync(new URL('../src/app/components/settings/SettingLayout.tsx', import.meta.url), 'utf8');
  assert.match(systemSettingsSource, /controlPanel\.system\.groups\.appearance/);
  assert.match(systemSettingsSource, /controlPanel\.system\.groups\.monitoringAndHotkeys/);
  assert.match(systemSettingsSource, /controlPanel\.system\.groups\.startupAndConnection/);
  assert.match(source, /device:\s*\([\s\S]*?<BlackSharkPanel\b/);
  assert.match(layoutSource, /text-\[15px\] font-semibold tracking-\[-0\.01em\] text-foreground/);
  assert.match(layoutSource, /text-\[13px\] leading-\[1\.45\] text-muted-foreground/);
  assert.match(fanControlSource, /powerSpoofConfigure/);
  assert.match(fanControlSource, /powerSpoofEnabledBadge/);
});

test('aligns thermal metrics and keeps hardware model pills at the right edge', () => {
  assert.match(source, /model: temperature\?\.cpuModel\?\.trim\(\) \|\| ''/);
  assert.match(source, /model: temperature\?\.gpuModel\?\.trim\(\) \|\| ''/);
  assert.match(source, /data-theme-ui="settings-overview-model"/);
  assert.match(source, /title=\{model\}/);
  assert.match(source, /border-primary\/20 bg-background\/80/);
  assert.match(source, /shadow-black\/15 backdrop-blur-md/);
  assert.match(source, /data-theme-ui="settings-overview-metrics"/);
  assert.match(source, /grid-cols-\[1rem_2\.25rem_minmax\(3\.25rem,1fr\)_1rem_2\.25rem_minmax\(3\.25rem,1fr\)\]/);
});

test('synchronizes persistent history controls across System Settings and Curve header', () => {
  assert.match(systemSettingsSource, /useTemperatureHistory/);
  assert.match(systemSettingsSource, /HISTORY_RETENTION_HOUR_OPTIONS/);
  assert.match(systemSettingsSource, /controlPanel\.system\.temperatureHistoryTitle/);
  assert.match(systemSettingsSource, /controlPanel\.system\.temperatureHistoryRetentionTitle/);

  const historySectionStart = fanCurveHistorySource.indexOf('data-theme-card="curve-history"');
  const displayDialogStart = fanCurveHistorySource.indexOf('data-theme-ui="history-display-dialog"');
  assert.ok(historySectionStart >= 0 && displayDialogStart > historySectionStart);
  const historyHeaderAndSummary = fanCurveHistorySource.slice(historySectionStart, displayDialogStart);
  const displayDialogBody = fanCurveHistorySource.slice(displayDialogStart);

  assert.match(historyHeaderAndSummary, /fanCurve\.history\.retention\.label/);
  assert.match(historyHeaderAndSummary, /HISTORY_RETENTION_HOUR_OPTIONS/);
  assert.doesNotMatch(displayDialogBody, /fanCurve\.history\.retention\.label/);
});

test('prevents settings panels from trapping bottom scroll or showing click focus outlines', () => {
  assert.match(source, /overflow-clip/);
  assert.match(source, /id=\{`settings-panel-\$\{id\}`\}[\s\S]*?tabIndex=\{-1\}/);
  assert.match(appShellSource, /<main[^>]*overflow-clip/);
  assert.match(styles, /\.app-scroll-root\s*\{[\s\S]*?overflow-anchor:\s*none/);
  assert.match(styles, /\[data-theme-ui="setting-section"\],[\s\S]*?overflow:\s*clip/);
});

test('exposes battery startup monitor-only scheme in System Settings with full locale coverage', () => {
  assert.match(systemSettingsSource, /BATTERY_MONITOR_ONLY_OPTIONS/);
  assert.match(systemSettingsSource, /controlPanel\.system\.batteryMonitorOnlyTitle/);
  assert.match(systemSettingsSource, /batteryMonitorOnlyMode/);
  assert.match(systemSettingsSource, /disabled=\{config\.monitorOnly === true\}/);

  for (const locale of ['zh-CN', 'en-US', 'ja-JP']) {
    const data = JSON.parse(readFileSync(new URL(`../src/app/locales/${locale}/translation.json`, import.meta.url), 'utf8'));
    assert.ok(data.controlPanel?.system?.batteryMonitorOnlyTitle, `${locale} missing batteryMonitorOnlyTitle`);
    assert.ok(data.controlPanel?.system?.batteryMonitorOnlyDescription, `${locale} missing batteryMonitorOnlyDescription`);
    assert.ok(data.controlPanel?.system?.batteryMonitorOnlyTip, `${locale} missing batteryMonitorOnlyTip`);
    for (const option of ['autostart', 'startup', 'off']) {
      assert.ok(data.controlPanel?.options?.batteryMonitorOnly?.[option], `${locale} missing batteryMonitorOnly.${option}`);
    }
  }
});
