// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';

import { boardSpanFromSearch, boardTargetParams } from './board-navigation';
import { parseBindParams, validateBinds } from './deep-link';
import { parseDashboardDefinition } from './definition';
import { timeRangeLinkFromSearch } from './time-range';

const target = { boardToken: 'pump-detail', slot: 'device', deviceToken: 'pump-2' };

describe('board navigation', () => {
  it('replaces source bindings and preserves the actual paused window and viewer settings', () => {
    const pausedAt = Date.parse('2026-11-01T06:30:00Z');
    const next = boardTargetParams('?bind.device=pump-1&bind.site=site-1&from=old&to=old&range=7d&theme=dark', target,
      { paused: true, pausedAt, spanSeconds: 3600 });
    expect(Object.fromEntries(next)).toEqual({
      theme: 'dark', 'bind.device': 'pump-2', from: '2026-11-01T05:30:00.000Z', to: '2026-11-01T06:30:00.000Z',
    });
    expect(timeRangeLinkFromSearch(next.toString(), pausedAt).absolute).toEqual({ fromMs: pausedAt - 3600000, toMs: pausedAt });
  });

  it('carries a live authored span and removes a prior fixed window', () => {
    const next = boardTargetParams('?from=old&to=old&paused=1', target, { paused: false, spanSeconds: 7200 });
    expect(Object.fromEntries(next)).toEqual({ 'bind.device': 'pump-2', spanSeconds: '7200' });
    expect(boardSpanFromSearch(next.toString())).toBe(7200);
    expect(boardSpanFromSearch('spanSeconds=999999999')).toBeUndefined();
  });

  it('opens a destination with its defaults when no device is passed', () => {
    const next = boardTargetParams('?bind.device=pump-1&theme=dark', { ...target, slot: '', deviceToken: '' },
      { paused: false, spanSeconds: 3600 });
    expect(Object.fromEntries(next)).toEqual({ theme: 'dark', range: '1h' });
  });

  it('admits only visible matching devices for a type-specific detail slot', async () => {
    const detail = parseDashboardDefinition({ schemaVersion: 2, widgets: [], slots: {
      device: { type: 'device', boardPicker: true, candidates: { deviceType: 'pump' } },
    } });
    expect(detail.slots?.device.boardPicker).toBe(true);
    const deviceExists = vi.fn(async () => true);
    const types = new Map([['pump-2', 'pump'], ['valve-2', 'valve']]);
    const deviceType = vi.fn(async (token: string) => types.get(token) ?? null);
    const check = (token: string) => validateBinds(parseBindParams(`bind.device=${token}`, detail).binds,
      { deviceExists, deviceType }, detail);
    expect((await check('pump-2')).ok).toEqual({ device: 'pump-2' });
    expect((await check('valve-2')).missing).toEqual([{ slot: 'device', token: 'valve-2' }]);
    expect((await check('invisible-pump')).missing).toEqual([{ slot: 'device', token: 'invisible-pump' }]);
    expect(deviceExists).not.toHaveBeenCalled();
    const noTypeCapability = await validateBinds({ device: 'pump-2' }, { deviceExists }, detail);
    expect(noTypeCapability.ok).toEqual({});
  });
});
