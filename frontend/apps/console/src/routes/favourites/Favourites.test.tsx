// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The star and the Favourites list in the real shell and sidebar; only the server is a stand-in.

import '@/i18n/config';
import type { ReactNode } from 'react';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const h = vi.hoisted(() => ({
  toast: vi.fn(),
  claims: { tenant: 'acme', username: 'dana@acme.test', typ: 'access', authorities: [] as string[], scopeAnchors: [] as string[] },
  api: { getMyFavourites: vi.fn(), setFavourite: vi.fn(), getFavouriteRecords: vi.fn() },
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, identityToken: 'one' }) }));
vi.mock('@/auth/TenantProvider', () => ({ TenantProvider: ({ children }: { children: ReactNode }) => children, useCurrentTenant: () => null }));
vi.mock('@/auth/CurrentUserProvider', () => ({ CurrentUserProvider: ({ children }: { children: ReactNode }) => children }));
vi.mock('@/components/console-search/SearchButton', () => ({ SearchButton: () => null }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
vi.mock('@/lib/api/agent-policy', () => ({ getAgentApprovalAccess: async () => null }));
vi.mock('@/lib/api/favourites', () => h.api);
vi.mock('@/lib/capabilities', async (orig) => ({ ...(await orig<typeof import('@/lib/capabilities')>()), useAreaStatus: () => 'absent' }));
vi.mock('@/routes/NavUser', () => ({ NavUser: () => null }));
vi.mock('@/routes/TenantChip', () => ({ TenantChip: () => null }));

import { PageShell } from '@/components/ui/page-shell';
import AppLayout from '@/routes/AppLayout';
import { FavouriteButton } from './FavouriteButton';
import type { Favourite } from './useFavourites';

const DEVICES: Favourite = { kind: 'PAGE', key: 'devices' };
const PUMP: Favourite = { kind: 'DEVICE', key: '12' };
const BOARD: Favourite = { kind: 'DASHBOARD', key: '7' };
const PUMP_RECORD = { token: 'pump 12', name: 'North pump' };
const BOARD_RECORD = { token: 'ops', name: 'Operations' };
const records = (devices: [string, object][] = [], dashboards: [string, object][] = []) =>
  ({ DEVICE: { records: new Map(devices) }, DASHBOARD: { records: new Map(dashboards) } });

/** The server's list: a change is made to it, as the server does. */
let pins: Favourite[];
beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
  h.claims.authorities = ['device:read', 'dashboard:read'];
  pins = [];
  h.api.getMyFavourites.mockImplementation(async () => pins);
  h.api.setFavourite.mockImplementation(async (target: Favourite, pinned: boolean) => {
    pins = pins.filter(({ kind, key }) => kind !== target.kind || key !== target.key);
    if (pinned) pins = [target, ...pins];
    return pins;
  });
  h.api.getFavouriteRecords.mockResolvedValue(records([['12', PUMP_RECORD]], [['7', BOARD_RECORD]]));
});
afterEach(cleanup);

