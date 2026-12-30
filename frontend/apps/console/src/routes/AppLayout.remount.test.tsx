// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ claims: { tenant: 'acme', username: 'alice', scopeAnchors: ['customer:a', 'customer:b'], exp: 1 } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

function Counter({ name }: { name: string }) {
  const [count, setCount] = useState(0);
  return <button onClick={() => setCount(count + 1)}>{name}: {count}</button>;
}
function Pass({ children }: { children?: ReactNode }) {
  return <>{children}</>;
}
vi.mock('@/auth/TenantProvider', () => ({
  TenantProvider: ({ children }: { children: ReactNode }) => <><Counter name="tenant" />{children}</>,
}));
vi.mock('@/auth/CurrentUserProvider', () => ({
  CurrentUserProvider: ({ children }: { children: ReactNode }) => <><Counter name="user" />{children}</>,
}));
vi.mock('@/components/ui/sidebar', () => ({
  SidebarProvider: Pass,
  SidebarInset: Pass,
  SidebarPage: Pass,
  SidebarSkipLink: () => null,
  SidebarTrigger: () => null,
}));
vi.mock('@/routes/AppSidebar', async (orig) => ({
  ...(await orig<typeof import('@/routes/AppSidebar')>()), AppSidebar: () => null, useVisibleNav: () => [],
}));
vi.mock('@/routes/TenantChip', () => ({ TenantChip: () => null }));
vi.mock('@/components/ui/error-boundary', () => ({ ErrorBoundary: Pass }));
vi.mock('@/components/RouteSuspense', () => ({ RouteSuspense: Pass }));

import { useAnnounceTitle } from '@/components/ui/top-bar';
import AppLayout from './AppLayout';

function LayoutRoute() {
  return (
    <MemoryRouter initialEntries={['/devices/pump-1']}>
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/devices/:id" element={<Counter name="page" />} />
        </Route>
      </Routes>
    </MemoryRouter>
  );
}

beforeEach(() => {
  h.claims = { tenant: 'acme', username: 'alice', scopeAnchors: ['customer:a', 'customer:b'], exp: 1 };
});
afterEach(cleanup);

function editState() {
  for (const name of ['tenant', 'user', 'page']) {
    fireEvent.click(screen.getByRole('button', { name: `${name}: 0` }));
    expect(screen.getByRole('button', { name: `${name}: 1` })).toBeTruthy();
  }
}

describe('AppLayout session identity', () => {
  it.each([
    { tenant: 'other' },
    { username: 'bob' },
    { scopeAnchors: ['customer:a'] },
  ])('remounts providers and the open page when identity or rights change: %o', (change) => {
    const view = render(<LayoutRoute />);
    editState();
    h.claims = { ...h.claims, ...change };
    view.rerender(<LayoutRoute />);
    for (const name of ['tenant', 'user', 'page']) {
      expect(screen.getByRole('button', { name: `${name}: 0` })).toBeTruthy();
    }
  });

  it('preserves provider and page state when tokens refresh for the same identity', () => {
    const view = render(<LayoutRoute />);
    editState();
    h.claims = { ...h.claims, exp: 2 };
    view.rerender(<LayoutRoute />);
    for (const name of ['tenant', 'user', 'page']) {
      expect(screen.getByRole('button', { name: `${name}: 1` })).toBeTruthy();
    }
  });
});

it('leads back to the record a page says it belongs to, and to its list until then', () => {
  function Review({ profile }: { profile?: string }) {
    useAnnounceTitle('Review', profile ? { to: `/device-profiles/${profile}?tab=change-review`, label: profile } : undefined);
    return null;
  }
  const page = (profile?: string) => (
    <MemoryRouter initialEntries={['/automation-reviews/r1']}>
      <Routes><Route element={<AppLayout />}><Route path="/automation-reviews/:id" element={<Review profile={profile} />} /></Route></Routes>
    </MemoryRouter>
  );
  const view = render(page());
  expect(screen.getByRole('link').getAttribute('href')).toBe('/device-profiles');
  view.rerender(page('pump'));
  expect(screen.getByRole('link', { name: 'pump' }).getAttribute('href')).toBe('/device-profiles/pump?tab=change-review');
});
