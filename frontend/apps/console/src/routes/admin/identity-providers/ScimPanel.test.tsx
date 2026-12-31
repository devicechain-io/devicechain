// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The directory of a connection, over a faked admin API: a token's value is on screen once and
// nowhere after, nothing is given or deleted without its question, and while SCIM is off a
// provider can be stopped but not let in.

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({
  getScimDirectory: vi.fn(),
  createScimDirectory: vi.fn(),
  issueScimToken: vi.fn(),
  revokeScimToken: vi.fn(),
  setScimGrants: vi.fn(),
  deleteScimDirectory: vi.fn(),
  getRoleMappings: vi.fn(),
  setRoleMappings: vi.fn(),
}));
const getSsoPreviews = vi.hoisted(() => vi.fn());
const toast = vi.hoisted(() => vi.fn());
const confirm = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api/scim-directories', () => api);
vi.mock('@/lib/api/saml-connections', () => ({ getSsoPreviews }));
vi.mock('@/lib/api/admin', () => ({
  listRoles: (scope: string) =>
    Promise.resolve(scope === 'tenant' ? [{ token: 'viewer', name: 'Viewer', authorities: ['device:read'] }, { token: 'owner', name: 'Owner', authorities: ['*'] }] : []),
}));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => confirm }));

import { ScimPanel } from './ScimPanel';

const at = (days: number) => new Date(Date.now() + days * 86_400_000).toISOString();
const key = (id: string, over = {}) => ({ id, createdAt: at(-1), createdBy: 'root@example.com', expiresAt: at(30), revokedAt: null, ...over });
const directory = (over = {}) => ({
  id: '7', tenant: 'acme', endpoint: 'https://dc/scim/v2/7', grantsFromScim: false, userCount: 12, groupCount: 3, createdAt: at(-1), tokens: [key('1')], ...over,
});
const SECRET = 'the-value-shown-once';

const button = (name: string | RegExp) => screen.getByRole('button', { name }) as HTMLButtonElement;
const settled = () => waitFor(() => expect(button('Delete directory').disabled).toBe(false));
async function open(d: object | null, props: Partial<Parameters<typeof ScimPanel>[0]> = {}) {
  api.getScimDirectory.mockResolvedValue(d);
  render(<ScimPanel protocol="oidc" connection={{ token: 'acme-idp', name: 'Acme login' }} tenants={['acme']} usable {...props} />);
  if (d) await settled();
}

beforeEach(() => {
  vi.resetAllMocks();
  getSsoPreviews.mockResolvedValue({ saml: false, scim: true });
  api.getRoleMappings.mockResolvedValue([]);
  confirm.mockResolvedValue(true);
});
afterEach(cleanup);

describe('the directory', () => {
  it('is offered only to a connection with exactly one tenant', () => {
    for (const tenants of [[], ['acme', 'globex']]) {
      render(<ScimPanel protocol="oidc" connection={{ token: 'x' }} tenants={tenants} usable />);
      expect(screen.getByText(/exactly one tenant/)).toBeTruthy();
      cleanup();
    }
    expect(api.getScimDirectory).not.toHaveBeenCalled();
  });

  it('is created, and shows its address and what it holds', async () => {
    await open(null);
    api.getScimDirectory.mockResolvedValue(directory());
    fireEvent.click(await screen.findByRole('button', { name: 'Create directory' }));
    expect(((await screen.findByLabelText('Address for the provider (SCIM endpoint)')) as HTMLInputElement).value).toBe('https://dc/scim/v2/7');
    expect(api.createScimDirectory).toHaveBeenCalledWith('acme-idp');
    expect(screen.getByText('12')).toBeTruthy();
    expect(screen.getByText('3')).toBeTruthy();
  });

  it('says so when the instance has no public address', async () => {
    await open(directory({ endpoint: null }));
    expect(screen.getByText(/no public address/)).toBeTruthy();
  });
});

