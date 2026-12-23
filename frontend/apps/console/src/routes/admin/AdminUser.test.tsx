// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { AuthProvider, useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { SidebarProvider } from '@/components/ui/sidebar';
import i18n from '@/i18n/config';
import { AdminUser } from './AdminUser';

vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql: vi.fn(),
}));
vi.mock('@/lib/hooks/use-metrics-available', () => ({ useMetricsAvailable: () => false }));
vi.mock('@/lib/hooks/use-mobile', () => ({ useIsMobile: () => false }));

afterEach(() => {
  cleanup();
  localStorage.clear();
});

function RefreshRoster() {
  const { refreshMemberships } = useAuth();
  return <Button onClick={refreshMemberships}>Refresh roster</Button>;
}

function ActiveTenant() {
  return <div>{useAuth().claims?.tenant}</div>;
}

it('lists IDs first, adds names when they arrive and enters with the original ID', async () => {
  await i18n.changeLanguage('en');
  const jwt = (claims: Record<string, string>) =>
    'h.' + btoa(JSON.stringify({ ...claims, exp: Math.floor(Date.now() / 1000) + 3600 })) + '.s';
  const identityToken = jwt({ username: 'operator@example.com' });
  const tenant = 'legacy-tenant-id';
  const membership = { tenant, roles: [], ssoRequired: false };
  localStorage.setItem('dc-identity', JSON.stringify({ identityToken, superuser: true, memberships: [membership, { ...membership, tenant: 'other-tenant' }] }));
  const accessToken = jwt({ tenant });
  const refreshToken = jwt({ tenant, jti: 'refresh' });
  const request = vi.mocked(gql);
  let finishEarlier!: () => void;
  const earlier = new Promise<void>((resolve) => { finishEarlier = resolve; });
  request.mockImplementation(async (_service, document) => {
    const text = String(document);
    if (text.includes('IdentityMembershipNames')) {
      await earlier;
      return { identityMemberships: [{ tenant, tenantName: 'New Works' }, { tenant: 'other-tenant', tenantName: null }] };
    }
    if (text.includes('IdentityMemberships')) return { identityMemberships: [membership, { ...membership, tenant: 'other-tenant' }] };
    return { selectTenant: { accessToken, refreshToken } };
  });

  render(
    <MemoryRouter initialEntries={['/admin']}>
      <AuthProvider>
        <Routes>
          <Route path="/admin" element={<SidebarProvider><RefreshRoster /><AdminUser /></SidebarProvider>} />
          <Route path="/" element={<ActiveTenant />} />
        </Routes>
      </AuthProvider>
    </MemoryRouter>,
  );

  fireEvent.click(screen.getByRole('button', { name: 'Refresh roster' }));
  const switchLabel = i18n.t('userMenu:switchToTenant');
  fireEvent.keyDown(screen.getByRole('button', { name: /operator@example.com/ }), { key: 'Enter' });
  fireEvent.click(await screen.findByRole('menuitem', { name: switchLabel }));
  expect(await screen.findByRole('dialog', { name: switchLabel })).toBeTruthy();
  // The IDs are listed and usable before the names answer.
  expect(screen.getByRole('button', { name: tenant })).toBeTruthy();
  await act(async () => finishEarlier());
  fireEvent.click(await screen.findByRole('button', { name: 'New Works', description: tenant }));
  await waitFor(() => expect(request).toHaveBeenLastCalledWith(
    'user-management', expect.anything(), { identityToken, tenant }, { anonymous: true },
  ));
  expect(await screen.findByText(tenant)).toBeTruthy();
  expect(JSON.parse(localStorage.getItem('dc-auth')!)).toEqual({ accessToken, refreshToken });
});
