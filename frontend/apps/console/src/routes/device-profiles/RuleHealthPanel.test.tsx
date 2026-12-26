// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import '@/i18n/lazy/deviceProfiles';
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

const row = { ruleToken: 'r', lastFiredAt: null, lastSignal: null, historyRemovedAt: null };
vi.mock('@/lib/api/event-processing', () => ({
  listRuleHealth: async () => [
    { ...row, ruleId: '1', name: 'Lap', status: 'ACTIVE', fireCount: 0, message: 'server text' },
    { ...row, ruleId: '2', name: 'Hot', status: 'ACTIVE', fireCount: 0, message: null },
    { ...row, ruleId: '3', name: 'Broken', status: 'COMPILE_ERROR', fireCount: 0, message: 'no such field' },
  ],
}));
vi.mock('@/lib/hooks/use-detection-stream', () => ({ useDetectionStream: () => ({ status: 'live' }) }));

import { RuleHealthPanel } from './RuleHealthPanel';

afterEach(cleanup);

it('says when a rule keeps its firings from this caller, and never shows them as zero', async () => {
  render(<RuleHealthPanel profileToken="p" />);
  const cells = async (name: string) => within((await screen.findByText(name)).closest('tr')!);
  const lap = await cells('Lap');
  lap.getByText(/you do not have location:read/);
  expect(lap.queryByText('0')).toBeNull();
  expect(lap.queryByText('server text')).toBeNull();
  const hot = await cells('Hot');
  hot.getByText('0');
  expect(hot.queryByText(/location:read/)).toBeNull();
  (await cells('Broken')).getByText('no such field');
});
