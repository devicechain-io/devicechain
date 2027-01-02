// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building in 3D with a floor picker, the flat plan and the list around it, on made-up buildings:
//
//   building-stack.html                  four floors with a basement and an alarm on floor 2
//   building-stack.html?size=limit       60 floors, 2,000 rooms and 2,000 devices, the most a building can hold
//   &equipment                           pumps, fans, valves and tanks in every state in the basement
//   &equipment=200                       as many as a building can hold, all on the ground floor, or on floor 30 with size=limit
//   &equipment=crowd                     a plant room where it stands close together, with devices on it
//   &pipes                               with &equipment: pipes between it, in every state; &pipes=100 with &equipment=200
//   &withheld                            the answer for someone who may not see where devices stand
//   &lang=de                             the language (default en)
//   &theme=dark                          dark; anything else is light
import '@/i18n/config';
import '@fontsource-variable/inter';
import '@/index.css';

import i18n from 'i18next';
import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { byElevation, settled, toDevice, toEquipment, toFloor, toRoom, type FloorSelection } from '@/routes/buildings/floor-selection';
import { FloorPicker } from '@/routes/buildings/FloorPicker';
import type { Kind, Pipe } from '@/routes/buildings/equipment';
import { readEquipment, readPipe, type Binding, type LiveEquipment, type LivePipe } from '@/routes/buildings/live-equipment';
import type { DeviceState } from '@/routes/buildings/live';
import type { PlanDevice } from '@/routes/buildings/plan-device';
import { PlanView } from '@/routes/buildings/PlanView';
import { holds } from '@/routes/buildings/rings';
import { RoomDeviceList } from '@/routes/buildings/RoomDeviceList';
import { FLAT, PlanViews, type Shown } from '@/routes/buildings/stack/PlanViews';

const query = new URLSearchParams(location.search);
const box = (x0: number, y0: number, x1: number, y1: number) => [[x0, y0], [x1, y0], [x1, y1], [x0, y1]].map(([x, y]) => ({ x, y }));
type Spot = [token: string, name: string, room: string, x: number, y: number, value: number | null, state?: DeviceState];

function juniperHouse() {
  const floor = (key: string, name: string, short: string, order: number, rooms: [string, string, ReturnType<typeof box>][]) =>
    ({ key, name, short, order, z: order * (order < 0 ? 6.8 : 3.4), height: order < 0 ? 6.8 : 3.4, picture: null, rooms: rooms.map(([room, label, polygon]) => ({ key: room, name: label, polygon, devices: [] as { token: string; name: string }[] })) });
  const floors = [
    floor('g', 'Ground floor', 'G', 0, [['lobby', 'Lobby', box(12, 0, 24, 8)], ['cafe', 'Café', box(0, 0, 12, 8)], ['hall-0', 'Hall', box(0, 8, 36, 11)], ['server', 'Server room', box(24, 0, 36, 8)], ['kitchen', 'Kitchen', box(0, 11, 14, 20)], ['stairs-0', 'Stairs', box(14, 11, 20, 20)], ['meeting', 'Meeting', box(20, 11, 36, 20)]]),
    floor('b', 'Basement', 'B1', -1, [['plant', 'Plant room', box(0, 0, 24, 11)], ['battery', 'Battery room', box(24, 0, 36, 11)], ['archive', 'Archive', box(0, 11, 14, 20)], ['stairs-b', 'Stairs', box(14, 11, 20, 20)], ['workshop', 'Workshop', box(20, 11, 36, 20)]]),
    floor('1', 'Floor 1', '1', 1, [['office', 'Open office', box(0, 0, 24, 8)], ['east', 'East office', box(24, 0, 36, 8)], ['hall-1', 'Hall', box(0, 8, 36, 11)], ['studio-1', 'Print room', box(0, 11, 14, 20)], ['stairs-1', 'Stairs', box(14, 11, 20, 20)],
      ['north', 'North office', [{ x: 20, y: 11 }, { x: 36, y: 11 }, { x: 36, y: 16 }, { x: 28, y: 20 }, { x: 20, y: 20 }]]]),
    floor('2', 'Floor 2', '2', 2, [['studio', 'Studio', box(0, 11, 14, 20)], ['stairs-2', 'Stairs', box(14, 11, 20, 20)], ['board', 'Board room', box(20, 11, 28, 20)], ['hall-2', 'Hall', box(0, 8, 28, 11)],
      ['cold', 'Cold store', box(16, 0, 28, 8)], ['lab', 'Lab', box(0, 0, 16, 8)]]),
  ];
  const spots: Spot[] = [
    ['studio-climate', 'Studio climate', 'studio', 6, 16, 21.2], ['lab-humidity', 'Lab humidity', 'lab', 6, 4, 45], ['cold-1', 'Cold store temperature', 'cold', 22, 4, 9.6, 'alarm'], ['cold-door', 'Cold store door', 'cold', 26, 7, 1, 'warning'], ['board-air', 'Board room air', 'board', 24, 16, 610],
    ['office-climate', 'Office climate', 'office', 5, 4, 22.4], ['office-air', 'Office air', 'office', 16, 5, 1180, 'warning'], ['east-climate', 'East climate', 'east', 30, 4, 21.9], ['printer', 'Printer', 'studio-1', 6, 16, null],
    ['fridge', 'Café fridge', 'cafe', 4, 4, 3.8], ['door', 'Entrance', 'lobby', 18, 1.5, 1], ['racks', 'Server racks', 'server', 30, 4, 24.1], ['leak', 'Kitchen leak', 'kitchen', 5, 14, 0],
    ['pump-1', 'Pump 1', 'plant', 8, 7, 3.2], ['pump-2', 'Pump 2', 'plant', 8, 3, null], ['tank', 'Buffer tank', 'plant', 3, 5, 72], ['charger', 'Battery', 'battery', 30, 5, 87],
  ];
  return { floors, spots };
}

