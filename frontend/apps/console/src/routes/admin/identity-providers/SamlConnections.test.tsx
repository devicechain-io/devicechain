// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SAML screens, over a faked admin API. What is asserted is what a careless page would lack:
// nothing is trusted before a person ticked that they checked it, every approval carries the
// revision on screen, a refusal re-reads, and while the Preview is off nothing can add trust but
// everything that takes access away still works.

import '@/i18n/config';
import { GraphQLRequestError } from '@devicechain/client';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({
  getSsoPreviews: vi.fn(),
  listSamlConnections: vi.fn(),
  getSamlConnection: vi.fn(),
  getSamlServiceProvider: vi.fn(),
  createSamlConnection: vi.fn(),
  importSamlMetadata: vi.fn(),
  approveSamlEndpoint: vi.fn(),
  confirmSamlCertificate: vi.fn(),
  retireSamlCertificate: vi.fn(),
  setSamlAuthnContexts: vi.fn(),
  enableSamlConnection: vi.fn(),
  disableSamlConnection: vi.fn(),
  addSamlDomain: vi.fn(),
  removeSamlDomain: vi.fn(),
  deleteSamlConnection: vi.fn(),
  linkIdentity: vi.fn(),
  unlinkIdentity: vi.fn(),
}));
const toast = vi.hoisted(() => vi.fn());
const confirm = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api/saml-connections', () => api);
vi.mock('@/lib/api/scim-directories', () => ({ getScimDirectory: () => Promise.resolve(null) }));
vi.mock('@/lib/api/admin', () => ({ listTenants: () => Promise.resolve([{ token: 'acme', name: 'Acme' }]) }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ isAuthenticated: false, isIdentityAuthenticated: true }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => confirm }));

import { SamlConnections } from './SamlConnections';
import SamlConnectionPage from './SamlConnectionPage';

const FP = 'aa11';
const day = 86_400_000;
const at = (days: number) => new Date(Date.now() + days * day).toISOString();
const cert = (over = {}) => ({
  fingerprintSha256: FP, subject: 'CN=idp', notBefore: at(-1), notAfter: at(30), state: 'staged', trusted: false,
  stagedBy: 'root@example.com', stagedAt: at(-1), confirmedBy: null, confirmedAt: null, retiredBy: null, retiredAt: null, ...over,
});
const connection = (over = {}) => ({
  token: 'acme-saml', name: 'Acme SAML', tenant: 'acme', entityId: 'https://idp.example/id', ssoUrl: null, ssoUrlApprovedBy: null,
  ssoUrlApprovedAt: null, pendingSsoUrl: 'https://idp.example/sso', trustRevision: 7, enabled: false, authnContexts: [] as string[],
  domains: [{ domain: 'example.com', verifiedAt: at(-1), verifiedBy: 'root@example.com' }], certificates: [cert()], ...over,
});
const ready = (over = {}) => connection({
  ssoUrl: 'https://idp.example/sso', pendingSsoUrl: null, certificates: [cert({ state: 'active', trusted: true })], authnContexts: ['urn:mfa'], ...over,
});

function visit(path: string) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/admin/identity-providers" element={<SamlConnections />} />
        <Route path="/admin/identity-providers/saml/:token" element={<SamlConnectionPage />} />
      </Routes>
    </MemoryRouter>,
  );
}
async function open(c: object, tab?: string) {
  api.getSamlConnection.mockResolvedValue(c);
  visit('/admin/identity-providers/saml/acme-saml');
  await screen.findByRole('heading', { name: 'Acme SAML' });
  if (tab) fireEvent.mouseDown(screen.getByRole('tab', { name: tab }), { button: 0 });
}
const button = (name: string | RegExp) => screen.getByRole('button', { name }) as HTMLButtonElement;

// Every action is off while one runs and while the page re-reads.
const settled = () => waitFor(() => expect(button('Delete').disabled).toBe(false));

beforeEach(() => {
  vi.resetAllMocks();
  api.getSsoPreviews.mockResolvedValue({ saml: true, scim: false });
  api.listSamlConnections.mockResolvedValue([]);
  api.getSamlServiceProvider.mockResolvedValue({ entityId: 'https://dc/entity', acsUrl: 'https://dc/acs', metadata: '<md/>' });
  confirm.mockResolvedValue(true);
});
afterEach(cleanup);

