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
    return answers[0] === null ? null : JSON.parse(answers[0] as string);
  };
  return { context, ask };
}

// Each worker loads the 6 MB of web-ifc anew, which a busy machine needs seconds for.
describe('the vendored reader', { timeout: 30_000 }, () => {
  it('is the pinned files, and the notice the console serves names them and says what was changed', () => {
    expect(Object.keys(PIN.files)).toEqual(['web-ifc-api-iife.js', 'web-ifc.wasm', 'LICENSE.md']);
    for (const [name, sum] of Object.entries(PIN.files)) expect(createHash('sha256').update(vendor(name)).digest('hex'), name).toBe(sum);
    for (const part of [PIN.version, `${PIN.source}/tree/${PIN.commit}`, 'earcut.hpp (ISC)', 'CC0 1.0 Universal', 'PlanePlaneIsect', 'intersect-ray-tri.h', '/hack/web-ifc']) expect(NOTICE).toContain(part);
  });

  // Numbers are compared to a micrometre.
  const rounded = (answer: unknown) => JSON.parse(JSON.stringify(answer, (_, v) => (typeof v === 'number' ? Math.round(v * 1e6) / 1e6 : v)));
  const storey = (n: number, name: string, elevation: number) => ({ id: `1aaaaaaaaaaaaaaaaaaaa${n}`, name, elevation, building: '0ccccccccccccccccccccc' });
  const space = (id: string, number: string, at: number, x: number, y: number, z: number, degrees: number) =>
    ({ id: `2aaaaaaaaaaaaaaaaaaa${id}`, number, name: null, storey: at, place: rounded({ x, y, z, turn: (degrees * Math.PI) / 180 }) });

  it('reads the storeys and rooms of mm-rotated in metres', async () => {
    expect(rounded(await worker().ask(sample('mm-rotated')))).toEqual({
      schema: 'IFC4',
      storeys: [storey(0, 'Ground', 0), storey(1, 'First', 3.2)],
      spaces: [space('00', 'Hall', 0, 10, 5, 0, 30), space('01', 'Ell', 0, 16.92820324, 9, 0, 30),
        space('10', 'Loft', 1, 10.616025404, 5.933012702, 3.2, 30)],
    });
  });

  it('names no building for a storey when two buildings have one ID, or the storey is in two', async () => {
    const text = new TextDecoder().decode(sample('mm-rotated'));
    const buildings = async (...lines: string[]) => (await worker().ask(new TextEncoder().encode(text.replace('ENDSEC;\nEND-ISO', [...lines, 'ENDSEC;\nEND-ISO'].join('\n'))))).storeys.map((storey: { building: string | null }) => storey.building);
    const other = (id: string) => `#901=IFCBUILDING('${id}',$,'Annex',$,$,#20,$,$,.ELEMENT.,$,$,$);`;
    const OURS = '0ccccccccccccccccccccc';
    expect(await buildings(other('0fffffffffffffffffffff'))).toEqual([OURS, OURS]);
    expect(await buildings(other(OURS))).toEqual([null, null]);
    expect(await buildings(other('0fffffffffffffffffffff'), "#902=IFCRELAGGREGATES('0ggggggggggggggggggggg',$,$,$,#901,(#29));")).toEqual([null, OURS]);
  });

  it('reads the storeys and rooms of feet in metres', async () => {
    expect(rounded(await worker().ask(sample('feet')))).toEqual({
      schema: 'IFC2X3',
      storeys: [storey(0, 'Level 1', 0), storey(1, 'Level 2', 3.6576)],
      spaces: [space('00', 'Office', 0, 30.48, 0, 0, 90),
        space('10', 'Store', 1, 28.956, 1.524, 3.6576, 90)],
    });
  });

  it('answers failed to a file that is not IFC', async () => {
    expect(await worker().ask(new TextEncoder().encode('not a building'))).toBeNull();
  });

  /** The feet sample with pieces of its text replaced. */
  const feet = (...changes: [string | RegExp, string][]) => new TextEncoder().encode(changes.reduce((text, [from, to]) => {
    expect(text).toMatch(from);
    return text.replace(from, () => to);
  }, new TextDecoder().decode(sample('feet'))));
  const READ = { schema: 'IFC2X3', storeys: 2, spaces: 2 };
  const counts = (found: { schema: string; storeys: unknown[]; spaces: unknown[] }) =>
    ({ schema: found.schema, storeys: found.storeys.length, spaces: found.spaces.length });
  const UNIT = "#4=IFCCONVERSIONBASEDUNIT(#3,.LENGTHUNIT.,'FOOT',#2);";

  it.each([
    ['no length unit', feet(['IFCUNITASSIGNMENT((#4))', 'IFCUNITASSIGNMENT(())'])],
    ['two length units', feet(['IFCUNITASSIGNMENT((#4))', 'IFCUNITASSIGNMENT((#4,#1))'])],
    ['a prefix that is not one a building is drawn in', feet(['IFCUNITASSIGNMENT((#4))', 'IFCUNITASSIGNMENT((#1))'], ['$,.METRE.', '.KILO.,.METRE.'])],
    ['a unit that is not a length in metres', feet(['$,.METRE.', '$,.GRAM.'])],
    ['a conversion of nothing', feet(['IFCLENGTHMEASURE(0.3048)', 'IFCLENGTHMEASURE(0.)'])],
    ['a unit of its own making', feet([UNIT, "#4=IFCCONTEXTDEPENDENTUNIT(#3,.LENGTHUNIT.,'PACE');"])],
    ['two projects', feet(['#13=', "#99=IFCPROJECT('0zzzzzzzzzzzzzzzzzzzzz',$,$,$,$,$,$,(#11),#5);\n#13="])],
  ])('answers failed to a file with %s', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  const MEASURE = 'IFCLENGTHMEASURE(0.3048)';
  it.each([
    ['its conversion given as an area', feet([MEASURE, 'IFCAREAMEASURE(2.)'])],
    ['a second length unit of its own making', feet([UNIT, `${UNIT}\n#99=IFCCONTEXTDEPENDENTUNIT(#3,.LENGTHUNIT.,'PACE');`], ['IFCUNITASSIGNMENT((#4))', 'IFCUNITASSIGNMENT((#4,#99))'])],
    ['a conversion from a unit of area', feet(['.LENGTHUNIT.,$,.METRE.', '.AREAUNIT.,$,.METRE.'])],
  ])('rescales nothing for a file with %s', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  it('takes a conversion given as a ratio', async () => {
    expect(counts(await worker().ask(feet([MEASURE, 'IFCRATIOMEASURE(0.3048)'])))).toEqual(READ);
  });

  // #64 places the Store within Level 2 (#59).
  const STORE = '#65=IFCLOCALPLACEMENT(#59,#64);';
  it.each([
    ['is placed within itself', feet([STORE, '#65=IFCLOCALPLACEMENT(#65,#64);'])],
    ['is tilted', feet(['#62=IFCDIRECTION((0.000000000,0.000000000,1.000000000))', '#62=IFCDIRECTION((0.,0.1,1.))'])],
    ['is upside down', feet(['#62=IFCDIRECTION((0.000000000,0.000000000,1.000000000))', '#62=IFCDIRECTION((0.,0.,-1.))'])],
    ['has no direction', feet(['#63=IFCDIRECTION((1.000000000,0.000000000,0.000000000))', '#63=IFCDIRECTION((0.,0.,0.))'])],
    ['is infinitely far', feet(['(5.000000,5.000000,0.000000)', '(1.E999,5.,0.)'])],
    ['is placed on a grid', feet([STORE, '#65=IFCGRIDPLACEMENT($,$);'])],
    ['is not placed', feet(["$,$,#65,#80", '$,$,$,#80'])],
    ['lacks a coordinate', feet(['(5.000000,5.000000,0.000000)', '(5.,$,0.)'])],
    ['has two coordinates in space', feet(['(5.000000,5.000000,0.000000)', '(5.,5.)'])],
    ['lacks a ratio of its direction', feet(['#63=IFCDIRECTION((1.000000000,0.000000000,0.000000000))', '#63=IFCDIRECTION((1.,0.))'])],
    ['overflows when it is put in metres', feet([MEASURE, 'IFCLENGTHMEASURE(2.)'], ['(5.000000,5.000000,0.000000)', '(1.E308,5.,0.)'])],
    ['is placed through 64 others', feet(
      [STORE, `${Array.from({ length: 64 }, (_, i) => `#${900 + i}=IFCLOCALPLACEMENT(#${i ? 899 + i : 59},#9);`).join('\n')}\n#65=IFCLOCALPLACEMENT(#963,#64);`])],
  ])('reports a room that %s, and reads the others', async (_, file) => {
    const found = await worker().ask(file);
    expect(found.spaces.map((s: { place: unknown }) => s.place !== null)).toEqual([true, false]);
  });

  it('takes a direction however short it is written', async () => {
    const found = await worker().ask(feet(['#63=IFCDIRECTION((1.000000000,0.000000000,0.000000000))', '#63=IFCDIRECTION((1.E-7,0.,0.))']));
    expect(rounded(found.spaces[1].place)).toEqual(rounded({ x: 28.956, y: 1.524, z: 3.6576, turn: Math.PI / 2 }));
  });

  // The Store's own placement, three around it (#59, #23, #17) and these between.
  it.each([[60, true], [61, false]])('counts %d placements put between one and its storey, although the storey was placed first', async (between, placed) => {
    const chain = Array.from({ length: between }, (_, i) => `#${900 + i}=IFCLOCALPLACEMENT(#${i ? 899 + i : 59},#9);`).join('\n');
    const found = await worker().ask(feet([STORE, `${chain}\n#65=IFCLOCALPLACEMENT(#${899 + between},#64);`]));
    expect(found.spaces[1].place !== null).toBe(placed);
  });

  it.each([
    ['part of a room on a storey', feet(['$,$,$,#60,(#81)', '$,$,$,#53,(#81)']), [0, 0]],
    ['rooms that are parts of each other', feet(['$,$,$,#60,(#81)', '$,$,$,#53,(#81)'], ['$,$,$,#32,(#53)', '$,$,$,#81,(#53)']), [null, null]],
    ['part of a room and of another storey', feet(['$,$,$,#60,(#81)', '$,$,$,#53,(#81)'], ['#83=', "#99=IFCRELAGGREGATES('3aaaaaaaaaaaaaaaaaaaa9',$,$,$,#60,(#81));\n#83="]), [0, null]],
  ])('follows a room to its storey: %s', async (_, file, storeys) => {
    const found = await worker().ask(file);
    expect(found.spaces.map((s: { storey: unknown }) => s.storey)).toEqual(storeys);
  });

  /** A worker that counts which entities web-ifc hands over, and how many ids are copied out of its lists. */
  async function watched(file: Uint8Array) {
    const { context, ask } = worker();
    const lines = new Map<number, number>();
    let copied = 0;
    const api = context.WebIFC.IfcAPI.prototype;
    const { GetLine, GetLineIDsWithType } = api;
    api.GetLine = function (model: number, id: number, ...rest: unknown[]) {
      lines.set(id, (lines.get(id) ?? 0) + 1);
      return GetLine.call(this, model, id, ...rest);
    };
    api.GetLineIDsWithType = function (model: number, type: number) {
      const list = GetLineIDsWithType.call(this, model, type);
      return { size: () => list.size(), get: (i: number) => { copied++; return list.get(i); } };
    };
    return { found: await ask(file), lines, copied };
  }

  it('looks at how many storeys there are before it copies them', async () => {
    const storeys = Array.from({ length: 199 }, (_, i) => `#${900 + i}=IFCBUILDINGSTOREY('1aaaaaaaaaaaaaaaaaaaa0',$,'x',$,$,$,$,$,.ELEMENT.,0.);`);
    const { found, copied } = await watched(feet(['#83=', `${storeys.join('\n')}\n#83=`]));
    expect(found).toBeNull();
    expect(copied).toBe(1); // the project's
  });

  it.each([
    ['no storey', feet(['$,$,$,#60,(#81)', '$,$,$,#24,(#81)']), [0, null]],
    ['two storeys', feet(['$,$,$,#60,(#81)', '$,$,$,#60,(#81,#53)']), [null, 1]],
  ])('reports a room in %s', async (_, file, storeys) => {
    const found = await worker().ask(file);
    expect(found.spaces.map((s: { storey: unknown }) => s.storey)).toEqual(storeys);
  });

  it('cuts a long name, keeps the long name apart from the number, and drops an id that is not one', async () => {
    const found = await worker().ask(feet(
      ["'2aaaaaaaaaaaaaaaaaaa00',$,'Office',$,$,#37,#52,$", `'office',$,'101',$,$,#37,#52,'${'B\\X2\\00FC\\X0\\'.repeat(200)}'`]));
    expect(found.spaces[0]).toMatchObject({ id: null, number: '101', name: 'Bü'.repeat(64) });
  });

  // Every entity the reader hands to JavaScript is handed there whole, outside the memory cap.
  const many = ',0.'.repeat(50_000);
  it.each([
    ['a point', feet(['(5.000000,5.000000,0.000000)', `(5.,5.,0.${many})`])],
    // web-ifc takes an entity's type from the first name whose CRC-32 is not 0, as this one's is.
    ['a point behind a name web-ifc passes over', feet(['#61=IFCCARTESIANPOINT((5.000000,5.000000,0.000000', `#61=ZIJASAKIY IFCCARTESIANPOINT((5.,5.,0.${many}`])],
  ])('does not open a file in which %s is very long', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  it('reads past a very long entity it does not look into', async () => {
    const file = feet(['ENDSEC;\nEND-ISO', `#99=IFCCARTESIANPOINTLIST3D((${'(0.,0.,0.),'.repeat(20_000)}(0.,0.,0.)));\nENDSEC;\nEND-ISO`]);
    expect(counts(await worker().ask(file))).toEqual(READ);
  });

  it.each([
    ['a long list', feet(["(('IFC2X3'))", `(('IFC2X3'${',0'.repeat(40_000)}))`])],
    ['none in the header and a long list later', feet([/FILE_SCHEMA[^;]*;([^]*?DATA;)/, `DATA;\n/*${' '.repeat(70_000)}*/\nFILE_SCHEMA(('IFC2X3'));`])],
    ['split in two in the header, with a long list later', feet([/FILE_SCHEMA[^;]*;([^]*?DATA;)/, `FILE_SC/**/HEMA(('IFC2X3'));\nDATA;\n/*${' '.repeat(70_000)}*/\nFILE_SCHEMA(('IFC2X3'));`])],
    ['a list that is not closed', feet(["(('IFC2X3'));", "(('IFC2X3';"])],
  ])('does not open a file whose FILE_SCHEMA is %s', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  it.each([
    ['is cut off', feet([/#55=[^]*/, ''])],
    ['has its end only in a comment', feet([/ENDSEC;\s*END-ISO-10303-21;\s*$/, '/* ENDSEC; END-ISO-10303-21; */'])],
    ['has its end only in a string', feet([/ENDSEC;\s*END-ISO-10303-21;\s*$/, "#99=IFCLABEL('ENDSEC; END-ISO-10303-21;');"])],
  ])('answers failed to a file that %s', async (_, file) => {
    expect(await worker().ask(file)).toBeNull();
  });

  it('is not misled by quotes and semicolons in strings, names and comments', async () => {
    const file = feet(["'x.ifc'", `'a'';b /*', /* it's; */ 'm\\S\\';n', .T., 1.E-05`]);
    expect(counts(await worker().ask(file))).toEqual(READ);
  });

  // web-ifc's C++ side matches the name as written and takes anything else for IFC2X3, so the name is put in
  // capitals before it sees the file.
  it.each([['IFC2x3', 'feet'], ['Ifc4', 'mm-rotated']] as const)('gives web-ifc a schema named %s in capitals', async (named, name) => {
    const written = new TextDecoder().decode(sample(name)).replace(/FILE_SCHEMA\(\('\w+/, `FILE_SCHEMA(('${named}`);
    const { context } = worker();
    const file = new TextEncoder().encode(written).buffer;
    let answer: unknown;
    context.postMessage = (said: unknown) => { answer = said; };
    await context.onmessage({ data: { wasm: new Uint8Array(vendor('web-ifc.wasm')).buffer, file } });
    expect(new TextDecoder().decode(file)).toContain(`FILE_SCHEMA(('${named.toUpperCase()}'))`);
    expect(JSON.parse(answer as string).schema).toBe(named.toUpperCase());
  });

  it('answers failed to a schema name that is written in escapes', async () => {
    expect(await worker().ask(feet(["'IFC2X3'", "'IFC2X\\X\\33'"]))).toBeNull();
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
  beforeAll(async () => { found = [await rooms('mm-rotated'), await rooms('feet')]; }, 30_000);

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

describe('the geometry engine as built', { timeout: 30_000 }, () => {
  // A 4 x 3 x 2 box, less a 2 x 2 x 3 box that overlaps one of its top corners by 1 x 1 x 1. The
  // edges of the notch are where planes of the two boxes meet, and web-ifc works it out with
  // functions that are DeviceChain's own (hack/web-ifc/): the plane-plane line, the ray-box test and
  // the ray-triangle test. The console meshes no boolean itself, so nothing else here would notice
  // if one of them were wrong.
  const NOTCH = `ISO-10303-21;
HEADER;
FILE_SCHEMA(('IFC4'));
ENDSEC;
DATA;
#1=IFCSIUNIT(*,.LENGTHUNIT.,$,.METRE.);
#2=IFCUNITASSIGNMENT((#1));
#3=IFCCARTESIANPOINT((0.,0.,0.));
#4=IFCAXIS2PLACEMENT3D(#3,$,$);
#5=IFCGEOMETRICREPRESENTATIONCONTEXT($,'Model',3,1.E-05,#4,$);
#6=IFCPROJECT('0aaaaaaaaaaaaaaaaaaaaa',$,$,$,$,$,$,(#5),#2);
#7=IFCLOCALPLACEMENT($,#4);
#8=IFCDIRECTION((0.,0.,1.));
#10=IFCCARTESIANPOINT((5.,4.));
#11=IFCAXIS2PLACEMENT2D(#10,$);
#12=IFCRECTANGLEPROFILEDEF(.AREA.,$,#11,4.,3.);
#13=IFCEXTRUDEDAREASOLID(#12,#4,#8,2.);
#20=IFCCARTESIANPOINT((7.,5.5));
#21=IFCAXIS2PLACEMENT2D(#20,$);
#22=IFCRECTANGLEPROFILEDEF(.AREA.,$,#21,2.,2.);
#23=IFCCARTESIANPOINT((0.,0.,1.));
#24=IFCAXIS2PLACEMENT3D(#23,$,$);
#25=IFCEXTRUDEDAREASOLID(#22,#24,#8,3.);
#30=IFCBOOLEANRESULT(.DIFFERENCE.,#13,#25);
#31=IFCSHAPEREPRESENTATION(#5,'Body','CSG',(#30));
#32=IFCPRODUCTDEFINITIONSHAPE($,$,(#31));
#33=IFCBUILDINGELEMENTPROXY('1aaaaaaaaaaaaaaaaaaaaa',$,'Notch',$,$,#7,#32,$,$);
ENDSEC;
END-ISO-10303-21;
`;

  it('cuts a corner out of a box', async () => {
    const { context } = worker();
    context.fetch = async () => new Response(vendor('web-ifc.wasm'), { headers: { 'Content-Type': 'application/wasm' } });
    const api = new context.WebIFC.IfcAPI();
    await api.Init((file: string) => file, true);
    const model = api.OpenModel(new TextEncoder().encode(NOTCH));
    const mesh = api.GetFlatMesh(model, 33);
    let [volume, area] = [0, 0];
    for (let g = 0; g < mesh.geometries.size(); g++) {
      const shape = api.GetGeometry(model, mesh.geometries.get(g).geometryExpressID);
      const v = api.GetVertexArray(shape.GetVertexData(), shape.GetVertexDataSize());
      const index = api.GetIndexArray(shape.GetIndexData(), shape.GetIndexDataSize());
      for (let i = 0; i < index.length; i += 3) {
        // six numbers a vertex: where it is, and its normal.
        const [a, b, c] = [0, 1, 2].map((corner) => [0, 1, 2].map((axis) => v[index[i + corner] * 6 + axis]));
        const cross = (p: number[], q: number[]) => [p[1] * q[2] - p[2] * q[1], p[2] * q[0] - p[0] * q[2], p[0] * q[1] - p[1] * q[0]];
        const dot = (p: number[], q: number[]) => p[0] * q[0] + p[1] * q[1] + p[2] * q[2];
        volume += dot(a, cross(b, c)) / 6;
        area += Math.hypot(...cross(b.map((n, k) => n - a[k]), c.map((n, k) => n - a[k]))) / 2;
      }
    }
    expect(Math.abs(volume)).toBeCloseTo(23, 3);
    expect(area).toBeCloseTo(52, 3);
  });
});

describe('a runaway parse', () => {
  // About 25 MB, the most a file may be, opened again and again without being closed.
  const points: string[] = [];
  for (let i = 1, size = 0; size < 24_900_000; i++) {
    points.push(`#${i}=IFCCARTESIANPOINT((${i}.5,${i}.25,0.));`);
    size += points[i - 1].length + 1;
  }
  const project = "#1000001=IFCSIUNIT(*,.LENGTHUNIT.,$,.METRE.);\n#1000002=IFCUNITASSIGNMENT((#1000001));\n#1000003=IFCPROJECT('0aaaaaaaaaaaaaaaaaaaaa',$,$,$,$,$,$,$,#1000002);";
  const text = `ISO-10303-21;\nHEADER;\nFILE_SCHEMA(('IFC4'));\nENDSEC;\nDATA;\n${points.join('\n')}\n${project}\nENDSEC;\nEND-ISO-10303-21;\n`;

  it('stops at 256 MiB', async () => {
    const { context, ask } = worker();
    const file = new TextEncoder().encode(text);
    expect(await ask(file)).toEqual({ schema: 'IFC4', storeys: [], spaces: [] });
    const api = new context.WebIFC.IfcAPI();
    context.fetch = async () => new Response(vendor('web-ifc.wasm'), { headers: { 'Content-Type': 'application/wasm' } });
    await api.Init((name: string) => name, true);
    let opened = 0;
    expect(() => { for (; opened < 12; opened++) api.OpenModel(file); }).toThrow();
    expect(opened).toBeGreaterThan(0);
    expect(context.memory.buffer.byteLength).toBeLessThanOrEqual(256 * 1024 * 1024);
  }, 60_000);
});
