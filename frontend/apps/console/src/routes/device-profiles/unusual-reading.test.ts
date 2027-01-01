// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// "Unlike its own past": the formula and the rule it writes, pinned against the files the backend
// compiler tests read (calcfield/distance_presets_test.go, rules/presets_golden_test.go).

import { describe, expect, it } from 'vitest';
import EN from '@/i18n/locales/en/deviceProfiles.json';
import FORMULAS from '../../../../../../backend/core/calcfield/testdata/distance-presets.txt?raw';
import GOLDEN from '../../../../../../backend/services/event-processing/internal/rules/testdata/presets/unlike-own-past.json?raw';
import { buildUnusualReading } from './rule-presets';
import { parseDefinition, rebuildFrom } from './rule-model';
import { distanceExpression, distanceMetricKey, readDistance, readDistanceFormula, unusualAlarmKey } from './unusual-reading';

const formulas = FORMULAS.trim()
  .split(/\r?\n/)
  .map((line) => line.split('\t'));

const definition = buildUnusualReading(
  { metric: 'temp_gap', distance: 5, alarmKey: unusualAlarmKey('temp') },
  { name: 'Unusual temp reading', description: EN.presetUnusualReadingDescription },
);

describe('the distance formula', () => {
  it('is spelled exactly as the compiler test compiles it', () => {
    expect(formulas).toHaveLength(5);
    for (const [key, type, length, formula] of formulas) expect(distanceExpression(key, type, length)).toBe(formula);
  });

  it('is recognised again, with the metric and window it reads', () => {
    for (const [key, type, length] of formulas) {
      expect(readDistanceFormula(distanceExpression(key, type, length))).toEqual({ source: key, length });
    }
    // The bare spelling an author writes by hand.
    expect(readDistanceFormula('math.abs(temp - window.avg(temp, "15m"))')).toEqual({ source: 'temp', length: '15m' });
    expect(readDistanceFormula('math.abs(double(a) - window.avg(a, "1h"))')).toEqual({ source: 'a', length: '1h' });
  });

  it('takes no other formula for one', () => {
    for (const other of [
      'temp - window.avg(temp, "15m")', // one side only
      'math.abs(temp - window.avg(humidity, "15m"))', // another metric's average
      'math.abs(temp - window.avg(temp, "15m")) * 2.0',
      'math.abs(temp - 20.0)',
      'math.abs(m["a\\qb"] - window.avg(m["a\\qb"], "15m"))',
      '',
    ]) {
      expect(readDistanceFormula(other), other).toBeNull();
    }
  });

  it('takes a key no metric has, and an alarm key of its own for each metric', () => {
    expect(distanceMetricKey('temp', ['temp'])).toBe('temp_gap');
    expect(distanceMetricKey('temp', ['temp_gap', 'temp_gap_2'])).toBe('temp_gap_3');
    expect(unusualAlarmKey('Flow Rate.L')).toBe('unusual-flow-rate-l');
    expect(unusualAlarmKey('温度')).toBe('unusual-reading');
  });

  it('needs a distance above zero', () => {
    for (const bad of ['', ' ', '0', '-1', 'x', 'Infinity']) expect(readDistance(bad), bad).toBeNull();
    expect(readDistance('0.5')).toBe(0.5);
  });
});

describe('the unusual-reading rule', () => {
  it('is a threshold, strictly farther than the distance, and the file the Go test compiles', () => {
    expect(JSON.parse(definition).when).toEqual({ metric: 'temp_gap', op: 'gt', threshold: 5 });
    expect(JSON.parse(definition)).toEqual(JSON.parse(GOLDEN));
  });

  it('reopens losslessly in the form', () => {
    const parsed = parseDefinition(definition);
    expect(parsed).not.toBeNull();
    expect(JSON.parse(rebuildFrom(parsed!))).toEqual(JSON.parse(definition));
  });
});