describe('the SAML part of the list', () => {
  it('explains the switch while SAML is off, and still lists what is there', async () => {
    api.getSsoPreviews.mockResolvedValue({ saml: false, scim: true });
    api.listSamlConnections.mockResolvedValue([connection()]);
    visit('/admin/identity-providers');
    expect(await screen.findByText(/functionalAreas\.user-management\.samlPreview/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'New SAML connection' })).toBeNull();
    expect(screen.getByRole('link', { name: /Acme SAML/ }).getAttribute('href')).toBe('/admin/identity-providers/saml/acme-saml');
  });

  it('creates a connection from the metadata and opens it', async () => {
    api.createSamlConnection.mockResolvedValue({ token: 'acme-saml' });
    api.getSamlConnection.mockResolvedValue(connection());
    visit('/admin/identity-providers');
    fireEvent.click(await screen.findByRole('button', { name: 'New SAML connection' }));
    const form = within(await screen.findByRole('dialog'));
    const submit = () => fireEvent.click(form.getByRole('button', { name: 'Create connection' }));
    const metadata = (value: string) => fireEvent.change(form.getByRole('textbox', { name: 'Provider metadata' }), { target: { value } });
    fireEvent.change(form.getByLabelText('Name'), { target: { value: 'Acme SAML' } });
    fireEvent.change(form.getByLabelText('ID'), { target: { value: 'acme-saml' } });
    submit();
    expect(await form.findByText('Select a tenant.')).toBeTruthy();
    fireEvent.click(form.getByLabelText(/^Tenant/));
    fireEvent.click(await screen.findByRole('button', { name: /Acme \(acme\)/ }));
    metadata('<x>-----BEGIN PRIVATE KEY-----</x>');
    submit();
    expect((await form.findAllByText(/contains a private key/)).length).toBeGreaterThan(0);
    expect(api.createSamlConnection).not.toHaveBeenCalled();
    metadata('<EntityDescriptor/>');
    submit();
    expect(await screen.findByRole('heading', { name: 'Acme SAML' })).toBeTruthy();
    expect(api.createSamlConnection).toHaveBeenCalledWith({ token: 'acme-saml', name: 'Acme SAML', tenant: 'acme', metadata: '<EntityDescriptor/>' });
  });
});

