// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { parseDashboardDefinition, type WidgetDataSource } from '@devicechain/dashboards';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { DashboardRenderer } from './dashboard-renderer';

vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql: vi.fn(async () => ({
    bucketedMeasurements: [{ name: 'fuel', bucketStart: '2026-11-02T10:00:00.000Z', avg: 50, min: 10, max: 90, sum: 100, count: 2 }],
  })),
}));

const hub: WidgetDataSource = {
  subscribeWidget: () => () => {},
  subscribeAlarms: () => () => {},
  subscribeCommands: () => () => {},
  subscribeLocations: () => () => {},
  isDatasourceAvailable: async () => true,
  now: () => Date.parse('2026-11-02T10:11:12Z'),
  latestMeasurements: async () => [{
    id: 'newer-fuel', deviceToken: 'tank-1', eventType: 2, name: 'fuel',
    value: 73, occurredTime: '2026-11-02T10:08:00.000Z', classifier: null,
  }],
};

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it('renders a stored legacy KPI with the current dashboard frame', async () => {
  vi.spyOn(Date, 'now').mockReturnValue(hub.now!());
  const stored = readFileSync('src/fixtures/legacy-kpi.json', 'utf8');
  const definition = parseDashboardDefinition(JSON.parse(stored));
  const { container } = render(<DashboardRenderer definition={definition} hub={hub} timeZone="UTC" />);
  await screen.findByText(/^(50|73)$/);
  expect(container.innerHTML).toMatchSnapshot();
});
