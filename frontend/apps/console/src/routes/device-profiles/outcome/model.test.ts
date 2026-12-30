// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { DECLARATION } from '@/routes/outcome-intents/fixtures';
import { buildLimits, EMPTY, readLimits, sameLimits, type LimitsForm } from './model';

const units = { reading: '°C', setting: '°C' };
const form = () => readLimits(DECLARATION)!;
const problemsOf = (change: Partial<LimitsForm>) => {
  const built = buildLimits({ ...form(), ...change }, units);
  return 'problems' in built ? built.problems : {};
};

describe('the outcome limits form', () => {
  it('shows real units and writes the same limits back', () => {
    expect(form()).toMatchObject({ plausibleMin: '-10', plausibleMax: '50', minProgress: '0.2', scale: '10' });
    const built = buildLimits(form(), units);
    expect('document' in built && sameLimits(built.document, DECLARATION)).toBe(true);
    // The version is stamped by the server, so the draft never carries one.
    expect(JSON.stringify(built)).not.toContain('profileVersion');
  });
  it('keeps every digit of a 64-bit number', () => {
    const built = buildLimits({ ...form(), maxSetting: '9007199254740993' }, units);
    expect('document' in built && built.document).toContain('"maxSetting":9007199254740993');
  });
  it('refuses to edit limits it could not write back exactly', () => {
    expect(readLimits(DECLARATION.replace('"scale":10,"plausibleMin"', '"scale":3,"plausibleMin"'))).toBeNull();
    expect(readLimits('{}')).toBeNull();
  });
  it('marks everything missing on an empty form', () => {
    const built = buildLimits(EMPTY, units);
    expect('problems' in built && Object.keys(built.problems)).toHaveLength(Object.keys(EMPTY).length);
  });
  it.each<[Partial<LimitsForm>, object]>([
    [{ plausibleMax: '20.55' }, { plausibleMax: 'eqExact' }],
    [{ step: '0.5' }, { step: 'eqWhole' }],
    [{ maxSetting: '16' }, { maxSetting: 'eqBelow' }],
    [{ maxMovement: '5' }, { maxMovement: 'eqRange' }],
    [{ maxPosts: '5' }, { maxPosts: 'eqRange' }],
    [{ minIntervalSeconds: '1799' }, { minIntervalSeconds: 'eqRange' }],
    [{ settleSeconds: '1801' }, { settleSeconds: 'eqRange' }],
    [{ responseDeadlineSeconds: '900' }, { responseDeadlineSeconds: 'eqRange' }],
    [{ maxAgeSeconds: '301' }, { maxAgeSeconds: 'eqRange' }],
    [{ minProgress: '0' }, { minProgress: 'eqRange' }],
    [{ settingMeasurement: 'room-temperature' }, { settingMeasurement: 'eqSameMetric' }],
  ])('refuses %o', (change, expected) => expect(problemsOf(change)).toEqual(expected));
  it('compares limits by content, not by their order or version', () => {
    const draft = JSON.parse(DECLARATION); delete draft.profileVersion;
    expect(sameLimits(JSON.stringify(Object.fromEntries(Object.entries(draft).reverse())), DECLARATION)).toBe(true);
    expect(sameLimits(JSON.stringify({ ...draft, step: 2 }), DECLARATION)).toBe(false);
    expect(sameLimits(null, DECLARATION)).toBe(false);
  });
});
