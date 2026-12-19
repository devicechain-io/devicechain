// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError, SchemaSkewError } from '@devicechain/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { FleetLatestReader, fleetRefusalCode, readFleetLatest, type FleetLatestOutcome, type FleetLatestRequest } from './fleet-latest';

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

type Fetch = (r: FleetLatestRequest, signal: AbortSignal) => Promise<unknown>;

// Time is faked: every wait, deadline and floor in the reader runs on it.
beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

function reader(fetch: Fetch, over: Partial<ConstructorParameters<typeof FleetLatestReader>[0]> = {}) {
  const r = new FleetLatestReader({ fetch, random: () => 0.5, ...over });
  return { r, advance: (ms: number) => vi.advanceTimersByTimeAsync(ms) };
}

// A read that has not answered, however long it is given.
const hang: Fetch = () => new Promise(() => undefined);

const settled = async <T,>(p: Promise<T>): Promise<T | 'pending'> => Promise.race([p, Promise.resolve('pending' as const)]);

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
    await advance(29_999);
    await r.read(request());
    expect(fetch).toHaveBeenCalledTimes(1);
    await advance(2);
    await r.read(request());
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('keeps the floor for a refusal too: a card told no does not ask again at once', async () => {
    const fetch = vi.fn(async () => {
      throw refusal('FLEET_READ_UNAVAILABLE');
    });
    const { r, advance } = reader(fetch, { floorMs: 30_000 });
    const first = await r.read(request());
    await advance(10_000);
    expect(await r.read(request())).toEqual(first);
    expect(fetch).toHaveBeenCalledTimes(1);
    await advance(20_001);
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
    const { r, advance } = reader(fetch);
    const all = Promise.all([r.read(request('a')), r.read(request('b')), r.read(request('c'))]);
    await advance(50);
    await all;
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(most).toBe(1);
  });

  it('gives every attempt a deadline and releases the line: A hangs, B completes', async () => {
    const signals: AbortSignal[] = [];
    const fetch = vi.fn((req: FleetLatestRequest, signal: AbortSignal) => {
      signals.push(signal);
      return req.target.token === 'a' ? hang(req, signal) : Promise.resolve(answer());
    });
    const { r, advance } = reader(fetch, { deadlineMs: 8_000 });
    const a = r.read(request('a'));
    const b = r.read(request('b'));
    await advance(7_999);
    expect(await settled(b)).toBe('pending');
    await advance(2);
    // A is given up on (and aborted), and B, which was behind it, is answered.
    expect(await a).toEqual({ ok: false, code: 'UNAVAILABLE', retry: 'later' });
    expect(signals[0]?.aborted).toBe(true);
    const out = await b;
    expect(out.ok && out.value.sum).toBe(480);
  });

  it('releases B when the viewer lookup for A never settles', async () => {
    const stalled = new Promise<string>(() => {});
    const viewer = vi.fn().mockResolvedValue('alice').mockResolvedValueOnce('alice').mockImplementationOnce(() => stalled);
    const fetch = vi.fn(async () => answer());
    const { r, advance } = reader(fetch, { viewer, deadlineMs: 100 });
    const a = r.read(request('a'));
    await advance(0);
    const b = r.read(request('b'));
    await advance(101);
    expect(await settled(b)).toMatchObject({ ok: true });
    expect(await settled(a)).toMatchObject({ ok: false, code: 'UNAVAILABLE' });
    expect(fetch).toHaveBeenCalled();
  });

  it('shares one deadline between a slow viewer lookup and fetch', async () => {
    const viewer = () => new Promise<string>((resolve) => setTimeout(() => resolve('alice'), 75));
    const fetch = vi.fn(hang);
    const { r, advance } = reader(fetch, { viewer, deadlineMs: 100 });
    const result = r.read(request());
    await advance(101);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(await settled(result)).toMatchObject({ ok: false, code: 'UNAVAILABLE' });
  });

  it.each([
    { retry: false, changed: 'visibility' }, { retry: true, changed: 'visibility' },
    { retry: false, changed: 'last card' }, { retry: true, changed: 'last card' },
    { retry: false, changed: 'session' }, { retry: true, changed: 'session' },
  ])('checks $changed after the viewer lookup (busy retry: $retry)', async ({ retry, changed }) => {
    let visible = true;
    let generation = 0;
    const controller = new AbortController();
    let release!: (viewer: string) => void;
    const lookup = new Promise<string>((resolve) => { release = resolve; });
    const viewer = vi.fn().mockResolvedValue('alice');
    if (!retry) viewer.mockImplementationOnce(() => lookup);
    const fetch = vi.fn<Fetch>().mockResolvedValue(answer());
    if (retry) fetch.mockRejectedValueOnce(refusal('FLEET_BUSY'));
    const { r, advance } = reader(fetch, { viewer, generation: () => generation, busyBaseMs: 100, random: () => 0 });
    const result = r.read(request(), { wanted: () => visible, signal: controller.signal });
    await advance(0);
    if (retry) {
      expect(fetch).toHaveBeenCalledTimes(1);
      viewer.mockImplementationOnce(() => lookup);
      await advance(51);
    }
    if (changed === 'visibility') visible = false;
    if (changed === 'last card') controller.abort();
    if (changed === 'session') generation++;
    release('alice');
    await advance(0);
    expect(await settled(result)).toMatchObject({ ok: false, code: 'CANCELLED' });
    expect(fetch).toHaveBeenCalledTimes(retry ? 1 : 0);
  });

  it('retries FLEET_BUSY with a growing, jittered wait and then succeeds', async () => {
    const fetch = vi.fn().mockRejectedValueOnce(refusal('FLEET_BUSY')).mockRejectedValueOnce(refusal('FLEET_BUSY')).mockResolvedValue(answer());
    const { r, advance } = reader(fetch, { busyBaseMs: 1000, random: () => 0 });
    const out = r.read(request());
    await advance(0);
    expect(fetch).toHaveBeenCalledTimes(1);
    // random 0 is the bottom of the spread: half of 1s, then half of 2s.
    await advance(499);
    expect(fetch).toHaveBeenCalledTimes(1);
    await advance(2);
    expect(fetch).toHaveBeenCalledTimes(2);
    await advance(990);
    expect(fetch).toHaveBeenCalledTimes(2);
    await advance(20);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect((await out).ok).toBe(true);
  });

  it('sends a busy retry to the END of the line: the wait never holds the questions behind it', async () => {
    const order: string[] = [];
    let busy = true;
    const fetch = vi.fn(async (req: FleetLatestRequest) => {
      order.push(req.target.token);
      if (req.target.token === 'a' && busy) {
        busy = false;
        throw refusal('FLEET_BUSY');
      }
      return answer();
    });
    const { r, advance } = reader(fetch, { busyBaseMs: 4_000, random: () => 1 - Number.EPSILON });
    const a = r.read(request('a'));
    const b = r.read(request('b'));
    await advance(1);
    // B was answered while A waited out its backoff.
    expect(order).toEqual(['a', 'b']);
    expect((await b).ok).toBe(true);
    await advance(4_000);
    expect(order).toEqual(['a', 'b', 'a']);
    expect((await a).ok).toBe(true);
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
    const { r, advance } = reader(fetch, { busyRetries: 3 });
    const out = r.read(request());
    await advance(60_000);
    expect(await out).toEqual({ ok: false, code: 'FLEET_BUSY', retry: 'later' });
    expect(fetch).toHaveBeenCalledTimes(4);
  });

  it('stops asking for a card that left: the last waiter takes its queued question away', async () => {
    const fetch = vi.fn((req: FleetLatestRequest, signal: AbortSignal) => (req.target.token === 'a' ? hang(req, signal) : Promise.resolve(answer())));
    const { r, advance } = reader(fetch, { deadlineMs: 8_000 });
    void r.read(request('a'));
    const gone = new AbortController();
    const stays = new AbortController();
    const b1 = r.read(request('b'), { signal: gone.signal });
    const b2 = r.read(request('b'), { signal: stays.signal });
    const c = r.read(request('c'), { signal: gone.signal });
    await advance(1);
    gone.abort();
    expect(await b1).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
    expect(await c).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
    await advance(8_000);
    // C, nobody's, was never asked; B, which a card still wants, was.
    const asked = fetch.mock.calls.map((c2) => c2[0].target.token);
    expect(asked).toEqual(['a', 'b']);
    expect((await b2).ok).toBe(true);
  });

  it('aborts the attempt in flight when its last card leaves', async () => {
    const seen: AbortSignal[] = [];
    const { r, advance } = reader((req, signal) => {
      seen.push(signal);
      return hang(req, signal);
    });
    const left = new AbortController();
    const out = r.read(request('a'), { signal: left.signal });
    await advance(1);
    left.abort();
    expect(await out).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
    expect(seen[0]?.aborted).toBe(true);
  });

  it('checks that a question is still wanted when it is dispatched, not only when it was asked', async () => {
    let visible = true;
    const fetch = vi.fn((req: FleetLatestRequest, signal: AbortSignal) => (req.target.token === 'a' ? hang(req, signal) : Promise.resolve(answer())));
    const { r, advance } = reader(fetch, { deadlineMs: 8_000 });
    void r.read(request('a'));
    const b = r.read(request('b'), { wanted: () => visible });
    await advance(1);
    // The tab is hidden while A holds the line.
    visible = false;
    await advance(8_000);
    expect(await b).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
    expect(fetch.mock.calls.map((c) => c[0].target.token)).toEqual(['a']);
  });

  it.each(['INVALID_REQUEST', 'FLEET_LIMIT_20000', 'FLEET_UNKNOWN_UNIT', 'FLEET_INVALID_VALUE', 'FORBIDDEN'])(
    'never retries %s, which asking again cannot change',
    async (code) => {
      const fetch = vi.fn(async () => {
        throw refusal(code);
      });
      const { r } = reader(fetch);
      expect(await r.read(request())).toEqual({ ok: false, code, retry: 'never' });
      expect(fetch).toHaveBeenCalledTimes(1);
    },
  );

  it.each(['FLEET_MEMBERSHIP_UNVERIFIED', 'FLEET_READ_UNAVAILABLE', 'FLEET_MIXED_UNITS'])('leaves %s to the next refresh without retrying inside the read', async (code) => {
    const fetch = vi.fn(async () => {
      throw refusal(code);
    });
    const { r } = reader(fetch);
    expect(await r.read(request())).toEqual({ ok: false, code, retry: 'later' });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it('turns a network failure, an empty answer and an answer that does not add up into a failed read', async () => {
    for (const bad of [
      null,
      {},
      answer({ count: 47 }),
      answer({ sum: null }),
      answer({ coverage: { visibleMembers: 3, contributing: 48, stale: 2, missing: 0 } }),
      // One contributor of fifty with nothing stale or missing would read as a complete fleet.
      answer({ count: 1, sum: 1, average: 1, min: 1, max: 1, coverage: { visibleMembers: 50, contributing: 1, stale: 0, missing: 0 } }),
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

  it.each([
    new GraphQLRequestError('Cannot query field "fleetLatestMeasurement" on type "Query".', 200),
    new GraphQLRequestError('Unknown type "FleetLatestMeasurementTargetInput".', 200),
    new SchemaSkewError('Instance does not serve the fleet query', 'unsupported', '/api/device-state/graphql'),
  ])('says a server without the query cannot total a fleet: %s', async (error) => {
    const old = reader(async () => { throw error; });
    expect(await old.r.read(request())).toEqual({ ok: false, code: 'UNSUPPORTED_SERVER', retry: 'later' });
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

  describe('whose answer it is', () => {
    const viewerReader = (fetch: Fetch) => {
      let who: string | null = 'tenant-1|alice';
      const made = reader(fetch, { viewer: async () => who });
      return { ...made, as: (next: string | null) => (who = next) };
    };

    it("never hands one viewer's total to the next, though it is inside the floor", async () => {
      const fetch = vi.fn(async () => answer({ sum: fetch.mock.calls.length * 100 }));
      const { r, as } = viewerReader(fetch);
      const a = await r.read(request());
      as('tenant-1|bob');
      const b = await r.read(request());
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(a.ok && a.value.sum).toBe(100);
      expect(b.ok && b.value.sum).toBe(200);
    });

    it('drops an answer that arrives after the viewer changed', async () => {
      let release: (v: unknown) => void = () => undefined;
      const fetch = vi.fn(() => new Promise((resolve) => (release = resolve)));
      const { r, as, advance } = viewerReader(fetch);
      const late: Promise<FleetLatestOutcome> = r.read(request());
      await advance(1);
      as('tenant-2|carol');
      release(answer({ sum: 999 }));
      expect(await late).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
      // ...and it is not kept for the next viewer either.
      const next = viewerReader(async () => answer({ sum: 5 }));
      expect((await next.r.read(request())).ok).toBe(true);
    });

    it('asks nothing for a signed-out viewer', async () => {
      const fetch = vi.fn(async () => answer());
      const { r, as } = viewerReader(fetch);
      as(null);
      expect(await r.read(request())).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
      expect(fetch).not.toHaveBeenCalled();
    });

    it('cancels what was queued for the viewer who left', async () => {
      let generation = 0;
      const fetch = vi.fn((req: FleetLatestRequest, signal: AbortSignal) => req.target.token === 'c' ? Promise.resolve(answer()) : hang(req, signal));
      const { r, advance } = reader(fetch, { generation: () => generation });
      const a = r.read(request('a'));
      const b = r.read(request('b'));
      await advance(1);
      generation++;
      const c = r.read(request('c'));
      expect(await a).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
      expect(await b).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
      await advance(30_000);
      expect((await c).ok).toBe(true);
      expect(fetch.mock.calls.map(([r]) => r.target.token)).toEqual(['a', 'c']);
    });
  });
});
