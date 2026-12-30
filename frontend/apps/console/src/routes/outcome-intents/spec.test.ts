// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { DECLARATION, SPEC } from './fixtures';
import { buildSpec, formatDecimal, formatScaled, fromScaled, readEquipment, readRule, toScaled } from './spec';

describe('exact numbers', () => {
  it('keeps every digit of a 64-bit number', () => {
    const rule = readRule(SPEC.replace('"high":225', '"high":9223372036854775807'))!;
    expect(rule.high).toBe('9223372036854775807');
    expect(fromScaled(rule.high, '10')).toBe('922337203685477580.7');
    expect(formatDecimal('922337203685477580.7')).toBe('922,337,203,685,477,580.7');
  });
  it('turns what a person types into the scaled whole number, or refuses it', () => {
    expect(toScaled('20.5', '10')).toBe('205');
    expect(toScaled('-.5', '10')).toBe('-5');
    expect(toScaled('20.55', '10')).toBeNull();
    expect(toScaled('0.25', '4')).toBe('1');
    expect(toScaled('', '10')).toBeNull();
    expect(toScaled('1e3', '10')).toBeNull();
    expect(fromScaled('-205', '10')).toBe('-20.5');
  });
  it('gives what 18 decimals cannot hold as an exact fraction, never as zero', () => {
    expect(formatScaled('1', '2000000000000000000')).toBe('1/2,000,000,000,000,000,000');
    expect(formatScaled('-10', '3')).toBe('-10/3');
    expect(formatScaled('4', '6')).toBe('2/3');
    expect(formatScaled('1', '1000000000000000000')).toBe('0.000000000000000001');
    expect(formatScaled('205', '10')).toBe('20.5');
  });
  it('does not take digits inside a text for a number', () => {
    expect(readRule(SPEC.replace('ahu-201', 'unit \\"7\\": 12'))!.deviceToken).toBe('unit "7": 12');
  });
  it('sends the declaration as it was published, beside what was chosen', () => {
    const exact = DECLARATION.replace('"plausibleMax":500', '"plausibleMax":9007199254740993');
    const spec = buildSpec(exact, { groupToken: 'g', groupVersion: 1, deviceToken: 'd', low: '205', high: '225' });
    expect(spec).toContain('"plausibleMax":9007199254740993');
    expect(JSON.parse(spec)).toMatchObject({ groupToken: 'g', groupVersion: 1, deviceToken: 'd', low: 205, high: 225, profileVersion: 'air-handler@3' });
  });
  it('does not read a declaration that lacks a part', () => {
    expect(readEquipment(DECLARATION)).not.toBeNull();
    expect(readEquipment(DECLARATION.replace('"step":1,', ''))).toBeNull();
    expect(readEquipment('[]')).toBeNull();
    expect(readEquipment(null)).toBeNull();
  });
});
