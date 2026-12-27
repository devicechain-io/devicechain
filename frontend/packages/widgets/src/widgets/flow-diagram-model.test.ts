// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementBucket } from '@devicechain/dashboards';
import { expect, it } from 'vitest';

import { flowAmount, flowEntries, flowExcess, flowLayout, flowNodes, type FlowAmount, type FlowEntry } from './flow-diagram-model';

const entry = (name: string, parent?: string) => ({ name, deviceToken: `d-${name}`, measurement: 'm', ...(parent ? { parent } : {}) });
const HOUR = 3_600_000;
// One value per given hour, in a window of ten hours read in one-hour buckets.
const amount = (reads: FlowEntry['reads'], values: Record<number, number | [number, number]>, count = 1) =>
  flowAmount(Object.entries(values).map(([hour, value]): MeasurementBucket => {
    const [min, max] = Array.isArray(value) ? value : [value, value];
    return { name: 'm', bucketStart: new Date(Number(hour) * HOUR).toISOString(), min, max, avg: (min + max) / 2, sum: ((min + max) / 2) * count, count };
  }), { measurement: 'm', reads }, 0, 10 * HOUR, 3600);
const every = (from: number, to: number, step: number, value: (hour: number) => number) => {
  const out: Record<number, number> = {};
  for (let hour = from; hour < to; hour += step) out[hour] = value(hour);
  return out;
};

it('reads the entries, with spaces trimmed and amounts to add up as the default', () => {
  expect(flowEntries([{ name: ' Main ', deviceToken: 'a', measurement: 'm', parent: ' ' }, { ...entry('b', 'Main'), reads: 'rate' }])).toEqual([
    { name: 'Main', deviceToken: 'a', measurement: 'm', parent: undefined, reads: 'amount' },
    { name: 'b', deviceToken: 'd-b', measurement: 'm', parent: 'Main', reads: 'rate' },
  ]);
  expect(flowEntries(undefined)).toEqual([]);
});

it.each([
  [[entry('a'), { name: 'b', deviceToken: 'x' }], { kind: 'incomplete', at: 2 }],
  [[entry('a'), entry('a')], { kind: 'duplicate', name: 'a' }],
  [[entry('a'), entry('b', 'c')], { kind: 'parent', name: 'b' }],
  [[entry('a', 'b'), entry('b', 'a')], { kind: 'cycle', name: 'a' }],
  [[entry('a'), entry('b', 'c'), entry('c', 'c')], { kind: 'cycle', name: 'c' }],
  [[entry('a'), entry('b', 'a'), entry('c', 'b'), entry('d', 'c'), entry('e', 'd')], { kind: 'deep', name: 'e' }],
  [Array.from({ length: 25 }, (_, i) => entry(`e${i}`)), { kind: 'many' }],
])('refuses entries that make no diagram', (entries, problem) => {
  expect(flowEntries(entries)).toEqual(problem);
});

it('adds up amounts, and holds a rate until the next reading', () => {
  expect(amount('amount', every(0, 10, 1, () => 5), 2)).toEqual({ amount: 100, covered: 1 });
  expect(amount('rate', every(0, 10, 1, () => 5))).toEqual({ amount: 50, covered: 1 });
  // A meter that reports every other hour runs in the hours between too.
  expect(amount('rate', every(1, 10, 2, () => 5))).toEqual({ amount: 50, covered: 1 });
});

it('takes a running total from its first to its last value', () => {
  expect(amount('total', every(0, 10, 1, (hour) => 100 + hour))).toEqual({ amount: 9, covered: 1 });
  expect(amount('total', { 3: [10, 14] }, 2).amount).toBe(4);
});

it('counts a long silence as time without readings, and adds nothing for it', () => {
  const read = amount('rate', { ...every(0, 4, 1, () => 5), 9: 5 });
  expect(read.covered).toBeCloseTo(0.5);
  expect(read.amount).toBeCloseTo(25);
  expect(amount('amount', every(5, 10, 1, () => 1)).covered).toBeCloseTo(0.5);
  expect(amount('amount', every(0, 5, 1, () => 1)).covered).toBeCloseTo(0.5);
});

