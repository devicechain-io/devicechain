// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building pages in a real browser, every state, light and dark, desktop and phone: nothing
// scrolls sideways or is cut off, and no native control is drawn. BUILDING_SHOTS names a directory to
// also save a picture of every case.

import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { faults, fullPageShot, openPage } from './page-checks';
import { expectPainted, watchPainted } from './painted';
import { prepareReview, sessionToken } from './review-fixtures';

type Json = Record<string, unknown>;
type Corner = [number, number];
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: results.length ? 1 : 0, pageEnd: results.length, totalRecords: results.length } });

const box = (x0: number, y0: number, x1: number, y1: number): Corner[] => [[x0, y0], [x1, y0], [x1, y1], [x0, y1]];
const shapes: [string, string, Corner[]][] = [
  ['store', 'Store', box(0, 12, 15, 20)], ['stairs', 'Stairs', box(15, 12, 21, 20)], ['battery', 'Battery room', box(21, 12, 36, 20)],
  ['plant', 'Plant room', box(0, 0, 21, 12)], ['corridor', 'Corridor', box(21, 8, 36, 12)], ['switch', 'Switch room', box(21, 0, 36, 8)],
];
// Room, name, place, readings, severity of an active alarm.
const things: [string, string | null, string, Corner | null, [string, number | string][], string?][] = [
  ['tank-1', 'plant', 'Buffer tank', [3, 6], [['level', 72]]], ['pump-1', 'plant', 'Pump 1', [9, 8.6], [['flow', 3.2], ['speed', 1450]]],
  ['pump-2', 'plant', 'Pump 2', [9, 3.4], [['speed', 0]], 'WARNING'], ['valve-1', 'plant', 'Supply valve', [14, 6], [['position', 'open']]],
  ['fan-1', 'plant', 'Air handler', [18.4, 6], [['speed', 820]]], ['leak-1', 'plant', 'Leak sensor', [14.5, 1.6], []],
  ['meter-1', 'switch', 'Main meter', [28.4, 3], [['power', 48.2]]], ['battery-1', 'battery', 'Battery', [28.4, 16.4], [['charge', 87]]],
  ['cold-1', 'store', 'Cold store temperature', [7, 16], [['temperature', 9.6]], 'CRITICAL'], ['tag-12', null, 'Tool tag 12', null, []],
];
const building = { token: 'juniper-house', name: 'Juniper House', updatedAt: '2026-12-20T10:00:00Z', publishedVersion: 3, placementEpoch: '9' };
const lie = { widthPx: 1500, heightPx: 900, originX: 40, originY: 850, metresPerPixel: 0.025, turnDegrees: 0 };
const plan = (withheld = false) => ({ publishedBuilding: {
  building, positionWithheld: withheld, equipment: [], pipes: [],
  floors: [{
    key: 'g', name: 'Ground floor', short: 'G', order: 0, z: 0, height: 3, picture: withheld ? null : { token: 'pic', ...lie },
    rooms: shapes.map(([key, name, corners]) => ({
      key, name, polygon: corners.map(([x, y]) => ({ x, y })), devices: things.filter((d) => d[1] === key).map(([token, , label]) => ({ token, name: label })),
    })),
  }],
  placements: things.map(([deviceToken, roomKey, , at]) => ({ deviceToken, floorKey: roomKey && 'g', roomKey, point: withheld || !at ? null : { x: at[0], y: at[1], z: 1 } })),
} });

/** The same building with floors under and over the ground floor, in the order they were drawn. `more` adds storeys on top. */
const tower = (withheld = false, more = 0) => {
  const { publishedBuilding: { floors: [ground], placements, ...rest } } = plan(withheld);
  const storey = (key: string, name: string, short: string, order: number, rooms: string[], device: string, label: string) => ({
    ...ground, key, name, short, order, z: order * 4,
    rooms: ground.rooms.filter((room) => rooms.includes(room.key)).map((room, i) => ({ ...room, key: `${key}-${room.key}`, devices: i === 0 ? [{ token: device, name: label }] : [] })),
  });
  const spot = (deviceToken: string, floorKey: string, roomKey: string, x: number, y: number) => ({ deviceToken, floorKey, roomKey: `${floorKey}-${roomKey}`, point: withheld ? null : { x, y, z: 1 } });
  return { publishedBuilding: { ...rest,
    floors: [
      ...Array.from({ length: more }, (_, i) => ({ ...ground, key: `s${i + 3}`, name: `Storey ${i + 3}`, short: String(i + 3), order: i + 3, z: (i + 3) * 4, rooms: [] })),
      storey('f1', 'First floor', '1', 1, ['store', 'stairs', 'plant'], 'cold-1', 'Cold store temperature'), storey('f2', 'Second floor, laboratories and offices', '2', 2, ['stairs', 'switch', 'corridor'], 'fan-1', 'Air handler'),
      { ...ground, rooms: ground.rooms.map((room) => ({ ...room, devices: room.devices.filter(({ token }) => !['cold-1', 'fan-1', 'leak-1'].includes(token)) })) },
      storey('b1', 'Basement', 'B1', -1, ['plant', 'battery'], 'leak-1', 'Leak sensor'),
    ],
    placements: [...placements.filter(({ deviceToken }) => !['cold-1', 'fan-1', 'leak-1'].includes(deviceToken)), spot('cold-1', 'f1', 'store', 7, 16), spot('fan-1', 'f2', 'stairs', 18, 16), spot('leak-1', 'b1', 'plant', 14.5, 1.6)],
  } };
};