describe('tokens', () => {
  it('shows the value once and keeps it nowhere', async () => {
    api.issueScimToken.mockResolvedValue({ id: '9', value: SECRET });
    await open(directory());
    fireEvent.change(screen.getByLabelText('Works for days (1 to 365)'), { target: { value: '90' } });
    fireEvent.click(button('Issue SCIM token'));
    const dialog = within(await screen.findByRole('dialog'));
    expect(api.issueScimToken).toHaveBeenCalledWith('acme-idp', '7', 90);
    expect((dialog.getByLabelText('SCIM token') as HTMLInputElement).value).toBe(SECRET);
    expect(dialog.getByText(/shown only once/)).toBeTruthy();
    expect(dialog.getByText(/it has the ID 9/)).toBeTruthy();
    expect(toast).not.toHaveBeenCalled();
    fireEvent.click(dialog.getByRole('button', { name: 'I have copied it' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.body.innerHTML).not.toContain(SECRET);
    expect(screen.queryByDisplayValue(SECRET)).toBeNull();
    expect(api.getScimDirectory).toHaveBeenCalledTimes(2);
  });

  it('takes 1 to 365 days', async () => {
    await open(directory());
    for (const [days, off] of [['0', true], ['366', true], ['1.5', true], ['', true], ['1', false], ['365', false]] as const) {
      fireEvent.change(screen.getByLabelText('Works for days (1 to 365)'), { target: { value: days } });
      expect(button('Issue SCIM token').disabled, days).toBe(off);
    }
  });

  it('counts only tokens that work towards the two', async () => {
    await open(directory({ tokens: [key('1'), key('2', { revokedAt: at(-0.5) }), key('3', { expiresAt: at(-0.5) })] }));
    expect(button('Issue SCIM token').disabled).toBe(false);
    expect(screen.getAllByRole('button', { name: /^Revoke SCIM token/ })).toHaveLength(2);
    cleanup();
    await open(directory({ tokens: [key('1'), key('2')] }));
    expect(button('Issue SCIM token').disabled).toBe(true);
  });

  it('revokes the one that was asked about', async () => {
    await open(directory({ tokens: [key('1'), key('2')] }));
    confirm.mockResolvedValueOnce(false);
    expect(screen.getByRole('cell', { name: '2' })).toBeTruthy();
    fireEvent.click(button(/^Revoke SCIM token 2,/));
    await waitFor(() => expect(confirm).toHaveBeenCalledTimes(1));
    expect(api.revokeScimToken).not.toHaveBeenCalled();
    expect(confirm.mock.calls[0][0].description).toMatch(/^Revoke SCIM token 2, which/);
    fireEvent.click(button(/^Revoke SCIM token 2,/));
    await waitFor(() => expect(api.revokeScimToken).toHaveBeenCalledWith('acme-idp', '2'));
  });
});

describe('who decides the roles', () => {
  it('asks with what the directory holds before groups decide', async () => {
    await open(directory());
    expect(screen.getByText('Sign-ins through this connection decide the roles.')).toBeTruthy();
    confirm.mockResolvedValueOnce(false);
    fireEvent.click(button('Let groups decide'));
    await waitFor(() => expect(confirm).toHaveBeenCalledTimes(1));
    expect(confirm.mock.calls[0][0].description).toMatch(/12 people and 3 groups/);
    expect(api.setScimGrants).not.toHaveBeenCalled();
    fireEvent.click(button('Let groups decide'));
    await waitFor(() => expect(api.setScimGrants).toHaveBeenCalledWith('acme-idp', '7', true));
  });

  it('says what a SAML connection is left with', async () => {
    await open(directory({ grantsFromScim: true }), { protocol: 'saml' });
    fireEvent.click(button('Stop groups deciding'));
    await waitFor(() => expect(api.setScimGrants).toHaveBeenCalledWith('acme-idp', '7', false));
    expect(confirm.mock.calls[0][0].description).toMatch(/12 people.*a SAML sign-in gives none either/);
  });

  it('shows a refusal and reads again', async () => {
    api.setScimGrants.mockRejectedValue(new Error('group G1 is not in the directory'));
    await open(directory());
    fireEvent.click(button('Let groups decide'));
    expect(await screen.findByText('group G1 is not in the directory')).toBeTruthy();
    await waitFor(() => expect(api.getScimDirectory).toHaveBeenCalledTimes(2));
    expect(toast).not.toHaveBeenCalled();
  });
});

// The server switches page by page. What it did stays done, so after a failure the state alone
// would offer only the opposite direction, which takes everybody's access away again.
describe('a switch that was interrupted', () => {
  it.each([
    ['on', false, true, 'Let groups decide', 'Give the groups’ roles again'],
    ['off', true, false, 'Stop groups deciding', 'Repeat stopping groups deciding'],
  ])('is repeated in its own direction: %s', async (_, before, on, first, again) => {
    api.setScimGrants.mockRejectedValueOnce(new Error('connection lost'));
    await open(directory({ grantsFromScim: before }));
    api.getScimDirectory.mockResolvedValue(directory({ grantsFromScim: on }));
    fireEvent.click(button(first));
    expect(await screen.findByText('The change did not finish')).toBeTruthy();
    fireEvent.click(await screen.findByRole('button', { name: again }));
    await waitFor(() => expect(api.setScimGrants.mock.calls).toEqual([['acme-idp', '7', on], ['acme-idp', '7', on]]));
    await waitFor(() => expect(screen.queryByText('The change did not finish')).toBeNull());
  });

  it('keeps its direction when nothing was switched yet', async () => {
    api.setScimGrants.mockRejectedValueOnce(new Error('connection lost'));
    await open(directory());
    fireEvent.click(button('Let groups decide'));
    expect(await screen.findByText(/until you repeat it/)).toBeTruthy();
    await settled();
    expect(button('Let groups decide').disabled).toBe(false);
    expect(screen.queryByRole('button', { name: /again|^Repeat/ })).toBeNull();
  });

  it('can be repeated after the page was left, too', async () => {
    await open(directory({ grantsFromScim: true }));
    fireEvent.click(button('Give the groups’ roles again'));
    await waitFor(() => expect(api.setScimGrants).toHaveBeenCalledWith('acme-idp', '7', true));
    expect(confirm).not.toHaveBeenCalled();
  });
});

// The reply to a write can be lost and the re-read after it fail: what is on screen is then old.
describe('after a failed re-read', () => {
  it('writes nothing until a Retry succeeds', async () => {
    api.issueScimToken.mockRejectedValueOnce(new Error('connection lost'));
    await open(directory());
    fireEvent.click(await screen.findByRole('button', { name: 'Add group' }));
    api.getScimDirectory.mockRejectedValueOnce(new Error('down'));
    fireEvent.click(button('Issue SCIM token'));
    const retry = await screen.findByRole('button', { name: 'Retry' });
    for (const name of ['Issue SCIM token', /^Revoke SCIM token 1/, 'Let groups decide', 'Delete directory', 'Save roles']) {
      expect(button(name).disabled, String(name)).toBe(true);
    }
    api.getScimDirectory.mockResolvedValue(directory({ tokens: [key('1'), key('2')] }));
    fireEvent.click(retry);
    await settled();
    expect(button(/^Revoke SCIM token 2/).disabled).toBe(false);
    expect(button('Issue SCIM token').disabled).toBe(true);
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
  });

  it('of the group roles does not save them', async () => {
    api.getRoleMappings.mockResolvedValue([{ group: 'G0', role: 'viewer', fullAuthority: false }]);
    api.setRoleMappings.mockRejectedValueOnce(new Error('connection lost'));
    await open(directory());
    fireEvent.change(await screen.findByLabelText('Group (external ID)'), { target: { value: 'G1' } });
    api.getRoleMappings.mockRejectedValueOnce(new Error('down'));
    fireEvent.click(button('Save roles'));
    const retry = await screen.findByRole('button', { name: 'Retry' });
    await settled();
    expect(button('Save roles').disabled).toBe(true);
    fireEvent.click(retry);
    await waitFor(() => expect(button('Save roles').disabled).toBe(false));
  });
});

// The server refuses these anyway. Taking access away is never refused for this reason.
it('opens nothing on a connection nobody can sign in through', async () => {
  await open(null, { usable: false });
  await waitFor(() => expect(button('Create directory').disabled).toBe(true));
  expect(screen.getAllByText(/Nobody can sign in through this connection at the moment/).length).toBeGreaterThan(0);
  cleanup();
  await open(directory(), { usable: false });
  expect(button('Issue SCIM token').disabled).toBe(true);
  expect(button('Let groups decide').disabled).toBe(true);
  expect(button(/^Revoke SCIM token/).disabled).toBe(false);
  cleanup();
  await open(directory({ grantsFromScim: true }), { usable: false });
  expect(button('Give the groups’ roles again').disabled).toBe(true);
  expect(button('Stop groups deciding').disabled).toBe(false);
});

describe('deleting', () => {
  it.each([
    [true, 'oidc', /every membership this connection manages in the tenant is switched off.*until it expires, 15 minutes by default.*can give access again/],
    [true, 'saml', /until it expires, 15 minutes by default.*a SAML sign-in gives none either/],
    [false, 'oidc', /memberships stay as they are/],
  ] as const)('says what happens to access when groups decide: %s, %s', async (grantsFromScim, protocol, text) => {
    await open(directory({ grantsFromScim }), { protocol });
    fireEvent.click(button('Delete directory'));
    expect(await screen.findByText(text)).toBeTruthy();
  });

  it('needs the ID or the name of the connection', async () => {
    await open(directory());
    fireEvent.click(button('Delete directory'));
    const dialog = within(await screen.findByRole('dialog'));
    const box = dialog.getByLabelText('Enter “Acme login” to confirm');
    const go = dialog.getByRole('button', { name: 'Delete for good' }) as HTMLButtonElement;
    for (const typed of ['', 'acme', 'Acme']) {
      fireEvent.change(box, { target: { value: typed } });
      expect(go.disabled, typed).toBe(true);
      fireEvent.submit(box.closest('form')!);
    }
    expect(api.deleteScimDirectory).not.toHaveBeenCalled();
    fireEvent.change(box, { target: { value: 'acme-idp' } });
    expect(go.disabled).toBe(false);
    fireEvent.change(box, { target: { value: 'Acme login' } });
    fireEvent.click(go);
    await waitFor(() => expect(api.deleteScimDirectory).toHaveBeenCalledWith('acme-idp', '7', 'Acme login'));
  });
});

it('while SCIM is off, lets no provider in and still stops one', async () => {
  getSsoPreviews.mockResolvedValue({ saml: true, scim: false });
  await open(null);
  expect(await screen.findByText('SCIM is switched off')).toBeTruthy();
  expect(screen.getAllByText(/functionalAreas\.user-management\.scimPreview/).length).toBeGreaterThan(0);
  expect(button('Create directory').disabled).toBe(true);
  cleanup();
  await open(directory({ grantsFromScim: true }));
  expect(button('Issue SCIM token').disabled).toBe(true);
  expect(button('Stop groups deciding').disabled).toBe(true);
  fireEvent.click(button(/^Revoke SCIM token/));
  await waitFor(() => expect(api.revokeScimToken).toHaveBeenCalledWith('acme-idp', '1'));
  await settled();
  fireEvent.click(button('Delete directory'));
  expect(await screen.findByRole('dialog')).toBeTruthy();
});

describe('roles of the groups', () => {
  const pick = async (label: string, role: RegExp) => {
    fireEvent.click(screen.getByLabelText(label));
    fireEvent.click(await screen.findByRole('button', { name: role }));
  };

  it('saves the whole list as entered, in place of the one that was read', async () => {
    api.getRoleMappings.mockResolvedValue([{ group: 'G0', role: 'viewer', fullAuthority: false }]);
    await open(directory());
    fireEvent.click(await screen.findByRole('button', { name: 'Add group' }));
    expect(button('Save roles').disabled).toBe(true);
    fireEvent.change(screen.getAllByLabelText('Group (external ID)')[1], { target: { value: ' G1 ' } });
    fireEvent.click(screen.getAllByLabelText(/^Role/)[1]);
    const offered = await screen.findAllByRole('button', { name: /^Viewer/ });
    fireEvent.click(offered[offered.length - 1]);
    fireEvent.click(button('Save roles'));
    await waitFor(() =>
      expect(api.setRoleMappings).toHaveBeenCalledWith('oidc', 'acme-idp', 'acme', [{ group: 'G0', role: 'viewer' }, { group: ' G1 ', role: 'viewer' }], [{ group: 'G0', role: 'viewer' }], false),
    );
    await waitFor(() => expect(api.getRoleMappings).toHaveBeenCalledTimes(2));
  });

  it('needs a tick for full authority, and again after a change', async () => {
    await open(directory());
    fireEvent.click(await screen.findByRole('button', { name: 'Add group' }));
    const group = screen.getByLabelText('Group (external ID)');
    fireEvent.change(group, { target: { value: 'G1' } });
    await pick('Role', /^Owner/);
    expect(button('Save roles').disabled).toBe(true);
    fireEvent.click(screen.getByRole('checkbox'));
    expect(button('Save roles').disabled).toBe(false);
    fireEvent.change(group, { target: { value: 'G2' } });
    expect(button('Save roles').disabled).toBe(true);
    fireEvent.click(screen.getByRole('checkbox'));
    fireEvent.click(button('Save roles'));
    await waitFor(() => expect(api.setRoleMappings).toHaveBeenCalledWith('oidc', 'acme-idp', 'acme', [{ group: 'G2', role: 'owner' }], [], true));
  });

  it('refuses a blank group', async () => {
    api.getRoleMappings.mockResolvedValue([{ group: 'G0', role: 'viewer', fullAuthority: false }]);
    await open(directory());
    fireEvent.change(await screen.findByLabelText('Group (external ID)'), { target: { value: '  ' } });
    expect(button('Save roles').disabled).toBe(true);
  });

  it('offers no full authority on a SAML connection, and still shows it where it is', async () => {
    getSsoPreviews.mockResolvedValue({ saml: true, scim: true });
    api.getRoleMappings.mockResolvedValue([{ group: 'G0', role: 'owner', fullAuthority: true }]);
    await open(directory(), { protocol: 'saml' });
    expect((await screen.findByLabelText('Role')).textContent).toMatch(/Owner/);
    fireEvent.click(button('Add group'));
    fireEvent.change(screen.getAllByLabelText('Group (external ID)')[1], { target: { value: 'G1' } });
    fireEvent.click(screen.getAllByLabelText(/^Role/)[1]);
    expect(await screen.findByRole('button', { name: /^Viewer/ })).toBeTruthy();
    expect(screen.queryAllByRole('button', { name: /^Owner/ })).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: /^Viewer/ }));
    expect(screen.queryByRole('checkbox')).toBeNull();
    fireEvent.click(button('Save roles'));
    await waitFor(() => expect(api.setRoleMappings.mock.calls[0].slice(3)).toEqual([
      [{ group: 'G0', role: 'owner' }, { group: 'G1', role: 'viewer' }], [{ group: 'G0', role: 'owner' }], true,
    ]));
  });

  it('are not saved while SAML is switched off, for a SAML connection only', async () => {
    api.getRoleMappings.mockResolvedValue([{ group: 'G0', role: 'viewer', fullAuthority: false }]);
    for (const [protocol, off] of [['saml', true], ['oidc', false]] as const) {
      await open(directory(), { protocol });
      fireEvent.change(await screen.findByLabelText('Group (external ID)'), { target: { value: 'G1' } });
      expect(button('Save roles').disabled, protocol).toBe(off);
      cleanup();
    }
  });
});
