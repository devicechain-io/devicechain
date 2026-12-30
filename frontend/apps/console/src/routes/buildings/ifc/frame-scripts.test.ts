// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The frame page's script, which runs away from the console, run here with
// stand-ins for what a browser gives it. reader.test.ts runs the worker's.
import { describe, expect, it, vi } from 'vitest';
import FRAME from '../../../../public/building-import/frame.html?raw';

function frame() {
  const SCRIPT = /<script>([\s\S]*?)<\/script>/.exec(FRAME)![1];
  let listener: ((message: unknown) => void) | undefined;
  const parent = { postMessage: vi.fn(() => expect(listener, 'listening before it says so').toBeDefined()) };
  const workers: FakeWorker[] = [];
  class FakeWorker {
    onmessage: ((answer: { data: unknown }) => void) | null = null;
    onerror: (() => void) | null = null;
    onmessageerror: (() => void) | null = null;
    postMessage = vi.fn();
    terminate = vi.fn();
    constructor() { workers.push(this); }
  }
  const addresses = { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() };
  new Function('addEventListener', 'removeEventListener', 'parent', 'Worker', 'URL', SCRIPT)(
    (_: string, heard: typeof listener) => { listener = heard; },
    () => { listener = undefined; },
    parent, FakeWorker, addresses,
  );
  const port = { postMessage: vi.fn(), close: vi.fn() };
  const send = (data: unknown) => listener!({ source: parent, data, ports: [port] });
  return { send, port, parent, workers, addresses };
}
const request = () => ({ code: new ArrayBuffer(1), wasm: new ArrayBuffer(1), file: new ArrayBuffer(10) });

describe('the frame page', () => {
  it('says it is ready once it listens', () => {
    expect(frame().parent.postMessage.mock.calls).toEqual([[{ ready: true }, '*']]);
  });

  it('passes one answer of the right shape on, then ends the worker and closes the port', () => {
    const { send, port, workers, addresses } = frame();
    send(request());
    const answer = workers[0].onmessage!;
    answer({ data: { schema: 'IFC4', storeys: 0, spaces: 10 } });
    expect(port.postMessage.mock.calls).toEqual([[{ schema: 'IFC4', storeys: 0, spaces: 10 }]]);
    expect(workers[0].terminate).toHaveBeenCalled();
    expect(port.close).toHaveBeenCalled();
    expect(addresses.revokeObjectURL).toHaveBeenCalledWith('blob:x');
    expect(workers[0].onmessage).toBeNull();
  });

  const fine = { schema: 'IFC4', storeys: 1, spaces: 1 };
  it.each([{ ...fine, storeys: -1 }, { ...fine, spaces: 11 }, { ...fine, spaces: '1' }, { ...fine, schema: '<b>' },
    { ...fine, more: new ArrayBuffer(9) }, null])(
    'passes nothing of %j on', (data) => {
      const { send, port, workers } = frame();
      send(request());
      workers[0].onmessage!({ data });
      expect(port.postMessage.mock.calls).toEqual([[null]]);
    });

  it('answers failed when the worker breaks or its answer cannot be read', () => {
    for (const how of ['onerror', 'onmessageerror'] as const) {
      const { send, port, workers } = frame();
      send(request());
      workers[0][how]!();
      expect(port.postMessage.mock.calls, how).toEqual([[null]]);
      expect(port.close).toHaveBeenCalled();
    }
  });

  it.each([null, 'x', {}, { code: 'x', wasm: new ArrayBuffer(1), file: new ArrayBuffer(1) }])(
    'answers failed to a request it cannot use: %j', (data) => {
      const { send, port, workers } = frame();
      send(data);
      expect(port.postMessage.mock.calls).toEqual([[null]]);
      expect(workers).toHaveLength(0);
    });
});