const answers: Record<string, (variables: Json) => unknown> = {
  Buildings: () => ({ buildings: pages([building, { ...building, token: 'annex', name: 'Annex', publishedVersion: null }, { ...building, token: 'warehouse-by-the-river', name: 'Warehouse by the river', publishedVersion: 12 }]) }),
  BuildingsOn: () => ({ buildingsByToken: [] }),
  BuildingByToken: () => ({ buildingsByToken: [building] }),
  PublishedBuilding: () => plan(),
  LatestMeasurements: ({ deviceToken }) => ({ latestMeasurements: things.find((d) => d[0] === deviceToken)![4].map(([name, value]) => ({
    id: name, name, value: typeof value === 'number' ? value : null, textValue: typeof value === 'string' ? value : null, occurredTime: '2026-12-29T08:05:00Z',
  })) }),
  Alarms: () => ({ alarms: pages(things.filter((d) => d[5]).map(([token, , , , , severity]) => ({
    id: token, token, originatorType: 'device', originatorId: '1', originatorToken: token, alarmKey: severity === 'CRITICAL' ? 'too-warm' : 'stopped', metricKey: 'temperature',
    state: 'ACTIVE', acknowledged: false, severity, raisedTime: '2026-12-29T08:00:00Z', clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, lastValue: 1,
  }))) }),
};
const refused = (code: string, more: Json = {}) => ({ errors: [{ message: 'building change failed', extensions: { code, ...more } }] });
const draft = {
  schemaVersion: 1, frame: { id: '7', token: 'site', revision: 2, latitude: 48.1, longitude: 11.5, elevationMeters: 520, yawDegrees: 0 },
  floors: [{
    key: 'g', name: 'Ground floor', short: 'G', order: 0, z: 0, height: 3,
    backdrop: { pictureToken: 'pic', widthPx: lie.widthPx, heightPx: lie.heightPx, origin: [lie.originX, lie.originY], metresPerPixel: lie.metresPerPixel, turnDegrees: 0 },
    rooms: shapes.map(([key, name, polygon]) => ({ key, name, kind: 'ROOM', polygon })),
  }],
};
const drafted = (document: object, updatedAt = building.updatedAt) => ({ buildingDraft: { document: JSON.stringify(document), updatedAt, severalFloors: false, equipmentWrites: false } });
answers.BuildingDraft = () => drafted(draft);
answers.Areas = () => ({ areas: pages([['11', 'north-hall', 'North hall'], ['12', 'river-terrace', null]].map(([id, token, name]) => ({ id, token, name, description: null, metadata: null, createdAt: null, updatedAt: null, areaType: null }))) });
answers.RuleRooms = () => refused('FEATURE_SWITCHED_OFF');
answers.DevicesToLocate = () => ({ devices: pages([]) });
answers.BuildingReportedPositions = () => ({ buildingReportedPositions: null });
/** The store and the plant room are used in rules, and the draft moves a wall of each. */
const reshaped = { ...draft, floors: [{ ...draft.floors[0], rooms: draft.floors[0].rooms.map((room) => (room.key === 'store' ? { ...room, polygon: box(0, 12, 13, 20) } : room.key === 'plant' ? { ...room, polygon: box(0, 0, 21, 11) } : room)) }] };
const { id: _, ...placement } = draft.frame;
const prism = (polygon: unknown) => JSON.stringify({ kind: 'PRISM_3D', geometry: { type: 'Polygon', coordinates: [] }, zone: { frame: placement, points: polygon, minZ: 0, maxZ: 3 } });
const digest = createHash('sha256').update('room').digest('hex');
const approval = { geometryDigest: digest, frameToken: 'site', frameId: '7', frameRevision: 2, fenceSetVersion: 14 };
const inRules = [['store', 'Store', 'room-00000000000000aa'], ['plant', 'Plant room', 'room-00000000000000bb']];
/** 3D zones off. It also leaves out the heat map, whose tab makes the strip of tabs of a geofence scroll on a phone. */
const flatOnly = () => ({ geoFenceKinds: ['POLYGON_2D'] });
const ruled: typeof answers = {
  RoomOwner: () => ({ geoFencesByToken: [{ roomOwner: { buildingToken: building.token, buildingName: building.name, roomName: inRules[0][1], floorName: 'Ground floor' } }] }),
  RuleRooms: () => ({ publishedBuilding: {
    building, roomFences: inRules.map(([roomKey, roomName, fenceToken]) => ({ roomKey, roomName, fenceToken })),
    floors: plan().publishedBuilding.floors,
  } }),
  RoomRules: () => ({ buildingDraft: { roomRules: true } }),
  ReviewZone: ({ geometry }) => ({ reviewZone: { ...approval, geometry: prism(geometry ? JSON.parse(geometry as string).zone.points : box(0, 12, 15, 20)), frameId: geometry ? '7' : null } }),
  PreviewBuildingPublication: () => ({ previewBuildingPublication: inRules.map(([roomKey, , fenceToken]) => ({ roomKey, fenceToken, ...approval, geometry: prism(reshaped.floors[0].rooms.find(({ key }) => key === roomKey)!.polygon) })) }),
  // Another geofence changed: a reason the server keeps to itself.
  PublishBuildingRooms: () => ({ errors: [{ message: 'building change failed' }] }),
  GeoFenceKinds: () => ({ geoFenceKinds: ['POLYGON_2D', 'PRISM_3D'] }),
  GeoFenceByToken: () => ({ geoFencesByToken: [{ id: '1', token: inRules[0][2], name: null, description: null, metadata: null, createdAt: building.updatedAt, kind: 'PRISM_3D', geometry: prism(box(0, 12, 15, 20)) }] }),
};
/** The device profiles a rule made from a room can go to. */
const roomProfiles: typeof answers = {
  ...ruled,
  DeviceProfiles: () => ({ deviceProfiles: pages([{ id: '1', token: 'badges', name: 'Staff badges', description: null, category: null, activeVersion: 1, deviceTypeCount: 1, metadata: null, location: null, createdAt: building.updatedAt }]) }),
};
const linkedTo = (id: string, token: string) => () => drafted({ ...draft, floors: [{ ...draft.floors[0], rooms: draft.floors[0].rooms.map((room) => (room.key === 'stairs' ? { ...room, area: { id, token } } : room)) }] });
answers.BuildingVersions = () => ({ buildingVersions: [3, 2, 1].map((version) => ({ version, publishedAt: `2026-12-${10 + version * 3}T09:30:00Z`, publishedBy: version === 2 ? 'lee@example.com' : 'sam@example.com' })) });
answers.LocalFrames = () => ({ localFrames: pages([{ name: 'Campus north', description: null, metadata: null, createdAt: building.updatedAt, updatedAt: building.updatedAt, ...draft.frame }]) });
/** The same draft on a server that takes several floors, with an upper floor and a basement without a picture. */
const floorsDraft = () => ({ buildingDraft: { ...drafted({ ...draft, schemaVersion: 2, floors: [
  draft.floors[0],
  { ...draft.floors[0], key: 'f1', name: 'First floor', short: '1', order: 1, z: 4, backdrop: { ...draft.floors[0].backdrop, origin: [lie.originX + 60, lie.originY - 40] }, rooms: draft.floors[0].rooms.slice(0, 2).map((room) => ({ ...room, key: `f1-${room.key}` })) },
  { ...empty.floors[0], key: 'b1', name: 'Basement', short: 'B1', order: -1, z: -3.5 },
] }).buildingDraft, severalFloors: true } });
/** Several floors live, and a room of the second floor used in rules that the draft no longer has. */
const missing: typeof answers = { BuildingDraft: () => { const { buildingDraft } = floorsDraft(); const plan = JSON.parse(buildingDraft.document); return { buildingDraft: { ...buildingDraft, document: JSON.stringify({ ...plan, floors: plan.floors.slice(0, 2) }) } }; }, RuleRooms: () => ({ publishedBuilding: { building, floors: tower().publishedBuilding.floors, roomFences: [{ roomKey: 'store', roomName: 'Store', fenceToken: inRules[0][2] }, { roomKey: 'f2-stairs', roomName: 'Stairs', fenceToken: inRules[1][2] }] } }) };
/** A draft with equipment on a server that takes it: a pump and a tank joined by a pipe, a turned fan, and something upstairs. */
const equipped = () => {
  const body = (key: string, label: string, kind: string, [x, y]: Corner, size: number[], yawDegrees = 0, more: Json = {}) => ({
    key, label, kind, floorKey: 'g', roomKey: 'plant', base: [x, y, 0], yawDegrees, size, binding: { metricKey: '', onAt: 1, thresholds: [], staleAfterSeconds: 180 }, ...more,
  });
  const { buildingDraft } = floorsDraft();
  return { buildingDraft: { ...buildingDraft, equipmentWrites: true, document: JSON.stringify({ ...JSON.parse(buildingDraft.document), schemaVersion: 3,
    equipment: [
      body('tank-1', 'Buffer tank', 'tank', [3, 6], [2, 2, 2.2]), body('pump-1', 'Circulation pump of the heating circuit', 'pump', [9, 8.6], [0.8, 1.4, 0.8], 270), body('fan-1', 'Air handler', 'fan', [17, 4], [1.5, 3, 1.8], 45),
      body('valve-9', 'Roof valve', 'valve', [18, 16], [0.3, 0.3, 0.4], 0, { floorKey: 'f1', roomKey: 'f1-stairs' }),
    ],
    pipes: [{ key: 'pipe-1', label: 'Supply pipe', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'tank-1', port: 'out' }, to: { equipmentKey: 'pump-1', port: 'in' }, bends: [], binding: { metricKey: '', onAt: 1, thresholds: [], staleAfterSeconds: 180 } }],
  }) } };
};
/** The same with a tank and a fan linked to a device; the metric of the fan is still to be chosen. */
const linked = () => {
  const { buildingDraft } = equipped();
  const document = JSON.parse(buildingDraft.document);
  document.equipment[0].binding = { device: { id: '1', token: 'tank-1' }, metricKey: 'level', onAt: 1, min: 0, max: 100, thresholds: [{ value: 0, level: 'critical' }, { value: 15, level: 'normal' }], staleAfterSeconds: 180 };
  document.equipment[2].binding = { ...document.equipment[2].binding, device: { id: '2', token: 'pump-1' } };
  return { buildingDraft: { ...buildingDraft, document: JSON.stringify(document) } };
};
const motors: typeof answers = {
  DevicesByTokenRows: ({ tokens }) => ({ devicesByToken: [{ id: '1', token: 'tank-1', name: 'Buffer tank' }, { id: '2', token: 'pump-1', name: 'Pump 1' }].filter(({ token }) => (tokens as string[]).includes(token)) }),
  DeviceMetricVocabulary: () => ({ deviceMetricVocabulary: { metrics: [['level', '%'], ['speed', 'rpm'], ['temperature', '°C']].map(([metricKey, unit]) => ({ metricKey, dataType: 'DOUBLE', unit, minValue: null, maxValue: null, allowedValues: null, calculated: false })) } }),
};
/** A building as it is right after it was created. */
const empty = { ...draft, floors: [{ ...draft.floors[0], rooms: [], backdrop: { pictureToken: 'no-picture', widthPx: 1, heightPx: 1, origin: [0, 0], metresPerPixel: 1, turnDegrees: 0 } }] };

/** The scanned drawing the rooms were traced from. */
async function drawing(page: Page): Promise<Buffer> {
  const px = ([x, y]: Corner) => `${lie.originX + x / lie.metresPerPixel},${lie.originY - y / lie.metresPerPixel}`;
  const paper = await page.context().newPage();
  await paper.setViewportSize({ width: lie.widthPx, height: lie.heightPx });
  await paper.setContent(`<body style="margin:0;background:#fff"><svg width="${lie.widthPx}" height="${lie.heightPx}" fill="none" stroke="#333" stroke-width="7">
    ${shapes.map(([, , corners]) => `<polygon points="${corners.map(px).join(' ')}"/>`).join('')}
    <g stroke-width="2">${[1, 2, 3, 4].map((n) => `<rect x="${n * 130}" y="90" width="50" height="190"/>`).join('')}<path d="M700 560v80a80 80 0 0 0 80-80"/><path d="M1200 210a80 80 0 0 1-80-80"/></g></svg></body>`);
  const picture = await paper.screenshot();
  await paper.close();
  return picture;
}

async function serve(page: Page, baseURL: string, theme: string, width: number, language: string, over: typeof answers = {}, pictureStatus = 200) {
  const picture = await drawing(page);
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, '/buildings', 'populated', language, theme, baseURL);
  await page.route('**/api/**/graphql', (route) => {
    const { query, variables } = route.request().postDataJSON();
    const answer = { ...answers, ...over }[/(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? ''];
    if (!answer) return route.fallback();
    const data = answer(variables) as Json | null;
    return route.fulfill({ json: data && 'errors' in data ? data : data === null ? { errors: [{ message: 'forbidden', extensions: { code: 'FORBIDDEN' } }] } : { data } });
  });
  await page.route('**/buildings/*/pictures/*', (route) => route.fulfill(pictureStatus === 200 ? { body: picture, contentType: 'image/png' } : { status: pictureStatus }));
}

