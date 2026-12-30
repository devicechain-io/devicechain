// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// The worker's script with the vendored web-ifc, as the frame runs them, in a context of its own.
// The IFC files in e2e/import-frame/samples were written for these tests.
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { beforeAll, describe, expect, it } from 'vitest';
import NOTICE from '../../../../public/building-import/web-ifc-notice.txt?raw';
import PIN from './web-ifc/web-ifc.json';

const app = path.resolve(import.meta.dirname, '../../../..');
const bytes = (file: string) => readFileSync(path.join(app, file));
const vendor = (name: string) => bytes(`src/routes/buildings/ifc/web-ifc/${name}`);
const sample = (name: string) => new Uint8Array(bytes(`e2e/import-frame/samples/${name}.ifc`));
const SCRIPT = `${bytes('src/routes/buildings/ifc/reader.js')}\n;\n${vendor('web-ifc-api-iife.js')}\n;globalThis.WebIFC = WebIFC;`;

/** A fresh worker. `ask` sends it the one message it takes; `memory` is the reader's, once it has grown. */
function worker() {
  const answers: unknown[] = [];
  const context = vm.createContext({
    console: { log() {}, info() {}, warn() {}, error() {}, debug() {} },
    TextDecoder, TextEncoder, performance, setTimeout, crypto, URL, Response,
    fetch: () => { throw new Error('the reader tried to fetch'); },
    postMessage: (answer: unknown) => answers.push(answer),
  });
  vm.runInContext(`
    globalThis.self = globalThis.window = globalThis;
    const real = WebAssembly.Memory.prototype.grow;
    WebAssembly.Memory.prototype.grow = function (pages) { const was = real.call(this, pages); globalThis.memory = this; return was; };
  `, context);
  vm.runInContext(SCRIPT, context);
  const ask = async (file: Uint8Array) => {
    await context.onmessage({ data: { wasm: new Uint8Array(vendor('web-ifc.wasm')).buffer, file: file.slice().buffer } });
    return JSON.parse(JSON.stringify(answers[0]));
  };
  return { context, ask };
}

