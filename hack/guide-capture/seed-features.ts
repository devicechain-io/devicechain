// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// seed-features: what the pictures of the features that are off by default need (buildings, a
// rule package, an outcome intent, a fence with a height range). It needs a sim tenant of its
// own, so that none of it changes the other pictures, and, in the test instance only, the
// automation area (`dcctl enable-area local guide automation`) and an upgrade whose values turn
// on fleetSnapshotScalePreview, zones3dPreview, areas3dPreview, buildingsPreview (with v2Writes,
// v3Writes and roomFences), intentExecutionPreview, outcomeIntentsPreview,
// automationPackagesPreview and liveAveragesPreview. Capture the other recipes before that.
//
//   dcctl sim create hq --manifest buildingpulse --tenant-name "Northwind Offices" \
//     --control-addr http://localhost:8094 ...
//   GUIDE_SIMS="... hq:8094" bash bringup.sh up
//   node seed-features.ts            # once
//   node seed-features.ts --feed     # keep running while the capture runs
//   GUIDE_KEEP_OUT=1 npx playwright test -g "buildings-|solution-import|profile-formula|outcome-intent|geofences-heat"
//
// IDEMPOTENT. The floor pictures are drawn here, so the repository holds no binary.

import { createHash } from 'node:crypto';
import { mkdirSync, writeFileSync } from 'node:fs';
import { connect } from 'node:tls';
import sharp from 'sharp';
import { readSimHandshake, signIn } from './session.ts';

const BASE = process.env.GUIDE_BASE_URL ?? 'http://localhost';
const SIM = process.env.GUIDE_FEATURES_SIM ?? 'hq';
const INSTANCE = process.env.GUIDE_INSTANCE ?? 'guide';
const INGEST = process.env.GUIDE_INGEST_URL ?? 'http://localhost:8081';

const DM = 'device-management';
const EP = 'event-processing';
const AU = 'automation';

const sim = readSimHandshake(SIM);
let token = '';

async function gql<T = any>(area: string, query: string, variables: Record<string, unknown> = {}): Promise<T> {
  const res = await fetch(`${BASE}/api/${area}/graphql`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', authorization: `Bearer ${token}` },
    body: JSON.stringify({ query, variables }),
  });
  const body = (await res.json()) as { data?: T; errors?: { message: string }[] };
  if (!res.ok || body.errors?.length) {
    throw new Error(`${area}: ${body.errors?.map((e) => e.message).join('; ') ?? `HTTP ${res.status}`}`);
  }
  return body.data as T;
}

const first = async (kind: string, tok: string, fields = 'token') =>
  (await gql(DM, `query($t:[String!]!){${kind}(tokens:$t){${fields}}}`, { t: [tok] }))[kind][0] as any;

async function create(kind: string, input: string, request: object) {
  await gql(DM, `mutation($r:${input}!){${kind}(request:$r){token}}`, { r: request });
}

// ---- Devices this seed owns, each with its own access token -------------------------------------

// An access token is at least 22 bytes.
const credentialOf = (device: string) => `${device}-guide-capture-access-key`;

async function ownDevice(device: string, name: string, type: string) {
  if (!(await first('devicesByToken', device))) await create('createDevice', 'DeviceCreateRequest', { token: device, name, deviceTypeToken: type });
  if ((await gql(DM, `query($d:String!){deviceCredentials(criteria:{pageNumber:1,pageSize:1,device:$d}){results{token}}}`, { d: device })).deviceCredentials.results.length) return;
  await gql(DM, `mutation($r:DeviceCredentialCreateRequest){createDeviceCredential(request:$r){token}}`, {
    r: { token: `cred-${device}`, deviceToken: device, credentialType: 'ACCESS_TOKEN', credentialId: credentialOf(device), enabled: true },
  });
}

async function send(device: string, eventType: 'Measurement' | 'Location', entries: object[]) {
  const res = await fetch(`${INGEST}/${INSTANCE}/${sim.tenant}/events`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ device, eventType, credentialType: 'ACCESS_TOKEN', credentialId: credentialOf(device), payload: { entries } }),
  });
  if (!res.ok) throw new Error(`ingest ${device}: HTTP ${res.status}`);
}

// ---- The fork-lifts of the loading yard ---------------------------------------------------------

