// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { getAuthSessionGeneration, GraphQLRequestError, invalidateAuthSession } from '@devicechain/client';
import { beforeEach, expect, it, vi } from 'vitest';

import { fleetHistoryAvailable, readFleetHistory } from './fleet-history';

const mock = vi.hoisted(() => ({ gql: vi.fn(), scoped: false }));
vi.mock('@devicechain/client', async (load) => ({
  ...await load<typeof import('@devicechain/client')>(),
  gql: mock.gql,
  resolveAuthToken: async () => 'fixture',
  decodeToken: () => ({
    tenant: 'test', username: 'viewer', typ: 'access', authorities: ['device:read', 'event:read'],
    scopeAnchors: mock.scoped ? ['customer:test'] : [],
  }),
}));

beforeEach(() => { mock.gql.mockReset(); mock.scoped = false; });

it('hides the source on an unavailable server and only offers it after tenant validation', async () => {
  for (const message of ['forbidden', 'Cannot query field "fleetMeasurementSeries" on type "Query".', 'unreachable']) {
    mock.gql.mockRejectedValueOnce(new GraphQLRequestError(message, 200));
    expect(await fleetHistoryAvailable(getAuthSessionGeneration())).toBe(false);
  }
  mock.gql.mockRejectedValueOnce(new GraphQLRequestError('invalid roster size, measurement name or unit', 200));
  expect(await fleetHistoryAvailable(getAuthSessionGeneration())).toBe(true);
});

it('never asks for group history for a scoped viewer', async () => {
  mock.scoped = true;
  expect(await fleetHistoryAvailable(getAuthSessionGeneration())).toBe(false);
  expect(mock.gql).not.toHaveBeenCalled();
});

it('requests one exact unit and never retries a mismatch without it', async () => {
  const request = {
    groupToken: 'west', name: 'power', unit: 'kW', intervalSeconds: 60, maxAgeSeconds: 120,
    from: new Date(0).toISOString(), to: new Date(60000).toISOString(),
  };
  mock.gql.mockRejectedValueOnce(new GraphQLRequestError('incompatible measurement name, unit or type', 200));
  await expect(readFleetHistory(request, getAuthSessionGeneration())).rejects.toThrow(/unit/);
  expect(mock.gql).toHaveBeenCalledTimes(1);
  const [, query, variables] = mock.gql.mock.calls[0];
  expect(query).toContain('unit: $unit');
  expect(variables).toEqual(request);
});

it('drops a response delivered after the tenant session ends', async () => {
  mock.gql.mockImplementationOnce(async () => {
    invalidateAuthSession();
    return { fleetMeasurementSeries: { points: [] } };
  });
  await expect(readFleetHistory({
    groupToken: 'north', name: 'power', unit: 'W', from: '', to: '', intervalSeconds: 60, maxAgeSeconds: 60,
  }, getAuthSessionGeneration())).resolves.toBeNull();
});

const busy = () => new GraphQLRequestError('busy', 200, [{ message: 'busy', extensions: { code: 'FLEET_BUSY' } }]);
const anyRequest = {
  groupToken: 'north', name: 'power', unit: 'W', from: '', to: '', intervalSeconds: 60, maxAgeSeconds: 60,
};

it('waits out another read of the tenant, then gives up, and stops when the session ends', async () => {
  vi.useFakeTimers();
  try {
    const series = { points: [] };
    mock.gql.mockRejectedValueOnce(busy()).mockRejectedValueOnce(busy())
      .mockResolvedValueOnce({ fleetMeasurementSeries: series });
    const read = readFleetHistory(anyRequest, getAuthSessionGeneration());
    await vi.runAllTimersAsync();
    await expect(read).resolves.toBe(series);
    expect(mock.gql).toHaveBeenCalledTimes(3);

    mock.gql.mockReset().mockRejectedValue(busy());
    const refused = expect(readFleetHistory(anyRequest, getAuthSessionGeneration())).rejects.toThrow('busy');
    await vi.advanceTimersByTimeAsync(7000);
    await refused;
    expect(mock.gql).toHaveBeenCalledTimes(6);

    mock.gql.mockClear();
    const dropped = readFleetHistory(anyRequest, getAuthSessionGeneration());
    await vi.advanceTimersByTimeAsync(0);
    invalidateAuthSession();
    await vi.runAllTimersAsync();
    await expect(dropped).resolves.toBeNull();
    expect(mock.gql).toHaveBeenCalledTimes(1);
  } finally {
    vi.useRealTimers();
  }
});
