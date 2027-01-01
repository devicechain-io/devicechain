// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Every entry point to buildings, against each answer a server can give: one question for all of them,
// and no trace of buildings unless the server said they are on.
import '@/i18n/config';
import '@/i18n/lazy/adminSettings';
import { GraphQLRequestError } from '@devicechain/client';
import { createBuiltinWidgetRegistry } from '@devicechain/widgets';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ ask: vi.fn(), auth: { isAuthenticated: true, claims: { authorities: ['device:read'], scopeAnchors: [] as string[] } } }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<typeof import('@devicechain/client')>()), gql: h.ask }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => h.auth }));

import { invalidateTenantSession } from '@/auth/tenantSession';
import { navLeaves, useVisibleNav } from '@/routes/AppSidebar';
import { tokenMasksSection } from '@/routes/admin/settings/TokenMasksEditor';
import { AddWidgetMenu } from '@/routes/dashboards/editor/AddWidgetMenu';

const refusal = (message: string, code?: string) => new GraphQLRequestError(message, 200, [{ message, extensions: code ? { code } : undefined }] as never);
const registry = createBuiltinWidgetRegistry();
const saved = vi.fn();

function Entries({ masks = [] }: { masks?: { key: string; mask: string }[] }) {
  const pages = navLeaves(useVisibleNav()).map(({ href }) => href);
  const Masks = tokenMasksSection.Body;
  return <><p data-testid="pages">{pages.join(' ')}</p><AddWidgetMenu registry={registry} onAdd={() => {}} /><Masks draft={{ rows: masks }} onChange={saved} /></>;
}

const settle = () => act(async () => { await new Promise((done) => setTimeout(done, 0)); });

/** What is offered: the sidebar page, the widget and the row of an ID mask. */
async function offered() {
  const page = screen.getByTestId('pages').textContent!.split(' ').includes('/buildings');
  fireEvent.pointerDown(screen.getByRole('button', { name: /add widget/i }), { button: 0, ctrlKey: false, pointerType: 'mouse' });
  await screen.findByTestId('add-widget-gauge');
  const widget = screen.queryByTestId('add-widget-building') !== null;
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
  await waitFor(() => expect(screen.queryByTestId('add-widget-gauge')).toBeNull());
  fireEvent.click(screen.getByRole('button', { name: /^Entity type/ }));
  const mask = within(await screen.findByRole('dialog')).queryByText('building') !== null;
  return { page, widget, mask };
}

beforeEach(() => {
  h.ask.mockReset();
  saved.mockReset();
  h.auth = { isAuthenticated: true, claims: { authorities: ['device:read'], scopeAnchors: [] } };
  invalidateTenantSession();
  window.history.replaceState(null, '', '/');
});
afterEach(cleanup);

const rows = [{ key: 'device', mask: '{slug}' }];

describe('the entry points to buildings', () => {
  it('are all there when buildings are on, for one question', async () => {
    h.ask.mockResolvedValue({ buildingsByToken: [] });
    render(<Entries masks={rows} />);
    await settle();
    expect(await offered()).toEqual({ page: true, widget: false, mask: true });
    expect(h.ask).toHaveBeenCalledTimes(1);
  });

  it.each([
    ['buildings are switched off', refusal('off', 'FEATURE_SWITCHED_OFF')],
    ['the server is older', refusal('Cannot query field "buildingsByToken" on type "Query".')],
    ['the server refuses to tell', refusal('forbidden', 'FORBIDDEN')],
    ['the check failed', new GraphQLRequestError('unreachable', 0)],
  ])('are not shown when %s', async (_why, error) => {
    h.ask.mockRejectedValue(error);
    render(<Entries masks={rows} />);
    await settle();
    expect(await offered()).toEqual({ page: false, widget: false, mask: false });
  });

  it('are not shown while the answer is on its way', async () => {
    h.ask.mockReturnValue(new Promise(() => {}));
    render(<Entries masks={rows} />);
    expect(await offered()).toEqual({ page: false, widget: false, mask: false });
  });

  it.each([
    ['is limited to some customers', { isAuthenticated: true, claims: { authorities: ['device:read'], scopeAnchors: ['customer:one'] } }],
    ['may not read devices', { isAuthenticated: true, claims: { authorities: ['dashboard:read'], scopeAnchors: [] } }],
    ['is in no tenant', { isAuthenticated: false, claims: { authorities: ['device:read'], scopeAnchors: [] } }],
  ])('ask nothing for a person who %s', async (_who, auth) => {
    h.auth = auth;
    render(<Entries />);
    await settle();
    expect(h.ask).not.toHaveBeenCalled();
  });

  it('ask again in another tenant, and hold back the answer of the one before', async () => {
    h.ask.mockResolvedValueOnce({ buildingsByToken: [] }).mockRejectedValueOnce(refusal('off', 'FEATURE_SWITCHED_OFF'));
    render(<Entries masks={rows} />);
    await settle();
    act(() => invalidateTenantSession());
    expect(screen.getByTestId('pages').textContent).not.toContain('/buildings');
    await settle();
    expect(await offered()).toEqual({ page: false, widget: false, mask: false });
    expect(h.ask).toHaveBeenCalledTimes(2);
  });

  it('ask again on the next page after a failed check, but not after an answer', async () => {
    h.ask.mockRejectedValueOnce(new GraphQLRequestError('unreachable', 0)).mockResolvedValueOnce({ buildingsByToken: [] });
    const { rerender } = render(<Entries />);
    await settle();
    for (const page of ['/devices', '/alarms']) {
      window.history.replaceState(null, '', page);
      rerender(<Entries />);
      await settle();
    }
    expect(screen.getByTestId('pages').textContent).toContain('/buildings');
    expect(h.ask).toHaveBeenCalledTimes(2);
  });
});

it('a stored mask for buildings stays listed when they are off, and a new row is of another type', async () => {
  h.ask.mockRejectedValue(refusal('off', 'FEATURE_SWITCHED_OFF'));
  // Every type before it is taken.
  const taken = ['default', 'ai-provider', 'alarm-maintenance', 'area', 'area-group', 'area-type', 'asset', 'asset-group', 'asset-type', 'board-report'].map((key) => ({ key, mask: '{slug}' }));
  const { rerender } = render(<Entries masks={[{ key: 'building', mask: 'b-{slug}' }]} />);
  await settle();
  expect(screen.getByRole('button', { name: 'Entity type building' })).toBeTruthy();
  expect(screen.getByDisplayValue('b-{slug}')).toBeTruthy();
  expect(screen.queryByText(/unrecognized entity type/i)).toBeNull();
  rerender(<Entries masks={taken} />);
  fireEvent.click(screen.getByRole('button', { name: 'Add a mask' }));
  expect(saved.mock.lastCall![0].rows.at(-1).key).toBe('command-definition');
});
