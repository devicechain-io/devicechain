// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Hands a building file to a reader that cannot reach the console. The reader runs in a worker
// inside a sandboxed frame without an origin, a session or a network, so this side downloads its
// code for it. Nothing is downloaded before readFile is called.
const LONGEST_MS = 30_000;

export type FileAnswer = { semicolons: number };
export type FileProblem = 'cancelled' | 'slow' | 'failed';

/** Reads the file once. Taking the frame away ends its worker, whatever that is doing. */
export async function readFile(file: Blob, cancel: AbortSignal, longestMs = LONGEST_MS): Promise<FileAnswer | FileProblem> {
  if (cancel.aborted) return 'cancelled';
  const late = AbortSignal.timeout(longestMs);
  const stop = AbortSignal.any([cancel, late]);
  const { port1: mine, port2: theirs } = new MessageChannel();
  const frame = document.createElement('iframe');
  frame.setAttribute('sandbox', 'allow-scripts');
  frame.hidden = true;
  frame.src = '/building-import/frame.html';

  async function download(url: URL): Promise<ArrayBuffer> {
    const response = await fetch(url, { credentials: 'omit', signal: stop });
    if (!response.ok) throw new Error(`${url.pathname}: ${response.status}`);
    return response.arrayBuffer();
  }
  async function read(): Promise<FileAnswer> {
    const ready = new Promise((resolve) => frame.addEventListener('load', resolve, { once: true }));
    document.body.append(frame);
    const [code, wasm, bytes] = await Promise.all([
      download(new URL('./reader.js', import.meta.url)), download(new URL('./count.wasm', import.meta.url)), file.arrayBuffer(), ready,
    ]);
    const answer = new Promise<MessageEvent>((resolve) => { mine.onmessage = resolve; });
    // A frame without an origin can only be addressed as '*'. The window is the one made above.
    frame.contentWindow!.postMessage({ code, wasm, file: bytes }, '*', [theirs, code, wasm, bytes]);
    const { data } = await answer;
    if (!Number.isSafeInteger(data?.semicolons)) throw new Error('the reader failed');
    return { semicolons: data.semicolons };
  }
  const stopped = new Promise<never>((_, reject) => stop.addEventListener('abort', () => reject(stop.reason), { once: true }));
  try {
    return await Promise.race([read(), stopped]);
  } catch {
    return cancel.aborted ? 'cancelled' : late.aborted ? 'slow' : 'failed';
  } finally {
    frame.remove();
    mine.close();
  }
}