const PLAN = '/buildings/juniper-house';
const drawn = async (page: Page) => {
  await openPage(page, PLAN);
  await expect(page.locator('main image')).toBeVisible();
  await expect(page.locator('[data-pin="cold-1"] [data-state-mark="alarm"]')).toBeVisible();
  await expect(page.locator('[data-pin="battery-1"]')).toHaveAttribute('aria-label', /87/);
};
const towered = async (page: Page) => {
  await openPage(page, PLAN);
  await expect(page.locator('main image')).toBeVisible();
  await expect(page.getByRole('radio', { name: '1 First floor, 1 device with an alarm' })).toBeVisible();
};
const cases: { name: string; over?: typeof answers; pictureStatus?: number; go: (page: Page) => Promise<void>; says: RegExp; scene?: boolean }[] = [
  { name: 'list', go: async (page) => { await openPage(page, '/buildings'); }, says: /Warehouse by the river/ },
  { name: 'list-off', over: { Buildings: () => refused('FEATURE_SWITCHED_OFF'), BuildingsOn: () => refused('FEATURE_SWITCHED_OFF') }, go: async (page) => { await openPage(page, '/buildings'); }, says: /not switched on/ },
  { name: 'plan', go: drawn, says: /Needs a place/ },
  { name: 'plan-device', go: async (page) => { await drawn(page); await page.locator('[data-pin="cold-1"]').click(); await expect(page.getByTestId('chosen-device')).toBeVisible(); }, says: /too-warm/ },
  { name: 'plan-room', go: async (page) => { await drawn(page); await page.getByRole('button', { name: /^Floor picture/ }).click(); await page.getByRole('button', { name: /^Plant room/ }).click(); }, says: /Plant room/ },
  { name: 'plan-withheld', over: { PublishedBuilding: () => plan(true) }, go: async (page) => { await openPage(page, PLAN); await expect(page.locator('main polygon')).toHaveCount(6); }, says: /not where it stands/ },
  { name: 'tower', over: { PublishedBuilding: () => tower() }, go: async (page) => { await towered(page); }, says: /Active alarms/ },
  { name: 'tower-alarm', over: { PublishedBuilding: () => tower() }, go: async (page) => {
    await towered(page);
    await page.getByRole('region', { name: 'Active alarms' }).getByRole('button', { name: /Cold store temperature/ }).click();
    await expect(page.locator('[data-pin="cold-1"]')).toBeVisible();
  }, says: /Store, First floor/ },
  { name: 'tower-withheld', over: { PublishedBuilding: () => tower(true) }, go: async (page) => {
    await page.goto(PLAN);
    await page.getByRole('radio', { name: /Second floor/ }).click();
    await expect(page.locator('main polygon')).toHaveCount(3);
    await expect(page.locator('[data-pin]')).toHaveCount(0);
  }, says: /not where it stands/ },
  { name: 'tower-tall', over: { PublishedBuilding: () => tower(false, 56) }, go: async (page) => {
    await towered(page);
    // From the list, so that the picker has to bring the floor into view by itself.
    await page.getByRole('button', { name: 'Storey 58' }).click();
    await expect(page.getByRole('radio', { name: '58 Storey 58' })).toBeInViewport({ ratio: 1 });
  }, says: /No rooms are drawn on this floor/ },
  ...(['Stacked floors', '3D with walls'] as const).map((view, i) => ({ name: ['tower-stack', 'tower-full'][i], over: { PublishedBuilding: () => tower() }, go: async (page: Page) => {
    await towered(page);
    await page.getByRole('radio', { name: view }).click();
    await page.getByRole('region', { name: 'Active alarms' }).getByRole('button', { name: /Cold store temperature/ }).click();
    await expect(page.locator('[data-pin="cold-1"]')).toBeVisible();
    await page.waitForTimeout(500);
  }, says: /too-warm/, scene: true })),
  { name: 'tower-full-withheld', over: { PublishedBuilding: () => tower(true) }, go: async (page) => {
    await page.goto(PLAN);
    await page.getByRole('radio', { name: '3D with walls' }).click();
    await expect(page.locator('[data-floor="g"]')).toBeVisible();
    await expect(page.locator('[data-pin]')).toHaveCount(0);
  }, says: /not where it stands/, scene: true },
  { name: 'plan-no-picture', pictureStatus: 503, go: async (page) => { await openPage(page, PLAN); }, says: /picture could not be loaded/ },
  { name: 'plan-unpublished', over: { BuildingByToken: () => ({ buildingsByToken: [{ ...building, publishedVersion: null }] }) }, go: async (page) => { await openPage(page, PLAN); }, says: /no published plan yet/ },
  { name: 'edit-picture', go: async (page) => { await edit(page, 'Picture and scale'); }, says: /up to 20 MB/ },
  { name: 'edit-picture-refused', go: async (page) => {
    await edit(page, 'Picture and scale');
    await page.locator('input[accept^="image"]').setInputFiles({ name: 'floor.svg', mimeType: 'image/svg+xml', buffer: Buffer.from('<svg/>') });
  }, says: /not a PNG or JPEG/ },
  { name: 'edit-rooms', go: (page) => edit(page, 'Rooms'), says: /4 corners/ },
  { name: 'edit-room', go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('button', { name: /^Stairs/ }).click(); }, says: /Name of the room/ },
  { name: 'edit-room-area', over: { BuildingDraft: linkedTo('11', 'north-hall') }, go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('button', { name: /^Stairs/ }).click(); await page.getByRole('button', { name: /^Area \(optional\)/ }).click(); }, says: /river-terrace/ },
  { name: 'edit-room-area-gone', over: { BuildingDraft: linkedTo('9', 'old-hall') }, go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('button', { name: /^Stairs/ }).click(); }, says: /The linked area old-hall was deleted/ },
  { name: 'floors-off', over: { BuildingDraft: () => ({ buildingDraft: { ...floorsDraft().buildingDraft, severalFloors: false } }), PublishedBuilding: () => tower() }, go: async (page) => { await openPage(page, `${PLAN}/edit`); await expect(page.getByRole('button', { name: /^Cold store temperature/ })).toBeVisible(); }, says: /switched off on this instance/ },
  { name: 'edit-room-overlap', go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: /^Stairs/ }).click();
    await page.getByRole('spinbutton', { name: 'Corner 2, metres to the right' }).fill('24');
  }, says: /partly over another one/ },
  { name: 'edit-drawing', go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: /^Stairs/ }).click();
    await page.getByRole('button', { name: 'Remove room' }).click();
    await page.getByRole('button', { name: 'Draw a room' }).click();
    const canvas = page.getByTestId('canvas');
    await canvas.focus();
    for (const key of ['Enter', 'Shift+ArrowRight', 'Enter', 'Shift+ArrowUp']) await canvas.press(key);
  }, says: /Corner 2 set/ },
  { name: 'create', go: async (page) => {
    await page.goto('/buildings');
    await page.getByRole('button', { name: 'New building' }).click();
    await page.getByRole('textbox', { name: 'Name' }).fill('Annex');
  }, says: /where the building stands/ },
  { name: 'edit-new', over: { BuildingDraft: () => drafted(empty) }, go: async (page) => { await openPage(page, `${PLAN}/edit`); }, says: /Choose a floor picture and set its scale/ },
  { name: 'edit-scale', go: async (page) => {
    await edit(page, 'Picture and scale');
    await page.getByRole('spinbutton', { name: 'Second point, pixels from the left' }).fill('1480');
    await page.getByRole('spinbutton', { name: 'Second point, pixels from the bottom' }).fill('50');
    await page.getByRole('spinbutton', { name: 'True distance between them (m)' }).fill('36');
  }, says: /With this scale the picture covers/ },
  { name: 'edit-devices', go: async (page) => { await edit(page, 'Devices'); await page.getByRole('button', { name: /^Main meter/ }).click(); }, says: /In Switch room/ },
  { name: 'edit-devices-none-chosen', go: (page) => edit(page, 'Devices'), says: /Each change is live at once/ },
  { name: 'edit-versions', go: (page) => edit(page, 'Versions'), says: /lee@example.com/ },
  { name: 'edit-conflict', go: async (page) => {
    await rename(page);
    await page.route('**/api/device-management/graphql', (route) => {
      const { query } = route.request().postDataJSON();
      if (query.includes('SaveBuildingDraft')) return route.fulfill({ json: refused('STALE_WRITE') });
      if (query.includes('BuildingDraft')) return route.fulfill({ json: { data: drafted(draft, '2026-12-29T10:00:01Z') } });
      if (query.includes('BuildingByToken')) return route.fulfill({ json: { data: { buildingsByToken: [{ ...building, updatedAt: '2026-12-29T10:00:01Z' }] } } });
      return route.fallback();
    });
    await page.getByRole('button', { name: 'Save' }).click();
  }, says: /Someone else changed this plan/ },
  { name: 'edit-refused-room', over: { PublishBuilding: () => refused('INVALID_ARGUMENT', { room: 'stairs', reason: 'OVERLAPS' }) }, go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: 'Publish' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  }, says: /partly over another one/ },
  { name: 'edit-publish', go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('button', { name: 'Publish' }).click(); }, says: /Publish this plan\?/ },
  { name: 'edit-publish-loses', over: { BuildingDraft: () => drafted({ ...draft, floors: [{ ...draft.floors[0], rooms: draft.floors[0].rooms.filter((r) => r.key !== 'plant') }] }) }, go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: 'Publish' }).click();
  }, says: /6 devices lose their place/ },
  { name: 'rules-rooms', over: ruled, go: (page) => edit(page, 'Rooms'), says: /Usable in rules/ },
  { name: 'rules-create', over: roomProfiles, go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: 'Create rule for Store' }).click();
    await page.getByRole('button', { name: /Choose a profile/ }).click();
    await page.getByText('Staff badges').click();
    await page.getByRole('button', { name: 'Create rule', exact: true }).click();
    await expect(page.getByLabel(/^Alarm key/)).toHaveValue(inRules[0][2]);
  }, says: /publish the device profile/ },
  { name: 'rules-use', over: ruled, go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('button', { name: 'Use Battery room in rules' }).click(); await expect(page.getByTestId('zone-plan')).toBeVisible(); }, says: /in alarm rules\?/ },
  { name: 'rules-publish', over: { ...ruled, BuildingDraft: () => drafted(reshaped) }, go: async (page) => { await reviewed(page); await page.getByRole('checkbox', { name: /Store/ }).click(); }, says: /2 rooms used in alarm rules/ },
  { name: 'rules-stale', over: { ...ruled, BuildingDraft: () => drafted(reshaped) }, go: async (page) => {
    await reviewed(page);
    for (const room of [/Store/, /Plant room/]) await page.getByRole('checkbox', { name: room }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  }, says: /may have changed since you looked/ },
  { name: 'rules-floors', over: { ...ruled, ...missing }, go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('button', { name: 'Publish' }).click(); }, says: /or restore the earlier version/ },
  { name: 'rules-off', over: { ...ruled, RoomRules: () => ({ buildingDraft: { roomRules: false } }) }, go: async (page) => { await edit(page, 'Rooms'); await expect(page.getByRole('button', { name: /^Stop using .* in rules/ })).toHaveCount(2); await expect(page.getByRole('button', { name: /^Use .* in rules/ })).toHaveCount(0); }, says: /Using more rooms in alarm rules is switched off/ },
  { name: 'rules-geofence', over: { ...ruled, GeoFenceKinds: flatOnly }, go: async (page) => { await openPage(page, `/geofences/${inRules[0][2]}`); await expect(page.getByTestId('zone-plan')).toBeVisible(); }, says: /This geofence belongs to/ },
  { name: 'edit-half-drawn', go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: 'Draw a room' }).click();
    await page.getByTestId('canvas').press('Enter');
    await page.getByRole('tab', { name: 'Versions' }).click();
    await page.getByRole('tab', { name: 'Rooms' }).click();
  }, says: /still drawing a room/ },
  { name: 'edit-corner-empty', go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: /^Stairs/ }).click();
    await page.getByRole('spinbutton', { name: 'Corner 2, metres to the right' }).fill('');
  }, says: /missing a number/ },
  { name: 'edit-picture-full', go: async (page) => {
    await page.route('**/buildings/*/pictures/*', (route) => (route.request().method() === 'PUT' ? route.fulfill({ status: 507 }) : route.fallback()));
    await edit(page, 'Picture and scale');
    await page.locator('input[accept^="image"]').setInputFiles({ name: 'floor.jpg', mimeType: 'image/jpeg', buffer: await sidewaysPhoto(page) });
  }, says: /no space left for floor pictures/ },
  { name: 'edit-devices-moved', over: { PlaceDevice: () => refused('STALE_WRITE') }, go: async (page) => {
    await edit(page, 'Devices');
    await page.getByRole('button', { name: /^Main meter/ }).click();
    await moved(page, { json: { data: { publishedBuilding: { ...plan().publishedBuilding, placements: plan().publishedBuilding.placements.map((p) => (p.deviceToken === 'meter-1' ? { ...p, point: { x: 33, y: 6, z: 2 } } : p)) } } } });
  }, says: /check the place and try again/ },
  { name: 'edit-devices-elsewhere', over: { PlaceDevice: () => refused('DEVICE_PLACED_ELSEWHERE') }, go: async (page) => {
    await edit(page, 'Devices');
    await page.getByRole('button', { name: /^Main meter/ }).click();
    await moved(page, { json: { data: { publishedBuilding: { ...plan().publishedBuilding, placements: plan().publishedBuilding.placements.filter((p) => p.deviceToken !== 'meter-1') } } } });
  }, says: /on the plan of another building/ },
  { name: 'edit-devices-stale', over: { PlaceDevice: () => refused('STALE_WRITE') }, go: async (page) => {
    await edit(page, 'Devices');
    await page.getByRole('button', { name: /^Main meter/ }).click();
    await moved(page, { status: 503 });
  }, says: /may be out of date/ },
  { name: 'floors-edit', over: { BuildingDraft: floorsDraft }, go: async (page) => { await edit(page, 'Picture and scale'); await page.getByRole('radio', { name: /First floor/ }).click(); }, says: /The dashed lines are the rooms of “Ground floor”/ },
  { name: 'floors-rooms', over: { BuildingDraft: floorsDraft }, go: async (page) => { await edit(page, 'Rooms'); await page.getByRole('radio', { name: /First floor/ }).click(); await expect(page.locator('[data-under]')).toHaveCount(6); }, says: /“Basement” needs a floor picture/ },
  { name: 'floors-new', over: { BuildingDraft: floorsDraft }, go: async (page) => { await edit(page, 'Picture and scale'); await page.getByRole('button', { name: 'Add floor above' }).click(); }, says: /Floor 2 was added/ },
  { name: 'floors-first', over: { BuildingDraft: () => ({ buildingDraft: { ...drafted(draft).buildingDraft, severalFloors: true } }) }, go: async (page) => { await edit(page, 'Picture and scale'); }, says: /Add floor below/ },
  { name: 'floors-overlap', over: { BuildingDraft: floorsDraft }, go: async (page) => {
    await edit(page, 'Picture and scale');
    await page.getByRole('radio', { name: /First floor/ }).click();
    await page.getByRole('spinbutton', { name: 'Elevation (m)' }).fill('2');
  }, says: /starts below the ceiling of/ },
  { name: 'floors-remove', over: { BuildingDraft: floorsDraft }, go: async (page) => {
    await edit(page, 'Picture and scale');
    await page.getByRole('radio', { name: /First floor/ }).click();
    await page.getByRole('button', { name: 'Remove floor' }).click();
  }, says: /Remove this floor\?/ },
  { name: 'floors-devices', over: { BuildingDraft: floorsDraft, PublishedBuilding: () => tower() }, go: async (page) => {
    await edit(page, 'Devices');
    await page.getByRole('button', { name: /^Cold store temperature/ }).click();
    await expect(page.getByRole('radio', { name: /First floor/ })).toBeChecked();
  }, says: /In Store/ },
  { name: 'equipment', over: { BuildingDraft: equipped }, go: async (page) => { await edit(page, 'Equipment'); await page.getByRole('button', { name: /^Air handler/ }).click(); }, says: /The arrow on the drawing/ },
  { name: 'equipment-new', over: { BuildingDraft: equipped }, go: async (page) => { await edit(page, 'Equipment'); await page.getByRole('button', { name: 'Valve', exact: true }).click(); }, says: /Click on the drawing where/ },
  { name: 'equipment-device', over: { BuildingDraft: linked, ...motors }, go: async (page) => { await edit(page, 'Equipment'); await page.getByRole('button', { name: /^Buffer tank/ }).click(); await expect(page.getByRole('button', { name: /^Metric level/ })).toBeEnabled(); await page.getByLabel(/^Sample value/).fill('10'); await expect(page.getByRole('group', { name: 'Sample state' })).toContainText('Critical'); }, says: /Out of date after/ },
  { name: 'equipment-metric', over: { BuildingDraft: linked, ...motors }, go: async (page) => { await edit(page, 'Equipment'); await page.getByRole('button', { name: /^Air handler/ }).click(); await page.getByRole('button', { name: 'Metric Choose a metric' }).click(); }, says: /Last reading 1,450 rpm/ },
  { name: 'equipment-device-gone', over: { BuildingDraft: linked, ...motors, DevicesByTokenRows: () => ({ devicesByToken: [] }) }, go: async (page) => { await edit(page, 'Equipment'); await page.getByRole('button', { name: /^Buffer tank/ }).click(); }, says: /The linked device tank-1 was deleted/ },
  { name: 'equipment-pipes', over: { BuildingDraft: equipped }, go: async (page) => {
    await edit(page, 'Equipment');
    await page.getByRole('button', { name: /^Buffer tank/ }).click();
    await page.getByRole('button', { name: 'Remove', exact: true }).click();
  }, says: /Supply pipe/ },
  { name: 'edit-delete', over: { BuildingByToken: () => ({ buildingsByToken: [{ ...building, publishedVersion: null }] }) }, go: async (page) => {
    await edit(page, 'Rooms');
    await page.getByRole('button', { name: 'Delete' }).click();
  }, says: /Delete this building\?/ },
  { name: 'edit-leave', go: async (page) => { await rename(page); await page.getByRole('link', { name: 'View live plan' }).click(); }, says: /Leave without saving\?/ },
];
/** Moves the main meter while the live plan answers something else than before. */
async function moved(page: Page, answer: { status: number } | { json: Json }) {
  await page.getByRole('spinbutton', { name: 'Main meter, metres to the right' }).fill('24');
  await page.route('**/api/device-management/graphql', (route) => (route.request().postDataJSON().query.includes('publishedBuilding(') ? route.fulfill(answer) : route.fallback()));
  await page.getByRole('button', { name: 'Move here' }).click();
}
async function rename(page: Page) {
  await edit(page, 'Rooms');
  await page.getByRole('button', { name: /^Stairs/ }).click();
  await page.getByRole('textbox', { name: 'Name of the room' }).fill('Stairwell');
}
async function reviewed(page: Page) {
  await edit(page, 'Rooms');
  await page.getByRole('button', { name: 'Publish' }).click();
  await expect(page.getByRole('dialog').getByRole('checkbox')).toHaveCount(2);
}
async function edit(page: Page, tab: string) {
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab', { name: tab }).click();
}

