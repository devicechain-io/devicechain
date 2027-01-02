// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import type { DecodedClaims } from '@devicechain/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';

const h = vi.hoisted(() => ({ claims: null as DecodedClaims | null, present: true, status: vi.fn(), set: vi.fn(), mfa: vi.fn() }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
vi.mock('@/lib/capabilities', async (orig) => ({ ...(await orig<object>()), useAreaPresent: () => h.present }));
vi.mock('@/lib/api/assistant-status', () => ({ getAssistantStatus: () => h.status(), setAssistantEnabled: (on: boolean) => h.set(on) }));
vi.mock('@/lib/api/mfa', async (orig) => ({ ...(await orig<object>()), getTenantMfa: () => h.mfa() }));

import TenantSecurityPage from '@/routes/TenantSecurityPage';

const administrator = { typ: 'access', tenant: 'acme', username: 'ada', authorities: ['ai:assistant-policy'], scopeAnchors: [] } as unknown as DecodedClaims;
const LABEL = 'Members can use the assistant';
const mount = () => render(<ToastProvider><ConfirmProvider><TenantSecurityPage /></ConfirmProvider></ToastProvider>);

beforeEach(() => {
  h.claims = administrator;
  h.present = true;
  h.status.mockReset().mockResolvedValue({ instanceEnabled: true, tenantEnabled: false });
  h.set.mockReset();
  h.mfa.mockReset().mockResolvedValue({ token: 'acme', mfaRequired: false, mfaRequiredByTier: false });
});
afterEach(cleanup);

describe('the tenant switch for the assistant', () => {
  it('says what leaves the tenant before and while it is turned on', async () => {
    mount();
    const box = await screen.findByRole('checkbox', { name: LABEL });
    expect(screen.getByText(/receives every question, including anything typed into it.*What the assistant looks up is never sent to it/)).toBeTruthy();
    fireEvent.click(box);
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('including anything typed into it');
    expect(h.set).not.toHaveBeenCalled();
    h.set.mockResolvedValue({});
    h.status.mockResolvedValue({ instanceEnabled: true, tenantEnabled: true });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Turn on' }));
    await waitFor(() => expect(screen.getByRole('checkbox', { name: LABEL }).getAttribute('aria-checked')).toBe('true'));
    expect(h.set.mock.calls).toEqual([[true]]);
  });

  it('turns off without a question, and shows a refusal', async () => {
    h.status.mockResolvedValue({ instanceEnabled: true, tenantEnabled: true });
    h.set.mockRejectedValue(new Error('refused'));
    mount();
    fireEvent.click(await screen.findByRole('checkbox', { name: LABEL }));
    expect(await screen.findByText('refused')).toBeTruthy();
    expect(h.set.mock.calls).toEqual([[false]]);
    expect(screen.getByRole('checkbox', { name: LABEL }).getAttribute('aria-checked')).toBe('true');
  });

  it('can still be turned off, and not on again, when the instance no longer offers it', async () => {
    h.status.mockResolvedValue({ instanceEnabled: false, tenantEnabled: true });
    mount();
    const box = await screen.findByRole('checkbox', { name: LABEL });
    expect(box.getAttribute('aria-checked')).toBe('true');
    expect(screen.getByText('This instance does not offer the assistant.')).toBeTruthy();
    h.set.mockResolvedValue({});
    h.status.mockResolvedValue({ instanceEnabled: false, tenantEnabled: false });
    fireEvent.click(box);
    await waitFor(() => expect(screen.queryByRole('checkbox')).toBeNull());
    expect(h.set.mock.calls).toEqual([[false]]);
  });

  it('is its own grant beside the sign-in requirement', async () => {
    mount();
    await screen.findByRole('checkbox', { name: LABEL });
    expect(screen.getAllByRole('checkbox')).toHaveLength(1);
    expect(h.mfa).not.toHaveBeenCalled();
    cleanup();
    h.claims = { ...administrator, authorities: ['member:write'] };
    h.status.mockClear();
    mount();
    await screen.findByRole('checkbox', { name: 'Require two-factor authentication' });
    expect(screen.getAllByRole('checkbox')).toHaveLength(1);
    expect(h.status).not.toHaveBeenCalled();
  });

  it.each([['the instance does not offer it', () => h.status.mockResolvedValue({ instanceEnabled: false, tenantEnabled: false })],
    ['the area is not deployed', () => { h.present = false; }]])('is not shown when %s', async (_, close) => {
    close();
    mount();
    expect(await screen.findByText('This instance does not offer the assistant.')).toBeTruthy();
    expect(screen.queryByRole('checkbox')).toBeNull();
    cleanup();
    h.claims = { ...administrator, authorities: ['ai:assistant-policy', 'member:write'] };
    mount();
    await screen.findByRole('checkbox', { name: 'Require two-factor authentication' });
    expect(screen.queryByRole('checkbox', { name: LABEL })).toBeNull();
    expect(screen.queryByText('This instance does not offer the assistant.')).toBeNull();
  });
});
