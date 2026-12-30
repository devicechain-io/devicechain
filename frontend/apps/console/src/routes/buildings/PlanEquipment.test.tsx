// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Equipment on the flat plan: where its outline lies, what its symbol says, and who gives way when it is close.
import '@/i18n/config';
import '@/i18n/lazy/buildings';
import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Alarm } from '@/lib/api/alarms';
import { plan } from './fixtures.testutil';
import type { Reading } from './live';
import { readEquipment, readPipe, type LiveEquipment, type LivePipe, type PublishedEquipment, type PublishedPipe } from './live-equipment';
import type { PlanDevice } from './plan-device';
import { PlanView } from './PlanView';
import { ART, TINY, placeSymbols, type DrawnEquipment } from './plan-symbols';
import type { Backdrop, Point } from './transform';

const time = '2026-12-29T08:00:00Z';
const now = Date.parse(time) + 60_000;
const [floor] = plan().floors;
type More = Partial<PublishedEquipment> & { value?: number | null; allowed?: boolean; at?: number; alarms?: Alarm[]; link?: Partial<PublishedEquipment['binding']> };
function piece(key: string, { value = 1, allowed = true, at = now, alarms, link, ...more }: More = {}): LiveEquipment {
  const body: PublishedEquipment = {
    key, label: key, kind: 'pump', floorKey: 'g', roomKey: 'plant', base: [5, 4, 0], yawDegrees: 0, size: [2, 1, 1],
    binding: { device: { token: 'plc' }, metricKey: 'speed', thresholds: [{ value: 90, level: 'critical' }], staleAfterSeconds: 180, ...link }, ...more,
  };
  return readEquipment(body, { allowed, now: at, alarms, readings: value === null ? [] : [{ id: 'r', name: 'speed', value, textValue: null, occurredTime: time } as unknown as Reading] });
}
const alarm = { token: 'a', alarmKey: 'too-warm', severity: 'CRITICAL', raisedTime: time } as Alarm;
const show = (equipment: LiveEquipment[], more: { backdrop?: Backdrop; devices?: PlanDevice[]; chosen?: string; pipes?: LivePipe[] } = {}) => {
  const said = { onRoom: vi.fn(), onEquipment: vi.fn() };
  render(<PlanView rooms={floor.rooms} devices={more.devices ?? []} equipment={equipment} pipes={more.pipes} picture={null} backdrop={more.backdrop} chosen={{ floor: 'g', equipment: more.chosen }} onDevice={() => {}} {...said} />);
  return said;
};
const symbol = (key: string) => document.querySelector<HTMLElement>(`[data-body="${key}"]`)!;
const art = (key: string) => symbol(key).querySelector<SVGElement>('svg[data-symbol]');
const sign = (key: string) => symbol(key).querySelector<HTMLElement>('[data-equipment-mark]')?.dataset.equipmentMark;
const outline = (key: string) => document.querySelector(`[data-footprint="${key}"] polygon`)!;
const corners = (element: Element) => element.getAttribute('points')!.split(' ').map((corner) => corner.split(',').map(Number) as [number, number]);

afterEach(cleanup);

it('an outline is turned once, together with the picture', () => {
  // The room of 10 by 8 metres gives the scale and the turn of what is drawn.
  const drawn = (backdrop?: Backdrop) => {
    show([piece('p', { yawDegrees: 30 })], { backdrop });
    const [o, right, , up] = corners(document.querySelector('[data-room="Plant room"]')!);
    const along = ([x, y]: Point) => {
      const [a, b, c, d] = [(right[0] - o[0]) / 10, (right[1] - o[1]) / 10, (up[0] - o[0]) / 8, (up[1] - o[1]) / 8];
      const det = a * d - b * c;
      return [((x - o[0]) * d - (y - o[1]) * c) / det, ((y - o[1]) * a - (x - o[0]) * b) / det];
    };
    const ring = corners(outline('p')).map(along);
    cleanup();
    return ring;
  };
  const [sin, cos] = [0.5, Math.sqrt(3) / 2];
  // 2 wide and 1 deep, 30 degrees clockwise.
  const want = [[-1, -0.5], [1, -0.5], [1, 0.5], [-1, 0.5]].map(([r, a]) => [5 + r * cos + a * sin, 4 - r * sin + a * cos]);
  for (const ring of [drawn(), drawn({ originX: 40, originY: 640, metresPerPixel: 0.02, turnDegrees: 50 })]) {
    ring.forEach(([x, y], i) => { expect(x).toBeCloseTo(want[i][0], 4); expect(y).toBeCloseTo(want[i][1], 4); });
  }
});

