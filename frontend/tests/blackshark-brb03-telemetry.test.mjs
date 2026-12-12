import assert from 'node:assert/strict';
import test from 'node:test';
import { readCurrentFanSpeed, readTargetFanSpeed } from '../src/app/lib/fan-speed.ts';

const brb03Profile = { id: 'builtin.blackshark.brb03.usb.rpm', transport: 'usb', speedUnit: 'rpm' };
const brb03FanData = { transport: 'usb', speedUnit: 'rpm' };

test('reports BRB03 measured RPM only when a valid heartbeat supplies it', () => {
  assert.equal(readCurrentFanSpeed({ ...brb03FanData, currentRpm: 1900 }, 'rpm', undefined, brb03Profile), undefined);
  assert.equal(readCurrentFanSpeed({ ...brb03FanData, physicalRpmValid: true }, 'rpm', undefined, brb03Profile), 0);
  assert.equal(readCurrentFanSpeed({ ...brb03FanData, physicalRpmValid: true, physicalRpm: 1170 }, 'rpm', undefined, brb03Profile), 1170);
  assert.equal(readTargetFanSpeed({ ...brb03FanData, targetRpm: 0 }, 'rpm', undefined, brb03Profile), undefined);
  assert.equal(readTargetFanSpeed({ ...brb03FanData, targetRpm: 1600 }, 'rpm', undefined, brb03Profile), 1600);
});
