// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What this side does without a browser's frames: e2e/import-frame runs the reader for real.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { readFile } from './read-file';

afterEach(() => vi.unstubAllGlobals());

const never = () => new Promise<Response>(() => {});

describe('readFile', () => {
  it('opens a frame that may run scripts and nothing else, and downloads without the session', async () => {
    const get = vi.fn(never);
    vi.stubGlobal('fetch', get);
    const cancel = new AbortController();
    const answer = readFile(new Blob(['a;']), cancel.signal);
    const frame = document.querySelector('iframe')!;
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts');
    expect(frame.getAttribute('src')).toBe('/building-import/frame.html');
    expect(get.mock.calls).toHaveLength(2);
    for (const [, how] of get.mock.calls as unknown as [URL, RequestInit][]) expect(how.credentials).toBe('omit');
    cancel.abort();
    expect(await answer).toBe('cancelled');
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('downloads nothing when it was cancelled before it began', async () => {
    const get = vi.fn(never);
    vi.stubGlobal('fetch', get);
    expect(await readFile(new Blob(['a;']), AbortSignal.abort())).toBe('cancelled');
    expect(get).not.toHaveBeenCalled();
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('gives up when a download takes too long, and says so when one is refused', async () => {
    vi.stubGlobal('fetch', never);
    expect(await readFile(new Blob(['a;']), new AbortController().signal, 20)).toBe('slow');
    vi.stubGlobal('fetch', async () => new Response('', { status: 404 }));
    expect(await readFile(new Blob(['a;']), new AbortController().signal)).toBe('failed');
    expect(document.querySelector('iframe')).toBeNull();
  });
});
