// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import '@/i18n/lazy/buildings';
import { act, cleanup, renderHook } from '@testing-library/react';
import i18n from 'i18next';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Reading, Readings } from './live';
import { equipmentText, lookOf, readEquipment, useLiveEquipment, type Binding, type PublishedEquipment } from './live-equipment';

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
    expect([full.fill, ...said(full)]).toEqual([0.25, 'running', '25 % full']);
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