const shots = process.env.BUILDING_SHOTS;
for (const width of [1440, 400]) for (const theme of ['light', 'dark']) for (const item of cases) {
  // The dark theme's look is for the pictures: its layout is the light one's. A scene is painted by itself.
  if (theme === 'dark' && !shots && !item.scene) continue;
  test(`${item.name} ${width} ${theme}`, async ({ page, baseURL }) => {
    await serve(page, baseURL!, theme, width, 'en', item.over, item.pictureStatus);
    if (item.scene) await watchPainted(page);
    await item.go(page);
    await expect(page.getByText(item.says).first()).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    if (item.scene) await expectPainted(page, theme);
    await fullPageShot(page, shots, `${item.name}-${width}-${theme}`);
    if (item.scene) await expectPainted(page, theme);
    expect(await faults(page)).toEqual([]);
  });
}

// The other languages where they are longest.
for (const width of [1440, 390]) for (const theme of ['light', 'dark']) test(`a geofence leads to its room, ${width} ${theme}`, async ({ page, baseURL }) => {
  if (theme === 'dark') test.skip(!shots, 'its layout is the light one');
  await serve(page, baseURL!, theme, width, 'en', { ...ruled, GeoFenceKinds: flatOnly });
  await page.goto(`/geofences/${inRules[0][2]}`);
  await page.getByRole('link', { name: 'Open the building' }).click();
  await expect(page).toHaveURL(new RegExp(`juniper-house\\?fence=${inRules[0][2]}$`));
  await expect(page.getByRole('button', { name: /^Store/, pressed: true }).first()).toBeVisible();
  await fullPageShot(page, shots, `geofence-room-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
});
for (const width of [1440, 390]) test(`a sample value in de, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'dark', width, 'de', { BuildingDraft: linked, ...motors });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab', { name: 'Anlagen' }).click();
  await page.getByRole('button', { name: /^Buffer tank/ }).click();
  await page.getByLabel(/^Testwert/).fill('10');
  await expect(page.getByRole('group', { name: 'Zustand beim Testwert' }).locator('[data-symbol=tank]')).toHaveAttribute('data-state', 'fault');
  await fullPageShot(page, shots, `equipment-sample-de-${width}-dark`);
  expect(await faults(page)).toEqual([]);
});
for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`withheld in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language, { PublishedBuilding: () => tower(true) });
  await openPage(page, PLAN);
  await expect(page.locator('main polygon')).toHaveCount(6);
  await fullPageShot(page, shots, `plan-withheld-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});

test('every pin and every row of the list can be reached and chosen with the keyboard', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en');
  await drawn(page);
  await page.locator('[data-pin="cold-1"]').focus();
  await page.keyboard.press('Tab');
  await expect(page.locator('[data-pin="battery-1"]')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('chosen-device')).toContainText('Battery');
  await page.getByRole('region', { name: 'Needs a place' }).getByRole('button').focus();
  await page.keyboard.press('Space');
  await expect(page.getByTestId('chosen-device')).toContainText('tag-12');
});

test('the flat plan never asks for three.js, a choice stays from view to view, and the flat plan is back when the graphics go', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en', { PublishedBuilding: () => tower() });
  const asked: string[] = [];
  page.on('request', (request) => { if (/three|\/scene[.-]/.test(request.url())) asked.push(request.url()); });
  await towered(page);
  await page.getByRole('region', { name: 'Active alarms' }).getByRole('button', { name: /Cold store temperature/ }).click();
  await expect(page.getByTestId('chosen-device')).toContainText('Cold store temperature');
  await page.waitForLoadState('networkidle');
  expect(asked).toEqual([]);
  await page.getByRole('radio', { name: 'Stacked floors' }).click();
  await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  expect(asked.length).toBeGreaterThan(0);
  await page.locator('[data-floor="b1"]').click();
  await page.getByRole('radio', { name: '3D with walls' }).click();
  await expect(page.getByRole('radio', { name: /Basement/ })).toBeChecked();
  await page.locator('[data-pin="leak-1"]').click();
  await page.locator('canvas').evaluate((canvas: HTMLCanvasElement) => canvas.getContext('webgl2')!.getExtension('WEBGL_lose_context')!.loseContext());
  await expect(page.getByRole('alert').filter({ hasText: /graphics/i })).toBeVisible();
  await expect(page.getByRole('radio', { name: 'Flat plan' })).toBeChecked();
  await expect(page.getByRole('radio', { name: /Basement/ })).toBeChecked();
  await expect(page.locator('main svg [data-pin="leak-1"], main [data-pin="leak-1"]').first()).toBeVisible();
  await expect(page.getByTestId('chosen-device')).toContainText('Leak sensor');
});

