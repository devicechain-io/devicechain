// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The tenant-wide event history. The event reads admit a member limited to some customers and
// apply that scope themselves, so the page must be open to them, send the same search an
// unscoped member sends, and show exactly what comes back.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock, claims } = vi.hoisted(() => ({
  gqlMock: vi.fn(),
  claims: {
    value: { tenant: 'oem', username: 'ann', roles: [], authorities: ['event:read'], typ: 'access', scopeAnchors: [] as string[] },
  },
}));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: claims.value }) }));

import EventsPage from './EventsPage';
import { scopedRouteAllowed } from '@/lib/scope';

const served = {
  events: {
    results: [
      { id: 'a', deviceToken: 'acme-1', eventType: 3, occurredTime: '2026-12-01T10:00:00Z', source: 'mqtt' },
      { id: 'b', deviceToken: 'acme-2', eventType: 2, occurredTime: '2026-12-01T09:00:00Z', source: 'http' },
    ],
    pagination: { pageStart: 1, pageEnd: 2, hasMore: false, totalRecords: null },
  },
};

function renderPage(authorities: string[], scopeAnchors: string[], path = '/events') {
  claims.value = { ...claims.value, authorities, scopeAnchors };
  render(
    <MemoryRouter initialEntries={[path]}>
      <EventsPage />
    </MemoryRouter>,
  );
}

const criteria = () => (gqlMock.mock.calls[gqlMock.mock.calls.length - 1][2] as { criteria: Record<string, unknown> }).criteria;

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
  gqlMock.mockResolvedValue(served);
});

describe('the event history page', () => {
  it('is a route a customer-scoped member may open', () => {
    expect(scopedRouteAllowed('/events')).toBe(true);
  });

  it.each([
    ['a customer-scoped member', ['customer:acme']],
    ['an unscoped member', []],
  ])('sends %s the same search and shows exactly the rows returned', async (_who, scope) => {
    renderPage(['event:read'], scope);
    expect(await screen.findByRole('link', { name: 'acme-1' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'acme-2' })).toBeTruthy();
    expect(screen.getAllByRole('row')).toHaveLength(3);
    const sent = criteria();
    expect(sent).toMatchObject({ pageNumber: 1, includeTotal: false });
    // Tenant-wide and last-day by default; no device, and no anchor invented from the scope.
    expect(sent.deviceToken).toBeUndefined();
    expect(sent.anchor).toBeUndefined();
    expect(Date.parse(sent.endTime as string) - Date.parse(sent.startTime as string)).toBe(24 * 3_600_000);
  });

  it('narrows to the device named in the link, and to one typed', async () => {
    renderPage(['event:read'], [], '/events?device=acme-1');
    await screen.findByRole('link', { name: 'acme-1' });
    expect(criteria().deviceToken).toBe('acme-1');
    fireEvent.change(screen.getByRole('textbox', { name: 'Device token' }), { target: { value: ' acme-2 ' } });
    await waitFor(() => expect(criteria().deviceToken).toBe('acme-2'));
  });

  it('asks nothing of a member whose role cannot read events', async () => {
    renderPage(['device:read'], []);
    expect(await screen.findByText('Your role cannot read events.')).toBeTruthy();
    expect(gqlMock).not.toHaveBeenCalled();
  });
});
