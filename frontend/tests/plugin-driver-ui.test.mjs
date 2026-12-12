import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const controlPanel = readFileSync(new URL('../src/app/components/ControlPanel.tsx', import.meta.url), 'utf8');
const deviceStatus = readFileSync(new URL('../src/app/components/DeviceStatus.tsx', import.meta.url), 'utf8');
const fanSpeedLib = readFileSync(new URL('../src/app/lib/fan-speed.ts', import.meta.url), 'utf8');
const fanCurve = readFileSync(new URL('../src/app/components/FanCurve.tsx', import.meta.url), 'utf8');
const fanCurveHistory = readFileSync(new URL('../src/app/components/FanCurveHistory.tsx', import.meta.url), 'utf8');
const fanControlSection = readFileSync(new URL('../src/app/components/settings/FanControlSection.tsx', import.meta.url), 'utf8');
const declarativeSettings = readFileSync(new URL('../src/app/components/settings/PluginDeclarativeSettings.tsx', import.meta.url), 'utf8');
const pluginsSection = readFileSync(new URL('../src/app/components/settings/PluginsSection.tsx', import.meta.url), 'utf8');
const advancedDevices = readFileSync(new URL('../src/app/components/AdvancedDevicesPanel.tsx', import.meta.url), 'utf8');
const marketplacePanel = readFileSync(new URL('../src/app/components/settings/MarketplacePanel.tsx', import.meta.url), 'utf8');
const appShell = readFileSync(new URL('../src/app/components/AppShell.tsx', import.meta.url), 'utf8');
const zhCN = JSON.parse(readFileSync(new URL('../src/app/locales/zh-CN/translation.json', import.meta.url), 'utf8'));
const enUS = JSON.parse(readFileSync(new URL('../src/app/locales/en-US/translation.json', import.meta.url), 'utf8'));
const jaJP = JSON.parse(readFileSync(new URL('../src/app/locales/ja-JP/translation.json', import.meta.url), 'utf8'));

test('ControlPanel mounts active device driver declarative settings and stall alert inside DeviceFeaturePanel', () => {
  assert.match(controlPanel, /apiService\s*\.\s*getActiveDeviceDriver\(\)/);
  assert.match(controlPanel, /<PluginDeclarativeSettings/);
  assert.match(controlPanel, /scope="driver"/);
  assert.match(controlPanel, /endpoint=\{activeDeviceDriver\.endpoint\}/);
  assert.match(controlPanel, /instanceVersion=\{activeDeviceDriver\.instanceVersion\}/);
  assert.match(controlPanel, /controlPanel\.device\.stallAlertTitle/);
});

