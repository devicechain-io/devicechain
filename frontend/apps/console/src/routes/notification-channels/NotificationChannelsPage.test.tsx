// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The notification-channels list: loading, empty and error states, a populated row (which
// opens the edit drawer, there being no detail route), and the write gate: without
// notification:write there is no create button, no per-row delete, and the drawer says the
// channel is read-only.

import { GraphQLRequestError } from '@devicechain/client';
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { selectOption } from '@/test/select';
import i18n from '@/i18n/config';
import { never, pageOf, renderListPage } from '@/test/list-page';

const h = vi.hoisted(() => ({
  preview: vi.fn(),
  attempts: vi.fn(),
  update: vi.fn(),
  list: vi.fn(),
  remove: vi.fn(),
  claims: { authorities: [] as string[], scopeAnchors: [] as string[] },
}));

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: h.claims }),
}));
vi.mock('@/lib/api/notifications', async (orig) => ({
  ...(await orig<typeof import('@/lib/api/notifications')>()),
  listNotificationChannelRecords: (...a: unknown[]) => h.list(...a),
  // A newer catalogue may answer even if the probe reaches an older pod.
  listNotificationChannelTypes: () => Promise.resolve([
    { id: 'slack', label: 'Slack', available: true },
    { id: 'sms', label: 'SMS', available: true },
  ]),
  updateNotificationChannel: h.update,
  deleteNotificationChannel: (...a: unknown[]) => h.remove(...a),
}));

vi.mock('@/lib/api/sms', () => ({
  readSmsPreview: h.preview,
  recentSmsAttempts: h.attempts,
}));

import NotificationChannelsPage from './NotificationChannelsPage';
import '@/i18n/lazy/entities';

const t = (key: string, opts: Record<string, unknown> = {}) => i18n.t(key, opts);

function row() {
  return {
    token: 'ops-email',
    name: 'Ops email',
    channelType: 'email',
    enabled: true,
    hasSecret: false,
    config: '{}',
  };
}

