// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import '@/i18n/config';
import type { SyntheticDataSource } from '@devicechain/dashboards';
import { render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ hub: undefined as unknown }));
vi.mock('@devicechain/widgets', async (original) => ({
  ...(await original<typeof import('@devicechain/widgets')>()),
  DashboardRenderer: ({ hub }: { hub: unknown }) => { h.hub = hub; return null; },
}));

import { PlanReview } from './PlanReview';
import { dashboardText, recipeDashboard, templateRecipe } from './recipe';

it('previews an on/off reading as 0 or 1', async () => {
  const t = (key: string) => key;
  const recipe = { ...templateRecipe('alarms', t), token: 'pump', dashboard: 'device' };
  const definition = dashboardText(recipeDashboard(recipe, t));
  render(<PlanReview recipe={recipe} checks={[]} plan={{ deviceBundleJson: '{}', dashboard: { token: 'pump', name: 'Pump', definition } } as never} />);
  const { values } = await (h.hub as SyntheticDataSource).rawMeasurementValues('d', 'running', {
    startTime: '2026-12-29T10:00:00Z', endTime: '2026-12-29T10:10:00Z',
  });
  expect(new Set(values)).toEqual(new Set([0, 1]));
});