test('equipment sent with the plan shows the last reading of its device, in the list and in 3D', async ({ page, baseURL }) => {
  const piece = (key: string, label: string, kind: string, [x, y]: Corner, token: string | null, metricKey: string, more: Json = {}) => ({
    key, label, kind, floorKey: 'g', roomKey: 'plant', base: { x, y, z: 0 }, yawDegrees: 0, size: { width: 1.5, depth: 1.5, height: 1.5 }, binding: { device: token && { token }, metricKey, onAt: null, thresholds: [], staleAfterSeconds: 180, min: null, max: null, ...more },
  });
  const equipment = [
    piece('p1', 'Circulation pump', 'pump', [6, 3], 'pump-1', 'speed'), piece('p2', 'Standby pump', 'pump', [12, 3], 'pump-2', 'speed'),
    piece('t1', 'Heating buffer', 'tank', [6, 9], 'tank-1', 'level', { min: 0, max: 100 }), piece('v1', 'Bypass valve', 'valve', [12, 9], null, ''), piece('f1', 'Extract fan', 'fan', [17, 9], 'fan-1', 'power'),
  ];
  const pipes = [{ key: 'l1', label: 'Supply line', floorKey: 'g', diameter: 0.2, from: { equipmentKey: 'p1', port: 'out' }, to: { equipmentKey: 'p2', port: 'in' }, bends: [{ x: 9, y: 3, z: 0.75 }], binding: { ...equipment[0].binding, device: { token: 'pump-1' }, metricKey: 'flow' } }];
  await page.clock.setFixedTime('2026-12-29T08:06:00Z');
  await serve(page, baseURL!, 'light', 1440, 'en', { PublishedBuilding: () => ({ publishedBuilding: { ...plan().publishedBuilding, equipment, pipes } }) });
  await openPage(page, '/buildings/juniper-house');
  // By key: the row of a pipe names the equipment at its ends too.
  const row = (name: string) => page.locator(`[data-equipment="${[...equipment, ...pipes].find(({ label }) => label === name)!.key}"]`);
  await expect(row('Circulation pump')).toContainText('Pump · Running');
  await expect(row('Standby pump')).toContainText('Pump · Stopped');
  await expect(row('Heating buffer')).toContainText('Tank · 72% full');
  await expect(row('Bypass valve')).toContainText('No device linked');
  await expect(row('Extract fan')).toContainText('No numeric reading');
  await expect(row('Supply line')).toContainText('Circulation pump → Standby pump');
  await row('Circulation pump').click();
  await expect(page.getByTestId('chosen-equipment').getByRole('link', { name: 'Pump 1' })).toHaveAttribute('href', '/devices/pump-1');
  await page.getByRole('radio', { name: '3D with walls' }).click();
  await expect(page.locator('[data-tag="p1"]')).toHaveAttribute('aria-pressed', 'true');
  await row('Heating buffer').click();
  await expect(page.getByTestId('chosen-equipment')).toContainText('0 – 100');
  await expect(page.locator('[data-tag="t1"]')).toBeVisible();
  if (shots) await page.screenshot({ path: `${shots}/equipment-page-1440-light.png` });
});

for (const view of ['Stacked floors', '3D with walls']) test(`${view}: the view goes along when a chosen device moves to another floor`, async ({ page, baseURL }) => {
  let now = tower();
  await page.clock.install();
  await serve(page, baseURL!, 'light', 1440, 'en', { PublishedBuilding: () => now });
  await towered(page);
  await page.getByRole('radio', { name: view }).click();
  const alarm = page.getByRole('region', { name: 'Active alarms' }).getByRole('button', { name: /Cold store temperature/ });
  await alarm.click();
  await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-room-name="f1-store"]')).toBeAttached();
  const { publishedBuilding: before } = now;
  now = { publishedBuilding: { ...before, placements: before.placements.map((p) => (p.deviceToken === 'cold-1' ? { ...p, floorKey: 'g', roomKey: 'plant', point: { x: 14.5, y: 1.6, z: 1 } } : p)) } };
  await page.clock.fastForward(61_000);
  // The 3D view names the rooms of the floor it is on.
  await expect(page.locator('[data-room-name="plant"]')).toBeAttached();
  await expect(page.locator('[data-room-name="f1-store"]')).toHaveCount(0);
  await expect(page.locator('[data-pin="cold-1"]')).toBeVisible();
  await expect(page.getByRole('radio', { name: /Ground floor/ })).toBeChecked();
  await alarm.click();
  await expect(page.getByRole('radio', { name: /Ground floor/ })).toBeChecked();
});

test('the building stays in the picture while the menu beside it closes and opens', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en', { PublishedBuilding: () => tower() });
  await watchPainted(page);
  await towered(page);
  await page.getByRole('radio', { name: 'Stacked floors' }).click();
  await expectPainted(page);
  const width = () => page.locator('[data-testid=stack] canvas').evaluate((canvas) => canvas.clientWidth);
  const before = await width();
  const menu = page.getByRole('button', { name: /sidebar/i }).first();
  await menu.click();
  await expect.poll(width).toBeGreaterThan(before);
  await page.waitForTimeout(500);
  await expectPainted(page);
  await menu.click();
  await expect.poll(width).toBe(before);
  await expectPainted(page);
});

/** The radio group picks what the arrow focuses only while the key is down, so hold it until the floor is picked: a fixed time is too short on a busy machine. */
async function arrowTo(page: Page, key: string, floor: RegExp) {
  await page.keyboard.down(key);
  await expect(page.getByRole('radio', { name: floor })).toBeChecked();
  await page.keyboard.up(key);
}

test('floors are picked with the keyboard at 400 px, one picture at a time, and an alarm goes to its floor', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 400, 'en', { PublishedBuilding: () => tower() });
  const asked: string[] = [];
  await page.route('**/buildings/*/pictures/*', (route) => { asked.push(route.request().url()); return route.fallback(); });
  await towered(page);
  await expect(page.getByRole('radio', { name: /Ground floor/ })).toBeChecked();
  expect(asked).toHaveLength(1);
  await page.getByRole('radio', { name: /Ground floor/ }).focus();
  await arrowTo(page, 'ArrowLeft', /Basement/);
  await expect(page.locator('[data-pin]')).toHaveCount(1);
  await arrowTo(page, 'ArrowRight', /Ground floor/);
  await expect(page.getByRole('radio', { name: /Ground floor/ })).toBeFocused();
  await arrowTo(page, 'ArrowRight', /First floor/);
  await expect(page.getByRole('radio', { name: /First floor/ })).toBeFocused();
  await expect(page.locator('main polygon')).toHaveCount(3);

  await page.getByRole('radio', { name: /Ground floor/ }).click();
  await page.getByRole('region', { name: 'Active alarms' }).getByRole('button', { name: /Cold store temperature/ }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('radio', { name: /First floor/ })).toBeChecked();
  await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-pin="cold-1"]')).toBeInViewport();
});

/** A photo taken with the camera on its side: 400 by 300 as stored, red on the left, with the note to turn it a quarter clockwise. */
async function sidewaysPhoto(page: Page): Promise<Buffer> {
  const jpeg = Buffer.from(await page.evaluate(async () => {
    const canvas = new OffscreenCanvas(400, 300);
    const pen = canvas.getContext('2d')!;
    pen.fillStyle = '#00f'; pen.fillRect(0, 0, 400, 300);
    pen.fillStyle = '#f00'; pen.fillRect(0, 0, 200, 300);
    return [...new Uint8Array(await (await canvas.convertToBlob({ type: 'image/jpeg' })).arrayBuffer())];
  }));
  const note = Buffer.concat([Buffer.from('Exif\0\0MM\0*', 'latin1'), Buffer.from([0, 0, 0, 8, 0, 1, 1, 18, 0, 3, 0, 0, 0, 1, 0, 6, 0, 0, 0, 0, 0, 0])]);
  return Buffer.concat([jpeg.subarray(0, 2), Buffer.from([255, 225, 0, note.length + 2]), note, jpeg.subarray(2)]);
}

for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`floors in the editor in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language, { BuildingDraft: floorsDraft });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab').first().click();
  await page.getByRole('radio', { name: /First floor/ }).click();
  await expect(page.locator('#floor-elevation')).toHaveValue('4');
  await fullPageShot(page, shots, `floors-edit-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});

const wordsOf = (language: string) => JSON.parse(readFileSync(new URL(`../src/i18n/locales/${language}/buildings.json`, import.meta.url), 'utf8')) as Record<string, string>;
/** The invented building of the reader's own tests, with rooms beside it that cannot come in: without an outline, over the hall, and on no storey. */
const buildingFile = () => readFileSync(new URL('./import-frame/samples/mm-rotated.ifc', import.meta.url), 'utf8')
  .replace('(#50,#73)', '(#50,#73,#201,#202)')
  .replace('ENDSEC;\nEND-ISO', ["#201=IFCSPACE('2aaaaaaaaaaaaaaaaaaa02',$,'Lift shaft',$,$,#34,$,$,.ELEMENT.,.SPACE.,$);", "#202=IFCSPACE('2aaaaaaaaaaaaaaaaaaa03',$,'Hall gallery',$,$,#34,#49,$,.ELEMENT.,.SPACE.,$);",
    "#203=IFCSPACE('2aaaaaaaaaaaaaaaaaaa04',$,'Roof garden',$,$,#34,#49,$,.ELEMENT.,.SPACE.,$);", 'ENDSEC;\nEND-ISO'].join('\n'));
