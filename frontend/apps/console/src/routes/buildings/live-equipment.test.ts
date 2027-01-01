// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import '@/i18n/lazy/buildings';
import { act, cleanup, renderHook } from '@testing-library/react';
import i18n from 'i18next';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { portPlace, type Equipment } from './equipment';
import type { Reading, Readings } from './live';
import { equipmentText, lookOf, pipePath, readEquipment, readPipe, useLiveEquipment, useLivePipes, type Binding, type PublishedEquipment, type PublishedPipe } from './live-equipment';
import { tagTexts } from './plan-symbols';

const at = '2026-12-29T08:00:00Z';
const now = Date.parse(at) + 60_000;
const reading = (name: string, value: number | null, occurredTime = at) => ({ id: name, name, value, textValue: value === null ? 'on' : null, occurredTime }) as Reading;
const body = (kind: PublishedEquipment['kind'], binding: Partial<Binding> = {}): PublishedEquipment => ({
  key: 'e', label: 'P-101', kind, floorKey: 'g', roomKey: 'plant', base: [1, 2, 0], yawDegrees: 0, size: [1, 1, 1],
  binding: { device: { token: 'plc' }, metricKey: 'speed', thresholds: [], staleAfterSeconds: 180, ...binding },
});
const read = (it: PublishedEquipment, readings: Reading[] | 'failed' | undefined, more = {}) => readEquipment(it, { readings, allowed: true, now, ...more });
const said = (live: ReturnType<typeof read>) => [live.state, equipmentText(live, i18n.getFixedT('en', 'buildings'))];

afterEach(() => { cleanup(); vi.useRealTimers(); });

describe('what equipment does', () => {
  it('follows the linked metric alone, by the rules of the dashboard symbols', () => {
    expect(said(read(body('pump'), [reading('power', 9), reading('speed', 0)]))).toEqual(['stopped', 'Stopped']);
    expect(said(read(body('valve'), [reading('speed', 1)]))).toEqual(['running', 'Open']);
    expect(said(read(body('fan', { onAt: 20 }), [reading('speed', 19)]))).toEqual(['stopped', 'Stopped']);
    expect(said(read(body('pump', { thresholds: [{ value: 90, level: 'critical' }] }), [reading('speed', 95)]))).toEqual(['fault', 'Fault']);
    expect(said(read(body('pump'), [reading('Speed', 1)]))).toEqual(['unknown', 'No numeric reading']);
  });

  it('claims nothing without a number that speaks for now, and says why', () => {
    expect(said(read(body('pump', { device: null }), [reading('speed', 1)]))).toEqual(['unknown', 'No device linked']);
    expect(said(read(body('pump'), [reading('speed', 1)], { allowed: false }))).toEqual(['unknown', 'Reading withheld']);
    expect(said(read(body('pump'), undefined))).toEqual(['unknown', 'Not read']);
    expect(said(read(body('pump'), 'failed'))).toEqual(['unknown', 'Reading could not be read']);
    expect(said(read(body('pump'), [reading('speed', null)]))).toEqual(['unknown', 'No numeric reading']);
    expect(said(read(body('pump'), [reading('speed', 1, '2026-12-29T08:05:00Z')]))).toEqual(['unknown', 'Reading is dated in the future']);
    const [state, text] = said(read(body('pump', { staleAfterSeconds: 60 }), [reading('speed', 1)]));
    expect([state, text.startsWith('Out of date, last reading ')]).toEqual(['unknown', true]);
  });

  it('a tank shows its level, and says so when it has no scale', () => {
    const full = read(body('tank', { min: 100, max: 300 }), [reading('speed', 150)]);
    expect([full.fill, ...said(full)]).toEqual([0.25, 'running', '25% full']);
    // The same spacing as beside its symbol, where the language writes the percentage.
    expect(tagTexts(full)[1]).toBe('25%');
    expect(read(body('tank', { min: 0, max: 10 }), [reading('speed', 50)]).fill).toBe(1);
    const bare = read(body('tank'), [reading('speed', 5)]);
    expect([bare.fill, lookOf(bare), said(bare)[1]]).toEqual([undefined, 'unknown', 'No scale: minimum and maximum are not set']);
  });
});

