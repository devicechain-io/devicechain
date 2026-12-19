// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { describe, expect, it, vi } from 'vitest';

import { FleetLatestReader, fleetRefusalCode, readFleetLatest, type FleetLatestRequest } from './fleet-latest';

const request = (token = 'g-1', over: Partial<FleetLatestRequest> = {}): FleetLatestRequest => ({
  target: { kind: 'group', token },
  name: 'fuel',
  maxAgeSeconds: 900,
  ...over,
});

const answer = (over: Record<string, unknown> = {}) => ({
  sum: 480,
  average: 10,
  min: 2,
  max: 40,
  count: 48,
  unit: 'L',
  asOf: '2026-12-19T10:00:00Z',
  coverage: { visibleMembers: 50, contributing: 48, stale: 2, missing: 0 },
  ...over,
});

const refusal = (code: string) => new GraphQLRequestError(code, 200, [{ message: code, extensions: { code } }]);

function reader(fetch: (r: FleetLatestRequest) => Promise<unknown>, over: Partial<ConstructorParameters<typeof FleetLatestReader>[0]> = {}) {
  let clock = 1_000_000;
  const sleeps: number[] = [];
  const r = new FleetLatestReader({
    fetch,
    now: () => clock,
    sleep: async (ms) => {
      sleeps.push(ms);
      clock += ms;
    },
    random: () => 0.5,
    ...over,
  });
  return { r, sleeps, advance: (ms: number) => (clock += ms) };
}

describe('a fleet total read', () => {
  it('asks an identical question once while it is in flight', async () => {
    const fetch = vi.fn(async () => answer());
    const { r } = reader(fetch);
    const [a, b, c] = await Promise.all([r.read(request()), r.read(request()), r.read(request())]);
    expect(fetch).toHaveBeenCalledTimes(1);
    for (const o of [a, b, c]) expect(o.ok && o.value.sum).toBe(480);
  });

  it('shares a good answer for the refresh floor and asks again after it', async () => {
    const fetch = vi.fn(async () => answer());
    const { r, advance } = reader(fetch, { floorMs: 30_000 });
    await r.read(request());
    advance(29_999);
    await r.read(request());
    expect(fetch).toHaveBeenCalledTimes(1);
    advance(2);
    await r.read(request());
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('runs different questions one after another, never side by side', async () => {
    let running = 0;
    let most = 0;
    const fetch = vi.fn(async () => {
      most = Math.max(most, ++running);
      await new Promise((resolve) => setTimeout(resolve, 5));
      running--;
      return answer();
    });
    const { r } = reader(fetch);
    await Promise.all([r.read(request('a')), r.read(request('b')), r.read(request('c'))]);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(most).toBe(1);
  });

  it('retries FLEET_BUSY with a growing, jittered wait and then succeeds', async () => {
    const fetch = vi.fn().mockRejectedValueOnce(refusal('FLEET_BUSY')).mockRejectedValueOnce(refusal('FLEET_BUSY')).mockResolvedValue(answer());
    const { r, sleeps } = reader(fetch, { busyBaseMs: 1000, random: () => 0 });
    const out = await r.read(request());
    expect(out.ok).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(3);
    // random 0 is the bottom of the spread: half of 1s, then half of 2s.
    expect(sleeps).toEqual([500, 1000]);
  });

  it('spreads the wait between half and all of the backoff, and caps it', () => {
    const { r } = reader(async () => answer(), { busyBaseMs: 1000, busyCapMs: 4000, random: () => 0.999999 });
    expect([0, 1, 2, 3, 9].map((n) => r.backoffMs(n))).toEqual([1000, 2000, 4000, 4000, 4000]);
    const low = reader(async () => answer(), { busyBaseMs: 1000, busyCapMs: 4000, random: () => 0 }).r;
    expect([0, 1, 9].map((n) => low.backoffMs(n))).toEqual([500, 1000, 2000]);
  });

  it('gives up on a FLEET_BUSY that does not clear, and says it may clear later', async () => {
    const fetch = vi.fn(async () => {
      throw refusal('FLEET_BUSY');
    });
    const { r } = reader(fetch, { busyRetries: 3 });
    const out = await r.read(request());
    expect(out).toEqual({ ok: false, code: 'FLEET_BUSY', retry: 'later' });
    expect(fetch).toHaveBeenCalledTimes(4);
  });

  it.each(['INVALID_REQUEST', 'FLEET_LIMIT_20000', 'FLEET_UNKNOWN_UNIT', 'FLEET_MIXED_UNITS', 'FLEET_INVALID_VALUE', 'FORBIDDEN'])(
    'never retries %s, which asking again cannot change',
    async (code) => {
      const fetch = vi.fn(async () => {
        throw refusal(code);
      });
      const { r, sleeps } = reader(fetch);
      expect(await r.read(request())).toEqual({ ok: false, code, retry: 'never' });
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(sleeps).toEqual([]);
    },
  );

  it.each(['FLEET_MEMBERSHIP_UNVERIFIED', 'FLEET_READ_UNAVAILABLE'])('leaves %s to the next refresh without retrying inside the read', async (code) => {
    const fetch = vi.fn(async () => {
      throw refusal(code);
    });
    const { r, sleeps } = reader(fetch);
    expect(await r.read(request())).toEqual({ ok: false, code, retry: 'later' });
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(sleeps).toEqual([]);
  });

  it('does not share a refusal as if it were a good answer', async () => {
    const fetch = vi.fn().mockRejectedValueOnce(refusal('FLEET_READ_UNAVAILABLE')).mockResolvedValue(answer());
    const { r } = reader(fetch);
    expect((await r.read(request())).ok).toBe(false);
    expect((await r.read(request())).ok).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('turns a network failure, an empty answer and an answer that does not add up into a failed read', async () => {
    for (const bad of [
      null,
      {},
      answer({ count: 47 }),
      answer({ sum: null }),
      answer({ coverage: { visibleMembers: 3, contributing: 48, stale: 2, missing: 0 } }),
      answer({ count: 0, coverage: { visibleMembers: 5, contributing: 0, stale: 0, missing: 5 } }),
    ]) {
      const { r } = reader(async () => bad);
      expect(await r.read(request())).toEqual({ ok: false, code: 'UNAVAILABLE', retry: 'later' });
    }
    const down = reader(async () => {
      throw new Error('network down');
    });
    expect(await down.r.read(request())).toEqual({ ok: false, code: 'UNAVAILABLE', retry: 'later' });
  });

  it('says a server without the field cannot total a fleet, and does not ask again', async () => {
    const old = reader(async () => {
      throw new GraphQLRequestError('Cannot query field "fleetLatestMeasurement" on type "Query".', 422);
    });
    expect(await old.r.read(request())).toEqual({ ok: false, code: 'UNSUPPORTED_SERVER', retry: 'never' });
  });

  it('keeps no answer with no contributor as a total', () => {
    const none = answer({
      sum: null,
      average: null,
      min: null,
      max: null,
      count: 0,
      unit: null,
      coverage: { visibleMembers: 5, contributing: 0, stale: 5, missing: 0 },
    });
    expect(readFleetLatest(none)?.coverage.contributing).toBe(0);
  });

  it('reads a code it does not know as a read that may pass', () => {
    expect(fleetRefusalCode(refusal('SOMETHING_NEW'))).toBe('UNAVAILABLE');
  });
});
