// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AlarmStreamState, WidgetProps } from '@devicechain/widget-sdk';
import { expect, it } from 'vitest';
import scenes from './scenes.json';
import { readings } from './model';

const now = Date.UTC(2026, 0, 1);
const sample = (age: number, value: number | null) => ({
  id: '1',
  name: 'bearing_temp',
  value,
  occurredTime: new Date(now - age).toISOString(),
  eventType: 1,
  deviceToken: 'p7',
  classifier: null,
});
const alarms: AlarmStreamState = {
  alarms: ['ACTIVE', 'CLEARED'].map((state) => ({
    token: state,
    originatorToken: 'p7',
    originatorType: 'DEVICE',
    metricKey: 'bearing_temp',
    alarmKey: 'hot',
    severity: 'MAJOR',
    state,
    acknowledged: false,
    acknowledgedBy: null,
    acknowledgedTime: null,
    lastValue: null,
    raisedTime: null,
    clearedTime: null,
  })),
  total: 2,
  loading: false,
  error: null,
};

function bearing(latest: WidgetProps['data']['latest'], error: unknown = null) {
  return readings(scenes.pump, { latest, samples: [], error }, alarms, 'p7', now).find((r) => r.id === 'bearing');
}

it('expires independently at the exact limit without losing an active alarm', () => {
  const speed = { ...sample(0, 1500), name: 'speed' };
  expect(bearing({ speed, bearing_temp: sample(14999, 80) })).toMatchObject({ value: 80, band: 3, alarms: ['hot'] });
  expect(bearing({ speed, bearing_temp: sample(15000, 80) })).toMatchObject({ value: null, band: -1, alarms: ['hot'] });
  expect(bearing({})).toMatchObject({ value: null, alarms: ['hot'] });
});

it('distinguishes zero from missing, bad, averaged, future or other-device data', () => {
  const s = sample(0, 0);
  expect(bearing({ bearing_temp: s })?.value).toBe(0);
  for (const bad of [
    sample(0, null),
    sample(0, NaN),
    sample(-100, 20),
    { ...s, occurredTime: null },
    { ...s, occurredTime: 'invalid' },
    { ...s, bucketSeconds: 10 },
    { ...s, deviceToken: 'other' },
  ]) {
    expect(bearing({ bearing_temp: bad })?.value).toBeNull();
  }
  expect(bearing({ bearing_temp: s }, new Error())?.value).toBeNull();
});
