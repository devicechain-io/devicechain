// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What this side does without a browser's frames: e2e/import-frame runs the reader for real.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { invalidateTenantSession } from '@/auth/tenantSession';
import { readFile } from './read-file';

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const never = () => new Promise<Response>(() => {});
const got = async () => new Response(new ArrayBuffer(8));
const FINE = { schema: 'IFC4', storeys: 2, spaces: 3 };
/** A file of `size` bytes, as far as this side looks at one. */
const file = (size = 10, arrayBuffer = vi.fn(async () => new ArrayBuffer(size))) => ({ size, arrayBuffer }) as unknown as Blob;
const read = (chosen = file(), cancel = new AbortController().signal, longestMs?: number) => readFile(chosen, cancel, longestMs);

/** Stands in for the frame's window: `say` sends a message from it, or from `source`. */
function frameWindow() {
  const frame = document.querySelector('iframe')!;
  const window_ = { postMessage: vi.fn() };
  Object.defineProperty(frame, 'contentWindow', { value: window_ });
  const say = (data: unknown, source: unknown = window_) => {
    const message = new MessageEvent('message', { data });
    Object.defineProperty(message, 'source', { value: source });
    window.dispatchEvent(message);
  };
  /** Waits for the file to be handed over and answers it through the port that came with it. */
  const answer = async (data: unknown) => {
    await vi.waitFor(() => expect(window_.postMessage).toHaveBeenCalled());
    (window_.postMessage.mock.calls[0][2] as MessagePort[])[0].postMessage(data);
  };
  return { frame, say, answer, post: window_.postMessage };
}

