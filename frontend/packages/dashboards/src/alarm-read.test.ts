// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ALARMS_QUERY, ALARMS_QUERY_BASE } from './internal/alarm-doc';
import { readAlarmPage, resetAlarmDisplaySupport } from './internal/alarm-read';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', () => ({ gql: (...args: unknown[]) => h.gql(...args) }));

const criteria = { pageNumber: 1, pageSize: 10 };
const result = { alarms: { results: [], pagination: { totalRecords: 0 } } };

beforeEach(() => {
  h.gql.mockReset();
  resetAlarmDisplaySupport();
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