describe('one SAML connection', () => {
  it('shows what to enter at the provider', async () => {
    await open(ready());
    expect(((await screen.findByLabelText('Answer address (ACS URL)')) as HTMLInputElement).value).toBe('https://dc/acs');
    expect((screen.getByLabelText('Our entity ID (audience)') as HTMLInputElement).value).toBe('https://dc/entity');
    expect((screen.getByLabelText('Our metadata (XML)') as HTMLInputElement).value).toBe('<md/>');
  });

  it('names what is missing and cannot be enabled before', async () => {
    await open(connection({ certificates: [cert({ state: 'active', notAfter: at(-0.5) })] }));
    for (const step of [/Approve the sign-in address/, /signing certificate that is valid now/, /ways of authenticating are accepted/]) {
      expect(screen.getByText(step)).toBeTruthy();
    }
    expect(button('Enable').disabled).toBe(true);
  });

  it('is not enabled while SAML is off', async () => {
    api.getSsoPreviews.mockResolvedValue({ saml: false, scim: true });
    await open(ready());
    await screen.findByText('SAML is switched off');
    expect(button('Enable').disabled).toBe(true);
  });

  it('enables with the revision on screen', async () => {
    await open(ready());
    expect(screen.queryByText(/Nobody can sign in/)).toBeNull();
    fireEvent.click(button('Enable'));
    await waitFor(() => expect(api.enableSamlConnection).toHaveBeenCalledWith('acme-saml', 7));
  });

  it('trusts the address and each certificate only after its own tick', async () => {
    await open(connection({ certificates: [cert(), cert({ fingerprintSha256: 'bb22' })] }), 'Trust');
    fireEvent.click(await screen.findByLabelText("This is the provider's sign-in address"));
    const second = within(screen.getByTestId('certificate-bb22'));
    const confirmSecond = second.getByRole('button', { name: 'Confirm certificate' }) as HTMLButtonElement;
    expect(confirmSecond.disabled).toBe(true);
    fireEvent.click(button('Approve address'));
    await waitFor(() => expect(api.approveSamlEndpoint).toHaveBeenCalledWith('acme-saml', 'https://idp.example/sso', 7));
    await settled();
    fireEvent.click(second.getByRole('checkbox'));
    await waitFor(() => expect(confirmSecond.disabled).toBe(false));
    fireEvent.click(confirmSecond);
    await waitFor(() => expect(api.confirmSamlCertificate).toHaveBeenCalledWith('acme-saml', 'bb22', 7));
    expect(api.confirmSamlCertificate).toHaveBeenCalledTimes(1);
  });

  it('re-reads after a refusal, and a tick does not carry over to what changed', async () => {
    await open(connection(), 'Trust');
    fireEvent.click(await screen.findByRole('checkbox', { name: /compared this fingerprint/ }));
    api.confirmSamlCertificate.mockRejectedValue(new Error('changed since you read it'));
    api.getSamlConnection.mockResolvedValue(connection({ trustRevision: 8 }));
    fireEvent.click(button('Confirm certificate'));
    expect(await screen.findByText('changed since you read it')).toBeTruthy();
    await waitFor(() => expect((screen.getByRole('checkbox', { name: /compared this fingerprint/ }) as HTMLInputElement).getAttribute('aria-checked')).toBe('false'));
    expect(button('Confirm certificate').disabled).toBe(true);
  });

  it('sets the accepted ways of authenticating, one per line', async () => {
    await open(ready(), 'Authentication');
    fireEvent.change(await screen.findByLabelText('Authentication context identifiers'), { target: { value: 'urn:mfa\n urn:key ' } });
    fireEvent.click(button('Save changes'));
    await waitFor(() => expect(api.setSamlAuthnContexts).toHaveBeenCalledWith('acme-saml', ['urn:mfa', 'urn:key'], 7));
  });

  it('links an account, and says so when there was no link to remove', async () => {
    await open(ready(), 'Accounts');
    const email = await screen.findByLabelText('Email of the DeviceChain account');
    fireEvent.change(email, { target: { value: 'ann@example.com' } });
    fireEvent.change(screen.getByLabelText('Identifier at the provider (NameID)'), { target: { value: 'n-1' } });
    fireEvent.click(button('Link account'));
    await waitFor(() => expect(api.linkIdentity).toHaveBeenCalledWith('ann@example.com', 'acme-saml', 'n-1'));
    await waitFor(() => expect((email as HTMLInputElement).value).toBe(''));
    fireEvent.change(email, { target: { value: 'bob@example.com' } });
    api.unlinkIdentity.mockResolvedValue(false);
    await waitFor(() => expect(button('Remove link').disabled).toBe(false));
    fireEvent.click(button('Remove link'));
    expect(await screen.findByText('bob@example.com is not linked on this connection.')).toBeTruthy();
  });

  it('shows in words why the last way in stays', async () => {
    api.disableSamlConnection.mockRejectedValue(new GraphQLRequestError('no', 200, [
      { message: 'no', extensions: { code: 'SSO_ENFORCED_TENANT_STRANDED', tenants: ['acme'] } },
    ]));
    await open(ready({ enabled: true }));
    fireEvent.click(button('Disable'));
    expect(await screen.findByText(/tenants that require single sign-on.*acme/)).toBeTruthy();
  });

  it('offers a directory once people can sign in', async () => {
    api.getSsoPreviews.mockResolvedValue({ saml: true, scim: true });
    for (const [c, off] of [[ready(), true], [connection({ enabled: true }), true], [ready({ enabled: true }), false]] as const) {
      await open(c, 'Directory (SCIM)');
      expect(((await screen.findByRole('button', { name: 'Create directory' })) as HTMLButtonElement).disabled).toBe(off);
      cleanup();
    }
  });

  it('writes nothing after a failed re-read until a Retry succeeds', async () => {
    await open(ready());
    api.enableSamlConnection.mockRejectedValue(new Error('connection lost'));
    api.getSamlConnection.mockRejectedValueOnce(new Error('down'));
    fireEvent.click(button('Enable'));
    const retry = await screen.findByRole('button', { name: 'Retry' });
    expect([button('Enable').disabled, button('Delete').disabled]).toEqual([true, true]);
    fireEvent.click(retry);
    await settled();
    expect(button('Enable').disabled).toBe(false);
  });

  it('while SAML is off, adds no trust and still takes access away', async () => {
    api.getSsoPreviews.mockResolvedValue({ saml: false, scim: true });
    await open(ready({ enabled: true, pendingSsoUrl: 'https://idp.example/new', certificates: [cert(), cert({ fingerprintSha256: 'bb22', state: 'active' })] }), 'Trust');
    expect(screen.getByText('SAML is switched off')).toBeTruthy();
    await screen.findByText('Signing certificates');
    for (const box of screen.getAllByRole('checkbox')) expect((box as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(screen.getByRole('textbox', { name: 'Provider metadata' }), { target: { value: '<md/>' } });
    for (const name of ['Approve address', 'Confirm certificate', 'Import metadata']) expect(button(name).disabled).toBe(true);
    fireEvent.click(button('Retire'));
    await waitFor(() => expect(api.retireSamlCertificate).toHaveBeenCalledWith('acme-saml', 'bb22'));
    await settled();
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Domains' }), { button: 0 });
    fireEvent.click(await screen.findByRole('button', { name: 'Remove domain example.com' }));
    await waitFor(() => expect(api.removeSamlDomain).toHaveBeenCalledWith('acme-saml', 'example.com'));
    await settled();
    expect(button('Add domain').disabled).toBe(true);
    fireEvent.click(button('Disable'));
    await waitFor(() => expect(api.disableSamlConnection).toHaveBeenCalledWith('acme-saml'));
    await settled();
    fireEvent.click(button('Delete'));
    await waitFor(() => expect(api.deleteSamlConnection).toHaveBeenCalledWith('acme-saml'));
  });
});