const SITE = { latitude: 41.9012, longitude: -87.6553, elevationMeters: 180 };
const FORKLIFTS: [string, string][] = [['forklift-1', 'Forklift 1'], ['forklift-2', 'Forklift 2'], ['forklift-3', 'Forklift 3']];
/** Where each one waits, in metres of the frame: they spend most of their time there. */
const STOPS: [number, number][][] = [
  [[4, -12], [12, -15], [20, -11]],
  [[12, -15], [8, -9], [20, -11]],
  [[20, -17], [4, -12], [12, -15]],
];

function place(x: number, y: number, z: number) {
  const latitude = SITE.latitude + y / 111_132;
  const longitude = SITE.longitude + x / (111_320 * Math.cos((SITE.latitude * Math.PI) / 180));
  return {
    latitude: latitude.toFixed(8), longitude: longitude.toFixed(8), elevation: (SITE.elevationMeters + z).toFixed(2),
    accuracy: '0.5', verticalAccuracy: '0.5',
  };
}

/** Where fork-lift `n` is `seconds` into its round: two thirds waiting at a stop, then driving on. */
function at(n: number, seconds: number): [number, number] {
  const stops = STOPS[n];
  const leg = 180 + n * 30;
  const i = Math.floor(seconds / leg) % stops.length;
  const t = (seconds % leg) / leg;
  const [ax, ay] = stops[i];
  const [bx, by] = stops[(i + 1) % stops.length];
  const f = t < 0.65 ? 0 : (t - 0.65) / 0.35;
  const sway = Math.sin(seconds / 7 + n) * 0.6;
  return [ax + (bx - ax) * f + sway, ay + (by - ay) * f + Math.cos(seconds / 11 + n) * 0.5];
}

// ---- The air handler the outcome intent is about ------------------------------------------------

const AHU = 'ahu-201';
const supplyTemperature = (seconds: number) => (22.4 + Math.sin(seconds / 420) * 0.9).toFixed(1);

async function feed() {
  console.log('seed-features: feeding until stopped');
  for (;;) {
    const now = Math.floor(Date.now() / 1000);
    try {
      for (const ahu of [AHU, 'ahu-202']) {
        await send(ahu, 'Measurement', [{ measurements: { supply_temperature: supplyTemperature(now), cooling_setpoint: '15' } }]);
      }
      for (const [n, [device]] of FORKLIFTS.entries()) {
        const [x, y] = at(n, now);
        await send(device, 'Location', [place(x, y, 1.5)]);
      }
    } catch (err) {
      console.error(err instanceof Error ? err.message : String(err));
    }
    await new Promise((r) => setTimeout(r, 10_000));
  }
}

// ---- Buildings ----------------------------------------------------------------------------------

const BUILDING = 'northwind-hq';
const W = 24; // metres
const D = 16;
const MPP = 0.02; // metres per picture pixel

type Room = { key: string; name: string; x: number; y: number; w: number; d: number; furniture?: 'desks' | 'tables' | 'racks' | 'pallets' | 'none' };
const GROUND: Room[] = [
  { key: 'lobby', name: 'Lobby', x: 0, y: 0, w: 8, d: 7, furniture: 'none' },
  { key: 'cafeteria', name: 'Cafeteria', x: 8, y: 0, w: 9, d: 7, furniture: 'tables' },
  { key: 'dock', name: 'Loading dock', x: 17, y: 0, w: 7, d: 7, furniture: 'pallets' },
  { key: 'corridor', name: 'Corridor', x: 0, y: 7, w: 24, d: 2, furniture: 'none' },
  { key: 'server', name: 'Server room', x: 0, y: 9, w: 5, d: 7, furniture: 'racks' },
  { key: 'plant', name: 'Plant room', x: 5, y: 9, w: 12, d: 7, furniture: 'none' },
  { key: 'fitness', name: 'Fitness centre', x: 17, y: 9, w: 7, d: 7, furniture: 'none' },
];
const UPPER: Room[] = [
  { key: 'office-west', name: 'Open office west', x: 0, y: 0, w: 12, d: 7, furniture: 'desks' },
  { key: 'office-east', name: 'Open office east', x: 12, y: 0, w: 12, d: 7, furniture: 'desks' },
  { key: 'corridor-1', name: 'Corridor', x: 0, y: 7, w: 24, d: 2, furniture: 'none' },
  { key: 'conference', name: 'Conference 2A', x: 0, y: 9, w: 8, d: 7, furniture: 'tables' },
  { key: 'air', name: 'Air handling', x: 8, y: 9, w: 10, d: 7, furniture: 'none' },
  { key: 'stair', name: 'Stairwell B', x: 18, y: 9, w: 6, d: 7, furniture: 'none' },
];