function atTheLimit(): ReturnType<typeof juniperHouse> {
  const spots: Spot[] = [];
  const floors = Array.from({ length: 60 }, (_, f) => ({
    key: `f${f}`, name: `Floor ${f}`, short: String(f), order: f, z: f * 3.2, height: 3.2, picture: null,
    rooms: Array.from({ length: f < 20 ? 34 : 33 }, (_, r) => {
      const [x, y] = [(r % 9) * 6, Math.floor(r / 9) * 8];
      // 24 corners each: about what a drawing of one megabyte leaves for a room.
      const ring = [...Array.from({ length: 11 }, (_, i) => ({ x: x + i * 0.6, y: y + (i % 2) * 0.2 })), { x: x + 6, y: y }, { x: x + 6, y: y + 8 },
        ...Array.from({ length: 10 }, (_, i) => ({ x: x + 6 - (i + 1) * 0.55, y: y + 8 + (i % 2 ? 0 : -0.2) })), { x, y: y + 8 }];
      if (spots.length < 2000) spots.push([`d${f}-${r}`, `Sensor ${f}.${r}`, `r${f}-${r}`, x + 3, y + 4, r, r === 7 && f % 6 === 0 ? 'alarm' : 'reporting']);
      return { key: `r${f}-${r}`, name: `Room ${f}.${r}`, polygon: ring, devices: [] as { token: string; name: string }[] };
    }),
  }));
  return { floors, spots };
}

const large = query.get('size') === 'limit';
const { floors: drawn, spots } = large ? atTheLimit() : juniperHouse();
// As the page has them: from the lowest up.
const floors = byElevation(drawn);
const withheld = query.has('withheld');
const floorOf = new Map(floors.flatMap(({ key, rooms }) => rooms.map((room) => [room.key, key] as const)));
const time = '2026-12-29T08:05:00Z';
const devices: PlanDevice[] = [
  ...spots.map(([token, name, room, x, y, value, state]): PlanDevice => ({
    token, name, room, floor: floorOf.get(room)!, point: withheld ? null : { x, y, z: 1 }, unread: false,
    alarms: state === 'alarm' || state === 'warning' ? [{ token: `${token}-1`, alarmKey: 'out-of-range', severity: state === 'alarm' ? 'CRITICAL' : 'WARNING', raisedTime: time } as never] : [],
    readings: value === null ? [] : [{ id: token, name: 'value', value, textValue: null, occurredTime: time } as never],
    state: state ?? (value === null ? 'silent' : 'reporting'),
  })),
];
if (!large) devices.push({ token: 'tag-12', name: 'Tool tag 12', room: null, floor: null, point: null, alarms: [], readings: [], unread: false, state: 'silent' });

