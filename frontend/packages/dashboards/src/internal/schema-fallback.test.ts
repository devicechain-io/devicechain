// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { SchemaFallback } from './schema-fallback';

const REQUEST_MS = 200;
const refuses = (err: unknown) => err instanceof Error && err.message === 'refused';

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe('SchemaFallback.read', () => {
  it('settles N readers against a failing service within two request times (the probe, then all followers in parallel), not N', async () => {
    const fallback = new SchemaFallback();
    const preferred = vi.fn(() => new Promise<string>((_, reject) => setTimeout(() => reject(new Error('network')), REQUEST_MS)));
    const settled = vi.fn();
    const readers = Array.from({ length: 6 }, () =>
      fallback.read(preferred, async () => 'legacy', refuses).catch((e: Error) => e.message).then(settled),
    );
    await vi.advanceTimersByTimeAsync(2 * REQUEST_MS + 1);
    expect(settled).toHaveBeenCalledTimes(6);
    expect(preferred).toHaveBeenCalledTimes(6);
    await Promise.all(readers);
  });

  it('does not let a probe that never settles hold the other readers', async () => {
    const fallback = new SchemaFallback();
    let calls = 0;
    const preferred = vi.fn(() => (calls++ === 0 ? new Promise<string>(() => {}) : Promise.resolve('new')));
    const hung = fallback.read(preferred, async () => 'legacy', refuses);
    void hung;
    const others = Promise.all([1, 2, 3].map(() => fallback.read(preferred, async () => 'legacy', refuses)));
    await vi.advanceTimersByTimeAsync(10_000);
    await expect(others).resolves.toEqual(['new', 'new', 'new']);
  });

  it('sends at most one extra request per interval to a service that refuses, and never flickers within a refresh', async () => {
    const fallback = new SchemaFallback();
    const preferred = vi.fn(async () => { throw new Error('refused'); });
    const results = await Promise.all(Array.from({ length: 5 }, () => fallback.read(preferred, async () => 'legacy', refuses)));
    expect(results).toEqual(Array(5).fill('legacy'));
    expect(preferred).toHaveBeenCalledTimes(1);
    await fallback.read(preferred, async () => 'legacy', refuses);
    expect(preferred).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(66_000);
    await fallback.read(preferred, async () => 'legacy', refuses);
    expect(preferred).toHaveBeenCalledTimes(2);
  });
});
