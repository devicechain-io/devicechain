// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<typeof import('@devicechain/client')>()), gql: h.gql }));
import { GraphQLRequestError } from '@devicechain/client';

const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
const page = { metricDefinitions: { results: [{ metricKey: 'temp' }], pagination: { totalRecords: 1 } } };

// The capability is remembered between calls, so each case gets a fresh module.
async function list() {
  vi.resetModules();
  return (await import('./device-management')).listMetricDefinitions('p');
}
beforeEach(() => {
  h.gql.mockReset();
});

it('lists metrics from a service that does not know historyOnly yet', async () => {
  h.gql.mockRejectedValueOnce(refused('Cannot query field "historyOnly" on type "MetricDefinition".')).mockResolvedValueOnce(page);
  expect(await list()).toEqual([{ metricKey: 'temp', historyOnly: null }]);
  expect(String(h.gql.mock.calls[1][1])).not.toContain('historyOnly');
});

it('passes any other refusal on, once', async () => {
  h.gql.mockImplementation(() => Promise.reject(refused('forbidden: historyOnly')));
  expect(await list().catch((err: Error) => err.message)).toBe('forbidden: historyOnly');
  expect(h.gql).toHaveBeenCalledTimes(1);
});