/** The devices of the sim, each with the room and the spot (metres) where it stands. */
const PLACED: [string, string, string, number, number][] = [
  ['bp-therm-001', 'Lobby thermostat', 'lobby', 3, 4.5],
  ['bp-therm-008', 'Cafeteria', 'cafeteria', 12.5, 4],
  ['bp-therm-009', 'Loading dock', 'dock', 20.5, 4],
  ['bp-therm-005', 'Server room', 'server', 2.5, 13],
  ['bp-therm-012', 'Plant room', 'plant', 7, 10.5],
  ['bp-therm-010', 'Fitness centre', 'fitness', 20.5, 12.5],
  ['bp-therm-007', 'Open office west', 'office-west', 6, 3.5],
  ['bp-therm-006', 'Open office east', 'office-east', 18, 3.5],
  ['bp-therm-004', 'Conference room 2A', 'conference', 4, 12.5],
  ['bp-therm-002', 'Air handler 1 return air', 'air', 10.5, 13],
  ['bp-therm-003', 'Air handler 2 return air', 'air', 15, 13],
  ['bp-therm-011', 'Stairwell B', 'stair', 21, 12.5],
];

function picture(rooms: Room[]): Promise<Buffer> {
  const px = (m: number) => m / MPP;
  const height = px(D);
  const top = (r: Room) => height - px(r.y + r.d);
  const furniture = (r: Room): string => {
    const out: string[] = [];
    const box = (x: number, y: number, w: number, h: number, fill = '#e4e7eb') =>
      out.push(`<rect x="${px(x)}" y="${height - px(y + h)}" width="${px(w)}" height="${px(h)}" rx="6" fill="${fill}" stroke="#9aa3ad" stroke-width="2"/>`);
    if (r.furniture === 'desks') for (let x = r.x + 1; x + 1.6 < r.x + r.w; x += 2.6) for (const y of [r.y + 1, r.y + 4.6]) box(x, y, 1.6, 0.8);
    if (r.furniture === 'tables') for (let x = r.x + 1.2; x + 1.2 < r.x + r.w; x += 2.6) for (const y of [r.y + 1.3, r.y + 4.6]) box(x, y, 1.2, 1.2);
    if (r.furniture === 'racks') for (let y = r.y + 1; y + 0.8 < r.y + r.d; y += 1.8) box(r.x + 0.8, y, 2.2, 0.8, '#cfd6de');
    if (r.furniture === 'pallets') for (let x = r.x + 0.8; x + 1.2 < r.x + r.w; x += 2) box(x, r.y + 0.7, 1.2, 1, '#e9dfcd');
    return out.join('');
  };
  const walls = rooms
    .map((r) => `<rect x="${px(r.x)}" y="${top(r)}" width="${px(r.w)}" height="${px(r.d)}" fill="#fbfbfa" stroke="#4b5563" stroke-width="8"/>${furniture(r)}`)
    .join('');
  // A door in every room, on the side of the corridor.
  const doors = rooms
    .filter((r) => r.d > 2)
    .map((r) => `<rect x="${px(r.x + r.w / 2 - 0.6)}" y="${height - px(r.y < 7 ? 7 : 9) - 6}" width="${px(1.2)}" height="12" fill="#fbfbfa"/>`)
    .join('');
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${px(W)}" height="${height}"><rect width="100%" height="100%" fill="#fbfbfa"/>${walls}${doors}</svg>`;
  return sharp(Buffer.from(svg)).png().toBuffer().then(bare);
}

/** The upload takes a PNG with its drawing chunks only; the encoder adds others (pixel density). */
function bare(png: Buffer): Buffer {
  const kept = [png.subarray(0, 8)];
  for (let at = 8; at < png.length; ) {
    const end = at + 12 + png.readUInt32BE(at);
    if (['IHDR', 'PLTE', 'tRNS', 'IDAT', 'IEND'].includes(png.toString('latin1', at + 4, at + 8))) kept.push(png.subarray(at, end));
    at = end;
  }
  return Buffer.concat(kept);
}

const ring = (r: Room) => [[r.x, r.y], [r.x + r.w, r.y], [r.x + r.w, r.y + r.d], [r.x, r.y + r.d]];

async function uploadPicture(png: Buffer) {
  const sha = createHash('sha256').update(png).digest('hex');
  const res = await fetch(`${BASE}/api/${DM}/buildings/${BUILDING}/pictures/${sha}`, {
    method: 'PUT',
    headers: { authorization: `Bearer ${token}`, 'content-type': 'image/png' },
    body: new Uint8Array(png),
  });
  if (!res.ok) throw new Error(`picture: HTTP ${res.status} ${await res.text()}`);
  return (await res.json()) as { token: string; widthPx: number; heightPx: number };
}

