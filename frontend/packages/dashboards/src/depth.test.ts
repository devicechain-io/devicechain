// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { resolveFrame } from './grid';
import { CURRENT_SCHEMA_VERSION, PALETTE_SCHEMA_VERSION } from './types';

it.each(['standard', 'operator'])('round-trips Depth using the existing %s board format', (palette) => {
  const raw = {
    title: 'Plant',
    canvas: { palette, depth: 'glass' },
    widgets: [{
      id: 'reading', type: 'latest-card',
      frame: { elevation: 'floating', header: 'show' },
      options: { title: 'Water pressure' },
      layout: { base: { mode: 'grid', row: 0, col: 0, rows: 2, cols: 3 } },
    }],
  };
  const saved = JSON.parse(serializeDefinition(parseDashboardDefinition(raw)));
  expect(saved.schemaVersion).toBe(palette === 'operator' ? PALETTE_SCHEMA_VERSION : CURRENT_SCHEMA_VERSION);
  expect(saved.canvas.depth).toBe('glass');
  expect(saved.widgets[0].frame).toEqual({ elevation: 'floating', header: 'show' });
  expect(resolveFrame(undefined, saved.widgets[0].frame).elevation).toBe('floating');

  // The prior reader projects the canvas and frame onto the keys it knows.
  const { depth, ...legacyCanvas } = saved.canvas;
  const { elevation, ...legacyFrame } = saved.widgets[0].frame;
  const legacy = parseDashboardDefinition({
    ...saved, canvas: legacyCanvas, widgets: [{ ...saved.widgets[0], frame: legacyFrame }],
  });
  expect(legacy.title).toBe('Plant');
  expect(legacy.widgets[0]).toMatchObject({ type: 'latest-card', options: { title: 'Water pressure' }, frame: { header: 'show' } });
  expect(legacy.canvas).not.toHaveProperty('depth');
});

it('uses the flat look when the setting is absent or unrecognized', () => {
  expect(parseDashboardDefinition({ widgets: [] }).canvas).not.toHaveProperty('depth');
  expect(parseDashboardDefinition({ canvas: { depth: 'future' }, widgets: [] }).canvas).not.toHaveProperty('depth');
  expect(resolveFrame(undefined, undefined)).not.toHaveProperty('elevation');
});
