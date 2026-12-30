// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// `@devicechain/widgets/scada` -- the rules that turn a reading into a process symbol's state,
// with no component behind them: no React, no chart or 3D library. The scada-symbol widget reads
// its state through this same function, so another view of the same equipment cannot disagree
// with it.
//
// Preview: this entry may change in a minor release.

import { bandAt, type Threshold } from '@devicechain/widget-sdk/thresholds';

import { readSymbol, type ScadaReading, type ScadaSymbol } from './scada-model';

export { parseThresholds, type SeverityLevel, type Threshold } from '@devicechain/widget-sdk/thresholds';
export {
  DEFAULT_ON_AT,
  ENERGY_SYMBOLS,
  SCADA_SYMBOLS,
  isContinuous,
  isEnergySymbol,
  isScadaSymbol,
  type EnergySymbol,
  type FlowDirection,
  type ScadaReading,
  type ScadaState,
  type ScadaSymbol,
} from './scada-model';

/**
 * What a symbol is doing, given its latest reading. No number (or a non-finite one) is
 * `unknown`. The model has no notion of age: a caller that treats an old reading as absent
 * passes `undefined`.
 *
 * `thresholds` must be ascending by value, as `parseThresholds` returns them; `band` is the one
 * the value is in.
 *
 * Preview: may change in a minor release.
 */
export function readScadaSymbol(
  symbol: ScadaSymbol,
  value: number | null | undefined,
  { onAt, thresholds = [] }: { onAt?: number; thresholds?: readonly Threshold[] } = {},
): ScadaReading & { band: Threshold | undefined } {
  const band = bandAt(thresholds, value);
  return { ...readSymbol(symbol, value ?? undefined, onAt, band), band };
}
