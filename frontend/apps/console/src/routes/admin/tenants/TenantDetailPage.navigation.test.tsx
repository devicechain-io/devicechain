// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Moving straight from one tenant to another on the same detail route. The tenant is found in
// a list that does not reload when only the token changes, and TenantForm seeds every field
// from the tenant it is first handed — so without a remount the second tenant's page showed
// the FIRST tenant's name, tier and governance overrides, and Save wrote them all to the
// second tenant.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useNavigate } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AdminTenant } from '@/lib/api/admin';

const { updateTenant, deleteTenant } = vi.hoisted(() => ({ updateTenant: vi.fn(), deleteTenant: vi.fn() }));

const TIER = { token: 'gold', name: 'Gold', color: '#d4af37' };
function tenant(token: string, name: string, ssoEnforced = false): AdminTenant {
  return {
    id: `id-${token}`,
    revision: `rev-${token}`,
    token,
    name,
    enabled: true,
    purgeState: 'active',
    purgeEpoch: null,
    ssoEnforced,
    mfaRequired: false,
    mfaRequiredByTier: false,
    tier: TIER,
    config: '',
    ingestReadingsPerSecond: null,
    ingestBurst: null,
    outboundCallsPerSecond: null,
    outboundBurst: null,
    aiExternalEnabled: false,
    aiInferenceRequestsPerMinute: null,
    aiInferenceBurst: null,
    provisioningRegistrationsPerSecond: null,
    provisioningBurst: null,
    heldCommandCeiling: null,
    shedPriority: null,
    geoFencePositionCeiling: null,
    geoFenceCeiling: null,
    geoFencePositionBudget: null,
    effectiveSettings: [],
    effectiveScalarSettings: [],
    createdAt: '2026-08-01T00:00:00Z',
    updatedAt: '2026-08-01T00:00:00Z',
  };
}

vi.mock('@/lib/api/admin', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api/admin')>();
  return {
    ...actual,
    listTenants: () => Promise.resolve([tenant('acme', 'Acme Corp'), tenant('globex', 'Globex Inc', true)]),
    listTenantTiers: () => Promise.resolve([TIER]),
    deleteTenant,
    updateTenant: (...args: unknown[]) => {
      updateTenant(...args);
      return Promise.resolve(tenant('globex', 'Globex Plus'));
    },
  };
});
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: false, isIdentityAuthenticated: true }),
}));
// The side panels read their own areas; none of them is what this test is about.
vi.mock('@/routes/admin/tenants/TenantSettingsPanel', () => ({ TenantSettingsPanel: () => null }));
vi.mock('@/routes/admin/tenants/TenantSsoPanel', () => ({ TenantSsoPanel: () => 'sso panel' }));
vi.mock('@/routes/admin/tenants/TenantAiModelsPanel', () => ({ TenantAiModelsPanel: () => null }));
vi.mock('./TenantDeletionPanel', () => ({ TenantDeletionPanel: () => null }));
vi.mock('@/components/AreaUnavailable', () => ({ AreaGate: () => null }));

import TenantDetailPage from './TenantDetailPage';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';

function GoTo({ to }: { to: string }) {
  const navigate = useNavigate();
  return (
    <button type="button" onClick={() => navigate(to)}>
      go-{to}
    </button>
  );
}

afterEach(cleanup);

describe('TenantDetailPage across a direct tenant-to-tenant navigation', () => {
  it('the form shows the NEW tenant, and Save writes the new tenant’s values', async () => {
    render(
      <MemoryRouter initialEntries={['/admin/tenants/acme']}>
        <ConfirmProvider>
          <GoTo to="/admin/tenants/globex" />
          <Routes>
            <Route path="/admin/tenants/:token" element={<TenantDetailPage />} />
          </Routes>
        </ConfirmProvider>
      </MemoryRouter>,
    );
    await waitFor(async () =>
      expect(((await screen.findByLabelText('Name')) as HTMLInputElement).value).toBe('Acme Corp'),
    );

    fireEvent.click(screen.getByRole('button', { name: 'go-/admin/tenants/globex' }));
    await waitFor(async () =>
      expect(((await screen.findByLabelText('Name')) as HTMLInputElement).value).toBe('Globex Inc'),
    );

    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Globex Plus' } });
    const save = await screen.findByRole('button', { name: 'Save changes' });
    await waitFor(() => expect((save as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(save);
    await waitFor(() => expect(updateTenant).toHaveBeenCalledTimes(1));
    expect(updateTenant).toHaveBeenCalledWith('globex', { expectedRevision: 'rev-globex', name: 'Globex Plus' });
  });

  it('keeps the sign-in rules in their own tab and says in the header when one is on', async () => {
    render(
      <MemoryRouter initialEntries={['/admin/tenants/globex']}>
        <ConfirmProvider>
          <Routes>
            <Route path="/admin/tenants/:token" element={<TenantDetailPage />} />
          </Routes>
        </ConfirmProvider>
      </MemoryRouter>,
    );
    expect(await screen.findByText('SSO required')).toBeTruthy();
    expect(screen.queryByText('Two-factor required')).toBeNull();
    expect(screen.queryByText('sso panel')).toBeNull();
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Security' }));
    expect(screen.getByText('sso panel')).toBeTruthy();
    expect(screen.getByText('Two-factor authentication')).toBeTruthy();
  });

  it('confirms deletion with the tenant name and ID before sending that ID', async () => {
    deleteTenant.mockResolvedValue(true);
    render(
      <MemoryRouter initialEntries={['/admin/tenants/acme']}>
        <ConfirmProvider>
          <Routes>
            <Route path="/admin/tenants/:token" element={<TenantDetailPage />} />
            <Route path="/admin/tenants" element={null} />
          </Routes>
        </ConfirmProvider>
      </MemoryRouter>,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('Delete “Acme Corp” (tenant ID acme)?');
    expect(deleteTenant).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(deleteTenant).toHaveBeenCalledWith('acme'));
  });
});
