// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';

import { SYNTHETIC_GENERATORS, SyntheticDataSource } from './synthetic';

const HOUR = { startTime: '2026-12-29T10:00:00Z', endTime: '2026-12-29T11:00:00Z' };

describe('SyntheticDataSource onOff', () => {
  it.each(SYNTHETIC_GENERATORS)('reports only 0 and 1 for an on/off reading, with %s', async (generator) => {
    const source = new SyntheticDataSource({ generator, onOff: ['running'] });
    const { values } = await source.rawMeasurementValues('d', 'running', HOUR);
    expect(values.every((v) => v === 0 || v === 1)).toBe(true);
    const others = await source.rawMeasurementValues('d', 'temperature', HOUR);
    expect(others.values.some((v) => v !== 0 && v !== 1)).toBe(true);
  });

  it('turns on and off, and knows the reading on a member of a fleet', async () => {
    const source = new SyntheticDataSource({ onOff: ['running'] });
    const { values } = await source.rawMeasurementValues('d', 'running', HOUR);
    expect(new Set(values)).toEqual(new Set([0, 1]));
    const [on, warm] = await source.latestMeasurements('synthetic-1', ['running', 'temperature'], HOUR);
    expect([0, 1]).toContain(on.value);
    expect([0, 1]).not.toContain(warm.value);
  });
});
