// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A fleet datasource as a stored definition: it round-trips, it is left alone by the slot migration
// (it names no device, so it has no binding), and a widget catalog accepts it only on the aggregate
// channel. Old boards, which carry no fleet, load as they always did.

import { describe, expect, it } from 'vitest';

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { migrateToSlots } from './slots';
import { CURRENT_SCHEMA_VERSION } from './types';
import { validateWidgetDescriptor } from './widget-catalog';

const board = (datasource: unknown) => ({
  schemaVersion: CURRENT_SCHEMA_VERSION,
  widgets: [{ id: 'w', type: 'fleet-total', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } }, datasource, options: { stat: 'sum', measurement: 'fuel' } }],
});

describe('a fleet datasource', () => {
  const fleet = { kind: 'fleet', target: { kind: 'customer', token: 'acme' }, measurements: [] };

  it('survives a parse and a serialize unchanged', () => {
    const def = parseDashboardDefinition(board(fleet));
    expect(def.widgets[0].datasource).toEqual(fleet);
    const again = parseDashboardDefinition(JSON.parse(serializeDefinition(def)));
    expect(again.widgets[0].datasource).toEqual(fleet);
  });

  it('is not turned into a slot, which would drop its target', () => {
    const def = parseDashboardDefinition(board(fleet));
    expect(migrateToSlots(def)).toBe(def);
  });

  it('keeps a half-authored target as written', () => {
    const half = { kind: 'fleet', target: { kind: 'group', token: '' }, measurements: [] };
    expect(parseDashboardDefinition(board(half)).widgets[0].datasource).toEqual(half);
  });

  it('leaves a device card exactly as before', () => {
    const device = { kind: 'device', deviceToken: 'd-1', measurements: ['fuel'] };
    expect(parseDashboardDefinition(board(device)).widgets[0].datasource).toEqual(device);
  });
});

describe('the fleet selector in a widget descriptor', () => {
  const descriptor = (channel: string) => ({
    id: 'acme/total',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'T', category: 'C' },
    channel,
    datasource: { mode: 'required', selectors: ['fleet'] },
    binding: {},
    options: {},
    defaults: {},
    interactions: {},
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 2 } },
  });
  const problems = (channel: string) => validateWidgetDescriptor(descriptor(channel)).filter((p) => p.path.startsWith('datasource.selectors'));

  it('is accepted only by an aggregate widget', () => {
    expect(problems('aggregate')).toEqual([]);
    expect(problems('measurement').map((p) => p.message).join()).toContain('only an aggregate-channel widget, or one whose binding.memberHistory is');
  });
});
