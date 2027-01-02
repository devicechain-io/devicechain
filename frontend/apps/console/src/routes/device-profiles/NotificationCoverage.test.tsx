// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// An instance without the notification area must show NO coverage panel: there is nothing to
// check and nowhere to create a policy. The present-area case is the control, so "renders
// nothing" cannot pass merely because the panel never renders in this harness.

import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const listFunctionalAreas = vi.fn();
vi.mock('@/lib/api/user-management', () => ({ listFunctionalAreas: (...a: unknown[]) => listFunctionalAreas(...a) }));
vi.mock('@/lib/api/admin', () => ({ listAdminFunctionalAreas: vi.fn(async () => []) }));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({
    isAuthenticated: true,
    isIdentityAuthenticated: false,
    isLoading: false,
    claims: { authorities: ['notification:write'] },
  }),
}));
const listChannels = vi.fn();
const createPolicy = vi.fn();
const listNotificationPolicies = vi.fn(async () => []);
vi.mock('@/lib/api/notifications', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  listNotificationPolicies: () => listNotificationPolicies(),
  listNotificationChannels: () => listChannels(),
  createSeverityPolicy: (...args: unknown[]) => createPolicy(...args),
}));

import { AreaCapabilityProvider } from '@/lib/capabilities';
import { NotificationCoverage } from './NotificationCoverage';

afterEach(cleanup);
beforeEach(() => {
  listFunctionalAreas.mockReset();
  listNotificationPolicies.mockClear();
});

const mount = () =>
  render(
    <MemoryRouter>
      <AreaCapabilityProvider>
        <NotificationCoverage severity="major" />
      </AreaCapabilityProvider>
    </MemoryRouter>,
  );

describe('NotificationCoverage and the area catalogue', () => {
  it('renders the panel when notification-management is deployed', async () => {
    listFunctionalAreas.mockResolvedValue(['user-management', 'notification-management']);
    const { container } = mount();
    await waitFor(() => expect(container.querySelector('[data-shot="rule-coverage"]')).not.toBeNull());
    await waitFor(() => expect(screen.queryByTestId('coverage-uncovered')).not.toBeNull());
  });

  it('uses the sms channel recipient without a recipients field or rule addresses', async () => {
    listFunctionalAreas.mockResolvedValue(['user-management', 'notification-management']);
    listChannels.mockResolvedValue([{ token: 'text', name: 'Ops', channelType: 'sms', enabled: true }]);
    const { container } = mount();
    await screen.findByTestId('coverage-uncovered');
    fireEvent.click(container.querySelector('[data-shot="rule-coverage-create"]')!);
    const severity = i18n.t('alarms:sevMajor').toLowerCase();
    const submit = screen.getByRole('button', { name: i18n.t('deviceProfiles:coverageCreateConfirm', { severity }) });
    await waitFor(() => expect(submit.hasAttribute('disabled')).toBe(false));
    expect(container.querySelector('#dr-coverage-recipients')).toBeNull();
    fireEvent.click(submit);
    expect(createPolicy).toHaveBeenCalledWith(expect.objectContaining({ channelToken: 'text', recipients: undefined }));
  });

  it('renders nothing once the catalogue says the area is absent', async () => {
    listFunctionalAreas.mockResolvedValue(['user-management', 'device-management']);
    const { container } = mount();
    // Until the catalogue answers the status is unknown, which fails open; it must then retract.
    await waitFor(() => expect(listFunctionalAreas).toHaveBeenCalled());
    await waitFor(() => expect(container.querySelector('[data-shot="rule-coverage"]')).toBeNull());
    expect(container.textContent).toBe('');
  });
});