describe('readFile', () => {
  it('opens a frame that may run scripts and nothing else, and downloads without the session', async () => {
    const get = vi.fn(never);
    vi.stubGlobal('fetch', get);
    const cancel = new AbortController();
    const answer = read(file(), cancel.signal);
    const frame = document.querySelector('iframe')!;
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts');
    expect(frame.getAttribute('src')).toBe('/building-import/frame.html');
    expect(get.mock.calls).toHaveLength(3);
    for (const [, how] of get.mock.calls as unknown as [URL, RequestInit][]) expect(how.credentials).toBe('omit');
    cancel.abort();
    expect(await answer).toBe('cancelled');
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('downloads nothing when it was cancelled before it began', async () => {
    const get = vi.fn(never);
    vi.stubGlobal('fetch', get);
    expect(await read(file(), AbortSignal.abort())).toBe('cancelled');
    expect(get).not.toHaveBeenCalled();
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('refuses a file over 25 MB by its size, without reading or downloading anything', async () => {
    const get = vi.fn(never);
    vi.stubGlobal('fetch', get);
    const arrayBuffer = vi.fn();
    expect(await read(file(25_000_001, arrayBuffer))).toBe('large');
    expect(arrayBuffer).not.toHaveBeenCalled();
    expect(get).not.toHaveBeenCalled();
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('hands the file over only when its own frame says it is ready', async () => {
    vi.stubGlobal('fetch', got);
    const chosen = file();
    const answer = read(chosen);
    const { frame, say, answer: reply, post } = frameWindow();
    frame.dispatchEvent(new Event('load'));
    say({ ready: true }, window);
    say('ready');
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(chosen.arrayBuffer).not.toHaveBeenCalled();
    expect(post).not.toHaveBeenCalled();
    say({ ready: true });
    await reply(FINE);
    expect(await answer).toEqual(FINE);
    expect(post).toHaveBeenCalledTimes(1);
  });

  it('can be cancelled while the file is being read, and hands nothing over afterwards', async () => {
    vi.stubGlobal('fetch', got);
    let finish!: (bytes: ArrayBuffer) => void;
    const arrayBuffer = vi.fn(() => new Promise<ArrayBuffer>((resolve) => { finish = resolve; }));
    const cancel = new AbortController();
    const answer = read(file(10, arrayBuffer), cancel.signal);
    const { say, post } = frameWindow();
    say({ ready: true });
    await vi.waitFor(() => expect(arrayBuffer).toHaveBeenCalled());
    cancel.abort();
    expect(await answer).toBe('cancelled');
    finish(new ArrayBuffer(10));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(post).not.toHaveBeenCalled();
  });

  it('cancels the read before it when another starts', async () => {
    vi.stubGlobal('fetch', got);
    const first = read();
    const { say, post } = frameWindow();
    say({ ready: true });
    await vi.waitFor(() => expect(post).toHaveBeenCalled());
    const cancel = new AbortController();
    const second = read(file(), cancel.signal);
    (post.mock.calls[0][2] as MessagePort[])[0].postMessage(FINE);
    expect(await first).toBe('cancelled');
    expect(document.querySelectorAll('iframe')).toHaveLength(1);
    cancel.abort();
    expect(await second).toBe('cancelled');
  });

  it('does not read the file when cancelled while the worker code is put together', async () => {
    vi.stubGlobal('fetch', got);
    let finish!: (bytes: ArrayBuffer) => void;
    const code = vi.spyOn(Blob.prototype, 'arrayBuffer').mockImplementation(() => new Promise((resolve) => { finish = resolve; }));
    const chosen = file();
    const cancel = new AbortController();
    const answer = read(chosen, cancel.signal);
    frameWindow().say({ ready: true });
    await vi.waitFor(() => expect(code).toHaveBeenCalled());
    cancel.abort();
    expect(await answer).toBe('cancelled');
    finish(new ArrayBuffer(8));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(chosen.arrayBuffer).not.toHaveBeenCalled();
  });

  it('is cancelled by signing out, and a late answer goes nowhere', async () => {
    vi.stubGlobal('fetch', got);
    const answer = read();
    const { say, post } = frameWindow();
    say({ ready: true });
    await vi.waitFor(() => expect(post).toHaveBeenCalled());
    invalidateTenantSession();
    (post.mock.calls[0][2] as MessagePort[])[0].postMessage(FINE);
    expect(await answer).toBe('cancelled');
    expect(document.querySelector('iframe')).toBeNull();
  });

  it.each([
    ['less than nothing', { ...FINE, storeys: -1 }],
    ['more than the file has bytes', { ...FINE, spaces: 11 }],
    ['not a whole number', { ...FINE, spaces: 1.5 }],
    ['of a schema that is not read', { ...FINE, schema: 'IFC4X3' }],
    ['carrying something else', { ...FINE, more: 'x' }],
    ['no answer', null],
  ])('fails on an answer that is %s', async (_, data) => {
    vi.stubGlobal('fetch', got);
    const answer = read();
    const { say, answer: reply } = frameWindow();
    say({ ready: true });
    await reply(data);
    expect(await answer).toBe('failed');
  });

  it('fails at once on an answer that cannot be read', async () => {
    vi.stubGlobal('fetch', got);
    const Real = MessageChannel;
    let mine!: MessagePort;
    vi.stubGlobal('MessageChannel', class { constructor() { const channel = new Real(); mine = channel.port1; return channel; } });
    const answer = read();
    const { say, post } = frameWindow();
    say({ ready: true });
    await vi.waitFor(() => expect(post).toHaveBeenCalled());
    (mine.onmessageerror as (event: MessageEvent) => void)(new MessageEvent('messageerror'));
    expect(await answer).toBe('failed');
  });

  it('says the reader is unavailable when a page loads that is not the reader', async () => {
    vi.stubGlobal('fetch', got);
    const chosen = file();
    const answer = read(chosen);
    document.querySelector('iframe')!.dispatchEvent(new Event('load'));
    expect(await answer).toBe('unavailable');
    expect(chosen.arrayBuffer).not.toHaveBeenCalled();
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('gives up when a download takes too long, and says so when one is refused', async () => {
    vi.stubGlobal('fetch', never);
    expect(await read(file(), new AbortController().signal, 20)).toBe('slow');
    vi.stubGlobal('fetch', async () => new Response('', { status: 404 }));
    expect(await read()).toBe('failed');
    expect(document.querySelector('iframe')).toBeNull();
  });

  it('leaves no timer and no listener behind', async () => {
    vi.useFakeTimers();
    vi.stubGlobal('fetch', async () => new Response('', { status: 404 }));
    const { signal } = new AbortController();
    const added = vi.spyOn(signal, 'addEventListener');
    const removed = vi.spyOn(signal, 'removeEventListener');
    expect(await read(file(), signal)).toBe('failed');
    expect(vi.getTimerCount()).toBe(0);
    expect(removed.mock.calls.map(([, listener]) => listener)).toEqual(added.mock.calls.map(([, listener]) => listener));
  });
});