describe('the symbol', () => {
  it.each<[string, More, string, boolean]>([
    ['running', {}, 'running', false], ['stopped', { value: 0 }, 'stopped', false], ['at fault', { value: 95 }, 'fault', false],
    ['out of date', { at: now + 180_000 }, 'unknown', true], ['withheld', { allowed: false }, 'unknown', true], ['without a number', { value: null }, 'unknown', true],
    ['without a device', { link: { device: null } }, 'unknown', true], ['a tank without a scale', { kind: 'tank', value: 5 }, 'unknown', true],
  ])('%s is told by its form', (_name, more, look, dashed) => {
    show([piece('p', more)]);
    expect([art('p')!.dataset.state, sign('p')]).toEqual([look, look]);
    expect(art('p')!.dataset.symbol).toBe(more.kind ?? 'pump');
    expect(outline('p').hasAttribute('stroke-dasharray')).toBe(dashed);
    expect(art('p')!.hasAttribute('data-motion-on')).toBe(false);
  });

  it('shows how full a tank is, and nothing in one that is not known', () => {
    const level = (more: More) => { show([piece('t', { kind: 'tank', size: [2, 2, 2], link: { min: 0, max: 100, thresholds: [] }, ...more })]); const it = document.querySelector('[data-liquid]')?.getAttribute('height'); const said = document.querySelector('[data-label="body t"]')?.textContent; cleanup(); return [it && Number(it) / 76, said]; };
    expect(level({ value: 25 })).toEqual([0.25, '25% · t']);
    expect(level({ value: 25, at: now + 180_000 })).toEqual([undefined, 't']);
    expect(level({ value: 25, link: {} })).toEqual([undefined, 't']);
  });

  it('a tank carries no running or stopped mark: its level is what it says', () => {
    show([piece('t', { kind: 'tank', link: { min: 0, max: 100, thresholds: [] }, value: 63 }), piece('e', { kind: 'tank', link: { min: 0, max: 100, thresholds: [] }, value: 0, base: [2, 2, 0] })]);
    for (const key of ['t', 'e']) expect([sign(key), symbol(key).querySelector('[data-equipment-mark]')!.textContent]).toEqual(['level', '']);
  });

  it('keeps the mark of an active alarm beside a normal reading, and beside none', () => {
    show([piece('p', { alarms: [alarm] }), piece('q', { alarms: [alarm], allowed: false, base: [2, 2, 0] }), piece('r', { base: [8, 2, 0] })]);
    const marks = ['p', 'q', 'r'].map((key) => symbol(key).querySelector<HTMLElement>('[data-state-mark]')?.dataset.stateMark);
    expect(marks).toEqual(['alarm', 'alarm', undefined]);
    expect(sign('p')).toBe('running');
  });

  it('says everything in words', () => {
    show([piece('Feed pump', { value: 95 })]);
    expect(symbol('Feed pump').getAttribute('aria-label')).toBe('Feed pump, Pump, Plant room, Fault, speed 95');
  });
});

it('without a place nothing of it is drawn', () => {
  show([piece('p', { base: null })]);
  expect(document.querySelector('[data-body], [data-footprint], [data-label]')).toBeNull();
});

it('a click means the equipment at that place, else the room', () => {
  const { onRoom, onEquipment } = show([piece('p'), piece('small', { base: [5.5, 4, 0], size: [0.3, 0.3, 0.3] })]);
  const room = document.querySelector('[data-room="Plant room"]')!;
  const click = (key: string, beside = 0) => { const at = corners(outline(key)); fireEvent.click(room, { clientX: (at[0][0] + at[2][0]) / 2 + beside, clientY: (at[0][1] + at[2][1]) / 2 }); };
  click('small');
  expect(onEquipment.mock.lastCall![0].key).toBe('small');
  click('p', -20);
  expect(onEquipment.mock.lastCall![0].key).toBe('p');
  click('p', -120);
  expect(onEquipment).toHaveBeenCalledTimes(2);
  expect(onRoom).toHaveBeenCalledWith('plant');
});