const building = async () =>
  (await gql(DM, `query($t:[String!]!){buildingsByToken(tokens:$t){token updatedAt publishedVersion placementEpoch}}`, { t: [BUILDING] })).buildingsByToken[0] as
    | { updatedAt: string; publishedVersion: number | null; placementEpoch: string }
    | undefined;

async function seedFrame() {
  const read = async () => (await first('localFramesByToken', 'hq-site', 'id token revision latitude longitude elevationMeters yawDegrees')) as any;
  if (!(await read())) {
    await create('createLocalFrame', 'LocalFrameCreateRequest', {
      token: 'hq-site', name: 'Headquarters site',
      description: 'Metres from the south-west corner of the building.',
      ...SITE, yawDegrees: 0,
    });
  }
  return read();
}

async function seedBuilding() {
  for (const [device, name] of PLACED) {
    await gql(DM, `mutation($t:String!,$r:DeviceUpdateRequest!){updateDevice(token:$t,request:$r){token}}`, { t: device, r: { name } });
  }
  const frame = await seedFrame();
  const noPicture = { pictureToken: 'no-picture', widthPx: 1, heightPx: 1, origin: [0, 0], metresPerPixel: 1, turnDegrees: 0 };
  const floor = (key: string, name: string, short: string, order: number, z: number, backdrop: object, rooms: Room[]) => ({
    key, name, short, order, z, height: 3.5, backdrop,
    rooms: rooms.map((r) => ({ key: r.key, name: r.name, kind: 'ROOM', polygon: ring(r) })),
  });
  if (!(await building())) {
    await create('createBuilding', 'BuildingCreateRequest', {
      token: BUILDING, name: 'Northwind headquarters',
      document: JSON.stringify({ schemaVersion: 1, frame, floors: [floor('ground', 'Ground floor', '0', 0, 0, noPicture, [])] }),
    });
  }
  if ((await building())?.publishedVersion == null) {
    const backdrops = [];
    for (const rooms of [GROUND, UPPER]) {
      const p = await uploadPicture(await picture(rooms));
      backdrops.push({ pictureToken: p.token, widthPx: p.widthPx, heightPx: p.heightPx, origin: [0, p.heightPx], metresPerPixel: MPP, turnDegrees: 0 });
    }
    const idOf = async (device: string) => ({ id: (await first('devicesByToken', device, 'id')).id, token: device });
    const binding = async (device: string, metricKey: string, extra: object = {}) => ({
      device: await idOf(device), metricKey, onAt: 1, thresholds: [], staleAfterSeconds: 900, ...extra,
    });
    const body = async (key: string, label: string, kind: string, x: number, y: number, size: number[], device: string, metric: string, extra: object = {}) => ({
      key, label, kind, floorKey: 'ground', roomKey: 'plant', base: [x, y, 0], yawDegrees: 0, size,
      binding: await binding(device, metric, extra),
    });
    const equipment = [
      await body('tank', 'Buffer tank', 'tank', 7.8, 14, [2, 2, 2.2], 'bp-therm-012', 'humidity', { min: 0, max: 100 }),
      await body('pump', 'Circulation pump', 'pump', 11.6, 14, [1, 1.4, 1], 'bp-therm-012', 'temperature'),
      await body('valve', 'Supply valve', 'valve', 15.4, 14, [0.7, 0.7, 0.8], 'bp-therm-012', 'temperature'),
      await body('fan', 'Extract fan', 'fan', 15.3, 11, [1.4, 1.4, 1.4], 'bp-therm-005', 'temperature'),
    ];
    const pipe = async (key: string, label: string, from: string, to: string) => ({
      key, label, floorKey: 'ground', diameter: 0.2,
      from: { equipmentKey: from, port: 'out' }, to: { equipmentKey: to, port: 'in' }, bends: [],
      binding: await binding('bp-therm-012', 'temperature'),
    });
    const document = JSON.stringify({
      schemaVersion: 3, frame,
      floors: [
        floor('ground', 'Ground floor', '0', 0, 0, backdrops[0], GROUND),
        floor('first', 'First floor', '1', 1, 3.5, backdrops[1], UPPER),
      ],
      equipment,
      pipes: [await pipe('feed', 'Tank to pump', 'tank', 'pump'), await pipe('supply', 'Pump to valve', 'pump', 'valve')],
    });
    const saved = await gql(DM, `mutation($t:String!,$e:String!,$d:String!){saveBuildingDraft(token:$t,expectedUpdatedAt:$e,document:$d){updatedAt}}`, {
      t: BUILDING, e: (await building())!.updatedAt, d: document,
    });
    await gql(DM, `mutation($t:String!,$e:String!,$p:ID!){publishBuilding(token:$t,expectedUpdatedAt:$e,expectedEpoch:$p){version}}`, {
      t: BUILDING, e: saved.saveBuildingDraft.updatedAt, p: (await building())!.placementEpoch,
    });
  }
  const placed = new Set<string>(
    (await gql(DM, `query($t:String!){publishedBuilding(token:$t){placements{deviceToken}}}`, { t: BUILDING })).publishedBuilding.placements.map((p: any) => p.deviceToken),
  );
  for (const [device, , roomKey, x, y] of PLACED) {
    if (placed.has(device)) continue;
    const b = (await building())!;
    await gql(DM, `mutation($r:PlaceDeviceRequest!){placeDevice(request:$r)}`, {
      r: { building: BUILDING, version: b.publishedVersion, expectedEpoch: b.placementEpoch, deviceToken: device, roomKey, point: { x, y, z: 1.5 } },
    });
  }
}

