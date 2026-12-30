// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Hands a building file to a reader that cannot reach the console. The reader runs in a worker
// inside a sandboxed frame without an origin, a session or a network, so this side downloads its
// code for it. Nothing is downloaded before readFile is called.
//
// The reader is web-ifc, vendored unmodified in web-ifc/ (version and checksums in web-ifc.json).
import { tenantSessionSignal } from '@/auth/tenantSession';

const LARGEST_BYTES = 25_000_000;
const LONGEST_MS = 30_000;
/** For the frame's page to load and say it is ready, however long the reading itself may take. */
const READY_MS = 10_000;
/** What the page said while loading may still be on its way when the frame reports its load. */
const AFTER_LOAD_MS = 1_000;

export type FileAnswer = { schema: 'IFC2X3' | 'IFC4'; storeys: number; spaces: number };
export type FileProblem = 'large' | 'cancelled' | 'slow' | 'unavailable' | 'failed';

/** Cancels the read now going on: there is one at a time. */
let earlier: (() => void) | undefined;

/**
 * Reads the file once. Taking the frame away ends its worker, whatever that is doing. Signing out,
 * changing tenant or starting another read cancels it.
 */
export async function readFile(file: Blob, cancel: AbortSignal, longestMs = LONGEST_MS): Promise<FileAnswer | FileProblem> {
  earlier?.();
  const session = tenantSessionSignal();
  if (cancel.aborted) return 'cancelled';
  if (file.size > LARGEST_BYTES) return 'large';
  const stop = new AbortController();
  let problem: FileProblem | undefined;
  const end = (why: FileProblem) => {
    problem ??= why;
    stop.abort();
  };
  const cancelled = () => end('cancelled');
  earlier = cancelled;
  cancel.addEventListener('abort', cancelled);
  session.addEventListener('abort', cancelled);
  const late = setTimeout(end, longestMs, 'slow');
  let missing: ReturnType<typeof setTimeout> | undefined;
  const { port1: mine, port2: theirs } = new MessageChannel();
  const frame = document.createElement('iframe');
  frame.setAttribute('sandbox', 'allow-scripts');
  frame.hidden = true;
  frame.src = '/building-import/frame.html';

  // A login page or an error page loads too, and must not be given the file: only the reader's page
  // says it is ready.
  function frameReady(): Promise<void> {
    return new Promise((resolve) => {
      let ready = false;
      const waitFor = (ms: number) => {
        clearTimeout(missing);
        missing = setTimeout(end, ms, 'unavailable');
      };
      window.addEventListener('message', ({ source, data }) => {
        if (source !== frame.contentWindow || data?.ready !== true) return;
        ready = true;
        clearTimeout(missing);
        resolve();
      }, { signal: stop.signal });
      frame.addEventListener('load', () => { if (!ready) waitFor(AFTER_LOAD_MS); }, { once: true });
      waitFor(READY_MS);
      document.body.append(frame);
    });
  }
  async function download(url: URL): Promise<ArrayBuffer> {
    const response = await fetch(url, { credentials: 'omit', signal: stop.signal });
    if (!response.ok) throw new Error(`${url.pathname}: ${response.status}`);
    return response.arrayBuffer();
  }
  async function read(): Promise<FileAnswer> {
    const ready = frameReady();
    const [ours, webIfc, wasm] = await Promise.all([
      download(new URL('./reader.js', import.meta.url)),
      download(new URL('./web-ifc/web-ifc-api-iife.js', import.meta.url)),
      download(new URL('./web-ifc/web-ifc.wasm', import.meta.url)),
      ready,
    ]);
    const code = await new Blob([ours, '\n;\n', webIfc]).arrayBuffer();
    stop.signal.throwIfAborted(); // a cancelled read does not read the file
    const bytes = await file.arrayBuffer();
    stop.signal.throwIfAborted();
    const size = bytes.byteLength;
    const answer = new Promise<unknown>((resolve, reject) => {
      mine.onmessage = ({ data }) => resolve(data);
      mine.onmessageerror = () => reject(new Error('the answer cannot be read'));
    });
    // A frame without an origin can only be addressed as '*'. The window is the one that said it was ready.
    frame.contentWindow!.postMessage({ code, wasm, file: bytes }, '*', [theirs, code, wasm, bytes]);
    const data = (await answer) as Partial<FileAnswer> | null;
    const count = (found: unknown) => Number.isSafeInteger(found) && (found as number) >= 0 && (found as number) <= size;
    if (!data || Object.keys(data).length !== 3 || !['IFC2X3', 'IFC4'].includes(data.schema!) || !count(data.storeys) || !count(data.spaces)) {
      throw new Error('the reader failed');
    }
    return { schema: data.schema!, storeys: data.storeys!, spaces: data.spaces! };
  }
  const stopped = new Promise<never>((_, reject) => stop.signal.addEventListener('abort', () => reject(), { once: true }));
  try {
    return await Promise.race([read(), stopped]);
  } catch {
    return problem ?? 'failed';
  } finally {
    if (earlier === cancelled) earlier = undefined;
    clearTimeout(late);
    clearTimeout(missing);
    cancel.removeEventListener('abort', cancelled);
    session.removeEventListener('abort', cancelled);
    stop.abort();
    frame.remove();
    mine.close();
  }
}
