// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Parity: what the scada-symbol widget draws and what `@devicechain/widgets/scada` answers are
// the same thing, for every symbol over the awkward readings. Each row also states the expected
// answer, so a rule changed for both at once still fails.

import type { KnownWidgetInstance } from '@devicechain/dashboards';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  ENERGY_SYMBOLS,
  SCADA_SYMBOLS,
  isContinuous,
  isEnergySymbol,
  parseThresholds,
  readScadaSymbol,
  type FlowDirection,
  type ScadaState,
  type ScadaSymbol,
} from './scada';
import { ScadaSymbol as Widget } from './widgets/scada-symbol';

const ON_AT = 10;
const LIMIT = 90;
const thresholds = [{ value: LIMIT, level: 'critical' }];

// [reading name, value, state of a switching symbol, state of a tank or sensor, a pipe's flow]
const READINGS: [string, number | null | undefined, ScadaState, ScadaState, FlowDirection][] = [
  ['none', undefined, 'unknown', 'unknown', 'none'],
  ['null', null, 'unknown', 'unknown', 'none'],
  ['not a number', Number.NaN, 'unknown', 'unknown', 'none'],
  ['infinite', Number.POSITIVE_INFINITY, 'unknown', 'unknown', 'none'],
  ['zero', 0, 'stopped', 'running', 'none'],
  ['just below onAt', ON_AT - 0.001, 'stopped', 'running', 'none'],
  ['exactly onAt', ON_AT, 'running', 'running', 'forward'],
  ['just above onAt', ON_AT + 0.001, 'running', 'running', 'forward'],
  ['just below the limit', LIMIT - 0.001, 'running', 'running', 'forward'],
  ['exactly the limit', LIMIT, 'fault', 'fault', 'forward'],
  ['just above the limit', LIMIT + 0.001, 'fault', 'fault', 'forward'],
  // Negative: a pipe flows backwards; every other switching symbol is below onAt.
  ['negative', -ON_AT, 'stopped', 'running', 'reverse'],
];

beforeEach(() => {
  document.documentElement.lang = 'en';
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }));
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function shown(symbol: ScadaSymbol, value: number | null | undefined) {
  const widget = {
    id: 's',
    type: 'scada-symbol',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
    datasource: { kind: 'device', deviceToken: 'd', measurements: ['m'] },
    options: { ...(isEnergySymbol(symbol) ? { energySymbol: symbol } : { symbol }), onAt: ON_AT, thresholds, min: -100, max: 100 },
  } as unknown as KnownWidgetInstance;
  const sample = { id: 'm', deviceToken: 'd', eventType: 0, occurredTime: '2026-11-07T12:00:00Z', name: 'm', value: value ?? null, classifier: null };
  const { container } = render(<Widget widget={widget} data={{ latest: value === undefined ? {} : { m: sample }, samples: [], error: null }} />);
  return {
    state: container.querySelector('svg[data-symbol]')!.getAttribute('data-state'),
    flow: container.querySelector('path[data-flow]')?.getAttribute('data-flow') ?? 'none',
    level: container.querySelector('[data-scada-state]')!.getAttribute('data-threshold-level') ?? undefined,
  };
}

describe.each<ScadaSymbol>([...SCADA_SYMBOLS, ...ENERGY_SYMBOLS])('%s: the widget and the entry agree', (symbol) => {
  it.each(READINGS)('%s', (_name, value, switching, continuous, pipeFlow) => {
    const answer = readScadaSymbol(symbol, value, { onAt: ON_AT, thresholds: parseThresholds(thresholds) });
    // A pipe runs on magnitude, so it runs where a pump reading the same negative value is stopped.
    const flowing = symbol === 'pipe' && pipeFlow === 'reverse';
    expect(answer.state).toBe(isContinuous(symbol) ? continuous : flowing ? 'running' : switching);
    expect(answer.flow).toBe(symbol === 'pipe' ? pipeFlow : 'none');
    expect(shown(symbol, value)).toEqual({ state: answer.state, flow: answer.flow, level: answer.band?.level });
  });
});

describe('readScadaSymbol', () => {
  it('defaults to onAt 1 and no bands', () => {
    expect(readScadaSymbol('pump', 1)).toEqual({ state: 'running', flow: 'none', band: undefined });
    expect(readScadaSymbol('pump', 0.999).state).toBe('stopped');
  });
});
