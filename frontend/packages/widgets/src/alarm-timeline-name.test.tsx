// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AlarmRow, WidgetDataSource, WidgetInstance } from '@devicechain/dashboards';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';

import { WidgetDataSourceContext } from './widget-data-source';
import { AlarmTimeline } from './widgets/incident-widgets';

afterEach(cleanup);

const raised = new Date(Date.now() - 600_000).toISOString();
const row = (over: Partial<AlarmRow>): AlarmRow => ({
  token: 'a-1', originatorType: 'device', originatorToken: 'd-1', alarmKey: 'over-temp', metricKey: 'temperature',
  state: 'ACTIVE', acknowledged: false, severity: 'MAJOR', raisedTime: raised, clearedTime: null,
  acknowledgedTime: null, acknowledgedBy: null, lastValue: 90, ...over,
});
const widget = { id: 'w', type: 'alarm-timeline', options: {}, datasource: { kind: 'device', deviceToken: 'd-1' } } as unknown as WidgetInstance;

function show(rows: AlarmRow[]) {
  const source = { readAlarmCycles: async () => ({ rows, truncated: false }) } as unknown as WidgetDataSource;
  render(<WidgetDataSourceContext.Provider value={source}><AlarmTimeline widget={widget} /></WidgetDataSourceContext.Provider>);
}

it('shows the authored alarm name and keeps the key as its tooltip', async () => {
  show([row({ alarmName: 'Engine too hot' })]);
  const name = await screen.findByText('Engine too hot');
  expect(name.getAttribute('aria-description')).toBe('over-temp');
});

it('falls back to the alarm key when the name is absent or blank', async () => {
  show([row({ token: 'a-1', alarmName: null }), row({ token: 'a-2', alarmKey: 'low-fuel', alarmName: '  ' })]);
  expect(await screen.findByText('over-temp')).toBeTruthy();
  expect(screen.getByText('low-fuel')).toBeTruthy();
});