// ---- A fence with a height range, and the fork-lifts around it ----------------------------------

async function seedYard() {
  if (!(await first('deviceProfilesByToken', 'forklift-profile'))) {
    await create('createDeviceProfile', 'DeviceProfileCreateRequest', { token: 'forklift-profile', name: 'Forklift tracker', location: {} });
    await gql(DM, `mutation{publishDeviceProfile(token:"forklift-profile",label:"First"){version}}`);
  }
  if (!(await first('deviceTypesByToken', 'forklift'))) {
    await create('createDeviceType', 'DeviceTypeCreateRequest', { token: 'forklift', name: 'Forklift', profileToken: 'forklift-profile' });
  }
  for (const [device, name] of FORKLIFTS) await ownDevice(device, name, 'forklift');
  if (!(await first('geoFencesByToken', 'loading-yard'))) {
    await create('createGeoFence', 'GeoFenceCreateRequest', {
      token: 'loading-yard', name: 'Loading yard',
      description: 'The yard south of the building, up to the height of a lorry.',
      geometry: JSON.stringify({
        kind: 'BOX_3D',
        box: { frame: { token: 'hq-site' }, center: { x: 12, y: -13, z: 2.5 }, headingDegrees: 0, size: { depth: 14, width: 24, height: 5 } },
      }),
    });
  }
  // The last 55 minutes of the yard, so that the heat map has an hour to show.
  const now = Math.floor(Date.now() / 1000);
  for (const [n, [device]] of FORKLIFTS.entries()) {
    const entries = [];
    for (let s = now - 3300; s < now; s += 10) {
      const [x, y] = at(n, s);
      entries.push({ ...place(x, y, 1.5), occurredTime: new Date(s * 1000).toISOString() });
    }
    for (let i = 0; i < entries.length; i += 55) await send(device, 'Location', entries.slice(i, i + 55));
  }
}

// ---- A rule package: rules of the thermostats, and a second profile to compare them with --------

const THERMOSTATS = 'bp-thermostat-profile';

async function thresholdRule(profile: string, tok: string, name: string, metric: string, value: number, alarmKey: string) {
  if (await first('detectionRulesByToken', tok)) return;
  const graph = JSON.stringify({
    schemaVersion: 1,
    nodes: [
      { id: 'source', type: 'source', config: { scope: { kind: 'profile', profileToken: profile } }, ui: { x: 60, y: 20 } },
      { id: 'limit', type: 'threshold', config: { name, severity: 'major', when: { metric, op: 'gt', threshold: { kind: 'literal', value } } }, ui: { x: 60, y: 150 } },
      { id: 'raise', type: 'action', config: { action: 'raiseAlarm', alarmKey }, ui: { x: 60, y: 280 } },
    ],
    edges: [{ from: 'source:out', to: 'limit:in' }, { from: 'limit:signal', to: 'raise:in' }],
  });
  const c = await gql(EP, `query($g:String!,$p:String!){compileCanvas(graph:$g,profileToken:$p){ok definition diagnostics{message}}}`, { g: graph, p: profile });
  if (!c.compileCanvas.ok) throw new Error(`${tok} did not compile: ${JSON.stringify(c.compileCanvas.diagnostics)}`);
  await create('createDetectionRule', 'DetectionRuleCreateRequest', {
    token: tok, deviceProfileToken: profile, name, definition: c.compileCanvas.definition, authoringGraph: graph, enabled: true,
  });
}

