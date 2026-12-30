// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The worker inside the sandboxed frame. It is sent ahead of web-ifc (web-ifc/) in one classic
// script, so it imports nothing; `WebIFC` is there by the time a message arrives.

// web-ifc's WebAssembly defines its own memory, up to 4 GiB, and grows it through this function.
// It is capped here, before the reader is loaded, at 256 MiB.
const MOST_PAGES = 4096;
const grow = WebAssembly.Memory.prototype.grow;
WebAssembly.Memory.prototype.grow = function (pages) {
  if (this.buffer.byteLength / 65536 + pages > MOST_PAGES) throw new RangeError('the reader is at its memory limit');
  return grow.call(this, pages);
};

const SCHEMAS = ['IFC2X3', 'IFC4'];
const MOST_STOREYS = 200;
const MOST_SPACES = 10_000;

self.onmessage = async ({ data }) => {
  self.onmessage = null;
  try {
    const { wasm, file } = data;
    // web-ifc asks for its WebAssembly by address. It gets the bytes it was handed; nothing is fetched.
    self.fetch = async () => new Response(wasm, { headers: { 'Content-Type': 'application/wasm' } });
    const api = new WebIFC.IfcAPI();
    await api.Init((name) => name, true); // one thread
    const model = api.OpenModel(new Uint8Array(file));
    const schema = api.GetModelSchema(model);
    const count = (type) => api.GetLineIDsWithType(model, type).size();
    const storeys = count(WebIFC.IFCBUILDINGSTOREY);
    const spaces = count(WebIFC.IFCSPACE);
    if (!SCHEMAS.includes(schema) || storeys > MOST_STOREYS || spaces > MOST_SPACES) throw new Error('not read');
    self.postMessage({ schema, storeys, spaces });
  } catch {
    self.postMessage(null);
  }
};