/** Kind, name, place, turn, size, value, and what is special about it. */
type Piece = [kind: Kind, label: string, x: number, y: number, yaw: number, size: [number, number, number], value: number | null, more?: Partial<Binding> & { old?: true; alarm?: true }];
const PLANT: Piece[] = [
  ['pump', 'Feed pump', 4, 8.4, 0, [1.4, 2, 1.4], 1], ['pump', 'Return pump', 8, 8.4, 0, [1.4, 2, 1.4], 0], ['pump', 'Booster pump', 12, 8.4, 90, [1.4, 2, 1.4], 98, { thresholds: [{ value: 90, level: 'critical' }] }],
  ['fan', 'Supply fan', 4, 4.8, 0, [1.8, 1.8, 1.4], 1, { alarm: true }], ['fan', 'Exhaust fan', 8, 4.8, 30, [1.8, 1.8, 1.4], 1, { old: true }],
  ['valve', 'Main valve', 12, 4.8, 0, [1, 1.8, 1.3], 1], ['valve', 'Drain valve', 16, 4.8, 45, [1, 1.8, 1.3], 0],
  ['tank', 'Buffer tank', 16.5, 8.4, 0, [2.2, 2.2, 3], 72, { min: 0, max: 100 }], ['tank', 'Fuel tank', 20.5, 8.4, 0, [2.2, 2.2, 3], 40], ['tank', 'Spare tank', 20.5, 4.8, 0, [2.2, 2.2, 3], null, { device: null }],
];
const KINDS_ALL: Kind[] = ['pump', 'fan', 'valve', 'tank'];
const wanted = query.get('equipment');
// Real sizes, side by side: too close for a symbol and a name each.
const CROWD: Piece[] = [
  ...Array.from({ length: 8 }, (_, i): Piece => ['pump', `Pump P-${i + 1}`, 1.2 + i * 1.3, 9, i === 5 ? 90 : 0, [0.6, 1, 0.6], i === 2 ? 98 : i % 3, { thresholds: [{ value: 90, level: 'critical' }], ...(i === 6 && { old: true }) }]),
  ...Array.from({ length: 14 }, (_, i): Piece => ['valve', `Valve V-${i + 1}`, 1 + i * 0.7, 6.6, 0, [0.3, 0.3, 0.4], i % 2, i === 9 ? { device: null } : {}]),
  ...Array.from({ length: 5 }, (_, i): Piece => ['tank', `Tank T-${i + 1}`, 13 + i * 2.2, 8.6, 0, [1.8, 1.8, 2.4], i * 25, i === 4 ? {} : { min: 0, max: 100 }]),
  ['fan', 'Air handler', 15, 3.6, 30, [3, 2, 2], 1], ['fan', 'Extract fan', 20, 3.6, 0, [1.4, 1.4, 1.4], 0],
];
// Keep the whole plant on the chosen floor of the tower. A phone omits equipment
// on every other floor. Eight units fit in each 6 by 8 metre room, in four pairs.
function unit(i: number): [string, string, Piece] {
  const pair = Math.floor(i / 2);
  const kind = KINDS_ALL[pair % KINDS_ALL.length];
  const room = Math.floor(i / 8);
  const floor = large ? floors[30].key : 'g';
  const x = large ? (room % 9) * 6 + 1.5 + (i % 2) * 3 : 0.7 + (pair % 20) * 1.75;
  const y = large ? Math.floor(room / 9) * 8 + 1 + (pair % 4) * 2 : 0.8 + Math.floor(pair / 20) * 3.9;
  return [floor, '', [kind, `Unit ${i}`, x, y, (i * 37) % 360, [1, 1, 1.4], i % 7, { min: 0, max: 7 }]];
}
const pieces: [string, string, Piece][] = wanted === null ? [] : wanted === '' || wanted === 'crowd' ? (wanted ? CROWD : PLANT).map((piece) => ['b', 'plant', piece])
  : Array.from({ length: Number(wanted) }, (_, i) => unit(i));
const now = Date.parse(time) + 30_000;
const equipment: LiveEquipment[] = pieces.map(([floorKey, roomKey, [kind, label, x, y, yawDegrees, size, value, { old, alarm, ...more } = {}]], i) => readEquipment({
  key: `eq-${i}`, label, kind, floorKey, base: withheld ? null : [x, y, 0], yawDegrees, size,
  roomKey: roomKey || floors.find(({ key }) => key === floorKey)!.rooms.find(({ polygon }) => holds(polygon.map((p): [number, number] => [p.x, p.y]), [x, y]))!.key,
  binding: { device: { token: `plc-${i}` }, metricKey: 'state', thresholds: [], staleAfterSeconds: 180, ...more },
}, { allowed: true, now, alarms: alarm && [{ token: `eq-${i}-1`, alarmKey: 'filter-blocked', severity: 'CRITICAL', raisedTime: time } as never], readings: value === null ? [] : [{ id: String(i), name: 'state', value, textValue: null, occurredTime: old ? '2026-12-29T07:00:00Z' : time } as never] }));