for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 390]) for (const theme of language === 'en' ? ['light', 'dark'] : ['light']) test(`rooms from a building file in ${language}, ${width}, ${theme}`, async ({ page, baseURL }) => {
  test.setTimeout(120_000); // four visits, each with a file to read
  const words = wordsOf(language);
  const shot = async (name: string) => { await fullPageShot(page, shots, `ifc-${name}-${language}-${width}-${theme}`); expect(await faults(page)).toEqual([]); };
  const choose = async (text: string) => {
    await page.goto(`${PLAN}/edit`);
    await page.getByRole('tab').first().click();
    await page.locator('input[accept=".ifc"]').setInputFiles({ name: 'juniper-house.ifc', mimeType: 'application/x-step', buffer: Buffer.from(text) });
  };
  let of: object = { ...draft, floors: [{ ...draft.floors[0], rooms: draft.floors[0].rooms.slice(0, 3) }] };
  let stored = '';
  let several = false;
  await serve(page, baseURL!, theme, width, language, { BuildingDraft: () => ({ buildingDraft: { ...drafted(of).buildingDraft, severalFloors: several } }), SaveBuildingDraft: ({ document }) => { stored = document as string; return { saveBuildingDraft: building }; } });
  await choose('not a building');
  await expect(page.getByText(words.ifcFailed)).toBeVisible();
  await shot('refused');
  await choose(buildingFile());
  await expect(page.getByRole('radio', { name: /^Ground/ })).toBeVisible();
  await shot('storeys');
  await page.getByRole('radio', { name: /^Ground/ }).click();
  // The first landmark by clicking in both drawings, the rest typed: a corner of the hall on the corner of the building.
  const canvas = (side: string) => page.getByRole('application', { name: words[`landmark_${side}`] });
  await canvas('file').click();
  await canvas('plan').click();
  await expect(page.getByRole('button', { name: words.landmark.replace('{{number}}', '2') })).toHaveAttribute('aria-pressed', 'true');
  // Two rooms lie in the same place. The one that can come in has its name there.
  await expect(canvas('file').getByText('Hall', { exact: true })).toBeVisible();
  await expect(canvas('file').getByText('Hall gallery')).toHaveCount(0);
  await shot('landmarks');
  const fields = page.getByRole('spinbutton');
  for (const [i, metres] of ['10', '5', '1', '1', '15.196', '8', '7.05', '1'].entries()) await fields.nth(i).fill(metres);
  await expect(page.getByRole('list', { name: words.ifcComing_other.replace('{{count}}', '2') })).toBeVisible();
  await shot('preview');
  await page.getByRole('button', { name: words.ifcAdd_other.replace('{{count}}', '2') }).click();
  await expect(page.getByRole('button', { name: /^Hall/ })).toBeVisible();
  await shot('added');
  of = empty;
  await page.reload();
  await choose(buildingFile());
  await page.getByRole('radio', { name: /^Ground/ }).click();
  await expect(page.getByText(words.landmarksPlain)).toBeVisible();
  await shot('empty-preview');
  // Saved, and then the file comes again: one room was renamed and one redrawn here, one is gone, and one has no outline now.
  const add = page.getByRole('button', { name: words.ifcAdd_other.replace('{{count}}', '2') });
  await add.click();
  await page.getByRole('button', { name: /^(Save|Speichern|Guardar|保存)$/ }).first().click();
  await expect.poll(() => stored).not.toBe('');
  const now = JSON.parse(stored) as typeof draft;
  const [hall, ell] = now.floors[0].rooms;
  const beside = (key: string, name: string, at: number) => ({ ...hall, key: `${hall.key.slice(0, -2)}${key}`, name, polygon: [[at, -6], [at + 3, -6], [at + 3, -3], [at, -3]] });
  now.floors[0].rooms = [{ ...hall, name: 'Foyer' }, { ...ell, polygon: ell.polygon.map(([x, y]) => [x, y + 0.2]) }, beside('02', 'Lift', 0), beside('ff', 'Old store', 4)] as typeof now.floors[0]['rooms'];
  now.floors[0].backdrop.heightPx += 700; // the lower two are on the paper too
  of = now;
  await page.reload();
  await choose(buildingFile());
  await page.getByRole('radio', { name: /^Ground/ }).click();
  for (const [i, metres] of ['10', '5', ...hall.polygon[0].map(String), '15.196', '8', ...hall.polygon[1].map(String)].entries()) await page.getByRole('spinbutton').nth(i).fill(metres);
  await expect(page.getByRole('checkbox')).toHaveCount(3);
  await page.getByRole('checkbox').nth(1).click();
  await shot('again');
  // Both storeys into an empty plan, the upper one drawn over the lower one.
  [of, several] = [empty, true];
  await page.reload();
  await choose(buildingFile());
  await page.getByRole('radio', { name: /^Ground/ }).click();
  await page.getByRole('checkbox', { name: 'First' }).click();
  await expect(page.getByText(words.landmarksShared)).toBeVisible();
  await expect(page.getByRole('button', { name: words.ifcAdd_other.replace('{{count}}', '3') })).toBeEnabled();
  await shot('several');
});
for (const [language, width] of [['en', 1440], ['de', 390]] as const) test(`what keeps a building file back in ${language}, ${width}`, async ({ page, baseURL }) => {
  test.setTimeout(120_000);
  const words = wordsOf(language);
  const shot = async (name: string) => { await fullPageShot(page, shots, `ifc-${name}-${language}-${width}-light`); expect(await faults(page)).toEqual([]); };
  const hex = (id: string) => [...id].reduce((all, digit) => all * 64n + BigInt('0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_$'.indexOf(digit)), 0n).toString(16).padStart(32, '0');
  const room = (id: string, name: string, x: number, y = 0) => ({ key: `ifc-${hex('0ccccccccccccccccccccc')}-${hex(`2aaaaaaaaaaaaaaaaaaa${id}`)}`, name, kind: 'ROOM', polygon: [[x, y], [x + 4, y], [x + 4, y + 3], [x, y + 3]] });
  const ground = (rooms: object[]) => ({ ...draft.floors[0], rooms });
  const up = (n: number, rooms: object[] = []) => ({ ...draft.floors[0], key: `up-${n}`, name: `Level ${n}`, short: String(n), order: n, z: n * 4, height: 3, rooms });
  let of: object = draft;
  await serve(page, baseURL!, 'light', width, language, { BuildingDraft: () => ({ buildingDraft: { ...drafted(of).buildingDraft, severalFloors: true } }) });
  const look = async (floors: object[], text = buildingFile()) => {
    of = { ...draft, schemaVersion: floors.length > 1 ? 2 : 1, floors };
    await page.goto(`${PLAN}/edit`);
    await page.getByRole('tab').first().click();
    await page.locator('input[accept=".ifc"]').setInputFiles({ name: 'juniper-house.ifc', mimeType: 'application/x-step', buffer: Buffer.from(text) });
    await page.getByRole('radio', { name: /^Ground/ }).click();
    for (const [i, metres] of ['10', '5', '1', '1', '15.196', '8', '7', '1'].entries()) await page.getByRole('spinbutton').nth(i).fill(metres);
  };
  const gone = [room('90', 'Office', 1, 8), room('91', 'Office', 8, 8)];
  await look([ground(gone)]);
  await page.getByRole('checkbox', { name: 'Office (2)' }).focus();
  await shot('numbered');
  await look([ground(gone)], buildingFile().replace("IFCSPACE('2aaaaaaaaaaaaaaaaaaa01'", "IFCSPACE('short'"));
  await expect(page.getByText(words.ifcUnsure)).toBeVisible();
  await shot('unsure');
  await look([ground(gone)], buildingFile().replace('ENDSEC;\nEND-ISO', "#901=IFCBUILDING('0ccccccccccccccccccccc',$,'Annex',$,$,#20,$,$,.ELEMENT.,$,$,$);\nENDSEC;\nEND-ISO"));
  await expect(page.getByText(words.ifcUnclear)).toBeVisible();
  await shot('unclear');
  await look([ground([]), up(1, [room('10', 'Loft', 1)]), up(2, [room('04', 'Roof garden', 1)])], buildingFile().replace('#80,(#101)', '#80,(#101,#203)'));
  await expect(page.getByRole('checkbox', { name: 'First' })).toBeDisabled();
  await expect(page.getByText(words.ifcSplit)).toBeVisible();
  await shot('split');
  await look([ground([]), ...Array.from({ length: 59 }, (_, i) => up(i + 2))]);
  await page.getByRole('checkbox', { name: 'First' }).click();
  await expect(page.getByText(words.ifcOver_floors)).toBeVisible();
  await shot('over');
});
for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 390]) test(`rooms in rules in ${language}, ${width}`, async ({ page, baseURL }) => {
  const words = wordsOf(language);
  let off = false;
  const shot = async (name: string) => { await fullPageShot(page, shots, `rules-${name}-${language}-${width}`); expect(await faults(page)).toEqual([]); };
  await serve(page, baseURL!, 'light', width, language, { ...ruled, BuildingDraft: () => drafted(reshaped), GeoFenceKinds: () => (off ? flatOnly() : ruled.GeoFenceKinds({})), RoomRules: () => ({ buildingDraft: { roomRules: !off } }) });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab', { name: words.rooms }).click();
  await expect(page.getByText(words.ruleOn).first()).toBeVisible();
  await shot('rooms');
  await page.getByRole('button', { name: words.publish, exact: true }).click();
  await expect(page.getByRole('dialog').getByRole('checkbox')).toHaveCount(2);
  await shot('publish');
  off = true;
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab', { name: words.rooms }).click();
  await expect(page.getByText(words.rulesOff)).toBeVisible();
  await shot('off');
  await openPage(page, `/geofences/${inRules[0][2]}`);
  await expect(page.getByText(words.fenceOwnedText)).toBeVisible();
  await expect(page.getByTestId('zone-plan')).toBeVisible();
  await shot('geofence');
});
for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 390]) test(`a moved frame and a plan that is switched off in ${language}, ${width}`, async ({ page, baseURL }) => {
  const words = wordsOf(language);
  let moved = false;
  let locked = false;
  const later = '2026-12-30T10:00:00Z';
  await serve(page, baseURL!, 'light', width, language, {
    ...ruled,
    BuildingByToken: () => ({ buildingsByToken: [{ ...building, updatedAt: moved ? later : building.updatedAt }] }),
    BuildingDraft: () => (locked ? drafted({ ...draft, schemaVersion: 3, equipment: [], pipes: [] }, later) : drafted(reshaped, moved ? later : undefined)),
    RoomRules: () => ({ buildingDraft: { roomRules: !locked } }),
    ReviewZone: () => ({ errors: [{ message: 'moved', extensions: { code: 'INVALID_VALUE', reason: 'FRAME_MOVED' } }] }),
    PreviewBuildingPublication: (variables) => (moved ? ruled.PreviewBuildingPublication(variables) : { errors: [{ message: 'the local frame moved', extensions: { code: 'INVALID_VALUE', reason: 'FRAME_MOVED' } }] }),
    RefreshBuildingFrame: () => { moved = true; return { refreshBuildingFrame: { updatedAt: later } }; },
  });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab', { name: words.rooms }).click();
  await page.locator('button[data-room]').filter({ hasText: words.ruleUse }).first().click();
  await expect(page.getByText(words.frameUseText)).toBeVisible();
  await fullPageShot(page, shots, `rules-moved-room-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
  await page.keyboard.press('Escape');
  const publish = page.getByRole('button', { name: words.publish, exact: true });
  await expect(publish).toBeEnabled();
  await publish.click();
  await expect(page.getByText(words.frameTitle)).toBeVisible();
  await fullPageShot(page, shots, `rules-moved-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
  await page.getByRole('button', { name: words.frameTake }).click();
  await expect(page.getByRole('dialog').getByRole('checkbox')).toHaveCount(2);
  locked = true;
  await openPage(page, `${PLAN}/edit`);
  await expect(page.getByText(words.rulesOff)).toBeVisible();
  await fullPageShot(page, shots, `rules-locked-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});
for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 390]) test(`a room in rules that is missing in the draft in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language, { ...ruled, ...missing });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab').nth(1).click();
  await expect(page.getByRole('tabpanel').getByRole('link')).toHaveCount(2);
  await page.getByRole('button', { name: wordsOf(language).publish, exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('Stairs, Second floor, laboratories and offices');
  await fullPageShot(page, shots, `rules-floors-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});

for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 390]) test(`equipment in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language, { BuildingDraft: linked, ...motors });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab').nth(2).click();
  await page.getByRole('button', { name: /^Air handler/ }).click();
  await page.locator('#equipment-floorHeight').fill('12');
  await fullPageShot(page, shots, `equipment-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});

for (const theme of ['light', 'dark']) test(`equipment is placed, moved and saved with the keyboard at 390 px, ${theme}`, async ({ page, baseURL }) => {
  let sent = '';
  await serve(page, baseURL!, theme, 390, 'en', { BuildingDraft: equipped, SaveBuildingDraft: ({ document }) => { sent = document as string; return { saveBuildingDraft: building }; } });
  await edit(page, 'Equipment');
  await page.getByRole('button', { name: 'Pump', exact: true }).press('Enter');
  const canvas = page.getByTestId('canvas');
  for (const key of ['ArrowDown', 'Enter']) await canvas.press(key);
  await expect(page.getByText(/^Pump 1 is in /)).toBeVisible();
  await page.getByRole('button', { name: 'Move on the drawing' }).press('Enter');
  for (const key of ['Shift+ArrowLeft', 'ArrowUp', 'Enter']) await canvas.press(key);
  await fullPageShot(page, shots, `equipment-placed-390-${theme}`);
  expect(await faults(page)).toEqual([]);
  // Enter on the drawing chooses what is under the cursor, and the list chooses the same.
  await page.getByRole('button', { name: /^Air handler/ }).press('Enter');
  await expect(page.locator('#equipment-label')).toHaveValue('Air handler');
  await canvas.press('Enter');
  await expect(page.locator('#equipment-label')).toHaveValue('Pump 1');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText(/^The draft is saved/)).toBeVisible();
  const { floors, equipment, pipes } = JSON.parse(sent);
  expect([floors.length, equipment.length, pipes.length]).toEqual([3, 5, 1]);
  expect(equipment[4].roomKey).toBe('plant');
});

const savedPipes = async (page: Page, sent: () => string) => {
  await page.getByRole('button', { name: 'Save' }).press('Enter');
  await expect(page.getByText(/^The draft is saved/)).toBeVisible();
  const { floors, equipment, pipes } = JSON.parse(sent());
  expect([floors.length, equipment.length, pipes.length]).toEqual([3, 4, 2]);
  return pipes[1];
};
for (const width of [1440, 390]) for (const theme of ['light', 'dark']) test(`a pipe with bends is made with the keyboard alone, ${width}, ${theme}`, async ({ page, baseURL }) => {
  let sent = '';
  await serve(page, baseURL!, theme, width, 'en', { BuildingDraft: linked, ...motors, SaveBuildingDraft: ({ document }) => { sent = document as string; return { saveBuildingDraft: building }; } });
  await edit(page, 'Equipment');
  await page.getByRole('button', { name: /^Air handler/ }).press('Enter');
  // It can be chosen once the metrics of the device are read. Until then it takes no focus, and a key goes to the button before it.
  const metric = page.getByRole('button', { name: 'Metric Choose a metric' });
  await expect(metric).toBeEnabled();
  await metric.press('Enter');
  for (const key of ['ArrowDown', 'ArrowDown', 'Enter']) await page.keyboard.press(key);
  await expect(page.getByRole('button', { name: /^Metric speed/ })).toBeVisible();
  await page.getByRole('button', { name: 'Pipe', exact: true }).press('Enter');
  const canvas = page.getByTestId('canvas');
  await canvas.focus();
  // The cursor starts in the middle of the picture, where no port is within reach.
  await canvas.press('Enter');
  await expect(page.locator('p[role=status]').last()).toHaveText(/^Click the inlet or outlet where the pipe starts/);
  const middle = async (part: Locator) => { const { x, y, width, height } = (await part.boundingBox())!; return [x + width / 2, y + height / 2]; };
  const port = await middle(page.locator('[data-mark="fan-1 in"] circle'));
  for (const [axis, back, on] of [[0, 'ArrowLeft', 'ArrowRight'], [1, 'ArrowUp', 'ArrowDown']] as const) {
    for (let left = 200; left > 0; left--) {
      const off = port[axis] - (await middle(page.getByTestId('cursor')))[axis];
      if (Math.abs(off) < 8) break;
      await canvas.press(off < 0 ? back : on);
    }
  }
  await canvas.press('Enter');
  await expect(page.getByText(/^The pipe starts here: Inlet of Air handler/)).toBeVisible();
  await fullPageShot(page, shots, `pipe-ports-${width}-${theme}`);
  await page.getByRole('combobox', { name: /^To/ }).press('Enter');
  await page.getByRole('option', { name: 'Inlet of Circulation pump of the heating circuit' }).press('Enter');
  for (const [right, ahead] of [['14', '9.5'], ['11', '9.5']]) {
    await page.getByRole('button', { name: 'Add bend' }).press('Enter');
    await page.getByRole('spinbutton', { name: /^Bend \d, metres to the right/ }).last().fill(right);
    await page.getByRole('spinbutton', { name: /^Bend \d, metres ahead/ }).last().fill(ahead);
  }
  await fullPageShot(page, shots, `pipe-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
  const { from, to, bends } = await savedPipes(page, () => sent);
  expect([from.equipmentKey, to, bends.map((bend: number[]) => bend.slice(0, 2))]).toEqual(['fan-1', { equipmentKey: 'pump-1', port: 'in' }, [[14, 9.5], [11, 9.5]]]);
});

test.describe('on a touch screen', () => {
  test.use({ hasTouch: true });
  test('a pipe with a bend is made with taps at 390 px', async ({ page, baseURL }) => {
    let sent = '';
    await serve(page, baseURL!, 'light', 390, 'en', { BuildingDraft: equipped, SaveBuildingDraft: ({ document }) => { sent = document as string; return { saveBuildingDraft: building }; } });
    await edit(page, 'Equipment');
    await page.getByRole('button', { name: 'Pipe', exact: true }).tap();
    const tap = async (port: string) => {
      const { x, y, width, height } = (await page.locator(`[data-mark="${port}"] circle`).boundingBox())!;
      await page.touchscreen.tap(x + width / 2, y + height / 2);
    };
    await page.getByTestId('canvas').scrollIntoViewIfNeeded();
    await tap('tank-1 in');
    await expect(page.getByText(/^The pipe starts here: Inlet of Buffer tank/)).toBeVisible();
    const inlet = (await page.locator('[data-mark="fan-1 in"] circle').boundingBox())!;
    await tap('fan-1 in');
    await expect(page.getByText('The pipe ends here: Inlet of Air handler.')).toBeVisible();
    await page.getByRole('button', { name: 'Add bend' }).tap();
    await page.getByTestId('canvas').scrollIntoViewIfNeeded();
    const now = (await page.getByTestId('canvas').boundingBox())!;
    await page.touchscreen.tap(inlet.x - 40, now.y + now.height * 0.85);
    await expect(page.getByText(/^Bend 1 set:/)).toBeVisible();
    const { from, to, bends } = await savedPipes(page, () => sent);
    expect([from, to, bends.length]).toEqual([{ equipmentKey: 'tank-1', port: 'in' }, { equipmentKey: 'fan-1', port: 'in' }, 1]);
  });
});

for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 390]) test(`a pipe in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language, { BuildingDraft: equipped });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab').nth(2).click();
  await page.getByRole('button', { name: /^Supply pipe/ }).click();
  await page.locator('#pipe-diameter').fill('2');
  await fullPageShot(page, shots, `pipe-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});

test('a photo is turned upright, drawn afresh as PNG and stored by its content', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en');
  let body: Buffer | null = null;
  let address = '';
  await page.route('**/buildings/*/pictures/*', (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    body = route.request().postDataBuffer();
    address = route.request().url();
    return route.fulfill({ json: { token: 'pic-2', sha256: 'x', widthPx: 300, heightPx: 400 } });
  });
  await page.goto(`${PLAN}/edit`);
  await page.getByRole('tab', { name: 'Picture and scale' }).click();
  await page.locator('input[accept^="image"]').setInputFiles({ name: 'floor.jpg', mimeType: 'image/jpeg', buffer: await sidewaysPhoto(page) });
  await expect(page.getByText('You have changes that are not saved.')).toBeVisible();
  const png = body!;
  expect(createHash('sha256').update(png).digest('hex')).toBe(address.split('/').pop());
  expect([png.readUInt32BE(16), png.readUInt32BE(20)]).toEqual([300, 400]);
  expect(png.includes('Exif')).toBe(false);
  const top = await page.evaluate(async (bytes) => {
    const picture = await createImageBitmap(new Blob([new Uint8Array(bytes)]));
    const pen = new OffscreenCanvas(1, 1).getContext('2d')!;
    pen.drawImage(picture, -150, -20);
    return [...pen.getImageData(0, 0, 1, 1).data];
  }, [...png]);
  expect(top[0]).toBeGreaterThan(200);
  expect(top[2]).toBeLessThan(60);
});