const publishProfile = async (profile: string, label: string) =>
  gql(DM, `mutation($t:String!,$l:String){publishDeviceProfile(token:$t,label:$l){version}}`, { t: profile, l: label });

const activeVersion = async (profile: string) => (await first('deviceProfilesByToken', profile, 'activeVersion'))?.activeVersion as number | null;

async function seedRulePackage() {
  const rulesOf = async (profile: string) =>
    (await gql(DM, `query($c:DetectionRuleSearchCriteria!){detectionRules(criteria:$c){results{token name}}}`, { c: { pageNumber: 1, pageSize: 20, deviceProfile: profile } }))
      .detectionRules.results as { token: string; name: string }[];

  if (!(await first('detectionRulesByToken', 'hq-humid'))) {
    await thresholdRule(THERMOSTATS, 'hq-humid', 'Air too humid', 'humidity', 70, 'hq-humid');
    await publishProfile(THERMOSTATS, 'Humidity limit');
  }

  const target = 'rtu-profile';
  if (!(await first('deviceProfilesByToken', target))) {
    await create('createDeviceProfile', 'DeviceProfileCreateRequest', { token: target, name: 'Rooftop unit', description: 'Packaged units on the roof.' });
    const metrics = (await gql(DM, `query($c:MetricDefinitionSearchCriteria!){metricDefinitions(criteria:$c){results{metricKey name dataType unit}}}`, {
      c: { pageNumber: 1, pageSize: 20, deviceProfile: THERMOSTATS },
    })).metricDefinitions.results as { metricKey: string; name: string | null; dataType: string; unit: string | null }[];
    for (const m of metrics) {
      await create('createMetricDefinition', 'MetricDefinitionCreateRequest', {
        token: `${target}-${m.metricKey}`, deviceProfileToken: target, metricKey: m.metricKey, name: m.name, dataType: m.dataType, unit: m.unit,
      });
    }
  }
  const sources = await rulesOf(THERMOSTATS);
  const over = sources.find((r) => r.name.includes('over-temperature'));
  if (!over) throw new Error(`no over-temperature rule on ${THERMOSTATS}: ${sources.map((r) => r.name).join(', ')}`);
  // Same name as one rule of the file, with another limit: the comparison shows the difference.
  await thresholdRule(target, 'rtu-over-temperature', over.name, 'temperature', 35, 'rtu-over-temperature');
  if ((await activeVersion(target)) == null) await publishProfile(target, 'First');
  await gql(DM, `mutation($p:String!,$s:AutomationReviewPolicyInput!){setAutomationReviewPolicy(profileToken:$p,settings:$s){applied}}`, {
    p: target, s: { required: true },
  });

  const exported = await gql(DM, `query($p:String!,$v:Int!,$r:[String!]!){exportAutomationPackage(profileToken:$p,version:$v,ruleTokens:$r,label:"Comfort alarms",revision:1){fileJson refusal rules{ruleToken exportable reason}}}`, {
    p: THERMOSTATS, v: await activeVersion(THERMOSTATS), r: [over.token, 'hq-humid'],
  });
  const file = exported.exportAutomationPackage.fileJson as string | null;
  if (!file) throw new Error(`export refused: ${JSON.stringify(exported.exportAutomationPackage)}`);
  mkdirSync('.run', { recursive: true });
  writeFileSync('.run/comfort-alarms.json', file);
}

// ---- The device's answer to its configuration, over MQTT ----------------------------------------

/** One MQTT 3.1.1 packet: the type byte, the length, and the body. */
function packet(type: number, ...parts: Buffer[]): Buffer {
  const body = Buffer.concat(parts);
  const length: number[] = [];
  for (let n = body.length; ; ) {
    const byte = n % 128;
    n = Math.floor(n / 128);
    length.push(n ? byte | 128 : byte);
    if (!n) break;
  }
  return Buffer.concat([Buffer.from([type, ...length]), body]);
}

const text = (value: string) => {
  const bytes = Buffer.from(value);
  return Buffer.concat([Buffer.from([bytes.length >> 8, bytes.length & 255]), bytes]);
};

/** Connects as the device, asks for its configuration and reports it APPLIED, as real equipment
 *  does. Without that answer a trial counts no minute. Needs the broker port forwarded. */