describe('the vendored reader', () => {
  it('is the pinned files, unchanged, and the notice the console serves names them', () => {
    expect(Object.keys(PIN.files)).toEqual(['web-ifc-api-iife.js', 'web-ifc.wasm', 'LICENSE.md']);
    for (const [name, sum] of Object.entries(PIN.files)) expect(createHash('sha256').update(vendor(name)).digest('hex'), name).toBe(sum);
    for (const part of [PIN.version, `${PIN.source}/tree/${PIN.commit}`, 'earcut.hpp (ISC)', 'CC0 1.0 Universal']) expect(NOTICE).toContain(part);
  });

  it.each([['mm-rotated', 'IFC4', 2, 3], ['feet', 'IFC2X3', 2, 2]] as const)('reads %s', async (name, schema, storeys, spaces) => {
    expect(await worker().ask(sample(name))).toEqual({ schema, storeys, spaces });
  });

  it('answers failed to a file that is not IFC', async () => {
    expect(await worker().ask(new TextEncoder().encode('not a building'))).toBeNull();
  });

  /** The feet sample with one piece of its text replaced. */
  const feet = (from: string | RegExp, to: string) => {
    const text = new TextDecoder().decode(sample('feet'));
    expect(text).toMatch(from);
    return new TextEncoder().encode(text.replace(from, () => to));
  };
  const READ = { schema: 'IFC2X3', storeys: 2, spaces: 2 };

  it.each([
    ['a long list', feet("(('IFC2X3'))", `(('IFC2X3'${',0'.repeat(40_000)}))`)],
    ['none in the header and a long list later', feet(/FILE_SCHEMA[^;]*;([^]*?DATA;)/, `DATA;\n/*${' '.repeat(70_000)}*/\nFILE_SCHEMA(('IFC2X3'));`)],
    ['split in two in the header, with a long list later', feet(/FILE_SCHEMA[^;]*;([^]*?DATA;)/, `FILE_SC/**/HEMA(('IFC2X3'));\nDATA;\n/*${' '.repeat(70_000)}*/\nFILE_SCHEMA(('IFC2X3'));`)],
    ['a list that is not closed', feet("(('IFC2X3'));", "(('IFC2X3';")],
  ])('does not open a file whose FILE_SCHEMA is %s', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  it.each([
    ['is cut off', feet(/#55=[^]*/, '')],
    ['has its end only in a comment', feet(/ENDSEC;\s*END-ISO-10303-21;\s*$/, '/* ENDSEC; END-ISO-10303-21; */')],
    ['has its end only in a string', feet(/ENDSEC;\s*END-ISO-10303-21;\s*$/, "#99=IFCLABEL('ENDSEC; END-ISO-10303-21;');")],
  ])('answers failed to a file that %s', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  it('is not misled by quotes and semicolons in strings, names and comments', async () => {
    const file = feet("'Invented'", `'a'';b /*', /* it's; */ 'm\\S\\';n', .T., 1.E-05`);
    expect(await worker().ask(file)).toEqual(READ);
  });

  it('reads a schema named in mixed case', async () => {
    expect(await worker().ask(feet('IFC2X3', 'IFC2x3'))).toEqual(READ);
  });
});

describe('what the pinned version reads', () => {
  let found: Awaited<ReturnType<typeof rooms>>[];

  /** Every room's storey elevation aside, its bounds in metres as east, up, north. */
  async function rooms(name: string) {
    const { context } = worker();
    context.fetch = async () => new Response(vendor('web-ifc.wasm'), { headers: { 'Content-Type': 'application/wasm' } });
    const { IfcAPI, IFCBUILDINGSTOREY, IFCSPACE } = context.WebIFC;
    const api = new IfcAPI();
    await api.Init((file: string) => file, true);
    const model = api.OpenModel(sample(name));
    const ids = (type: number) => { const list = api.GetLineIDsWithType(model, type); return Array.from({ length: list.size() }, (_, i) => list.get(i)); };
    return {
      elevations: ids(IFCBUILDINGSTOREY).map((id) => api.GetLine(model, id).Elevation.value),
      rooms: Object.fromEntries(ids(IFCSPACE).map((id) => {
        const low = [Infinity, Infinity, Infinity], high = [-Infinity, -Infinity, -Infinity];
        const mesh = api.GetFlatMesh(model, id);
        for (let g = 0; g < mesh.geometries.size(); g++) {
          const { geometryExpressID, flatTransformation: m } = mesh.geometries.get(g);
          const shape = api.GetGeometry(model, geometryExpressID);
          const v = api.GetVertexArray(shape.GetVertexData(), shape.GetVertexDataSize());
          for (let i = 0; i < v.length; i += 6) {
            for (let axis = 0; axis < 3; axis++) {
              const at = m[axis] * v[i] + m[4 + axis] * v[i + 1] + m[8 + axis] * v[i + 2] + m[12 + axis];
              low[axis] = Math.min(low[axis], at);
              high[axis] = Math.max(high[axis], at);
            }
          }
        }
        // web-ifc's z points south.
        return [api.GetLine(model, id).Name.value, [low[0], high[0], low[1], high[1], -high[2], -low[2]].map((n) => Math.round(n * 1000) / 1000 + 0)];
      })),
    };
  }
  beforeAll(async () => { found = [await rooms('mm-rotated'), await rooms('feet')]; });

  it('millimetres under a site rotated 30 degrees', () => {
    expect(found[0]).toEqual({
      elevations: [0, 3200],
      rooms: { Hall: [8, 15.196, 0, 3, 5, 11.464], Ell: [14.928, 21.258, 0, 2.5, 9, 13.464], Loft: [9.616, 13.214, 3.2, 5.6, 5.933, 9.165] },
    });
  });

  it('feet under a site rotated 90 degrees', () => {
    expect(found[1]).toEqual({
      elevations: [0, 12],
      rooms: { Office: [27.432, 30.48, 0, 2.743, 0, 6.096], Store: [26.518, 28.956, 3.658, 6.096, 1.524, 3.962] },
    });
  });
});

describe('a runaway parse', () => {
  // About 25 MB, the most a file may be, opened again and again without being closed.
  const points: string[] = [];
  for (let i = 1, size = 0; size < 24_900_000; i++) {
    points.push(`#${i}=IFCCARTESIANPOINT((${i}.5,${i}.25,0.));`);
    size += points[i - 1].length + 1;
  }
  const text = `ISO-10303-21;\nHEADER;\nFILE_SCHEMA(('IFC4'));\nENDSEC;\nDATA;\n${points.join('\n')}\nENDSEC;\nEND-ISO-10303-21;\n`;

  it('stops at 256 MiB', async () => {
    const { context, ask } = worker();
    const file = new TextEncoder().encode(text);
    expect(await ask(file)).toEqual({ schema: 'IFC4', storeys: 0, spaces: 0 });
    const api = new context.WebIFC.IfcAPI();
    context.fetch = async () => new Response(vendor('web-ifc.wasm'), { headers: { 'Content-Type': 'application/wasm' } });
    await api.Init((name: string) => name, true);
    let opened = 0;
    expect(() => { for (; opened < 12; opened++) api.OpenModel(file); }).toThrow();
    expect(opened).toBeGreaterThan(0);
    expect(context.memory.buffer.byteLength).toBeLessThanOrEqual(256 * 1024 * 1024);
  }, 60_000);
});
