// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { cellBounds, checkHeat, heatStep, startingArea, stepLimits, type HeatArea } from './heat';

const placement = { latitude: 40, longitude: -74, elevationMeters: 3, yawDegrees: 10 };
const area: HeatArea = { minX: '-5', maxX: '5', minY: '0', maxY: '8', minZ: '0', maxZ: '4', cell: '3' };
const ask = { devices: ['a'], from: '2026-12-10T08:00', to: '2026-12-10T09:00', area, placement };

describe('the question of a heat map', () => {
  it('starts around a stored shape in whole squares', () => {
    expect(startingArea({ minX: -12.3, maxX: 22.5, minY: -8, maxY: 19.25, minZ: 0, maxZ: 7.5 }))
      .toEqual({ minX: '-14', maxX: '24', minY: '-8', maxY: '20', minZ: '0', maxZ: '7.5', cell: '2' });
    // The heights have no honest default, so they are left to the person.
    expect(startingArea()).toMatchObject({ minZ: '', maxZ: '' });
  });

  it('names the first thing missing, within the server\'s limits', () => {
    expect(checkHeat({ ...ask, placement: undefined }).problem).toBe('frame');
    expect(checkHeat({ ...ask, devices: [] }).problem).toBe('devices');
    expect(checkHeat({ ...ask, to: ask.from }).problem).toBe('time');
    expect(checkHeat({ ...ask, to: '2026-12-11T08:01' }).problem).toBe('time');
    expect(checkHeat({ ...ask, area: { ...area, minZ: '' } }).problem).toBe('area');
    expect(checkHeat({ ...ask, area: { ...area, cell: '0' } }).problem).toBe('area');
    expect(checkHeat({ ...ask, area: { ...area, cell: '0.07' } }).problem).toBe('cells');
    expect(checkHeat(ask).input).toMatchObject({ deviceTokens: ['a'], frame: placement, minX: -5, cellSize: 3, band: { minZ: 0, maxZ: 4 } });
  });
});

it('cuts the last squares at the edge of the area', () => {
  const { input } = checkHeat(ask);
  expect(cellBounds(input!, { x: 3, y: 2 })).toEqual({ x0: 4, x1: 5, y0: 6, y1: 8 });
});

it('gives every time a step, the longest one included', () => {
  expect(stepLimits(160)).toEqual([10, 20, 40, 80, 160]);
  expect([0.1, 10, 11, 80.5, 160].map((s) => heatStep(s, 160))).toEqual([0, 0, 1, 4, 4]);
});
