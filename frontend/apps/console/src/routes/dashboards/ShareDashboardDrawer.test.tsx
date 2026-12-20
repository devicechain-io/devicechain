// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { buildSchema, graphql } from 'graphql';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
// The viewer's own reader of the fragment, so the test judges the link this screen builds by the
// code that has to accept it, not by a copy of its pattern.
import { shareCredential } from '../../../../dashboard/src/share-api';
import { ShareDashboardDrawer } from './ShareDashboardDrawer';

const fixture = vi.hoisted(() => ({
  authorities: [] as string[],
  customers: [{ token: 'harbor', name: 'Harbor Foods' }],
}));

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: {
    tenant: 'harbor-operations',
    username: 'member@example.test',
    typ: 'access',
    authorities: fixture.authorities,
  } }),
}));
vi.mock('@/lib/api/customers', () => ({
  listCustomers: async () => ({ results: fixture.customers, pagination: { pageEnd: 1, totalRecords: 1 } }),
}));
vi.mock('@/lib/api/device-management', () => ({ listAccessScopeGroups: async () => [] }));

// All the requests run against the v1.18 SDL, including the existing signed-in sharing
// lookup, so a newer selection or input field would fail validation before reaching a resolver.
const previous = buildSchema(readFileSync(resolve(
  '../../../backend/core/graphql/testdata/previous-release/dashboard-management/schema.graphql',
), 'utf8'));
// The issued shape: the dcsl1_ prefix and 43 base64url characters, hyphen and underscore included.
const credential = `dcsl1_${'aB3-_xY9'.repeat(5)}Q7z`;
const existing = {
  id: 'first-link', customerToken: 'harbor', version: 3,
  createdAt: '2026-12-18T08:00:00Z', expiresAt: '2099-12-18T08:00:00Z', revokedAt: null,
};
const list = vi.fn();
const create = vi.fn();
const revoke = vi.fn();

function refusal(code: string, message: string) {
  return Object.assign(new Error(message), { extensions: { code } });
}

