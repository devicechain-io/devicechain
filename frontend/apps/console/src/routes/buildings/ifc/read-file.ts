// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Hands a building file to a reader that cannot reach the console. The reader runs in a worker
// inside a sandboxed frame without an origin, a session or a network, so this side downloads its
// code for it. Nothing is downloaded before readFile is called.
//
// The reader is web-ifc, vendored in web-ifc/ (version and checksums in web-ifc.json). Three of its
// functions are our own: hack/web-ifc/ holds them and builds the files.
import { tenantSessionSignal } from '@/auth/tenantSession';
import type { Point } from '../transform';

const LARGEST_BYTES = 25_000_000;
const LONGEST_MS = 30_000;
/** For the frame's page to load and say it is ready, however long the reading itself may take. */
const READY_MS = 10_000;
/** What the page said while loading may still be on its way when the frame reports its load. */
const AFTER_LOAD_MS = 1_000;

/** Metres in the file's own frame (x, y and up), and the turn about up in radians. */
export type Place = { x: number; y: number; z: number; turn: number };
/** `building` is the ID of the building it is in, null when the file does not say one unambiguously. */
export type Storey = { id: string | null; name: string | null; elevation: number | null; building: string | null };
/** Why the reader gives a room no outline. */
const PROBLEMS = ['place', 'missing', 'parts', 'shape', 'holes', 'curves', 'tilted', 'corners'] as const;
export type Unread = (typeof PROBLEMS)[number];
/** `storey` indexes `storeys`. It and `place` are null when the file does not say them unambiguously. */
export type Space = {
  id: string | null; number: string | null; name: string | null; storey: number | null; place: Place | null;
  /** The corners of the room in the same metres, unrounded, and its height; or why they are not there. */
  outline: Point[] | null; height: number | null; problem: Unread | null;
};
export type FileAnswer = { schema: 'IFC2X3' | 'IFC4'; storeys: Storey[]; spaces: Space[] };
export type FileProblem = 'large' | 'cancelled' | 'slow' | 'unavailable' | 'failed';

/** Cancels the read now going on: there is one at a time. */
let earlier: (() => void) | undefined;

/** The reader's answer, if it is exactly of the shape and within the bounds it may have. */
function checked(said: unknown): FileAnswer {
  const has = (value: unknown, ...keys: string[]) =>
    typeof value === 'object' && value !== null && Object.keys(value).sort().join() === keys.sort().join();
  function list<T>(value: unknown, most: number, right: (item: T) => boolean) {
    return Array.isArray(value) && value.length <= most && (value as T[]).every(right);
  }
  const nullOr = (value: unknown, right: (value: unknown) => boolean) => value === null || right(value);
  // 22 digits of 6 bits for 128 bits: the first is 3 at most.
  const id = (value: unknown) => typeof value === 'string' && /^[0-3][0-9A-Za-z_$]{21}$/.test(value);
  const name = (value: unknown) => typeof value === 'string' && value.length <= 256 && [...value].length <= 128;
  const number = (value: unknown) => Number.isFinite(value);
  const corner = (value: unknown) => Array.isArray(value) && value.length === 2 && value.every(number);
  const data = JSON.parse(said as string) as FileAnswer;
  const right =
    has(data, 'schema', 'storeys', 'spaces') &&
    ['IFC2X3', 'IFC4'].includes(data.schema) &&
    list(data.storeys, 200, (storey: Storey) =>
      has(storey, 'id', 'name', 'elevation', 'building') && nullOr(storey.id, id) && nullOr(storey.name, name) && nullOr(storey.elevation, number) &&
      nullOr(storey.building, id)) &&
    list(data.spaces, 10_000, (space: Space) =>
      has(space, 'id', 'number', 'name', 'storey', 'place', 'outline', 'height', 'problem') &&
      (space.problem === null
        ? list(space.outline, 64, corner) && space.outline!.length >= 3 && Number.isFinite(space.height) && space.height! > 0
        : PROBLEMS.includes(space.problem) && space.outline === null && space.height === null) && nullOr(space.id, id) && nullOr(space.number, name) && nullOr(space.name, name) &&
      nullOr(space.storey, (at) => Number.isInteger(at) && data.storeys[at as number] !== undefined) &&
      nullOr(space.place, (place) => has(place, 'x', 'y', 'z', 'turn') && Object.values(place as Place).every(number))) &&
    data.spaces.reduce((all, space) => all + (space.outline?.length ?? 0), 0) <= 64_000;
  if (!right) throw new Error('the reader failed');
  return data;
}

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
    const answer = new Promise<unknown>((resolve, reject) => {
      mine.onmessage = ({ data }) => resolve(data);
      mine.onmessageerror = () => reject(new Error('the answer cannot be read'));
    });
    // A frame without an origin can only be addressed as '*'. The window is the one that said it was ready.
    frame.contentWindow!.postMessage({ code, wasm, file: bytes }, '*', [theirs, code, wasm, bytes]);
    return checked(await answer);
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