it('a click on a small sign means what it stands for, also over the outline of something larger', () => {
  // The tank is nearest to every click and larger than the distance between the two.
  const { onEquipment } = show([piece('v', { kind: 'valve', base: [3, 4, 0], size: [0.3, 0.3, 0.3] }), piece('t', { kind: 'tank', base: [3.45, 4, 0], size: [0.8, 0.8, 1] })]);
  const { left, width } = symbol('v').style;
  expect(width).toBe(`${TINY}px`);
  const [ring] = [corners(outline('t'))];
  const x = parseFloat(left) + 6;
  expect(x).toBeGreaterThan(Math.min(...ring.map(([right]) => right)));
  fireEvent.click(document.querySelector('[data-room="Plant room"]')!, { clientX: x, clientY: parseFloat(symbol('v').style.top) });
  expect(onEquipment.mock.lastCall![0].key).toBe('v');
});

describe('close together', () => {
  const box = { width: 600, height: 400 };
  const room: Point[] = [[0, 0], [600, 0], [600, 400], [0, 400]];
  const at = (key: string, x: number, y: number, more: More = {}, side = 10): DrawnEquipment => ({
    body: piece(key, more) as DrawnEquipment['body'], room, side, middle: [x, y], ring: [[x - side / 2, y - side / 2], [x + side / 2, y - side / 2], [x + side / 2, y + side / 2], [x - side / 2, y + side / 2]],
  });
  const place = (drawn: DrawnEquipment[], pins: { left: number; top: number; width: number; height: number }[] = [], chosen?: string) => placeSymbols(drawn, pins, [...pins], box, chosen);
  const row = (more: Record<number, More> = {}) => Array.from({ length: 5 }, (_, i) => at(`v${i}`, 100 + i * 18, 100, more[i]));

  it('a row of small ones has a small sign each, and one at fault or chosen is larger', () => {
    expect([...place(row()).values()].map(({ size }) => size)).toEqual([TINY, TINY, TINY, TINY, TINY]);
    expect(place(row({ 2: { value: 95 } })).get('v2')).toEqual({ left: 136, top: 100, size: ART });
    expect(place(row({ 2: { alarms: [alarm] } })).get('v2')!.size).toBe(ART);
    const both = place(row({ 2: { value: 95 } }), [], 'v3');
    expect(both.get('v3')).toEqual({ left: 154, top: 100, size: ART });
    expect(both.get('v2')).not.toMatchObject({ left: 136, size: ART });
  });

  it('a full floor is laid out without going through every marker for every try', () => {
    let read = 0;
    const pins = Array.from({ length: 2000 }, (_, i) => ({ get left() { read++; return (i * 37) % 690; }, top: (i * 53) % 370, width: 30, height: 30 }));
    const drawn = Array.from({ length: 200 }, (_, i) => at(`v${i}`, (i * 71) % 600, (i * 43) % 400, i % 2 ? { value: 95 } : {}));
    place(drawn, pins);
    // Not even once for each piece and marker: only those close by count.
    expect(read).toBeLessThan(200 * 2000 / 2);
  });

  it('it goes beside a device marker on it, but into no other room', () => {
    const pin = { left: 85, top: 85, width: 30, height: 30 };
    const spot = place([at('p', 100, 100)], [pin]).get('p')!;
    expect(spot).toEqual({ left: 134, top: 100, size: ART });
    const narrow: Point[] = [[0, 0], [115, 0], [115, 400], [0, 400]];
    const { left } = place([{ ...at('p', 100, 100), room: narrow }], [pin]).get('p')!;
    expect(left).toBeLessThan(115);
  });
});

