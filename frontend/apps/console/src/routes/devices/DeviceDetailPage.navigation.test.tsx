// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Moving straight from one device to another on the same route. The device read was keyed
// on the reload counter alone, so the page kept showing — and every tab kept acting on —
// the FIRST device under the second device's URL.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({
    claims: { tenant: 'oem', username: 'ann', roles: [], authorities: ['*'], typ: 'access', scopeAnchors: [] },
  }),
}));
vi.mock('@/lib/updateAuthority', () => ({
  useUpdateAccess: () => ({ status: 'available', present: false, canRead: false, canWrite: false, canTrust: false }),
}));

import DeviceDetailPage from './DeviceDetailPage';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { FavouritesContext } from '@/routes/favourites/useFavourites';

function device(token: string, name: string) {
  return {
    id: `id-${token}`,
    token,
    name,
    description: '',
    externalId: null,
    metadata: null,
    createdAt: '2026-08-12T12:00:00Z',
    enabled: true,
    disabledAt: null,
    gateway: null,
    children: { results: [], pagination: { totalRecords: 0 } },
    deviceType: { id: 'dt-1', token: 'sensor', name: 'Sensor', icon: 'cpu', backgroundColor: '#000', foregroundColor: '#fff', borderColor: '#000' },
  };
}

const DEVICES: Record<string, ReturnType<typeof device>> = {
  'dev-1': device('dev-1', 'Device One'),
  'dev-2': device('dev-2', 'Device Two'),
};

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
  gqlMock.mockImplementation((service: string, _doc: unknown, vars?: { tokens?: string[] }) => {
    if (service !== 'device-management') return Promise.resolve({});
    const tokens = vars?.tokens ?? [];
    return Promise.resolve({
      devicesByToken: tokens.map((t) => DEVICES[t]).filter(Boolean),
      deviceTypes: { results: [], pagination: {} },
    });
  });
});

function GoTo({ to }: { to: string }) {
  const navigate = useNavigate();
  return (
    <button type="button" onClick={() => navigate(to)}>
      go-{to}
    </button>
  );
}

describe('DeviceDetailPage across a direct device-to-device navigation', () => {
  it('pins the device by its record ID', async () => {
    const set = vi.fn(async () => undefined);
    render(<MemoryRouter initialEntries={['/devices/dev-1']}>
      <FavouritesContext value={{ pins: [], error: null, unavailable: false, retry: () => undefined, set }}>
        <ConfirmProvider><Routes><Route path="/devices/:token" element={<DeviceDetailPage />} /></Routes></ConfirmProvider>
      </FavouritesContext>
    </MemoryRouter>);
    fireEvent.click(await screen.findByRole('button', { name: 'Pin to favourites' }));
    expect(set).toHaveBeenCalledWith({ kind: 'DEVICE', key: 'id-dev-1' }, true);
  });
  it('opens command history from a proposal result link', async () => {
    render(<MemoryRouter initialEntries={['/devices/dev-1?tab=commands#command-c1']}>
      <ConfirmProvider><Routes><Route path="/devices/:token" element={<DeviceDetailPage />} /></Routes></ConfirmProvider>
    </MemoryRouter>);
    expect((await screen.findByRole('tab', { name: 'Commands' })).getAttribute('aria-selected')).toBe('true');
  });
  it('reads and shows the device the URL names', async () => {
    render(
      <MemoryRouter initialEntries={['/devices/dev-1?tab=basic']}>
        <ConfirmProvider>
          <GoTo to="/devices/dev-2?tab=basic" />
          <Routes>
            <Route path="/devices/:token" element={<DeviceDetailPage />} />
          </Routes>
        </ConfirmProvider>
      </MemoryRouter>,
    );
    expect(((await screen.findByLabelText('Name')) as HTMLInputElement).value).toBe('Device One');

    fireEvent.click(screen.getByRole('button', { name: 'go-/devices/dev-2?tab=basic' }));
    await waitFor(() =>
      expect(gqlMock).toHaveBeenCalledWith('device-management', expect.anything(), { tokens: ['dev-2'] }),
    );
    await waitFor(async () =>
      expect(((await screen.findByLabelText('Name')) as HTMLInputElement).value).toBe('Device Two'),
    );
  });

  const open = (entry: string) => render(<MemoryRouter initialEntries={[entry]}>
    <ConfirmProvider>
      <GoTo to="/devices/dev-1?tab=basic" />
      <Routes><Route path="/devices/:token" element={<DeviceDetailPage />} /></Routes>
    </ConfirmProvider>
  </MemoryRouter>);
  const isOpen = (name: string) => screen.getByRole('button', { name }).getAttribute('aria-expanded') === 'true';

  // The address of every tab the page had before its sections were grouped.
  it.each([
    ['basic', 'Details', 'Basic'], ['assignment', 'Details', 'Assignment'], ['facets', 'Details', 'Facets'],
    ['connectivity', 'Connection', 'Connectivity'], ['credentials', 'Connection', 'Credentials'],
    ['connect', 'Connection', 'Send data'], ['gateway', 'Connection', 'Gateway'], ['replacement', 'Connection', 'Replacement'],
    ['commands', 'Commands', 'Commands'], ['configuration', 'Commands', 'Configuration'],
  ])('a link to the old tab "%s" opens its section and no other', async (id, tab, section) => {
    open(`/devices/dev-1?tab=${id}`);
    expect((await screen.findByRole('tab', { name: tab })).getAttribute('aria-selected')).toBe('true');
    expect(isOpen(section)).toBe(true);
    expect(document.querySelectorAll('h2 > [aria-expanded="true"]')).toHaveLength(1);
  });

  it('keeps what was typed in a section that is closed, and a second link opens it again', async () => {
    open('/devices/dev-1?tab=basic');
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'Half typed' } });
    fireEvent.click(screen.getByRole('button', { name: 'Basic' }));
    expect(isOpen('Basic')).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'go-/devices/dev-1?tab=basic' }));
    expect(isOpen('Basic')).toBe(true);
    expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('Half typed');
  });

  it('loads a section only when it is opened', async () => {
    open('/devices/dev-1?tab=connectivity');
    await screen.findByRole('button', { name: 'Credentials' });
    const asked = () => gqlMock.mock.calls.some((c) => /query DeviceCredentials/.test(String(c[1])));
    expect(asked()).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'Credentials' }));
    await waitFor(() => expect(asked()).toBe(true));
    expect(isOpen('Connectivity')).toBe(true);
  });
});
