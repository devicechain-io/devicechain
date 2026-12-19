// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, expect, it, vi } from 'vitest';

import { DashboardHub } from './hub';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it('aborts six hung bucket fetches so a queued latest read can use the shared limiter', async () => {
  vi.useFakeTimers();
  const signals: Array<AbortSignal | null | undefined> = [];
  const fetch = vi.fn<typeof globalThis.fetch>((_url, init) => {
    if (String(init?.body).includes('latestMeasurements')) {
      return Promise.resolve(Response.json({ data: { latestMeasurements: [] } }));
    }
    const signal = init?.signal;
    signals.push(signal);
    return new Promise<Response>((_resolve, reject) => {
      signal?.addEventListener('abort', () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal('fetch', fetch);
  const hub = new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
  const window = { startTime: '2026-12-19T09:00:00Z', endTime: '2026-12-19T09:59:59.999999Z', intervalSeconds: 60 };
  const bucketReads = Promise.allSettled(Array.from({ length: 6 }, (_, i) =>
    hub.bucketMeasurements({ kind: 'device', deviceToken: `d-${i}`, measurements: ['power'] }, window)));
  await vi.advanceTimersByTimeAsync(0);
  expect(fetch).toHaveBeenCalledTimes(6);

  const latest = hub.latestMeasurements('d-7', ['power']);
  const done = vi.fn();
  void latest.then(done);
  expect(done).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(30_001);
  expect(done).toHaveBeenCalledWith([]);
  expect(signals).toHaveLength(6);
  expect(signals.every((signal) => signal?.aborted)).toBe(true);
  expect((await bucketReads).every((result) => result.status === 'rejected')).toBe(true);
});
