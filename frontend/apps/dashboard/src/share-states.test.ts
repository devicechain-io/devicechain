// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it, vi } from 'vitest';
import { resolveShareStack, ShareStateRefused, takeFragmentCredential, type SharedBoard, type ShareWidget } from './share-api';

const latest: ShareWidget = {
  id: 'card', type: 'latest-card', layout: { base: { col: 0, row: 0, cols: 4, rows: 1 } },
  series: ['reading'], options: {}, pushState: 's1',
};
const detail: ShareWidget = { ...latest, id: 'detail', pushState: 's2' };
const payload: SharedBoard['payload'] = {
  schemaVersion: 1, title: 'Plant', columns: 4, breakpoints: {}, widgets: [latest],
  states: [{ id: 's1', name: 'Pump', widgets: [detail] }, { id: 's2', name: 'Readings', widgets: [] }],
};

it('resolves only routes reached from the current exposed layout', () => {
  const available = new Set(['reading']);
  expect(resolveShareStack(payload, '?boardState=s1&boardState=s2', available)).toEqual({
    widgets: [], names: ['Pump', 'Readings'],
  });
  for (const query of ['?boardState=s2', '?boardState=s3', '?boardState=s1~other-device']) {
    expect(() => resolveShareStack(payload, query, available)).toThrow(ShareStateRefused);
  }
  expect(() => resolveShareStack(payload, '?boardState=s1', new Set())).toThrow(ShareStateRefused);
});

it('keeps state route ids while removing the public credential and other query parameters', () => {
  const replaceState = vi.fn();
  const credential = `dcsl1_${'a'.repeat(43)}`;
  expect(takeFragmentCredential({
    hash: `#${credential}`, pathname: '/dash/share.html', search: '?boardState=s1&bind.device=other-device',
  }, { replaceState })).toBe(credential);
  expect(replaceState).toHaveBeenCalledWith(null, '', '/dash/share.html?boardState=s1');
});