function confirmConfiguration(device: string): Promise<void> {
  const topic = (name: string) => `${INSTANCE}/${sim.tenant}/${name}/${device}`;
  const publish = (payload: object) => packet(0x30, text(topic('device-reports')), Buffer.from(JSON.stringify(payload)));
  // The sim's handshake says whether this test instance's broker certificate can be verified.
  const socket = connect({ host: 'localhost', port: Number(process.env.GUIDE_MQTT_PORT ?? 21883), rejectUnauthorized: !sim.mqttTLSInsecure });
  return new Promise((resolve, reject) => {
    const done = (err?: Error) => {
      clearTimeout(timer);
      socket.destroy();
      if (err) reject(err);
      else resolve();
    };
    const timer = setTimeout(() => done(new Error(`${device} got no configuration over MQTT`)), 30_000);
    socket.on('error', done);
    // CONNECT with a user name and no password: an access token is the second half of the user name.
    socket.on('secureConnect', () =>
      socket.write(packet(0x10, text('MQTT'), Buffer.from([4, 0x82, 0, 60]), text(`${INSTANCE}:${sim.tenant}:${device}`), text(`${sim.tenant}:${credentialOf(device)}`))),
    );
    let pending = Buffer.alloc(0);
    socket.on('data', (chunk) => {
      pending = Buffer.concat([pending, chunk]);
      for (;;) {
        let length = 0;
        let at = 1;
        for (let scale = 1; ; scale *= 128) {
          if (at >= pending.length) return;
          length += (pending[at] & 127) * scale;
          if (!(pending[at++] & 128)) break;
        }
        if (pending.length < at + length) return;
        const type = pending[0] >> 4;
        const body = pending.subarray(at, at + length);
        pending = pending.subarray(at + length);
        if (type === 2) {
          if (body[1] !== 0) return done(new Error(`the broker refused ${device} (code ${body[1]})`));
          socket.write(packet(0x82, Buffer.from([0, 1]), text(topic('device-desired')), Buffer.from([0])));
        } else if (type === 9) {
          socket.write(publish({ v: 1, kind: 'sync', config: { haveRevision: 0 } }));
        } else if (type === 3) {
          const message = JSON.parse(body.subarray(2 + body.readUInt16BE(0)).toString());
          if (message.kind !== 'config.revision') continue;
          socket.write(publish({ v: 1, kind: 'config.status', revision: message.revision, digest: message.digest, status: 'APPLIED' }));
          socket.write(packet(0xe0), () => done());
        }
      }
    });
  });
}

// ---- An outcome intent and the air handler it watches -------------------------------------------

