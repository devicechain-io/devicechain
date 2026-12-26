// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The tenant's Members page: what a row shows, which rows offer actions, and the
// invitation link an admin is shown exactly once. The transport is faked; the page, the
// access sheet and the error mapping are real.

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const h = vi.hoisted(() => ({
  claims: { username: 'boss@oem.example', authorities: ['*'], scopeAnchors: [] as string[] },
  members: [] as unknown[],
  invite: vi.fn(),
  setScope: vi.fn(),
  setRoles: vi.fn(),
  setAccess: vi.fn(),
  setEnabled: vi.fn(),
  remove: vi.fn(),
  toast: vi.fn(),
  criteria: null as unknown,
  read: null as Promise<void> | null,
}));

vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => vi.fn(async () => true) }));
vi.mock('@/lib/api/customers', () => ({
  listCustomers: vi.fn(async () => ({
    results: [
      { token: 'acme', name: 'Acme Corp' },
      { token: 'globex', name: 'Globex' },
    ],
    pagination: { pageStart: 1, pageEnd: 2, totalRecords: 2 },
  })),
  getCustomerNames: vi.fn(async (tokens: string[]) =>
    Object.fromEntries(tokens.filter((t) => t === 'acme').map((t) => [t, 'Acme Corp'])),
  ),
}));
vi.mock('@/lib/api/device-management', async (orig) => ({
  ...(await orig<typeof import('@/lib/api/device-management')>()),
  // The access-scope groups the picker offers: only these, never every group.
  listAccessScopeGroups: vi.fn(async () => [{ token: 'north', name: 'North wing' }]),
  getGroupNames: vi.fn(async (tokens: string[]) =>
    Object.fromEntries(tokens.filter((t) => t === 'north').map((t) => [t, 'North wing'])),
  ),
}));
vi.mock('@devicechain/client', async (orig) => ({
  ...(await orig<typeof import('@devicechain/client')>()),
  // Only the read of one member goes through the real module here.
  gql: vi.fn(async (_area: string, _doc: unknown, vars: { criteria: unknown }) => {
    h.criteria = vars.criteria;
    await h.read;
    return { members: { results: h.members, pagination: { pageStart: 1, pageEnd: h.members.length, totalRecords: h.members.length } } };
  }),
}));
vi.mock('@/lib/api/members', async (orig) => ({
  ...(await orig<typeof import('@/lib/api/members')>()),
  listMembers: vi.fn(async () => ({
    results: h.members,
    pagination: { pageStart: 1, pageEnd: h.members.length, totalRecords: h.members.length },
  })),
  listInvitations: vi.fn(async () => ({ results: [], pagination: { pageStart: null, pageEnd: null, totalRecords: 0 } })),
  listTenantRoles: vi.fn(async () => [
    { token: 'viewer', name: 'Viewer', description: null, authorities: ['device:read'], owner: 'INSTANCE' },
    { token: 'acme-operator', name: 'Acme operator', description: null, authorities: ['device:read'], owner: 'TENANT' },
  ]),
  inviteMember: h.invite,
  setMemberScope: h.setScope,
  setMemberRoles: h.setRoles,
  setMemberAccess: h.setAccess,
  setMemberEnabled: h.setEnabled,
  removeMember: h.remove,
}));

import { MemberAccessForm } from './MemberAccessSheet';
import MemberPage from './MemberPage';
import MembersPage from './MembersPage';

const member = (over: Record<string, unknown>) => ({
  email: 'x@example.com',
  firstName: null,
  lastName: null,
  enabled: true,
  roles: [{ token: 'viewer', name: 'Viewer', owner: 'INSTANCE' }],
  scope: [],
  managedByIdentityProvider: false,
  invitationPending: false,
  mfaEnabled: false,
  ...over,
});

