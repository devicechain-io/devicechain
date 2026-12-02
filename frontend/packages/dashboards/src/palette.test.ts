// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { setCanvasPalette } from './editor-model';
import { CANVAS_PALETTES, isCanvasPalette } from './types';

describe('canvas.palette', () => {
  it('is absent by default, so an old board is byte-identical after a round trip', () => {
    const def = parseDashboardDefinition({ widgets: [] });
    expect(def.canvas.palette).toBeUndefined();
    expect(JSON.parse(serializeDefinition(def)).canvas).not.toHaveProperty('palette');
  });

  it('parses each palette and writes it back', () => {
    for (const palette of CANVAS_PALETTES) {
      const def = parseDashboardDefinition({ widgets: [], canvas: { palette } });
      expect(def.canvas.palette).toBe(palette);
      expect(JSON.parse(serializeDefinition(def)).canvas.palette).toBe(palette);
    }
  });

  it('falls back to the default for a value this build does not know', () => {
    expect(parseDashboardDefinition({ widgets: [], canvas: { palette: 'neon' } }).canvas.palette).toBeUndefined();
    expect(parseDashboardDefinition({ widgets: [], canvas: { palette: 1 } }).canvas.palette).toBeUndefined();
    expect(isCanvasPalette('operator')).toBe(true);
    expect(isCanvasPalette('dark')).toBe(false);
  });

  it('setCanvasPalette stores operator and removes the key for standard', () => {
    const base = parseDashboardDefinition({ widgets: [] });
    const operator = setCanvasPalette(base, 'operator');
    expect(operator.canvas.palette).toBe('operator');
    const back = setCanvasPalette(operator, 'standard');
    expect(back.canvas).not.toHaveProperty('palette');
    expect(serializeDefinition(back)).toBe(serializeDefinition(base));
  });
});
