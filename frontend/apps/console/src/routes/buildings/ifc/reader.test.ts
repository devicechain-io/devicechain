// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// The vendored web-ifc, in a context of its own.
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
const SCRIPT = `${vendor('web-ifc-api-iife.js')}\n;globalThis.WebIFC = WebIFC;`;

/** A fresh context with web-ifc in it. */
function worker() {
  const context = vm.createContext({
    console: { log() {}, info() {}, warn() {}, error() {}, debug() {} },
    TextDecoder, TextEncoder, performance, setTimeout, crypto, URL, Response,
  });
  vm.runInContext('globalThis.self = globalThis.window = globalThis;', context);
  vm.runInContext(SCRIPT, context);
  return { context };
}

// Each worker loads the 6 MB of web-ifc anew, which a busy machine needs seconds for.
describe('the vendored reader', { timeout: 30_000 }, () => {
  it('is the pinned files, and the notice the console serves names them and says what was changed', () => {
    expect(Object.keys(PIN.files)).toEqual(['web-ifc-api-iife.js', 'web-ifc.wasm', 'LICENSE.md']);
    for (const [name, sum] of Object.entries(PIN.files)) expect(createHash('sha256').update(vendor(name)).digest('hex'), name).toBe(sum);
    for (const part of [PIN.version, `${PIN.source}/tree/${PIN.commit}`, 'earcut.hpp (ISC)', 'CC0 1.0 Universal', 'PlanePlaneIsect', 'intersect-ray-tri.h', '/hack/web-ifc']) expect(NOTICE).toContain(part);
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