test('PluginDeclarativeSettings supports driver-scoped saving, localized labels, and request sequencing', () => {
  assert.match(declarativeSettings, /saveDeviceDriverSettings\(pluginId,\s*endpoint,\s*instanceVersion/);
  assert.match(declarativeSettings, /resolveLocalized\(field\.title,\s*field\.titleI18n/);
  assert.match(declarativeSettings, /resolveLocalized\(opt\.label,\s*opt\.labelI18n/);
  assert.match(declarativeSettings, /settingsAppliedToDevice/);
  assert.match(declarativeSettings, /settingsSavedAsDefault/);
  assert.match(declarativeSettings, /reqSeqRef/);
});

test('Device Management owns device drivers, removes template section, and isolates functional Plugins UI', () => {
  assert.match(advancedDevices, /apiService\.getDeviceDrivers\(\)/);
  assert.match(advancedDevices, /apiService\.setDeviceDriverEnabled\(/);
  assert.match(advancedDevices, /apiService\.getHardwareRecommendations\(\)/);
  assert.match(advancedDevices, /apiService\.onHardwareRecommendationsUpdate\(/);
  assert.match(advancedDevices, /mode="drivers"/);
  assert.doesNotMatch(advancedDevices, /advancedDevices\.sections\.supported/);

  assert.doesNotMatch(pluginsSection, /getHardwareRecommendations/);
  assert.doesNotMatch(pluginsSection, /'device-driver'\s*\|/);
  assert.doesNotMatch(pluginsSection, /uninstallScriptDriverHint/);
  assert.match(marketplacePanel, /catalog\?\.drivers/);
  assert.match(marketplacePanel, /!isDriverEntry\(item\)/);
  assert.match(marketplacePanel, /advancedDevices\.driversStore\.searchPlaceholder/);
  assert.match(marketplacePanel, /advancedDevices\.actions\.manageDriver/);
  assert.match(marketplacePanel, /advancedDevices\.actions\.uninstallDriver/);
  assert.match(advancedDevices, /refreshNonce=\{driverMarketRefreshNonce\}/);
  assert.match(advancedDevices, /onManageInstalled=/);
  assert.doesNotMatch(advancedDevices, /<MarketplacePanel[\s\S]*onRequestUninstall=/);
});

test('device driver marketplace shows installed and catalog versions and offers in-place updates', () => {
  assert.match(marketplacePanel, /item\.installedVersion && item\.installedVersion !== item\.version/);
  assert.match(marketplacePanel, /v\$\{item\.installedVersion\} → v\$\{item\.version\}/);
  assert.match(marketplacePanel, /item\.installStatus === 'update_available'[\s\S]*?updateButton/);
  assert.match(marketplacePanel, /mode === 'drivers'[\s\S]*?installMarketplaceDriver\(item\.id, item\.downloadUrl, item\.sha256\)/);
});

test('all three locale files define v3.1.0 device management, driver, and stall alert copy', () => {
  for (const [name, locale] of [['zh-CN', zhCN], ['en-US', enUS], ['ja-JP', jaJP]]) {
    assert.ok(locale.controlPanel.device.pluginDriverSettingsTitle, `${name}: pluginDriverSettingsTitle`);
    assert.ok(locale.controlPanel.device.stallAlertTitle, `${name}: stallAlertTitle`);
    assert.ok(locale.controlPanel.device.stallAlertDescription, `${name}: stallAlertDescription`);
    assert.ok(locale.controlPanel.plugins.settingsSavedAsDefault, `${name}: settingsSavedAsDefault`);
    assert.ok(locale.controlPanel.plugins.settingsAppliedToDevice, `${name}: settingsAppliedToDevice`);
    assert.ok(locale.advancedDevices.tabs.myDevices, `${name}: tabs.myDevices`);
    assert.ok(locale.advancedDevices.tabs.discover, `${name}: tabs.discover`);
    assert.ok(locale.advancedDevices.tabs.diy, `${name}: tabs.diy`);
    assert.ok(locale.advancedDevices.sections.nativeDevices, `${name}: sections.nativeDevices`);
    assert.ok(locale.advancedDevices.sections.compatDevices, `${name}: sections.compatDevices`);
    assert.ok(locale.advancedDevices.hardwareRecommendation.title, `${name}: hardwareRecommendation.title`);
    assert.ok(locale.advancedDevices.hardwareRecommendation.installNow, `${name}: hardwareRecommendation.installNow`);
    assert.ok(locale.advancedDevices.driversStore.title, `${name}: driversStore.title`);
    assert.ok(locale.advancedDevices.driversStore.searchPlaceholder, `${name}: driversStore.searchPlaceholder`);
    assert.ok(locale.advancedDevices.actions.manageDriver, `${name}: actions.manageDriver`);
    assert.ok(locale.advancedDevices.actions.connectDriver, `${name}: actions.connectDriver`);
    assert.ok(locale.advancedDevices.actions.switchNow, `${name}: actions.switchNow`);
    assert.ok(locale.advancedDevices.toast.driverInstalledBusy, `${name}: toast.driverInstalledBusy`);
    assert.ok(locale.deviceStatus.hardwareDiscovery.title, `${name}: hardwareDiscovery.title`);
    assert.ok(locale.deviceStatus.hardwareDiscovery.installAndConnect, `${name}: hardwareDiscovery.installAndConnect`);
    assert.ok(locale.deviceStatus.hardwareDiscovery.browseMoreDevices, `${name}: hardwareDiscovery.browseMoreDevices`);
    assert.ok(locale.controlPanel.fan.driverStartupFloorHint, `${name}: driverStartupFloorHint`);
    assert.ok(locale.fanCurve.hints.driverStartupFloor, `${name}: fanCurve.hints.driverStartupFloor`);
  }
});

test('Home page supports split-domain RPM/PWM display, startup floor hints, and one-click hardware discovery install', () => {
  assert.match(fanSpeedLib, /export function readTelemetryFanSpeed\(/);
  assert.match(fanSpeedLib, /export function readPreciseTargetFanSpeed\(/);
  assert.match(fanSpeedLib, /export function getDriverMinActivePercent\(/);
  assert.match(deviceStatus, /<LiveHardwareDiscoveryCard/);
  assert.match(deviceStatus, /readTelemetryFanSpeed\(/);
  assert.match(deviceStatus, /readPreciseTargetFanSpeed\(/);
  assert.match(deviceStatus, /telemetryUnit=\{telemetryUnitLabel\}/);
  assert.match(deviceStatus, /installMarketplaceDriver\(rec\.pluginId,\s*'',\s*''\)/);
  assert.match(controlPanel, /readTelemetryFanSpeed\(/);
  assert.match(appShell, /readTelemetryFanSpeed\(/);
  assert.match(fanControlSection, /driverStartupFloorHint/);
  assert.match(fanCurve, /fanCurve\.hints\.driverStartupFloor/);
  assert.match(fanCurveHistory, /historyFanSpeedRange/);
  assert.match(fanCurveHistory, /historyFanUnitSuffix/);
  assert.match(advancedDevices, /connectDeviceDriver\(/);
  assert.match(advancedDevices, /if \(activeSubTab === 'discover'\)\s*\{\s*setDriverMarketRefreshNonce/);
  assert.match(marketplacePanel, /activeDeviceBusy/);
  assert.match(marketplacePanel, /requestSeqRef/);
  assert.match(marketplacePanel, /useState\(true\)/);
});