function open(at = '/devices') {
  render(
    <MemoryRouter initialEntries={[at]}>
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/devices" element={<PageShell title="All devices">list</PageShell>} />
          <Route path="/devices/:token" element={<PageShell title="One device" titleAdornment={<FavouriteButton kind="DEVICE" id="12" />}>record</PageShell>} />
          <Route path="*" element={<PageShell title="Somewhere else">page</PageShell>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}
const star = () => screen.findByRole('button', { name: 'Pin to favourites' });
const entry = () => screen.findByRole('button', { name: /^Favourites/ });
const list = () => screen.findByRole('dialog', { name: 'Favourites' });
const rows = async () => within(await list()).findAllByRole('listitem');

describe('the star', () => {
  it('pins and unpins the page, under the address without its filters', async () => {
    open('/devices?type=pump');
    fireEvent.click(await star());
    await waitFor(async () => expect((await star()).getAttribute('aria-pressed')).toBe('true'));
    expect(h.api.setFavourite).toHaveBeenLastCalledWith(DEVICES, true);
    fireEvent.click(await star());
    await waitFor(async () => expect((await star()).getAttribute('aria-pressed')).toBe('false'));
    expect(h.api.setFavourite).toHaveBeenLastCalledWith(DEVICES, false);
  });

  it('of a record pins the record, and its list has no second star there', async () => {
    open('/devices/pump%2012');
    fireEvent.click(await star());
    await waitFor(() => expect(h.api.setFavourite).toHaveBeenCalledWith(PUMP, true));
    expect(screen.getAllByRole('button', { name: 'Pin to favourites' })).toHaveLength(1);
  });

  it('is there for Home, and not for a page that is no entry of this person’s sidebar', async () => {
    open('/');
    await star();
    cleanup();
    open('/roles');
    await entry();
    await waitFor(() => expect(h.api.getMyFavourites).toHaveBeenCalledTimes(2));
    expect(screen.queryByRole('button', { name: 'Pin to favourites' })).toBeNull();
  });

  it('asks to remove one when the list is full', async () => {
    h.api.setFavourite.mockRejectedValue(new GraphQLRequestError('favourites: 11 exceeds 10', 200, [{ message: 'x', extensions: { code: 'LIMIT_EXCEEDED' } }]));
    open();
    fireEvent.click(await star());
    await waitFor(() => expect(h.toast).toHaveBeenCalledWith('Remove a favourite first: you can pin up to 10.', 'error'));
    expect((await star()).getAttribute('aria-pressed')).toBe('false');
  });
});

describe('the list', () => {
  it('stands below Home, asks for names only when opened, and shows the newest pin first', async () => {
    pins = [BOARD, PUMP, DEVICES];
    open();
    const button = await entry();
    const home = screen.getByRole('link', { name: 'Home' });
    expect(home.closest('li')!.nextElementSibling!.contains(button)).toBe(true);
    await star();
    expect(h.api.getFavouriteRecords).not.toHaveBeenCalled();

    fireEvent.click(button);
    const links = await waitFor(async () => {
      const found = within(await list()).getAllByRole('link');
      expect(found).toHaveLength(3);
      return found;
    });
    expect(links.map((link) => link.getAttribute('href'))).toEqual(['/dashboards/ops', '/devices/pump%2012', '/devices']);
    expect(links.map((link) => link.textContent)).toEqual(['Operations', 'North pump', 'Devices']);
    expect(h.api.getFavouriteRecords).toHaveBeenCalledTimes(1);
  });

  it('removes a row, keeps the focus in the list and asks no names again', async () => {
    pins = [PUMP, DEVICES];
    open();
    fireEvent.click(await entry());
    const remove = await within(await list()).findByRole('button', { name: 'Remove North pump from favourites' });
    remove.focus();
    fireEvent.click(remove);
    await waitFor(async () => expect(await rows()).toHaveLength(1));
    expect(h.api.setFavourite).toHaveBeenCalledWith(PUMP, false);
    expect((await list()).contains(document.activeElement)).toBe(true);
    expect(h.api.getFavouriteRecords).toHaveBeenCalledTimes(1);
    fireEvent.click(within(await list()).getByRole('button', { name: 'Remove Devices from favourites' }));
    await within(await list()).findByText(/^Choose the star beside the title/);
  });

  it('shows a record or page this person cannot open as unavailable, with removal only', async () => {
    h.claims.authorities = ['device:read'];
    h.api.getFavouriteRecords.mockResolvedValue(records());
    pins = [PUMP, { kind: 'PAGE', key: 'roles' }, { kind: 'PAGE', key: 'no-longer-a-page' }];
    open();
    fireEvent.click(await entry());
    await waitFor(async () => expect(within(await list()).getAllByText('Unavailable')).toHaveLength(3));
    expect(within(await list()).queryByRole('link')).toBeNull();
    expect((await list()).textContent).not.toMatch(/12|roles|no-longer/i);
    fireEvent.click(within(await list()).getAllByRole('button', { name: 'Remove Unavailable from favourites' })[1]);
    await waitFor(() => expect(h.api.setFavourite).toHaveBeenCalledWith({ kind: 'PAGE', key: 'roles' }, false));
  });

  it('closes on navigation and forgets the names', async () => {
    pins = [PUMP];
    open();
    fireEvent.click(await entry());
    fireEvent.click(await within(await list()).findByRole('link', { name: /North pump/ }));
    await screen.findByText('record');
    expect(screen.queryByRole('dialog')).toBeNull();
    h.api.getFavouriteRecords.mockResolvedValue(records([['12', { ...PUMP_RECORD, name: 'South pump' }]]));
    fireEvent.click(await entry());
    await within(await list()).findByText('South pump');
  });

  it('keeps what it could read when one service fails, and reads again on Retry', async () => {
    pins = [BOARD, PUMP, DEVICES];
    h.api.getFavouriteRecords.mockResolvedValueOnce({ ...records([['12', PUMP_RECORD]]), DASHBOARD: { records: new Map(), error: new Error('Boards are down.') } });
    open();
    fireEvent.click(await entry());
    await within(await list()).findByText('Boards are down.');
    expect(await rows()).toHaveLength(2);
    fireEvent.click(within(await list()).getByRole('button', { name: 'Retry' }));
    await within(await list()).findByText('Operations');
    expect(screen.queryByText('Boards are down.')).toBeNull();
  });

  it('says why there are no pins yet during an upgrade, and shows no star', async () => {
    h.api.getMyFavourites.mockRejectedValueOnce(new GraphQLRequestError('Available after the upgrade.', 200));
    open();
    fireEvent.click(await entry());
    await within(await list()).findByText('Available after the upgrade.');
    expect(screen.queryByRole('button', { name: 'Pin to favourites' })).toBeNull();
    fireEvent.click(within(await list()).getByRole('button', { name: 'Retry' }));
    await within(await list()).findByText(/^Choose the star/);
  });

  it('is absent for a session that has no list', async () => {
    h.api.getMyFavourites.mockRejectedValue(new GraphQLRequestError('forbidden', 200, [{ message: 'forbidden', extensions: { code: 'FORBIDDEN' } }]));
    open();
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Favourites/ })).toBeNull());
  });
});