function renderPage(entry = '/members') {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route path="/members" element={<MembersPage />} />
        <Route path="/members/:email" element={<MemberPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  h.claims = { username: 'boss@oem.example', authorities: ['*'], scopeAnchors: [] };
  h.read = null;
  h.invite.mockReset();
  h.setScope.mockReset();
  h.setRoles.mockReset();
  h.setAccess.mockReset();
  h.toast.mockReset();
  h.setEnabled.mockReset();
  h.remove.mockReset();
});
afterEach(cleanup);

describe('the members list', () => {
  it('names what each member can see: the whole tenant, or the customers and groups they are limited to', async () => {
    h.members = [
      member({ email: 'staff@oem.example' }),
      member({ email: 'ann@acme.example', scope: [{ kind: 'CUSTOMER', token: 'acme' }] }),
      member({ email: 'gus@globex.example', scope: [{ kind: 'CUSTOMER', token: 'globex' }] }),
      member({
        email: 'nora@oem.example',
        scope: [
          { kind: 'GROUP', token: 'north' },
          { kind: 'GROUP', token: 'retired' },
        ],
      }),
    ];
    renderPage();
    const staff = (await screen.findByText('staff@oem.example')).closest('tr')!;
    expect(within(staff).getByText('Whole tenant')).toBeTruthy();
    const ann = screen.getByText('ann@acme.example').closest('tr')!;
    await waitFor(() => expect(within(ann).getByText('Acme Corp')).toBeTruthy());
    // A customer whose name could not be read is shown by its token, never as "whole tenant".
    const gus = screen.getByText('gus@globex.example').closest('tr')!;
    expect(within(gus).getByText('globex')).toBeTruthy();
    expect(within(gus).queryByText('Whole tenant')).toBeNull();
    // A group is named like a customer, and marked as a group, not a customer.
    const nora = screen.getByText('nora@oem.example').closest('tr')!;
    await waitFor(() => expect(within(nora).getByText('North wing')).toBeTruthy());
    expect(within(nora).getByText('retired')).toBeTruthy();
    const groupHints = within(nora).getAllByText('Group of devices');
    expect(groupHints).toHaveLength(2);
    for (const hint of groupHints) {
      const badge = hint.previousElementSibling!;
      fireEvent.focus(badge);
      expect(screen.getByRole('tooltip').textContent).toBe('Group of devices');
      fireEvent.blur(badge);
    }
    expect(within(nora).queryByText('Whole tenant')).toBeNull();
  });

  it('shows whether each member has two-factor authentication on, and nothing for a pending invitation', async () => {
    h.members = [
      member({ email: 'on@oem.example', mfaEnabled: true }),
      member({ email: 'off@oem.example' }),
      member({ email: 'new@oem.example', invitationPending: true }),
    ];
    renderPage();
    const on = (await screen.findByText('on@oem.example')).closest('tr')!;
    expect(within(on).getByText('On')).toBeTruthy();
    expect(within(screen.getByText('off@oem.example').closest('tr')!).getByText('Off')).toBeTruthy();
    const pending = screen.getByText('new@oem.example').closest('tr')!;
    expect(within(pending).queryByText('On')).toBeNull();
    expect(within(pending).queryByText('Off')).toBeNull();
  });

  it('offers no actions on your own row or on a membership the identity provider manages', async () => {
    h.members = [
      member({ email: 'boss@oem.example' }),
      member({ email: 'idp@oem.example', managedByIdentityProvider: true }),
      member({ email: 'ann@acme.example' }),
    ];
    renderPage();
    await screen.findByText('ann@acme.example');
    expect(screen.queryByRole('button', { name: 'Actions for boss@oem.example' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Actions for idp@oem.example' })).toBeNull();
    expect(screen.getByText('Managed by the identity provider')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Actions for ann@acme.example' })).toBeTruthy();
  });

  it('offers no invite and no actions to a member without member:write', async () => {
    h.claims = { username: 'reader@oem.example', authorities: ['member:read'], scopeAnchors: [] };
    h.members = [member({ email: 'ann@acme.example' })];
    renderPage();
    await screen.findByText('ann@acme.example');
    expect(screen.queryByRole('button', { name: 'Invite member' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Actions for ann@acme.example' })).toBeNull();
  });
});

describe('inviting a member', () => {
  it('sends the chosen scope and shows the one-time link with the code in its fragment', async () => {
    h.members = [];
    h.invite.mockResolvedValue({ member: { email: 'new@acme.example' }, invitationCode: 'c0de+/=' });
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: 'Invite member' }));
    fireEvent.change(await screen.findByLabelText('Email'), { target: { value: ' new@acme.example ' } });
    // Roles are picked through the kit's multi-select; open it and choose one.
    fireEvent.click(screen.getByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Acme operator'));
    fireEvent.click(screen.getByRole('radio', { name: 'Specific customers or groups' }));
    fireEvent.click(await screen.findByLabelText('Customers'));
    fireEvent.click(await screen.findByText('Acme Corp'));
    fireEvent.click(screen.getByRole('button', { name: 'Invite member', hidden: false }));

    await waitFor(() =>
      expect(h.invite).toHaveBeenCalledWith({
        email: 'new@acme.example',
        roleTokens: ['acme-operator'],
        scope: [{ kind: 'CUSTOMER', token: 'acme' }],
      }),
    );
    const link = (await screen.findByLabelText('Invitation link')) as HTMLInputElement;
    // The code rides the fragment, which a browser never sends to a server.
    expect(link.value).toBe(`${window.location.origin}/invitation#code=${encodeURIComponent('c0de+/=')}`);
    expect(screen.getByText(/shown only once/)).toBeTruthy();
    fireEvent.keyDown(screen.getByLabelText('Invitation link'), { key: 'Escape' });
    const overlay = document.querySelector('[data-slot="dialog-overlay"]')!;
    fireEvent.pointerDown(overlay, { button: 0, pointerType: 'mouse' });
    fireEvent.click(overlay);
    expect(screen.getByLabelText('Invitation link')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    expect(screen.queryByLabelText('Invitation link')).toBeNull();

  });

  it('limits a member to an access-scope group, beside a customer, and says where a missing group is enabled', async () => {
    h.members = [];
    h.invite.mockResolvedValue({ member: { email: 'nora@oem.example' }, invitationCode: 'c0de' });
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: 'Invite member' }));
    fireEvent.change(await screen.findByLabelText('Email'), { target: { value: 'nora@oem.example' } });
    fireEvent.click(screen.getByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Viewer'));
    fireEvent.click(screen.getByRole('radio', { name: 'Specific customers or groups' }));
    expect(screen.getByText(/enable it as an access scope on the group's page/)).toBeTruthy();
    fireEvent.click(await screen.findByLabelText('Customers'));
    fireEvent.click(await screen.findByText('Acme Corp'));
    fireEvent.click(screen.getByLabelText('Groups of devices'));
    fireEvent.click(await screen.findByText('North wing'));
    fireEvent.click(screen.getByRole('button', { name: 'Invite member', hidden: false }));

    await waitFor(() =>
      expect(h.invite).toHaveBeenCalledWith({
        email: 'nora@oem.example',
        roleTokens: ['viewer'],
        scope: [
          { kind: 'CUSTOMER', token: 'acme' },
          { kind: 'GROUP', token: 'north' },
        ],
      }),
    );
  });

  it('keeps a group already in the scope when it is edited, even once it is no longer an access scope', async () => {
    h.members = [member({ email: 'nora@oem.example', scope: [{ kind: 'GROUP', token: 'retired' }] })];
    h.setRoles.mockResolvedValue(undefined);
    renderPage();
    fireEvent.pointerDown(await screen.findByRole('button', { name: 'Actions for nora@oem.example' }), {
      button: 0,
      ctrlKey: false,
      pointerType: 'mouse',
    });
    fireEvent.click(await screen.findByText('Edit access'));
    // The page opens LIMITED with the group still picked, though no access scope offers it:
    // dropping it here would narrow the member's scope on the next save, or show the member
    // as seeing the whole tenant.
    const groupsField = await screen.findByLabelText('Groups of devices');
    expect(within(groupsField).getByText('retired')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Remove retired' })).toBeTruthy();
    fireEvent.click(await screen.findByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Acme operator'));
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(h.setRoles).toHaveBeenCalled());
    // Only the roles changed: the scope, naming the group, is not rewritten.
    expect(h.setScope).not.toHaveBeenCalled();
  });

  // Roles and scope changed together are one write: if the server refuses it, neither half is
  // saved, so the banner's "not saved" is true. Two calls would have saved the roles first.
  it('saves roles and scope changed together in one call', async () => {
    h.members = [member({ email: 'ann@acme.example', scope: [{ kind: 'CUSTOMER', token: 'acme' }] })];
    h.setAccess.mockResolvedValue(undefined);
    renderPage();
    fireEvent.pointerDown(await screen.findByRole('button', { name: 'Actions for ann@acme.example' }), {
      button: 0,
      ctrlKey: false,
      pointerType: 'mouse',
    });
    fireEvent.click(await screen.findByText('Edit access'));
    fireEvent.click(await screen.findByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Acme operator'));
    fireEvent.click(await screen.findByLabelText('Groups of devices'));
    fireEvent.click(await screen.findByText('North wing'));
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() =>
      expect(h.setAccess).toHaveBeenCalledWith('ann@acme.example', ['viewer', 'acme-operator'], [
        { kind: 'CUSTOMER', token: 'acme' },
        { kind: 'GROUP', token: 'north' },
      ]),
    );
    expect(h.setRoles).not.toHaveBeenCalled();
    expect(h.setScope).not.toHaveBeenCalled();
  });

  it('maps a refusal code to words that say what to do', async () => {
    h.members = [];
    h.invite.mockRejectedValue(
      new GraphQLRequestError('GraphQL error', 200, [{ message: 'already a member', extensions: { code: 'CONFLICT' } }]),
    );
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: 'Invite member' }));
    fireEvent.change(await screen.findByLabelText('Email'), { target: { value: 'dup@oem.example' } });
    fireEvent.click(screen.getByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Viewer'));
    fireEvent.click(screen.getByRole('button', { name: 'Invite member', hidden: false }));
    expect(await screen.findByText('That person is already a member of this tenant.')).toBeTruthy();
  });
});

describe('the page of a member', () => {
  const heading = (name: string) => screen.findByRole('heading', { level: 1, name });

  it('opens from the list by its address, and the list by its name with the email under it', async () => {
    h.members = [member({ email: 'ann+1@acme.example', firstName: 'Ann', lastName: 'Lee', mfaEnabled: true })];
    renderPage();
    const link = await screen.findByRole('link', { name: 'Ann Lee ann+1@acme.example' });
    expect(link.getAttribute('href')).toBe('/members/ann%2B1%40acme.example');
    fireEvent.click(link);
    expect(await heading('Ann Lee')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeTruthy();
  });

  it('shows exactly the member the address names, whatever else starts with the same text', async () => {
    h.members = [member({ email: 'ann@acme.example.org' }), member({ email: 'ann@acme.example', enabled: false })];
    renderPage('/members/Ann@acme.example');
    expect(await heading('ann@acme.example')).toBeTruthy();
    expect(h.criteria).toMatchObject({ emailPrefix: 'Ann@acme.example' });
    expect(screen.getByRole('button', { name: 'Enable' })).toBeTruthy();
  });

  it('says when there is no such member', async () => {
    h.members = [member({ email: 'ann@acme.example.org' })];
    renderPage('/members/ann@acme.example');
    expect(await screen.findByRole('link', { name: 'Back to the list' })).toBeTruthy();
  });

  it.each([
    ['your own membership', { username: 'ann@acme.example', authorities: ['*'], scopeAnchors: [] as string[] }, {}, /cannot change your own membership/],
    ['a membership the identity provider manages', null, { managedByIdentityProvider: true }, /managed by the tenant's identity provider/],
    ['a reader', { username: 'r@oem.example', authorities: ['member:read'], scopeAnchors: [] as string[] }, {}, null],
  ])('shows the access without any change for %s', async (_, claims, over, reason) => {
    if (claims) h.claims = claims;
    h.members = [member({ email: 'ann@acme.example', scope: [{ kind: 'CUSTOMER', token: 'acme' }], ...over })];
    renderPage('/members/ann@acme.example');
    expect(await screen.findByText('Viewer')).toBeTruthy();
    expect(await screen.findByText('Acme Corp')).toBeTruthy();
    for (const name of ['Save changes', 'Disable', 'Remove']) expect(screen.queryByRole('button', { name })).toBeNull();
    if (reason) expect(screen.getAllByText(reason).length).toBeGreaterThan(0);
  });

  it('goes back to the list after the member is removed', async () => {
    h.members = [member({ email: 'ann@acme.example' })];
    h.remove.mockResolvedValue(undefined);
    renderPage('/members/ann@acme.example');
    fireEvent.click(await screen.findByRole('button', { name: 'Remove' }));
    expect(await heading('Members')).toBeTruthy();
    expect(h.remove).toHaveBeenCalledWith('ann@acme.example');
  });

  it('offers no second change while one is running', async () => {
    h.members = [member({ email: 'ann@acme.example' })];
    h.setEnabled.mockReturnValue(new Promise(() => {}));
    renderPage('/members/ann@acme.example');
    fireEvent.click(await screen.findByRole('button', { name: 'Disable' }));
    await waitFor(() => expect((screen.getByRole('button', { name: 'Remove' }) as HTMLButtonElement).disabled).toBe(true));
  });

  it('stays on the list when an action is chosen in the menu of a row', async () => {
    h.members = [member({ email: 'ann@acme.example' })];
    h.setEnabled.mockResolvedValue(undefined);
    renderPage();
    fireEvent.pointerDown(await screen.findByRole('button', { name: 'Actions for ann@acme.example' }), { button: 0, ctrlKey: false, pointerType: 'mouse' });
    fireEvent.click(await screen.findByText('Disable'));
    await waitFor(() => expect(h.setEnabled).toHaveBeenCalledWith('ann@acme.example', false));
    expect(await heading('Members')).toBeTruthy();
  });

  it('takes no edit from Save until the member is read again', async () => {
    h.members = [member({ email: 'ann@acme.example' })];
    let saved = () => {};
    let read = () => {};
    h.setRoles.mockReturnValue(new Promise<void>((resolve) => { saved = resolve; }));
    renderPage('/members/ann@acme.example');
    const off = () => [screen.getByLabelText('Roles'), screen.getByRole('radio', { name: 'Whole tenant' }), screen.getByRole('button', { name: 'Save changes' })]
      .map((el) => (el as HTMLButtonElement).disabled);
    fireEvent.click(await screen.findByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Acme operator'));
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(off()).toEqual([true, true, true]));
    h.read = new Promise<void>((resolve) => { read = resolve; });
    saved();
    await waitFor(() => expect(h.toast).toHaveBeenCalled());
    expect(off()).toEqual([true, true, true]);
    read();
    await waitFor(() => expect(off()).toEqual([false, false, false]));
  });

  it('compares with what was saved when the member could not be read again', async () => {
    h.setRoles.mockResolvedValue(undefined);
    const onDone = vi.fn();
    render(<MemberAccessForm member={member({ email: 'ann@acme.example' }) as never} onDone={onDone} />);
    fireEvent.click(await screen.findByLabelText('Roles'));
    fireEvent.click(await screen.findByText('Acme operator'));
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByRole('button', { name: 'Remove Acme operator' }));
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(2));
    expect(h.setRoles).toHaveBeenLastCalledWith('ann@acme.example', ['viewer']);
  });
});
