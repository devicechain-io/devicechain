// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { DashboardHub } from './hub';

const gql = vi.hoisted(() => vi.fn());
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql,
}));

const resolver = { devicesForAnchor: vi.fn(async () => []), deviceExists: vi.fn(async () => true) };
afterEach(() => { gql.mockReset(); vi.useRealTimers(); });

describe('dashboard device information reads', () => {
  it('batches device lookups, drops unrequested rows, and reads tracked anchors only for devices the server returned', async () => {
    gql.mockImplementation(async (_area: string, doc: string, vars: { tokens?: string[]; deviceTokens?: string[] }) => {
      if (doc.includes('deviceScopeAnchors')) {
        return { deviceScopeAnchors: vars.deviceTokens!.map((deviceToken) => ({ deviceToken, anchors: ['area:east'] })) };
      }
      return { devicesByToken: [...vars.tokens!.filter((token) => token !== 'hidden').map((token) => ({ token })), { token: 'stray' }] };
    });
    const tokens = Array.from({ length: 1000 }, (_, i) => `device-${i}`);
    const hub = new DashboardHub({ resolver });
    const rows = await hub.readDeviceInfo([...tokens, tokens[0], 'hidden'], true);
    expect(rows).toHaveLength(1000);
    expect(rows.every((row) => row.anchors?.status === 'ready')).toBe(true);
    expect(gql.mock.calls.map(([area]) => area)).toEqual(Array(3).fill('device-management'));
    const queries = gql.mock.calls.filter(([, doc]) => doc.includes('devicesByToken'));
    expect(queries.map(([, , vars]) => vars.tokens.length)).toEqual([1000, 1]);
    expect(queries[0][1]).toMatch(/installedPosition\s*\{ latitude longitude \}[\s\S]*positionWithheld/);
    const anchors = gql.mock.calls.find(([, doc]) => doc.includes('deviceScopeAnchors'));
    expect(anchors?.[2]).toEqual({ deviceTokens: tokens });
    expect(rows.some((row) => row.token === 'stray' || row.token === 'hidden')).toBe(false);
  });

  it('keeps scoped identity visible when the service denies tracked anchors', async () => {
    gql.mockResolvedValueOnce({ devicesByToken: [{ token: 'one' }] }).mockRejectedValueOnce(
      new GraphQLRequestError('denied', 200, [{ message: 'denied', extensions: { code: 'FORBIDDEN' } }]),
    );
    const hub = new DashboardHub({ resolver });
    expect(await hub.readDeviceInfo(['one'], true)).toEqual([{ token: 'one', anchors: { status: 'forbidden' } }]);
    gql.mockClear();
    gql.mockResolvedValueOnce({ devicesByToken: [{ token: 'one' }] });
    expect(await hub.readDeviceInfo(['one'])).toEqual([{ token: 'one' }]);
    expect(gql).toHaveBeenCalledTimes(1);
    expect(await hub.readDeviceInfo([])).toEqual([]);
    expect(gql).toHaveBeenCalledTimes(1);
  });

  it('polls presence over the supplied roster, requests both transition timestamps and stops on disposal', async () => {
    vi.useFakeTimers();
    const next = vi.fn();
    const hub = new DashboardHub({ resolver });
    gql.mockResolvedValue({ deviceStatesByDeviceToken: [] });
    const stop = hub.subscribeDevicePresence(['a', 'b', 'a'], { next });
    await vi.advanceTimersByTimeAsync(1);
    expect(gql).toHaveBeenCalledTimes(1);
    expect(gql.mock.calls[0][0]).toBe('device-state');
    expect(gql.mock.calls[0][1]).toMatch(/lastConnectTime\s+lastDisconnectTime/);
    expect(gql.mock.calls[0][2]).toEqual({ deviceTokens: ['a', 'b'] });
    expect(next).toHaveBeenCalledWith([]);
    stop();
    await vi.advanceTimersByTimeAsync(30_000);
    expect(gql).toHaveBeenCalledTimes(1);
  });
});
