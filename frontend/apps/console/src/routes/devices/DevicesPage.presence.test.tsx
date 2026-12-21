// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The presence filter on the device list. Presence lives in device-state, so the list is read
// from there (page and total are the server's) and the device records fetched for that page.
// Only the transport is faked.
import '@/i18n/config';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ gql: vi.fn(), authorities: ['*'] as string[] }));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { username: 'ann', authorities: h.authorities, scopeAnchors: [] } }),
}));
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => h.gql(...args) };
});

import DevicesPage from './DevicesPage';

const TYPE = { id: 't1', token: 'pump', name: 'Pump', icon: null, backgroundColor: null, foregroundColor: null, borderColor: null };
const device = (token: string) => ({
  id: token, token, name: `Device ${token}`, description: null, externalId: null, metadata: null,
  createdAt: '2026-10-01T00:00:00Z', enabled: true, disabledAt: null, deviceType: TYPE,
});

let sent: { op: string; variables: any }[] = [];
beforeEach(() => {
  h.authorities = ['*'];
  sent = [];
  h.gql.mockImplementation((service: string, doc: unknown, variables: any) => {
    if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
    const op = /(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1] ?? '';
    sent.push({ op, variables });
    switch (op) {
      case 'DeviceStatesPage':
        // A 120-row filtered set, of which this is page 2: the total is the server's.
        return Promise.resolve({
          deviceStates: {
            results: [{ deviceToken: 'a' }, { deviceToken: 'gone' }, { deviceToken: 'b' }],
            pagination: { pageStart: 21, pageEnd: 23, totalRecords: 120 },
          },
        });
      case 'DevicesByTokenRows':
        // 'gone' no longer exists as a device.
        return Promise.resolve({ devicesByToken: variables.tokens.filter((t: string) => t !== 'gone').map(device) });
      case 'Devices':
        return Promise.resolve({ devices: { results: [device('plain')], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } });
      default:
        return Promise.resolve({ deviceStatesByDeviceToken: [] });
    }
  });
});
afterEach(cleanup);

const renderPage = (search = '') =>
  render(
    <MemoryRouter initialEntries={[`/devices${search}`]}>
      <DevicesPage />
    </MemoryRouter>,
  );
const ops = (op: string) => sent.filter((s) => s.op === op).map((s) => s.variables);

describe('device list presence filter', () => {
  it.each([
    ['online', { active: true }],
    ['offline', { active: false }],
    ['disconnected', { active: false, presenceSource: 'ASSERTED' }],
  ])('asks device-state for %s and lists only that page\'s devices', async (presence, expected) => {
    renderPage(`?presence=${presence}`);
    await screen.findByText('Device a');
    expect(screen.getByText('Device b')).toBeTruthy();
    expect(ops('DeviceStatesPage')[0].criteria).toEqual({ pageNumber: 1, pageSize: 20, ...expected });
    expect(ops('DevicesByTokenRows')[0].tokens).toEqual(['a', 'gone', 'b']);
    // The device list itself is not asked: its page could not honour the filter.
    expect(ops('Devices')).toHaveLength(0);
  });

  it('is ignored without state:read, and the plain list is read', async () => {
    h.authorities = ['device:read'];
    renderPage('?presence=online');
    await screen.findByText('Device plain');
    expect(ops('DeviceStatesPage')).toHaveLength(0);
    expect(screen.queryByLabelText('Status')).toBeNull();
  });

  it('shows the filter and says it stands alone while it is applied', async () => {
    renderPage('?presence=offline');
    await screen.findByText('Device a');
    expect(screen.getByRole('combobox', { name: /Status/ })).toBeTruthy();
    expect(screen.getByText(/not combined with the other filters/)).toBeTruthy();
  });

  it('reads the plain list when no presence is chosen', async () => {
    renderPage();
    await waitFor(() => expect(ops('Devices')).toHaveLength(1));
    expect(ops('DeviceStatesPage')).toHaveLength(0);
  });
});