describe('a pipe', () => {
  const ends = (yawDegrees = 0) => [piece('a', { base: [2, 2, 0], size: [1, 1, 1] }), piece('b', { base: [8, 6, 0], size: [1, 1, 1], yawDegrees })];
  const pipe = (value: number | null, { at = now, ...more }: Partial<PublishedPipe> & { at?: number } = {}) => readPipe({
    key: 'p', label: 'Feed', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'a', port: 'out' }, to: { equipmentKey: 'b', port: 'in' }, bends: [[2, 4, 0.5], [2, 4, 2], [8, 4, 2]],
    binding: { device: { token: 'plc' }, metricKey: 'flow', thresholds: [{ value: 90, level: 'critical' }], staleAfterSeconds: 180 }, ...more,
  }, { allowed: true, now: at, readings: value === null ? [] : [{ id: 'f', name: 'flow', value, textValue: null, occurredTime: time } as unknown as Reading] });
  const run = () => document.querySelector<SVGGElement>('[data-pipe="p"]')!;
  const line = () => run().querySelectorAll('polyline')[1];
  const turns = () => [...run().querySelectorAll('[data-arrow]')].map((arrow) => Number(/rotate\((.+)\)/.exec(arrow.getAttribute('transform')!)![1]) % 360);
  const signTurn = () => symbol('p').querySelector<HTMLElement>('[data-equipment-mark] span')?.style.rotate;

  it('has arrows the way it flows, and the other way for reverse flow', () => {
    show(ends(), { pipes: [pipe(4)] });
    // Its long piece leads to the right.
    expect([turns().slice(0, 2), signTurn(), run().dataset.flow]).toEqual([[0, 0], '0deg', 'forward']);
    cleanup();
    show(ends(), { pipes: [pipe(-4)] });
    expect([turns().slice(0, 2), signTurn(), run().dataset.flow]).toEqual([[180, 180], '180deg', 'reverse']);
  });

  it.each([['stale', 4, now + 180_000, 'unknown', true], ['without a number', null, now, 'unknown', true], ['stopped', 0, now, 'stopped', false], ['at fault', 95, now, 'fault', false]] as const)('%s is told by its form', (_name, value, at, look, dashed) => {
    show(ends(), { pipes: [pipe(value, { at })] });
    expect([sign('p'), line().hasAttribute('stroke-dasharray')]).toEqual([look, dashed]);
    expect(turns().length > 0).toBe(look === 'fault');
  });

  it('ends where its equipment has the port, also when that is turned, and marks where it rises', () => {
    show(ends(90), { pipes: [pipe(4)] });
    const way = corners(line());
    // The port "in" is at the back: 90 degrees clockwise from behind is left.
    const [left, , , top] = corners(outline('b'));
    expect(way[4][0]).toBeCloseTo((left[0] + corners(outline('b'))[1][0]) / 2, 3);
    expect(way[4][0]).toBeLessThan(top[0]);
    expect(run().querySelectorAll('circle')).toHaveLength(1);
  });

  it('is chosen by a click on it or near it and with its button, but its equipment goes first where it stands', () => {
    const { onEquipment, onRoom } = show(ends(), { pipes: [pipe(4)] });
    const way = corners(line());
    const hit = run().querySelector('polyline:last-of-type')!;
    const [x, y] = [(way[2][0] + way[3][0]) / 2, way[2][1]];
    fireEvent.click(hit, { clientX: x, clientY: y + 8 });
    expect(onEquipment.mock.lastCall![0].key).toBe('p');
    fireEvent.click(hit, { clientX: way[0][0], clientY: way[0][1] + 4 });
    expect(onEquipment.mock.lastCall![0].key).toBe('a');
    fireEvent.click(symbol('p'));
    expect(onEquipment.mock.lastCall![0].key).toBe('p');
    expect(symbol('p').getAttribute('aria-label')).toBe('Feed, Pipe, a → b, Flowing, flow 4');
    fireEvent.click(document.querySelector('[data-room="Plant room"]')!, { clientX: x, clientY: y - 60 });
    expect(onRoom).toHaveBeenCalledWith('plant');
  });

  it('is not drawn at all when a place is withheld', () => {
    show(ends(), { pipes: [pipe(4, { bends: null })] });
    expect(document.querySelector('[data-pipe], [data-body="p"], [data-label="pipe p"]')).toBeNull();
    cleanup();
    show(ends().map((body) => ({ ...body, base: null })), { pipes: [pipe(4)] });
    expect(document.querySelector('[data-pipe], [data-body]')).toBeNull();
  });
});
