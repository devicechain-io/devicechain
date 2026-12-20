// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ALARMS_QUERY, ALARMS_QUERY_BASE } from './internal/alarm-doc';
import { readAlarmPage, readAlarmPages, resetAlarmDisplaySupport } from './internal/alarm-read';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', () => ({ gql: (...args: unknown[]) => h.gql(...args) }));

const criteria = { pageNumber: 1, pageSize: 10 };
const result = { alarms: { results: [], pagination: { totalRecords: 0 } } };
const refusal = 'Cannot query field "alarmName" on type "Alarm".';
const documents = () => h.gql.mock.calls.map((call) => call[1]);

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(0);
  vi.spyOn(Math, 'random').mockReturnValue(0.5);
  h.gql.mockReset();
  resetAlarmDisplaySupport();
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe('readAlarmPage', () => {
  it('asks for the display fields first', async () => {
    h.gql.mockResolvedValue(result);
    await readAlarmPage(criteria);
    expect(h.gql).toHaveBeenCalledTimes(1);
    expect(h.gql.mock.calls[0][1]).toBe(ALARMS_QUERY);
    for (const field of ['alarmName', 'lastValueMetricKey', 'unit', 'originatorName']) {
      expect(ALARMS_QUERY).toContain(field);
      expect(ALARMS_QUERY_BASE).not.toContain(field);
    }
  });

  // Fails if the fallback is removed: an older service refuses the new fields, and the page must
  // still arrive, through the query without them.
  it('falls back to the query without display fields on an older service, and remembers', async () => {
    h.gql.mockImplementation(async (_area: string, doc: unknown) => {
      if (doc === ALARMS_QUERY) throw new Error('Cannot query field "alarmName" on type "Alarm".');
      return result;
    });
    await expect(readAlarmPage(criteria)).resolves.toBe(result);
    expect(h.gql.mock.calls.map((c) => c[1])).toEqual([ALARMS_QUERY, ALARMS_QUERY_BASE]);

    h.gql.mockClear();
    await readAlarmPage(criteria);
    expect(h.gql.mock.calls.map((c) => c[1])).toEqual([ALARMS_QUERY_BASE]);
  });

  it('recognizes the refusal inside a GraphQL error list', async () => {
    h.gql.mockImplementation(async (_area: string, doc: unknown) => {
      if (doc === ALARMS_QUERY) {
        throw Object.assign(new Error('request failed'), { errors: [{ message: 'Cannot query field "originatorName" on type "Alarm".' }] });
      }
      return result;
    });
    await expect(readAlarmPage(criteria)).resolves.toBe(result);
  });

  it('recovers after the last old pod leaves and keeps using the newer read', async () => {
    let newPod = false;
    const named = { alarms: { results: [{ alarmName: 'High temperature', unit: '°C' }], pagination: { totalRecords: 1 } } };
    h.gql.mockImplementation(async (_area, doc) => {
      if (doc === ALARMS_QUERY && !newPod) throw new Error(refusal);
      return doc === ALARMS_QUERY ? named : result;
    });
    await expect(readAlarmPage(criteria)).resolves.toBe(result);
    newPod = true;
    vi.setSystemTime(59_999);
    await expect(readAlarmPage(criteria)).resolves.toBe(result);
    vi.setSystemTime(60_000);
    await expect(readAlarmPage(criteria)).resolves.toBe(named);

    // The successful probe can still be followed by an old pod during the overlap.
    newPod = false;
    await expect(readAlarmPage(criteria)).resolves.toBe(result);
    newPod = true;
    vi.setSystemTime(120_000);
    await expect(readAlarmPage(criteria)).resolves.toBe(named);
    await expect(readAlarmPage(criteria)).resolves.toBe(named);
    expect(documents()).toEqual([
      ALARMS_QUERY, ALARMS_QUERY_BASE, ALARMS_QUERY_BASE,
      ALARMS_QUERY, ALARMS_QUERY, ALARMS_QUERY_BASE, ALARMS_QUERY, ALARMS_QUERY,
    ]);
  });

  it('uses one selection shape when a refresh is split across old and new pods', async () => {
    const named = { alarms: { results: [{ alarmName: 'High temperature', unit: '°C' }], pagination: { totalRecords: 1 } } };
    h.gql.mockImplementation(async (_area, doc, { criteria }) => {
      if (doc === ALARMS_QUERY && criteria.originatorToken === 'old') throw new Error(refusal);
      return doc === ALARMS_QUERY ? named : result;
    });
    await expect(readAlarmPages([
      { ...criteria, originatorToken: 'new' },
      { ...criteria, originatorToken: 'old' },
    ])).resolves.toEqual([result, result]);
    expect(documents()).toEqual([ALARMS_QUERY, ALARMS_QUERY, ALARMS_QUERY_BASE, ALARMS_QUERY_BASE]);
  });

  it('shares one probe among parallel widgets in each interval on a permanently old service', async () => {
    vi.mocked(Math.random).mockReturnValueOnce(0.1).mockReturnValue(0.9);
    h.gql.mockImplementation(async (_area, doc, { criteria }) => {
      if (doc === ALARMS_QUERY) throw new Error(refusal);
      return criteria.pageNumber;
    });
    const refresh = () => Promise.all([1, 2, 3, 4].map((pageNumber) => readAlarmPage({ ...criteria, pageNumber })));
    for (const [time, probes] of [[0, 1], [55_999, 0], [56_000, 1], [119_999, 0], [120_000, 1]]) {
      vi.setSystemTime(time);
      h.gql.mockClear();
      await expect(refresh()).resolves.toEqual([1, 2, 3, 4]);
      expect(documents().filter((doc) => doc === ALARMS_QUERY)).toHaveLength(probes);
      expect(documents().filter((doc) => doc === ALARMS_QUERY_BASE)).toHaveLength(4);
    }
  });

  it.each([403, 0])('propagates status %s even when the error contains validator wording', async (status) => {
    const error = Object.assign(new Error(refusal), { status, errors: [{ message: refusal }] });
    h.gql.mockRejectedValueOnce(error).mockResolvedValueOnce(result);
    await expect(readAlarmPage(criteria)).rejects.toBe(error);
    await expect(readAlarmPage(criteria)).resolves.toBe(result);
    expect(documents()).toEqual([ALARMS_QUERY, ALARMS_QUERY]);
  });

  it('does not mistake other failures for an older service', async () => {
    const denied = new Error('forbidden');
    h.gql.mockRejectedValue(denied);
    await expect(readAlarmPage(criteria)).rejects.toBe(denied);
    expect(h.gql).toHaveBeenCalledTimes(1);
    h.gql.mockRejectedValue(new Error('Cannot query field "fleetLatestMeasurement" on type "Query".'));
    await expect(readAlarmPage(criteria)).rejects.toThrow(/fleetLatestMeasurement/);
    expect(h.gql).toHaveBeenCalledTimes(2);
  });
});