/** Name, ends, bends, and what flows. */
type Run = [label: string, from: number, to: number, bends: [number, number, number][], value: number, more?: { out?: 'in'; into?: 'out'; old?: true }];
const RUNS: Run[] = [
  ['Feed line', 0, 7, [[4, 10.3, 0.7], [4, 10.3, 3.8], [16.5, 10.3, 3.8], [16.5, 8.4, 3.8]], 3.2],
  ['Return line', 5, 1, [[12, 6.6, 0.65], [8, 6.6, 0.65]], -2.4],
  ['Booster line', 2, 7, [[14, 8.4, 0.7], [14, 9.8, 0.7], [16.5, 9.8, 0.7]], 98, { into: 'out' }],
  ['Fuel line', 8, 9, [[20.5, 10, 1.5], [22.8, 10, 1.5], [22.8, 10, 3.8], [22.8, 4.8, 3.8], [20.5, 4.8, 3.8]], 2, { old: true }],
  ['Drain line', 6, 5, [[15.36, 2.4, 0.65], [12, 2.4, 0.65]], 0, { out: 'in' }],
];
// Ten straight pieces each, a thousand in all: from one unit to the next on its floor.
const many = (count: number): Run[] => Array.from({ length: count }, (_, i) => {
  const from = large ? 2 * i : i;
  const to = large ? from + 1 : from + 2;
  const [[x0, y0], [x1, y1]] = [pieces[from][2], pieces[to][2]].map((piece) => [piece[2], piece[3]]);
  return [`Line ${i}`, from, to, Array.from({ length: 9 }, (_v, k) => [x0 + ((x1 - x0) * k) / 8, y0 + ((y1 - y0) * k) / 8 + 0.9 + (k % 2) * 0.4, 1.6 + (k % 3) * 0.4]), [3, -3, 0, 98][i % 4], i % 5 === 4 ? { old: true } : {}];
});
const pipes: LivePipe[] = !query.has('pipes') ? [] : (query.get('pipes') ? many(Number(query.get('pipes'))) : RUNS).map(([label, from, to, bends, value, { out, into, old } = {}], i) => readPipe({
  key: `pipe-${i}`, label, floorKey: pieces[from][0], diameter: 0.2, bends: withheld ? null : bends as Pipe['bends'],
  from: { equipmentKey: `eq-${from}`, port: out ?? 'out' }, to: { equipmentKey: `eq-${to}`, port: into ?? 'in' },
  binding: { device: { token: `flow-${i}` }, metricKey: 'flow', thresholds: [{ value: 90, level: 'critical' }], staleAfterSeconds: 180 },
}, { allowed: true, now, readings: [{ id: `f${i}`, name: 'flow', value, unit: 'l/s', textValue: null, occurredTime: old ? '2026-12-29T07:00:00Z' : time } as never] }));

const top = floors[floors.length - 1];

function Page() {
  const [chosen, choose] = useState<FloorSelection>(() => settled(null, floors));
  const [plan, readAgain] = useState(floors);
  // What a poll does: the same plan as new objects.
  Object.assign(window, {
    readAgain: () => readAgain(structuredClone(floors)),
    // A new version with one more floor on top.
    addFloor: () => readAgain([...floors, { ...top, rooms: top.rooms.map((room) => ({ ...room, key: `${room.key}-3` })), key: '3', name: 'Floor 3', short: '3', order: 3, z: 10.2 }]),
  });
  const floor = plan.find(({ key }) => key === chosen.floor)!;
  const [view, show] = useState<Shown>(FLAT);
  return (
    <main className="space-y-4 bg-background p-4 text-foreground" data-chosen={[chosen.floor, chosen.room, chosen.device ?? chosen.equipment].join('/')}
      data-rooms={floorOf.size} data-devices={devices.length}>
      <h1 className="text-lg font-semibold">Juniper House</h1>
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_23rem]">
        <div className="min-w-0">
          <FloorPicker floors={plan} value={floor.key} onChange={(key) => choose(toFloor(key))} />
          <PlanViews shown={view} onShow={show} floors={plan} devices={devices} equipment={equipment} pipes={pipes} chosen={chosen} onSelect={choose}>
            <PlanView rooms={floor.rooms} devices={devices.filter((d) => d.floor === floor.key)} equipment={equipment.filter((e) => e.floorKey === floor.key)} pipes={pipes.filter((p) => p.floorKey === floor.key)} picture={null} backdrop={null} chosen={chosen}
              onRoom={(room) => choose(toRoom(chosen, floor.key, room))} onDevice={(device) => choose(toDevice(chosen, device))} onEquipment={(body) => choose(toEquipment(chosen, body))} />
          </PlanViews>
        </div>
        <RoomDeviceList floors={plan} devices={devices} equipment={equipment} pipes={pipes} chosen={chosen} onChoose={choose} />
      </div>
    </main>
  );
}

document.documentElement.classList.toggle('dark', query.get('theme') === 'dark');
void i18n.changeLanguage(query.get('lang') ?? 'en').then(() => createRoot(document.getElementById('root')!).render(<MemoryRouter><Page /></MemoryRouter>));