async function seedOutcome() {
  const profile = 'ahu-profile';
  if (!(await first('deviceProfilesByToken', profile))) {
    await create('createDeviceProfile', 'DeviceProfileCreateRequest', { token: profile, name: 'Air handler', description: 'Supply air and cooling setpoint.' });
    for (const [key, name] of [['supply_temperature', 'Supply air temperature'], ['cooling_setpoint', 'Cooling setpoint']]) {
      await create('createMetricDefinition', 'MetricDefinitionCreateRequest', {
        token: `${profile}-${key}`.replaceAll('_', '-'), deviceProfileToken: profile, metricKey: key, name, dataType: 'DOUBLE', unit: 'Cel',
      });
    }
    await gql(DM, `mutation($t:String!,$k:[ConfigurationKeyInput!]!){setDeviceProfileConfigurationDeclaration(token:$t,keys:$k){token}}`, {
      t: profile, k: [{ key: 'coolingSetpoint', valueType: 'LONG', description: 'Cooling setpoint in degrees Celsius' }],
    });
    await gql(DM, `mutation($t:String!,$d:String!){setDeviceProfileOutcome(token:$t,declaration:$d){token}}`, {
      t: profile,
      d: JSON.stringify({
        measurement: 'supply_temperature', unit: 'Cel', scale: 10, plausibleMin: -400, plausibleMax: 600,
        settingMeasurement: { name: 'cooling_setpoint', unit: 'Cel', scale: 1 }, minProgress: 5, responseDeadlineSeconds: 1200,
        configKey: 'coolingSetpoint', settingUnit: 'Cel', settingType: 'LONG', direction: 'DIRECT',
        minSetting: 12, maxSetting: 18, step: 1, maxAgeSeconds: 120, minIntervalSeconds: 1800, settleSeconds: 600, maxPosts: 2, maxMovement: 2,
      }),
    });
    await publishProfile(profile, 'First');
  }
  if (!(await first('deviceTypesByToken', 'ahu'))) {
    await create('createDeviceType', 'DeviceTypeCreateRequest', { token: 'ahu', name: 'Air handler', profileToken: profile });
  }
  for (const [device, name] of [[AHU, 'Air handler 201'], ['ahu-202', 'Air handler 202']]) {
    await ownDevice(device, name, 'ahu');
    await gql(DM, `mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){attrKey}}`, {
      r: { entityType: 'device', entity: device, scope: 'SHARED', attrKey: 'duty', valueType: 'STRING', value: device === AHU ? 'cooling' : 'standby' },
    });
  }
  // The baseline of a trial: the setting the platform wants the device to have now.
  await gql(DM, `mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){attrKey}}`, {
    r: { entityType: 'device', entity: AHU, scope: 'SHARED', attrKey: 'coolingSetpoint', valueType: 'LONG', value: '15' },
  });
  // An outcome intent watches one device: its group must hold that device and no other.
  const group = 'cooling-air-handlers';
  if (!(await first('entityGroupsByToken', group))) {
    await create('createEntityGroup', 'EntityGroupCreateRequest', {
      token: group, memberType: 'device', membershipMode: 'dynamic', selector: 'attr["duty"] == "cooling"', name: 'Cooling air handlers',
    });
    await gql(DM, `mutation($t:String!){publishEntityGroup(token:$t,label:"First"){version}}`, { t: group });
  }
  const now = Math.floor(Date.now() / 1000);
  await send(AHU, 'Measurement', [{ measurements: { supply_temperature: supplyTemperature(now), cooling_setpoint: '15' } }]);

  await confirmConfiguration(AHU);
  const published = (await gql(AU, `{outcomeIntents(first:10){rows{token}}}`)).outcomeIntents.rows.length;
  if (published) return;
  const dev = (await gql(DM, `query($t:[String!]!){devicesByToken(tokens:$t){deviceType{profile{activeProfileVersion{outcome}}}}}`, { t: [AHU] })).devicesByToken[0];
  const declaration = dev.deviceType.profile.activeProfileVersion.outcome as string;
  const version = (await first('entityGroupsByToken', group, 'activeVersion')).activeVersion;
  const own = `"groupToken":"${group}","groupVersion":${version},"deviceToken":"${AHU}","low":190,"high":210`;
  const spec = `{${own},${declaration.trim().slice(1)}`;
  const id = 'ahu-201-supply-air';
  const checked = (await gql(AU, `query($t:String!,$s:String!){checkOutcomeIntent(token:$t,spec:$s){canonicalSpec nextVersion targetDigest trialAllowed reasons}}`, { t: id, s: spec }))
    .checkOutcomeIntent;
  if (!checked.trialAllowed) throw new Error(`intent refused: ${JSON.stringify(checked.reasons)}`);
  await gql(AU, `mutation($t:String!,$s:String!,$v:Int!,$d:String!){publishOutcomeIntent(token:$t,spec:$s,expectedVersion:$v,targetDigest:$d){version}}`, {
    t: id, s: checked.canonicalSpec, v: checked.nextVersion, d: checked.targetDigest,
  });
}

// -------------------------------------------------------------------------------------------------

async function main() {
  const s = await signIn(BASE, sim.email, sim.password, sim.tenant);
  token = s.auth!.accessToken;
  // The name the console shows for this signed-in person; the capture shows a persona's address.
  await gql('user-management', `mutation($r:ProfileUpdateRequest!){updateProfile(request:$r){email}}`, { r: { firstName: 'Priya', lastName: 'Natarajan' } });
  if (process.argv.includes('--feed')) {
    // The feeder posts with the devices' own credentials, so it outlives this sign-in.
    await feed();
  }
  const problems: string[] = [];
  const only = process.env.GUIDE_FEATURES_ONLY?.split(',').filter(Boolean);
  for (const [name, step] of [
    ['building', seedBuilding],
    ['yard', seedYard],
    ['rule package', seedRulePackage],
    ['outcome intent', seedOutcome],
  ] as const) {
    if (only?.length && !only.includes(name)) continue;
    try {
      await step();
      console.log(`seed-features: ${name} ok`);
    } catch (err) {
      problems.push(`${name}: ${err instanceof Error ? err.message : String(err)}`);
    }
  }
  for (const p of problems) console.error(`seed-features: ${p}`);
  if (problems.length) process.exit(1);
}

await main();
