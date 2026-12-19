// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { DashboardHub } from './hub';
import { SyntheticDataSource } from './synthetic';
import { validateWidgetDescriptor } from './widget-catalog';

vi.mock('@devicechain/client', async (original) => ({
  ...await original<typeof import('@devicechain/client')>(),
  gql: vi.fn(),
}));

const bounds = { startTime: '2026-03-08T04:00:00.000Z', endTime: '2026-03-08T05:00:00.000Z' };
const hub = new DashboardHub({
  resolver: { deviceExists: async () => true, devicesForAnchor: async () => [] },
});
const query = vi.mocked(gql);

beforeEach(() => { query.mockReset(); });

it('rejects an unrecognized distribution feed in a measurement descriptor', () => {
  const valid = {
    id: 'test/distribution', version: '1.0.0', sdkApiVersion: 1, optionsVersion: 1,
    display: { title: 'Test distribution', category: 'Telemetry' },
    channel: 'measurement', datasource: { mode: 'required', selectors: ['device'] },
    binding: { distribution: { const: 'raw' } }, interactions: {}, options: {}, defaults: {},
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 1, rows: 1 } },
  };
  expect(validateWidgetDescriptor(valid)).toEqual([]);
  expect(validateWidgetDescriptor({ ...valid, binding: { distribution: { const: 'unbounded' } } }))
    .toContainEqual(expect.objectContaining({ path: 'binding.distribution' }));
});

describe('raw distribution reads', () => {
  it('scans one bounded page and reports unscanned rows even when no selected reading was found', async () => {
    query.mockResolvedValue({
      measurementEvents: { results: [], pagination: { hasMore: true } },
    });
    await expect(hub.rawMeasurementValues('pump', 'flow', bounds)).resolves.toEqual({ values: [], truncated: true });
    expect(query).toHaveBeenCalledExactlyOnceWith('event-management', expect.stringContaining('measurementEvents'), {
      criteria: { deviceToken: 'pump', ...bounds, pageNumber: 1, pageSize: 1000, includeTotal: false },
    });
  });

  it('keeps only actual numeric readings for the requested name, device and instants, including zero', async () => {
    const reading = { deviceToken: 'pump', name: 'flow', occurredTime: bounds.startTime, value: 0 };
    query.mockResolvedValue({
      measurementEvents: {
        results: [
          reading,
          { ...reading, occurredTime: bounds.endTime, value: 10 },
          { ...reading, deviceToken: 'other', value: 1 },
          { ...reading, name: 'pressure', value: 2 },
          { ...reading, occurredTime: '2026-03-08T03:59:59.999Z', value: 3 },
          { ...reading, occurredTime: '2026-03-08T05:00:00.001Z', value: 4 },
          { ...reading, value: null },
        ],
        pagination: { hasMore: false },
      },
    });
    await expect(hub.rawMeasurementValues('pump', 'flow', bounds)).resolves.toEqual({ values: [0, 10], truncated: false });
  });

  it('refuses an oversized request before asking the server and a response with no truncation flag', async () => {
    await expect(hub.rawMeasurementValues('pump', 'flow', { ...bounds, endTime: '2026-05-01T00:00:00Z' })).rejects.toThrow(RangeError);
    expect(query).not.toHaveBeenCalled();
    query.mockResolvedValue({ measurementEvents: { results: [], pagination: {} } });
    await expect(hub.rawMeasurementValues('pump', 'flow', bounds)).rejects.toThrow('Invalid raw measurement page');
  });
});

it('previews raw readings and UTC days without a server, even across midnight in a short range', async () => {
  const preview = new SyntheticDataSource();
  const midnight = { startTime: '2026-03-08T23:50:00Z', endTime: '2026-03-09T00:10:00Z' };
  const raw = await preview.rawMeasurementValues('pump', 'flow', midnight);
  expect(raw.values).toHaveLength(120);
  expect(raw.truncated).toBe(false);
  const buckets = await preview.bucketMeasurements(
    { kind: 'device', deviceToken: 'pump', measurements: ['flow'] },
    { ...midnight, intervalSeconds: 86400 },
  );
  expect(buckets.map(({ bucketStart }) => bucketStart)).toEqual(['2026-03-08T00:00:00.000Z', '2026-03-09T00:00:00.000Z']);
  expect(query).not.toHaveBeenCalled();
});