it('gives no amount where the readings have none to give', () => {
  expect(amount('amount', {})).toEqual({ why: 'none', covered: 0 });
  expect(amount('total', { 4: 7 }).why).toBe('one');
  expect(amount('total', { ...every(0, 5, 1, (h) => 90 + h), ...every(5, 10, 1, (h) => h) }).why).toBe('reset');
  expect(amount('amount', every(0, 10, 1, () => -1)).why).toBe('negative');
});

const nodes = (amounts: Record<string, FlowAmount>, ...entries: FlowEntry[]) => flowNodes(entries, new Map(Object.entries(amounts)));
const full = (value: number): FlowAmount => ({ amount: value, covered: 1 });
const list = (...entries: ReturnType<typeof entry>[]) => flowEntries(entries) as FlowEntry[];

it('keeps what the parts do not explain as a flow of its own, after them', () => {
  const read = nodes({ main: full(100), a: full(30), a1: full(30), b: full(50) }, ...list(entry('b', 'main'), entry('a1', 'a'), entry('a', 'main'), entry('main')));
  expect(read.map(({ name, level, rest, amount: value }) => [name, level, rest === true, value])).toEqual([
    ['main', 0, false, 100], ['b', 1, false, 50], ['a', 1, false, 30], ['a1', 2, false, 30], ['main', 1, true, 20],
  ]);
  expect(read[4]!.incomplete).toBe(false);
  expect(flowExcess(read[0]!)).toBeUndefined();
});

it('does not know whether the rest is unaccounted when a part is missing or incomplete', () => {
  for (const part of [{ why: 'none', covered: 0 }, { amount: 10, covered: 0.6 }] as FlowAmount[]) {
    const read = nodes({ main: full(100), a: part }, ...list(entry('main'), entry('a', 'main')));
    expect(read.find(({ rest }) => rest)).toMatchObject({ incomplete: true, amount: 100 - (part.amount ?? 0) });
  }
});

it('says by how much the parts go beyond their parent, and changes no figure', () => {
  const read = nodes({ main: full(100), a: full(70), b: full(50) }, ...list(entry('main'), entry('a', 'main'), entry('b', 'main')));
  expect(flowExcess(read[0]!)).toBe(20);
  expect(read.map(({ amount: value }) => value)).toEqual([100, 70, 50]);
});

it('takes the dust of adding fractions for nothing', () => {
  const read = nodes({ main: full(0.3), a: full(0.1), b: full(0.2) }, ...list(entry('main'), entry('a', 'main'), entry('b', 'main')));
  expect(read).toHaveLength(3);
  expect(flowExcess(read[0]!)).toBeUndefined();
  const above = nodes({ main: full(0.8), a: full(0.1), b: full(0.7) }, ...list(entry('main'), entry('a', 'main'), entry('b', 'main')));
  expect(above).toHaveLength(3);
});

it('draws every amount at one scale and leaves each label its line', () => {
  const read = nodes({ main: full(100), a: full(60), b: full(1) }, ...list(entry('main'), entry('a', 'main'), entry('b', 'main')));
  const { boxes, height } = flowLayout(read, 300);
  const [main, a, b, rest] = boxes;
  expect(height).toBe(300);
  expect(a!.height / main!.height).toBeCloseTo(0.6);
  expect(b!.height / main!.height).toBeCloseTo(0.01);
  expect(rest!.fromY! + rest!.height).toBeCloseTo(main!.y + main!.height);
  expect(rest!.y - b!.y).toBeGreaterThanOrEqual(18);
  expect(Math.max(...boxes.map((box) => box.y + box.height))).toBeLessThanOrEqual(300.001);
  // More labels than fit make it taller, not illegible.
  expect(flowLayout(read, 10).height).toBeGreaterThanOrEqual(3 * 18);
});

it('places a diagram with nothing to draw', () => {
  const { boxes } = flowLayout(nodes({ main: { why: 'none', covered: 0 } }, ...list(entry('main'))), 100);
  expect(boxes[0]).toMatchObject({ y: 0, height: 0 });
});