test('signing out with unsaved rooms asks once, and leaves only when told to', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en');
  await rename(page);
  const signOut = async () => { await page.locator('[data-shot="user-menu"]').click(); await page.getByRole('menuitem', { name: 'Sign out' }).click(); };
  await signOut();
  await page.getByRole('dialog', { name: 'Leave without saving?' }).getByRole('button', { name: 'Stay here' }).click();
  await expect(page.getByRole('textbox', { name: 'Name of the room' })).toHaveValue('Stairwell');
  await signOut();
  await page.getByRole('button', { name: 'Leave and lose changes' }).click();
  await expect(page.getByRole('textbox', { name: 'Name of the room' })).toBeHidden();
  await expect(page).not.toHaveURL(/juniper-house/);
  await expect(page.getByRole('dialog', { name: 'Leave without saving?' })).toBeHidden();
});

/** The rooms of two customers' areas on two floors, as the server gives them to a member limited to them. */
const customerView = (withheld = false) => ({ buildingView: { name: building.name, version: 'seen', positionWithheld: withheld, floors: [['plant', 'corridor', 'store'], ['switch']].map((keys, i) => ({
  number: i + 1,
  rooms: shapes.filter(([key]) => keys.includes(key)).map(([key, , corners]) => ({
    key, areaToken: key === 'corridor' ? null : key, outline: corners.map(([x, y]) => ({ x: x - corners[0][0], y: y - corners[0][1] })),
    devices: things.filter((d) => d[1] === key).map(([token, , , at]) => ({ token, position: withheld ? null : { x: at![0] - corners[0][0], y: at![1] - corners[0][1], z: 1 } })),
  })),
})) } });
async function asCustomer(page: Page, baseURL: string, theme: string, width: number, language: string, answer: unknown, more: typeof answers = {}) {
  await serve(page, baseURL, theme, width, language, {
    ...more,
    BuildingView: () => answer,
    AreaByToken: ({ tokens }) => ({ areasByToken: (tokens as string[]).map((token) => ({ token, name: shapes.find(([key]) => key === token)![1] })) }),
    DeviceNames: ({ tokens }) => ({ devicesByToken: (tokens as string[]).map((token) => ({ token, name: things.find((d) => d[0] === token)![2] })) }),
  });
  const [head, claims, tail] = sessionToken().split('.');
  const token = [head, Buffer.from(JSON.stringify({ ...JSON.parse(Buffer.from(claims, 'base64url').toString()), scp: ['customer:harbor'] })).toString('base64url'), tail].join('.');
  await page.addInitScript((accessToken) => localStorage.setItem('dc-auth', JSON.stringify({ accessToken, refreshToken: accessToken })), token);
  const asked: string[] = [];
  page.on('request', (request) => { if (request.url().endsWith('/graphql')) asked.push(/(?:query|mutation)\s+(\w+)/.exec(request.postDataJSON().query)![1]); });
  await openPage(page, PLAN);
  return asked;
}