describe('NotificationChannelsPage', () => {
  beforeEach(() => {
    h.list.mockReset();
    h.preview.mockReset().mockResolvedValue(undefined);
    h.attempts.mockReset().mockResolvedValue([]);
    h.update.mockReset();
    h.remove.mockReset();
    h.claims = { authorities: ['notification:read', 'notification:write'], scopeAnchors: [] };
  });
  afterEach(cleanup);

  it('shows the loading state while the list is read', () => {
    h.list.mockReturnValue(never());
    renderListPage(<NotificationChannelsPage />);
    expect(screen.getByRole('status').textContent).toBe(t('common:loading'));
    expect(screen.queryByRole('table')).toBeNull();
  });

  it('shows the empty state, not an empty table, when there are none', async () => {
    h.list.mockResolvedValue(pageOf([]));
    renderListPage(<NotificationChannelsPage />);
    expect(await screen.findByText(t('entities:notificationChannelListEmpty'))).toBeTruthy();
    expect(screen.queryByRole('table')).toBeNull();
  });

  it('shows the error, not an empty table, when the read fails', async () => {
    h.list.mockImplementation(() => Promise.reject(new GraphQLRequestError('upstream exploded', 500)));
    renderListPage(<NotificationChannelsPage />);
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('upstream exploded');
    expect(screen.queryByText(t('entities:notificationChannelListEmpty'))).toBeNull();
    expect(screen.queryByRole('table')).toBeNull();
  });

  it('lists a row that opens its edit drawer', async () => {
    h.list.mockResolvedValue(pageOf([row()]));
    renderListPage(<NotificationChannelsPage />);
    const rowEl = await screen.findByRole('button', { name: /Ops email/ });
    fireEvent.click(rowEl);
    expect(await screen.findByText(t('entities:notificationChannelEdit', { token: row().name }))).toBeTruthy();
  });

  it('offers create and delete to a writer', async () => {
    h.list.mockResolvedValue(pageOf([row()]));
    renderListPage(<NotificationChannelsPage />);
    await screen.findByRole('table');
    expect(screen.getByRole('button', { name: new RegExp(t('entities:notificationChannelNew')) })).toBeTruthy();
    expect(screen.getByRole('button', { name: t('common:delete') })).toBeTruthy();
  });

  it('offers neither create nor delete to a read-only member, whose drawer is read-only', async () => {
    h.claims = { authorities: ['notification:read'], scopeAnchors: [] };
    h.list.mockResolvedValue(pageOf([row()]));
    renderListPage(<NotificationChannelsPage />);
    const rowEl = await screen.findByRole('button', { name: /Ops email/ });
    expect(screen.queryByRole('button', { name: new RegExp(t('entities:notificationChannelNew')) })).toBeNull();
    expect(screen.queryByRole('button', { name: t('common:delete') })).toBeNull();
    fireEvent.click(rowEl);
    expect(await screen.findByText(t('entities:notificationChannelReadOnly'))).toBeTruthy();
  });
  it('says the channel was not deleted, and refreshes the list, when the server answers false', async () => {
    h.list.mockResolvedValue(pageOf([row()]));
    h.remove.mockResolvedValue(false);
    renderListPage(<NotificationChannelsPage />);
    await screen.findByRole('table');
    fireEvent.click(screen.getByRole('button', { name: t('common:delete') }));
    const buttons = await screen.findAllByRole('button', { name: t('common:delete') });
    fireEvent.click(buttons[buttons.length - 1]);
    expect(await screen.findByText(t('common:notDeletedToast', { token: row().name }))).toBeTruthy();
    expect(screen.queryByText(t('entities:notificationChannelDeletedToast', { token: row().name }))).toBeNull();
    await waitFor(() => expect(h.list).toHaveBeenCalledTimes(2));
  });

  const preview = { available: true, dailyLimit: 12, usedToday: 4 };
  const smsRow = { ...row(), channelType: 'sms', hasSecret: true, config: '{"locale":"de"}' };

  async function openText() {
    h.list.mockResolvedValue(pageOf([smsRow]));
    h.preview.mockResolvedValue(preview);
    renderListPage(<NotificationChannelsPage />);
    fireEvent.click(await screen.findByRole('button', { name: new RegExp(row().name) }));
    await screen.findByText(t('entities:notificationChannelEdit', { token: row().name }));
  }

  it.each([null, undefined])('hides sms when the probe returns %s even if the catalogue lists it', async (answer) => {
    h.preview.mockResolvedValue(answer);
    h.list.mockResolvedValue(pageOf([row()]));
    renderListPage(<NotificationChannelsPage />);
    await screen.findByRole('table');
    expect(screen.queryByText(t('deviceProfiles:smsUnavailable'))).toBeNull();
    expect(screen.queryByRole('alert')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: t('entities:notificationChannelNew') }));
    fireEvent.pointerDown(await screen.findByRole('combobox'), { button: 0, pointerType: 'mouse' });
    await screen.findByRole('listbox');
    const options = screen.getAllByRole('option').map((option) => option.textContent?.trim());
    expect(options).toEqual(['Slack']);
  });

  it('offers the preview at the daily limit and requires fresh consent for a complete create', async () => {
    h.preview.mockResolvedValue({ ...preview, available: false, usedToday: 12 });
    h.list.mockResolvedValue(pageOf([row()]));
    renderListPage(<NotificationChannelsPage />);
    await screen.findByText(t('deviceProfiles:smsLimit'));
    expect(screen.getByText(t('deviceProfiles:smsUsage', { used: 12, limit: 12 }))).toBeTruthy();
    fireEvent.click(await screen.findByRole('button', { name: t('entities:notificationChannelNew') }));
    await selectOption(await screen.findByRole('combobox'), t('deviceProfiles:smsType'));
    const token = screen.getByLabelText(t('common:colToken'));
    fireEvent.change(token, { target: { value: 'ops' } });
    for (const key of ['smsAccount', 'smsToken', 'smsFrom', 'smsTo']) {
      const input = screen.getByLabelText(t('deviceProfiles:' + key));
      // Only the token is hidden: a mistyped number must be visible before it is saved.
      expect(input.getAttribute('type') === 'password').toBe(key === 'smsToken');
      fireEvent.change(input, { target: { value: 'typed' } });
    }
    const save = screen.getByRole('button', { name: t('entities:notificationChannelCreateAction') });
    expect(save.hasAttribute('disabled')).toBe(true);
    fireEvent.click(screen.getByRole('checkbox', { name: t('deviceProfiles:smsConsent') }));
    expect(save.hasAttribute('disabled')).toBe(false);
  });

  it('never echoes stored or submitted details, even on a server error', async () => {
    await openText();
    expect(await screen.findByText(t('deviceProfiles:smsStored'))).toBeTruthy();
    const values = ['testAccount72', 'typedSecret89', '+12025550101', '+12025550102'];
    const inputs = Array.from(document.querySelectorAll<HTMLInputElement>('input[id^="sms-"]'));
    expect(inputs.map((x) => x.value)).toEqual(['', '', '', '']);
    inputs.forEach((x, i) => fireEvent.change(x, { target: { value: values[i] } }));
    const save = screen.getByRole('button', { name: t('common:saveChanges') });
    expect(save.hasAttribute('disabled')).toBe(true);
    fireEvent.click(screen.getByRole('checkbox', { name: t('deviceProfiles:smsConsent') }));
    h.update.mockRejectedValueOnce(new Error(values.join(' ')));
    fireEvent.click(save);
    await screen.findByText(t('deviceProfiles:smsSaveError'));
    for (const value of values) {
      expect(document.body.textContent).not.toContain(value);
      expect(window.location.href).not.toContain(value);
    }
    h.update.mockResolvedValue({});
    fireEvent.click(save);
    await waitFor(() => expect(screen.queryByText(t('deviceProfiles:smsStored'))).toBeNull());
    fireEvent.click(await screen.findByRole('button', { name: new RegExp(row().name) }));
    await screen.findByText(t('deviceProfiles:smsStored'));
    expect(screen.queryAllByDisplayValue(/1202555|typedSecret89|testAccount72/)).toHaveLength(0);
  });

  it('says that the preview is off only to a tenant that has a text channel', async () => {
    h.preview.mockResolvedValue(null);
    h.list.mockResolvedValue(pageOf([smsRow]));
    renderListPage(<NotificationChannelsPage />);
    expect(await screen.findByText(t('deviceProfiles:smsUnavailable'))).toBeTruthy();
  });

  it('shows the reason the server gives when it holds nothing that was typed', async () => {
    await openText();
    fireEvent.change(screen.getByLabelText(t('common:colName')), { target: { value: 'Other' } });
    h.update.mockRejectedValueOnce(new Error('to must be a phone number'));
    fireEvent.click(screen.getByRole('button', { name: t('common:saveChanges') }));
    expect(await screen.findByText('to must be a phone number')).toBeTruthy();
  });

  it('ends consent only after confirmation and disables the channel in the same write', async () => {
    await openText();
    const end = t('deviceProfiles:smsEnd');
    fireEvent.click(await screen.findByRole('button', { name: end }));
    await screen.findByText(t('deviceProfiles:smsEndHelp'));
    expect(h.update).not.toHaveBeenCalled();
    const dialog = await screen.findByRole('dialog', { name: t('deviceProfiles:smsEndTitle') });
    fireEvent.click(within(dialog).getByRole('button', { name: end }));
    await waitFor(() => expect(h.update).toHaveBeenCalledWith(smsRow.token, { secret: null, enabled: false }));
  });

  it('shows attempts to readers without credential, save or end consent controls', async () => {
    h.claims.authorities = ['notification:read'];
    h.attempts.mockResolvedValue([
      { id: '1', attemptedAt: '2026-12-01T12:00:00Z', status: 'UNKNOWN', errorCode: null },
      { id: '2', attemptedAt: '2026-12-01T12:01:00Z', status: 'FAILED', errorCode: 'UNCONFIRMED' },
      { id: '3', attemptedAt: '2026-12-01T12:02:00Z', status: 'NOT_ATTEMPTED', errorCode: 'DAILY_LIMIT' },
    ]);
    await openText();
    expect(await screen.findByText(t('deviceProfiles:smsDailyLimit'))).toBeTruthy();
    expect(screen.getAllByText(t('deviceProfiles:smsUnknown'))).toHaveLength(2);
    expect(screen.queryByText(t('deviceProfiles:smsAccount'))).toBeNull();
    expect(screen.queryByRole('button', { name: t('deviceProfiles:smsEnd') })).toBeNull();
    expect(screen.queryByRole('button', { name: t('common:saveChanges') })).toBeNull();
  });
});