beforeEach(() => {
  fixture.authorities = ['dashboard:write', 'member:write'];
  list.mockReset().mockReturnValue([existing]);
  create.mockReset().mockReturnValue({ link: { ...existing, id: 'new-link' }, credential });
  revoke.mockReset().mockReturnValue({ ...existing, revokedAt: '2026-12-19T08:00:00Z' });
  vi.stubGlobal('fetch', vi.fn(async (_url: unknown, init: RequestInit) => {
    const { query, variables } = JSON.parse(init.body as string);
    return Response.json(await graphql({
      schema: previous,
      source: query,
      variableValues: variables,
      rootValue: {
        dashboard: { token: 'cold-chain', publishedVersion: 3, sharedWith: [{ kind: 'CUSTOMER', token: 'harbor' }] },
        dashboardShareLinks: list,
        createDashboardShareLink: create,
        revokeDashboardShareLink: revoke,
      },
    }));
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function Harness() {
  const [trigger, setTrigger] = useState<HTMLButtonElement | null>(null);
  return (
    <ConfirmProvider>
      <button onClick={(event) => setTrigger(event.currentTarget)}>Share dashboard</button>
      {trigger && (
        <ShareDashboardDrawer
          token="cold-chain"
          name="Cold chain"
          trigger={trigger}
          onClose={() => setTrigger(null)}
          onShared={() => setTrigger(null)}
        />
      )}
    </ConfirmProvider>
  );
}

async function openPublicLinks() {
  fireEvent.click(screen.getByRole('button', { name: 'Share dashboard' }));
  const tab = await screen.findByRole('tab', { name: 'Public link' });
  fireEvent.mouseDown(tab, { button: 0, ctrlKey: false });
  return screen.findByRole('tabpanel', { name: 'Public link' });
}

describe('the Share drawer on the previous server schema', () => {
  it('forgets the one-time credential when the drawer closes', async () => {
    const copy = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(window.navigator, 'clipboard', { configurable: true, value: { writeText: copy } });
    const location = window.location.href;
    const storage = vi.spyOn(localStorage, 'setItem');
    render(<Harness />);
    const panel = await openPublicLinks();
    fireEvent.click(within(panel).getByRole('button', { name: 'Create public link' }));
    const revealed = await screen.findByTestId('issued-public-link');
    expect(revealed.textContent).toBe(`${window.location.origin}/dash/share.html#${credential}`);
    expect(create.mock.calls[0][0]).toEqual({
      input: { dashboardToken: 'cold-chain', customerToken: 'harbor', version: 3, expiresInSeconds: 86400 },
    });
    fireEvent.click(within(panel).getByRole('button', { name: 'Copy link' }));
    expect(copy).toHaveBeenCalledWith(revealed.textContent);
    expect(window.location.href).toBe(location);
    expect(JSON.stringify(storage.mock.calls)).not.toContain(credential);
    expect(document.querySelector(`a[href*="${credential}"]`)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByTestId('issued-public-link')).toBeNull();
    await openPublicLinks();
    expect(screen.queryByTestId('issued-public-link')).toBeNull();
    expect(screen.getByRole('button', { name: 'Create public link' })).toBeTruthy();
    Reflect.deleteProperty(window.navigator, 'clipboard');
  });

  it('builds a link the viewer accepts and never lets the credential reach an error, the console or storage', async () => {
    const written: string[] = [];
    Object.defineProperty(window.navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
    });
    const output = [
      vi.spyOn(console, 'log'), vi.spyOn(console, 'info'), vi.spyOn(console, 'warn'),
      vi.spyOn(console, 'error'), vi.spyOn(console, 'debug'),
    ];
    for (const store of [localStorage, sessionStorage]) {
      vi.spyOn(Object.getPrototypeOf(store) as Storage, 'setItem').mockImplementation((key, value) => { written.push(`${key}=${value}`); });
    }
    render(<Harness />);
    const panel = await openPublicLinks();
    fireEvent.click(within(panel).getByRole('button', { name: 'Create public link' }));
    const revealed = await screen.findByTestId('issued-public-link');
    // The viewer reads what follows the # of the address it is given.
    expect(shareCredential(new URL(revealed.textContent as string).hash)).toBe(credential);
    // A refused copy says so without repeating the link.
    fireEvent.click(within(panel).getByRole('button', { name: 'Copy link' }));
    await screen.findByText(/cop/i, { selector: '[role="status"], [role="alert"], p' }).catch(() => undefined);
    const visible = (document.body.textContent ?? '').replace(revealed.textContent as string, '');
    expect(visible).not.toContain(credential);
    expect(JSON.stringify(output.map((spy) => spy.mock.calls))).not.toContain(credential);
    expect(written.join('\n')).not.toContain(credential);
    expect(document.body.innerHTML.replace(revealed.outerHTML, '')).not.toContain(credential);
    Reflect.deleteProperty(window.navigator, 'clipboard');
  });

  it('keeps the existing row after a failed revoke', async () => {
    revoke.mockImplementation(() => { throw refusal('INTERNAL', 'Unavailable'); });
    render(<Harness />);
    const panel = await openPublicLinks();
    fireEvent.click(within(panel).getByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: 'Revoke public link?' });
    expect(within(dialog).getByText(/immediately lose access/)).toBeTruthy();
    expect(revoke).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    expect(await within(panel).findByText(/Couldn’t revoke/)).toBeTruthy();
    const row = within(panel).getByRole('listitem');
    expect(within(row).getByText('Harbor Foods')).toBeTruthy();
    expect(within(row).getByText('Active')).toBeTruthy();
    expect(within(row).getByRole('button', { name: 'Revoke' })).toBeTruthy();
  });

  it('hides the public entry and create when member write authority is missing', async () => {
    fixture.authorities = ['dashboard:write'];
    render(<Harness />);
    fireEvent.click(screen.getByRole('button', { name: 'Share dashboard' }));
    expect(await screen.findByText(/tenant administrator can grant/)).toBeTruthy();
    expect(screen.queryByRole('tab', { name: 'Public link' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Create public link' })).toBeNull();
    expect(list).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Save sharing' })).toBeTruthy();
  });

  it('keeps signed-in sharing available when the tenant has public links disabled', async () => {
    list.mockImplementation(() => { throw refusal('SHARE_LINKS_DISABLED', 'Links are off'); });
    render(<Harness />);
    fireEvent.click(screen.getByRole('button', { name: 'Share dashboard' }));
    expect(await screen.findByText(/instance operator can enable/)).toBeTruthy();
    expect(screen.queryByRole('tab', { name: 'Public link' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Save sharing' })).toBeTruthy();
  });

  it.each([
    ['widget "tank-history" ("Tank history") uses a chart type that a public link cannot show',
      'Tank history', 'Set the chart type to Line'],
    ['widget "fleet-total" is a fleet total, which totals what a signed-in viewer may see and so cannot be shown on a public link',
      'fleet-total', 'Remove the fleet total'],
  ])('shows the widget refusal and corrective action for %s', async (detail, widget, action) => {
    create.mockImplementation(() => {
      throw refusal('INVALID_VALUE', `this version cannot be published as a public link: ${detail}`);
    });
    render(<Harness />);
    const panel = await openPublicLinks();
    fireEvent.click(within(panel).getByRole('button', { name: 'Create public link' }));
    const alert = await within(panel).findByRole('alert');
    expect(alert.textContent).toContain(widget);
    expect(alert.textContent).toContain(detail);
    expect(alert.textContent).toContain(action);
  });
});
