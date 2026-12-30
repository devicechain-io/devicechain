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
// web-ifc hands the FILE_SCHEMA line it takes, the first in the file, to JavaScript whole, outside the
// cap above. That line has to end within this many bytes.
const HEADER_BYTES = 65_536;

/**
 * Whether the file is all there, with its schema named near the start. Strings, binary values, names
 * between dots and comments are stepped over as web-ifc's tokenizer steps over them.
 */
function complete(bytes) {
  let text = ''; // the start of this statement, without spaces, comments and quoted values
  let last = '';
  let before = '';
  let keyword = ''; // the statement's first name, by which web-ifc files it
  let open = 0;
  let named = false;
  const is = (i, set) => i < bytes.length && set.test(String.fromCharCode(bytes[i]));
  for (let i = 0; i < bytes.length; i++) {
    let c = String.fromCharCode(bytes[i]);
    if (c === ' ' || c === '\n' || c === '\r' || c === '\t') continue;
    if (c === "'") {
      // A quote is doubled inside a string, or follows \S\ as the character it encodes.
      for (let from = i + 1; ; ) {
        const at = bytes.indexOf(39, from);
        if (at < 0) return false;
        const encoded = at - 3 > i && bytes[at - 3] === 92 && (bytes[at - 2] | 32) === 115 && bytes[at - 1] === 92;
        if (!encoded && bytes[at + 1] !== 39) {
          i = at;
          break;
        }
        from = at + (encoded ? 1 : 2);
      }
    } else if (c === '"' || c === '.') {
      i = bytes.indexOf(bytes[i], i + 1);
      if (i < 0) return false;
    } else if (c === '*' && bytes[i - 1] === 47) {
      do i = bytes.indexOf(47, i + 1); // "/*/" is a whole comment to web-ifc
      while (i >= 0 && bytes[i - 1] !== 42);
      if (i < 0) return false;
    } else if (c === ';') {
      if (open !== 0) return false;
      if (i < HEADER_BYTES && keyword === 'FILE_SCHEMA') named = true;
      keyword = '';
      before = last;
      last = text;
      text = '';
    } else if (c !== '/') {
      // A number or a name is taken whole, so a dot in it opens nothing.
      const rest = /[0-9]/.test(c) ? /[0-9.eE+-]/ : /[A-Za-z_#]/.test(c) ? /[A-Za-z0-9_]/ : null;
      if (c === '(') open++;
      if (c === ')' && --open < 0) return false;
      while (rest && is(i + 1, rest)) {
        i++;
        if (c.length < 20) c += String.fromCharCode(bytes[i]);
      }
      if (!keyword && /^[A-Za-z]/.test(c)) keyword = c;
      if (text.length < 20) text += c;
    }
  }
  return named && text === '' && before === 'ENDSEC' && last === 'END-ISO-10303-21';
}

self.onmessage = async ({ data }) => {
  self.onmessage = null;
  try {
    const { wasm, file } = data;
    const bytes = new Uint8Array(file);
    if (!complete(bytes)) throw new Error('not read');
    // web-ifc asks for its WebAssembly by address. It gets the bytes it was handed; nothing is fetched.
    self.fetch = async () => new Response(wasm, { headers: { 'Content-Type': 'application/wasm' } });
    const api = new WebIFC.IfcAPI();
    await api.Init((name) => name, true); // one thread
    const model = api.OpenModel(bytes);
    const schema = api.GetModelSchema(model).toUpperCase(); // as written, and web-ifc takes any case
    const count = (type) => api.GetLineIDsWithType(model, type).size();
    const storeys = count(WebIFC.IFCBUILDINGSTOREY);
    const spaces = count(WebIFC.IFCSPACE);
    if (!SCHEMAS.includes(schema) || storeys > MOST_STOREYS || spaces > MOST_SPACES) throw new Error('not read');
    self.postMessage({ schema, storeys, spaces });
  } catch {
    self.postMessage(null);
  }
};
