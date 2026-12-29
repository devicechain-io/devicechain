// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The worker inside the sandboxed frame. It is sent as it stands, so it imports nothing.
// For now it only proves the way in and out: it counts the semicolons of the file with count.wasm.
self.onmessage = async ({ data: { wasm, file } }) => {
  try {
    const { instance } = await WebAssembly.instantiate(wasm);
    const { memory, count } = instance.exports;
    memory.grow(Math.ceil(file.byteLength / 65536));
    new Uint8Array(memory.buffer).set(new Uint8Array(file));
    self.postMessage({ semicolons: count(file.byteLength) });
  } catch {
    self.postMessage(null);
  }
};