it('a reading becomes too old by itself, without another answer of the server', () => {
  vi.useFakeTimers({ now });
  const equipment = [body('pump')];
  const readings: Readings = new Map([['plc', [reading('speed', 1)]]]);
  const { result } = renderHook(() => useLiveEquipment(equipment, readings, true, undefined));
  expect(result.current[0].state).toBe('running');
  act(() => { vi.advanceTimersByTime(119_000); });
  expect(result.current[0].state).toBe('running');
  act(() => { vi.advanceTimersByTime(1_100); });
  expect([result.current[0].state, result.current[0].gap]).toEqual(['unknown', 'stale']);
  expect(vi.getTimerCount()).toBe(0);
});

describe('a pipe', () => {
  const pipe = (binding: Partial<Binding> = {}, more: Partial<PublishedPipe> = {}): PublishedPipe => ({
    key: 'p', label: 'Feed', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'a', port: 'out' }, to: { equipmentKey: 'b', port: 'in' }, bends: [[3, 9, 1]],
    binding: { device: { token: 'plc' }, metricKey: 'flow', thresholds: [], staleAfterSeconds: 180, ...binding }, ...more,
  });
  const flows = (value: number | null, binding?: Partial<Binding>, more = {}) => {
    const live = readPipe(pipe(binding), { readings: [reading('flow', value)], allowed: true, now, ...more });
    return [live.state, live.flow, equipmentText(live, i18n.getFixedT('en', 'buildings'))];
  };

  it('flows forwards, in reverse below zero, or not at all', () => {
    expect(flows(4)).toEqual(['running', 'forward', 'Flowing']);
    expect(flows(-4)).toEqual(['running', 'reverse', 'Flowing in reverse']);
    expect(flows(0.5)).toEqual(['stopped', 'none', 'No flow']);
    expect(flows(-0.5)).toEqual(['stopped', 'none', 'No flow']);
  });

  it('is at fault by the signed value, and still says which way it flows', () => {
    const thresholds = [{ value: 90, level: 'critical' as const }];
    expect(flows(95, { thresholds })).toEqual(['fault', 'forward', 'Fault · Flowing']);
    expect(flows(-95, { thresholds })).toEqual(['running', 'reverse', 'Flowing in reverse']);
  });

  it('shows no flow for a stale, future, missing or withheld reading, and says why', () => {
    expect(flows(4, {}, { now: now + 180_000 }).slice(0, 2)).toEqual(['unknown', 'none']);
    expect(flows(4, {}, { now: now + 180_000 })[2]).toMatch(/^Out of date/);
    expect(flows(4, {}, { now: now - 300_000 })).toEqual(['unknown', 'none', 'Reading is dated in the future']);
    expect(flows(null)).toEqual(['unknown', 'none', 'No numeric reading']);
    expect(flows(4, {}, { allowed: false })).toEqual(['unknown', 'none', 'Reading withheld']);
    expect(flows(4, { device: null })).toEqual(['unknown', 'none', 'No device linked']);
  });

  it('stops to flow by itself when its reading becomes too old', () => {
    vi.useFakeTimers({ now });
    const [pipes, readings]: [PublishedPipe[], Readings] = [[pipe()], new Map([['plc', [reading('flow', -4)]]])];
    const { result } = renderHook(() => useLivePipes(pipes, readings, true, undefined));
    expect(result.current[0].flow).toBe('reverse');
    act(() => { vi.advanceTimersByTime(120_100); });
    expect([result.current[0].flow, result.current[0].gap]).toEqual(['none', 'stale']);
  });

  it('ends at the ports of its equipment, also when that is turned', () => {
    const [a, b] = [{ ...body('pump'), key: 'a' }, { ...body('pump'), key: 'b', base: [8, 2, 0] as const }];
    expect(pipePath(pipe(), [a, b])).toEqual([[1, 2.5, 0.5], [3, 9, 1], [8, 1.5, 0.5]]);
    const turned = { ...b, yawDegrees: 90 };
    expect(pipePath(pipe(), [a, turned])).toEqual([[1, 2.5, 0.5], [3, 9, 1], [7.5, 2, 0.5]]);
    expect(pipePath(pipe(), [a, turned])![2]).toEqual(portPlace(turned as unknown as Equipment, 'in'));
  });

  it('has no way at all when any part of it is withheld', () => {
    const [a, b] = [{ ...body('pump'), key: 'a' }, { ...body('pump'), key: 'b' }];
    expect(pipePath(pipe(), [a, { ...b, base: null }])).toBeNull();
    expect(pipePath(pipe({}, { bends: null }), [a, b])).toBeNull();
    expect(pipePath(pipe({}, { from: null }), [a, b])).toBeNull();
    expect(pipePath(pipe({}, { to: null }), [a, b])).toBeNull();
    expect(pipePath(pipe(), [a])).toBeNull();
  });
});