for (const width of [1440, 390]) for (const theme of ['light', 'dark']) for (const [name, answer, says] of [
  ['rooms', customerView(), 'Each room is drawn by itself'], ['withheld', customerView(true), 'not where it stands'], ['none', { buildingView: null }, 'This building is not available.'],
] as const) test(`customer-${name} ${width} ${theme}`, async ({ page, baseURL }) => {
  if (theme === 'dark') test.skip(!shots, 'its layout is the light one');
  const asked = await asCustomer(page, baseURL!, theme, width, 'en', answer);
  await expect(page.getByText(says).first()).toBeVisible();
  await expect(page.locator('main polygon')).toHaveCount(name === 'none' ? 0 : 3);
  await expect(page.locator('[data-pin]')).toHaveCount(name === 'rooms' ? 7 : 0);
  if (name === 'rooms') await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-label', /9\.6/);
  await page.evaluate(() => document.fonts.ready);
  await fullPageShot(page, shots, `customer-${name}-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
  expect(asked.filter((op) => /^(Buildings?|BuildingByToken|PublishedBuilding|BuildingDraft|BuildingVersions|DeviceMetricVocabulary)$/.test(op))).toEqual([]);
});

for (const language of ['de', 'es', 'zh-CN']) test(`customer-withheld in ${language}, 390`, async ({ page, baseURL }) => {
  await asCustomer(page, baseURL!, 'light', 390, language, customerView(true));
  await expect(page.locator('main polygon')).toHaveCount(3);
  await fullPageShot(page, shots, `customer-withheld-${language}-390`);
  expect(await faults(page)).toEqual([]);
});

/** Trucks and tags by the position they report: in a room, too old by now, on another floor, and one for every reason to name no room. */
const NOW = '2026-12-29T08:06:00Z';
const moving = (rooms: [string, string, number, number, number, number][], limited = false): typeof answers => {
  const at = (seconds: number) => new Date(Date.parse(NOW) - seconds * 1000).toISOString();
  const rows = [
    ...rooms.map(([token, room, x, y, seconds, accuracy]) => ({ token, status: 'PLACED', room, position: { x, y }, accuracy, fixTime: at(seconds) })),
    ...(limited ? ['STALE', 'UNKNOWN', 'NO_FIX'] : ['STALE', 'FLOOR_UNKNOWN', 'ROOM_UNKNOWN', 'OUTSIDE', 'INVALID_FIX', 'NO_FIX']).map((status, i) => ({ token: `tag-2${i}`, status, room: null, position: null, accuracy: null, fixTime: status === 'NO_FIX' ? null : at(status === 'STALE' ? 7300 : status === 'INVALID_FIX' ? -900 : 95) })),
  ];
  const version = limited ? 'seen' : String(building.publishedVersion);
  const names: Record<string, string> = { 'truck-1': 'Forklift 1', 'truck-2': 'Pallet truck of the night shift', 'cart-7': 'Cart 7', 'cart-8': 'Cart 8' };
  return {
    DevicesToLocate: () => ({ devices: { results: rows.map(({ token }) => ({ token, name: names[token] ?? null })), pagination: { pageStart: 1, pageEnd: 500, totalRecords: limited ? rows.length : 1240 } } }),
    BuildingReportedPositions: ({ deviceTokens }) => ({ buildingReportedPositions: rows.filter(({ token }) => (deviceTokens as string[]).includes(token)).map((row) => ({ ...row, version })) }),
  };
};
for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 390]) for (const theme of ['light', 'dark']) {
  const mine = `${language}-${width}-${theme}`;
  test(`reported positions ${mine}`, async ({ page, baseURL }) => {
    if (theme === 'dark') test.skip(!shots, 'its layout is the light one');
    await page.clock.setFixedTime(NOW);
    await serve(page, baseURL!, theme, width, language, { PublishedBuilding: () => tower(), ...moving([['truck-1', 'plant', 11, 9, 20, 0.4], ['truck-2', 'battery', 3, 3, 130, 1.5], ['cart-7', 'store', 12, 2, 420, 0.8], ['cart-8', 'f1-store', 4, 4, 45, 0.5]]) });
    await openPage(page, PLAN);
    await expect(page.locator('[data-reported]')).toHaveCount(3);
    await expect(page.locator('[data-accuracy]')).toHaveCount(2);
    await expect(page.locator('[data-accuracy="truck-1"]')).toBeAttached();
    await expect(page.locator('[data-accuracy="truck-2"]')).toBeAttached();
    await expect(page.locator('[data-reported-mark=old]')).toHaveCount(2); // On the plan and in the list.
    await expect(page.locator('main image')).toBeVisible();
    // However long the name is, its age is inside the label.
    expect(await page.locator('[data-kept]').evaluateAll((all) => all.filter((kept) => kept.getBoundingClientRect().right > kept.closest('[data-label]')!.getBoundingClientRect().right).length)).toBe(0);
    await fullPageShot(page, shots, `reported-${mine}`);
    expect(await faults(page)).toEqual([]);
  });
  test(`reported positions for a customer ${mine}`, async ({ page, baseURL }) => {
    if (theme === 'dark') test.skip(!shots, 'its layout is the light one');
    await page.clock.setFixedTime(NOW);
    await asCustomer(page, baseURL!, theme, width, language, customerView(), moving([['truck-1', 'plant', 11, 9, 20, 0.4], ['cart-7', 'store', 12, 2, 420, 0.8]], true));
    await expect(page.locator('[data-reported]')).toHaveCount(2);
    await expect(page.locator('[data-accuracy]')).toHaveCount(1);
    await expect(page.locator('[data-accuracy="truck-1"]')).toBeAttached();
    await fullPageShot(page, shots, `reported-customer-${mine}`);
    expect(await faults(page)).toEqual([]);
  });
}

test('clicks on the accuracy circle reach the room, including in forced colours', async ({ page, baseURL }) => {
  await page.clock.setFixedTime(NOW);
  await serve(page, baseURL!, 'light', 1440, 'en', moving([['truck-2', 'battery', 3, 3, 20, 1.5]]));
  await page.goto(PLAN);
  const room = page.getByRole('button', { name: /^Battery room/ });
  const ring = page.locator('[data-accuracy="truck-2"]');
  await expect(ring).toBeVisible();
  await expect(room).toHaveAttribute('aria-pressed', 'false');

  for (const forcedColors of ['none', 'active'] as const) {
    await page.emulateMedia({ forcedColors });
    await ring.scrollIntoViewIfNeeded();
    // Hit the stroke itself, where the dashed line starts. A synthetic click
    // dispatched directly to the room would bypass browser hit testing.
    const edge = await ring.evaluate((layer) => {
      const [under, over] = layer.querySelectorAll('circle');
      const box = over.getBoundingClientRect();
      return {
        x: box.right, y: box.top + box.height / 2,
        background: getComputedStyle(under).stroke,
        foreground: getComputedStyle(over).stroke,
        hit: document.elementFromPoint(box.right, box.top + box.height / 2)?.getAttribute('data-room'),
      };
    });
    expect(edge.foreground).not.toBe('none');
    expect(edge.foreground).not.toBe(edge.background);
    expect(edge.hit).toBe('Battery room');
    await page.mouse.click(edge.x, edge.y);
    await expect(room).toHaveAttribute('aria-pressed', String(forcedColors === 'none'));
  }
});

test('a customer picks a floor, a room and a device with the keyboard at 390 px', async ({ page, baseURL }) => {
  await asCustomer(page, baseURL!, 'light', 390, 'en', customerView());
  await page.getByRole('radio', { name: 'Floor 1' }).focus();
  await arrowTo(page, 'ArrowRight', /^Floor 2$/);
  await expect(page.locator('[data-pin]')).toHaveCount(1);
  await page.keyboard.press('Tab');
  await expect(page.locator('[data-pin="meter-1"]')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('chosen-device')).toContainText('Switch room, Floor 2');
  await page.getByRole('button', { name: /Cold store temperature/ }).last().focus();
  await page.keyboard.press('Space');
  await expect(page.getByRole('radio', { name: /^Floor 1/ })).toBeChecked();
  await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-room-drawing]').filter({ has: page.locator('[data-pin="cold-1"]') })).toBeInViewport();
});

for (const on of [true, false]) test(`the sidebar ${on ? 'has' : 'has no'} entry for buildings when they are switched ${on ? 'on' : 'off'}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en', on ? {} : { BuildingsOn: () => refused('FEATURE_SWITCHED_OFF') });
  await openPage(page, '/geofences');
  await expect(page.locator('a[href="/local-frames"]')).toBeVisible();
  await expect(page.locator('a[href="/buildings"]')).toHaveCount(on ? 1 : 0);
});
