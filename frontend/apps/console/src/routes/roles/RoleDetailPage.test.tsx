// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { listTenantAuthorities, listTenantRoles, updateTenantRole } from '@/lib/api/members';
import i18n from '@/i18n/config';
import RoleDetailPage from './RoleDetailPage';

vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { authorities: ['*'], scopeAnchors: [] } }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => vi.fn() }));
vi.mock('@/lib/api/members', () => ({
  listTenantRoles: vi.fn(),
  listTenantAuthorities: vi.fn(),
  updateTenantRole: vi.fn(),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const propose = 'alarm:propose-delegated-ack';
const review = 'alarm:review-delegated-ack';
const ordinary = 'alarm:read';
const box = (name: string) => screen.getByRole('checkbox', { name });

async function openRole(authorities: string[], preview = true) {
  vi.mocked(listTenantRoles).mockResolvedValue([
    { token: 'ops', name: 'Ops', description: 'Operations', owner: 'TENANT', authorities },
  ]);
  vi.mocked(listTenantAuthorities).mockResolvedValue(preview ? ['*', ordinary, propose, review] : ['*', ordinary]);
  render(
    <MemoryRouter initialEntries={['/roles/ops']}>
      <Routes>
        <Route path="/roles/:token" element={<RoleDetailPage />} />
      </Routes>
    </MemoryRouter>,
  );
  await screen.findByRole('checkbox', { name: ordinary });
}

it('keeps stored delegated grants removable after Preview is switched off', async () => {
  await openRole(['*', propose], false);
  expect(box(propose).getAttribute('aria-checked')).toBe('true');
  expect(screen.queryByRole('checkbox', { name: review })).toBeNull();
  fireEvent.click(box(propose));
  expect(screen.queryByRole('checkbox', { name: propose })).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: i18n.t('common:saveChanges') }));
  expect(updateTenantRole).toHaveBeenCalledWith('ops', expect.objectContaining({ authorities: ['*'] }));
});

it('checks and locks ordinary permissions only for a wildcard role', async () => {
  await openRole(['*']);
  expect(box(ordinary).getAttribute('aria-checked')).toBe('true');
  expect(box(ordinary).hasAttribute('disabled')).toBe(true);
  for (const grant of [propose, review]) {
    expect(box(grant).getAttribute('aria-checked')).toBe('false');
    expect(box(grant).hasAttribute('disabled')).toBe(false);
  }
});

it('keeps an explicit grant editable alongside a wildcard', async () => {
  await openRole(['*', review]);
  expect(box(review).getAttribute('aria-checked')).toBe('true');
  expect(box(propose).getAttribute('aria-checked')).toBe('false');
  fireEvent.click(box(review));
  expect(box(review).getAttribute('aria-checked')).toBe('false');
  fireEvent.click(box(propose));
  fireEvent.click(screen.getByRole('button', { name: i18n.t('common:saveChanges') }));
  expect(updateTenantRole).toHaveBeenCalledWith('ops', expect.objectContaining({ authorities: ['*', propose] }));
});
