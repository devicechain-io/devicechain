// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A certificate provisioning profile: one that names a trust anchor and so authenticates its
// devices by client certificate. It has NO secret, so everywhere the console reads the issued
// secret it must cope with null: nothing to reveal, no rotate action, no false "Rotate required"
// alarm. The derived-token rule (`pv-` plus the certificate CN) is stated where devices are
// earmarked. Only the transport is faked.

import { selectedLabel, selectOption } from '@/test/select';
import '@/i18n/config';
import { useState } from 'react';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  claims: { username: 'boss@oem.example', authorities: ['*'], scopeAnchors: [] as string[] },
  gql: vi.fn(),
  toast: vi.fn(),
  confirm: vi.fn(),
}));

vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => h.confirm }));
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => h.gql(...args) };
});

import { GraphQLRequestError } from '@devicechain/client';
import ProvisioningProfilesPage from './ProvisioningProfilesPage';
import ProvisioningProfileDetailPage from './ProvisioningProfileDetailPage';
import { ProvisioningProfilePicker } from './ProvisioningProfilePicker';

const CERT_PROFILE = {
  id: 'p-9',
  token: 'cert-fleet',
  name: 'Certificate fleet',
  description: null,
  provisionKey: 'cert-fleet',
  strategy: 'ALLOW_NEW',
  credentialType: 'X509_CERTIFICATE',
  enabled: true,
  expiresAt: null,
  maxDevices: null,
  provisionedDeviceCount: 0,
  // Always false for a certificate profile: there is no secret to have issued.
  secretIssued: false,
  x509RenewalEnabled: false,
  x509RenewalGraceSeconds: 0,
  x509RetireOnFirstUse: false,
  x509RenewalKeyChange: false,
  createdAt: '2026-10-01T00:00:00Z',
  updatedAt: '2026-10-01T00:00:00Z',
  deviceType: { id: 'dt-1', token: 'gateway', name: 'Gateway' },
  trustAnchor: { token: 'acme-ca', name: 'Acme device CA' },
};

const ANCHORS = [
  { id: 'ta-1', token: 'acme-ca', name: 'Acme device CA', enabled: true, notAfter: '2036-01-01T00:00:00Z' },
  { id: 'ta-2', token: 'old-ca', name: 'Withdrawn CA', enabled: false, notAfter: '2036-01-01T00:00:00Z' },
];

let profiles: unknown[] = [];
let keyChangeUnserved = false;
let sent: { op: string; variables: Record<string, unknown> }[] = [];

function install() {
  sent = [];
  h.gql.mockImplementation((service: string, doc: unknown, variables: Record<string, unknown>) => {
    if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
    const op = /(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1] ?? '';
    sent.push({ op, variables });
    switch (op) {
      case 'ProvisioningProfiles':
        return Promise.resolve({
          provisioningProfiles: {
            results: profiles,
            pagination: { pageStart: 1, pageEnd: profiles.length, totalRecords: profiles.length },
          },
        });
      case 'ProvisioningProfileByToken':
        return Promise.resolve({ provisioningProfilesByToken: profiles.length ? [profiles[0]] : [] });
      case 'ProvisioningProfileRenewalKeyChange':
        if (keyChangeUnserved) {
          const message = 'Cannot query field "x509RenewalKeyChange" on type "ProvisioningProfile".';
          return Promise.reject(new GraphQLRequestError(message, 200, [{ message }]));
        }
        return Promise.resolve({ provisioningProfilesByToken: profiles.slice(0, 1) });
      case 'DeviceTrustAnchors':
        return Promise.resolve({
          deviceTrustAnchors: { results: ANCHORS, pagination: { pageStart: 1, pageEnd: 2, totalRecords: 2 } },
        });
      case 'DeviceTypes':
        return Promise.resolve({
          deviceTypes: {
            results: [{ id: 'dt-1', token: 'gateway', name: 'Gateway' }],
            pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 },
          },
        });
      case 'EarmarkedDeviceCount':
        return Promise.resolve({ devices: { pagination: { totalRecords: 2 } } });
      case 'CreateProvisioningProfile':
        profiles = [CERT_PROFILE];
        // The server issues no secret for a certificate profile.
        return Promise.resolve({ createProvisioningProfile: { issuedSecret: null, profile: CERT_PROFILE } });
      case 'SetProvisioningProfileRenewal': {
        const stored = profiles[0] as typeof CERT_PROFILE;
        const input = variables.input as { enabled?: boolean; graceSeconds?: number; retireOnFirstUse?: boolean; allowKeyChange?: boolean };
        const updated = {
          ...stored,
          x509RenewalEnabled: input.enabled ?? stored.x509RenewalEnabled,
          x509RenewalGraceSeconds: input.graceSeconds ?? stored.x509RenewalGraceSeconds,
          x509RetireOnFirstUse: input.retireOnFirstUse ?? stored.x509RetireOnFirstUse,
          x509RenewalKeyChange: input.allowKeyChange ?? stored.x509RenewalKeyChange,
        };
        profiles = [updated];
        return Promise.resolve({ setProvisioningProfileRenewal: updated });
      }
      default:
        return Promise.resolve({});
    }
  });
}

beforeEach(() => {
  h.claims = { username: 'boss@oem.example', authorities: ['*'], scopeAnchors: [] };
  h.toast.mockReset();
  h.confirm.mockReset();
  profiles = [];
  keyChangeUnserved = false;
  install();
});
afterEach(cleanup);

describe('creating a certificate profile', () => {
  it('names the anchor, sends no secret fields, and opens no reveal dialog for the null secret', async () => {
    render(
      <MemoryRouter initialEntries={['/provisioning-profiles']}>
        <Routes>
          <Route path="/provisioning-profiles" element={<ProvisioningProfilesPage />} />
        </Routes>
      </MemoryRouter>,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'New provisioning profile' }));
    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'cert-fleet' } });
    fireEvent.click(screen.getByRole('radio', { name: 'Certificate' }));
    // No key to choose for a certificate profile.
    expect(screen.queryByLabelText('Provision key')).toBeNull();
    fireEvent.click(document.getElementById('pp-type') as HTMLButtonElement);
    fireEvent.click(await screen.findByText('Gateway'));
    fireEvent.click(document.getElementById('pp-anchor') as HTMLButtonElement);
    // Only an enabled anchor can be named.
    expect(await screen.findByText('Acme device CA')).toBeTruthy();
    expect(screen.queryByText('Withdrawn CA')).toBeNull();
    fireEvent.click(screen.getByText('Acme device CA'));

    const create = screen.getByRole('button', { name: 'Create provisioning profile' }) as HTMLButtonElement;
    await waitFor(() => expect(create.disabled).toBe(false));
    fireEvent.click(create);

    await waitFor(() => expect(sent.some((s) => s.op === 'CreateProvisioningProfile')).toBe(true));
    const request = sent.find((s) => s.op === 'CreateProvisioningProfile')!.variables.request as Record<string, unknown>;
    expect(request).toMatchObject({
      token: 'cert-fleet',
      trustAnchorToken: 'acme-ca',
      credentialType: 'X509_CERTIFICATE',
      deviceTypeToken: 'gateway',
    });
    // The new profile is on the list, badged as a certificate profile and NOT as needing a rotate.
    expect(await screen.findByText('Certificate fleet')).toBeTruthy();
    expect(screen.queryByText('Rotate required')).toBeNull();
    expect(document.querySelector('[data-shot="provisioning-secret"]')).toBeNull();
    expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('cert-fleet'));
  });

  it('keeps Create off until an anchor is chosen', async () => {
    render(
      <MemoryRouter>
        <ProvisioningProfilesPage />
      </MemoryRouter>,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'New provisioning profile' }));
    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'cert-fleet' } });
    fireEvent.click(screen.getByRole('radio', { name: 'Certificate' }));
    fireEvent.click(document.getElementById('pp-type') as HTMLButtonElement);
    fireEvent.click(await screen.findByText('Gateway'));
    const create = screen.getByRole('button', { name: 'Create provisioning profile' }) as HTMLButtonElement;
    expect(create.disabled).toBe(true);
  });
});

describe('a certificate profile on screen', () => {
  const renewalEnabled = 'Allow in-place certificate renewal';
  const retirement = 'Retire the old certificate when the replacement first connects successfully.';
  const keyChangeLabel = "Allow a renewal to change the device's key (Preview)";
  const graceLabel = 'Grace period';
  const unitLabel = 'Unit for the grace period';
  const renewalWrites = () => sent.filter(({ op }) => op === 'SetProvisioningProfileRenewal');
  const renewalSave = () => screen.getByRole<HTMLButtonElement>('button', { name: 'Save renewal settings' });

  const renderDetail = () =>
    render(
      <MemoryRouter initialEntries={['/provisioning-profiles/cert-fleet']}>
        <Routes>
          <Route path="/provisioning-profiles/:token" element={<ProvisioningProfileDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

  beforeEach(() => {
    profiles = [CERT_PROFILE];
  });

  it('shows the stored defaults and the limit on grace', async () => {
    renderDetail();
    expect(await screen.findByRole('heading', { name: 'Certificate renewal' })).toBeTruthy();
    expect(screen.queryByText('Preview')).toBeNull();
    expect(screen.getByRole('checkbox', { name: renewalEnabled }).getAttribute('aria-checked')).toBe('false');
    expect(screen.getByRole<HTMLInputElement>('textbox', { name: graceLabel }).value).toBe('0');
    expect(selectedLabel(screen.getByRole('combobox', { name: unitLabel }))).toBe('Hours');
    expect(screen.getByRole('checkbox', { name: retirement }).getAttribute('aria-checked')).toBe('false');
    expect(screen.getByText(/The grace period never extends authentication/)).toBeTruthy();
    expect(renewalSave().disabled).toBe(true);
  });

  it('sends explicit false for changed toggles and adopts the saved policy', async () => {
    profiles = [{ ...CERT_PROFILE, x509RenewalEnabled: true, x509RetireOnFirstUse: true }];
    renderDetail();
    const enabled = await screen.findByRole('checkbox', { name: renewalEnabled });
    const retire = screen.getByRole('checkbox', { name: retirement });
    fireEvent.click(enabled);
    fireEvent.click(retire);
    fireEvent.click(renewalSave());
    await waitFor(() => expect(h.toast).toHaveBeenCalledWith('Certificate renewal settings saved'));
    expect(renewalWrites().map(({ variables }) => variables)).toEqual([
      { token: 'cert-fleet', input: { enabled: false, retireOnFirstUse: false } },
    ]);
    expect(enabled.getAttribute('aria-checked')).toBe('false');
    expect(retire.getAttribute('aria-checked')).toBe('false');
    expect(renewalSave().disabled).toBe(true);
  });

  it('offers a key change, and not on a server without it', async () => {
    profiles = [CERT_PROFILE];
    const { unmount } = renderDetail();
    const box = await screen.findByRole('checkbox', { name: keyChangeLabel });
    fireEvent.click(box);
    fireEvent.click(renewalSave());
    await waitFor(() => expect(renewalWrites().map(({ variables }) => variables)).toEqual([
      { token: 'cert-fleet', input: { allowKeyChange: true } },
    ]));
    await waitFor(() => expect(renewalSave().disabled).toBe(true));
    expect(screen.getByRole('checkbox', { name: keyChangeLabel }).getAttribute('aria-checked')).toBe('true');
    unmount();

    keyChangeUnserved = true;
    renderDetail();
    await screen.findByRole('checkbox', { name: renewalEnabled });
    expect(screen.queryByRole('checkbox', { name: keyChangeLabel })).toBeNull();
  });

  it('sends explicit zero when clearing a configured grace period', async () => {
    profiles = [{ ...CERT_PROFILE, x509RenewalEnabled: true, x509RenewalGraceSeconds: 86_400 }];
    renderDetail();
    const grace = await screen.findByRole<HTMLInputElement>('textbox', { name: graceLabel });
    expect(grace.value).toBe('1');
    expect(selectedLabel(screen.getByRole('combobox', { name: unitLabel }))).toBe('Days');
    fireEvent.change(grace, { target: { value: '0' } });
    fireEvent.click(renewalSave());
    await waitFor(() => expect(renewalWrites().map(({ variables }) => variables)).toEqual([
      { token: 'cert-fleet', input: { graceSeconds: 0 } },
    ]));
    await waitFor(() => expect(h.toast).toHaveBeenCalledWith('Certificate renewal settings saved'));
    expect(grace.value).toBe('0');
  });

  it('omits untouched values and changes reverted before saving', async () => {
    profiles = [{ ...CERT_PROFILE, x509RenewalGraceSeconds: 86_400, x509RetireOnFirstUse: true }];
    renderDetail();
    const enabled = await screen.findByRole('checkbox', { name: renewalEnabled });
    const grace = screen.getByRole('textbox', { name: graceLabel });
    fireEvent.change(grace, { target: { value: '7' } });
    fireEvent.change(grace, { target: { value: '1' } });
    expect(renewalSave().disabled).toBe(true);
    fireEvent.click(enabled);
    fireEvent.click(renewalSave());
    await waitFor(() => expect(renewalWrites().map(({ variables }) => variables)).toEqual([
      { token: 'cert-fleet', input: { enabled: true } },
    ]));
  });

  it('stores the same seconds whether the grace period is typed in hours or days', async () => {
    profiles = [{ ...CERT_PROFILE, x509RenewalEnabled: true, x509RenewalGraceSeconds: 5_400 }];
    renderDetail();
    const grace = await screen.findByRole<HTMLInputElement>('textbox', { name: graceLabel });
    const unit = screen.getByRole('combobox', { name: unitLabel });
    expect(grace.value).toBe('1.5');
    expect(selectedLabel(unit)).toBe('Hours');
    fireEvent.change(grace, { target: { value: '36' } });
    fireEvent.click(renewalSave());
    await waitFor(() => expect(renewalWrites().map(({ variables }) => variables)).toEqual([
      { token: 'cert-fleet', input: { graceSeconds: 129_600 } },
    ]));
    // 129600 s is a whole number of days only at 1.5; switching the unit keeps the length of time.
    await selectOption(screen.getByRole('combobox', { name: unitLabel }), 'Days');
    expect(grace.value).toBe('1.5');
    fireEvent.change(grace, { target: { value: '2' } });
    expect(renewalSave().disabled).toBe(false);
    fireEvent.click(renewalSave());
    await waitFor(() => expect(renewalWrites().map(({ variables }) => variables)[1]).toEqual(
      { token: 'cert-fleet', input: { graceSeconds: 172_800 } },
    ));
  });

  it('blocks an empty grace period and values outside the server range', async () => {
    renderDetail();
    const grace = await screen.findByRole('textbox', { name: graceLabel });
    for (const value of ['', '-1', 'abc', '0.0001', '169']) {
      fireEvent.change(grace, { target: { value } });
      expect(grace.getAttribute('aria-invalid')).toBe('true');
      expect(renewalSave().disabled).toBe(true);
    }
    fireEvent.change(grace, { target: { value: '168' } });
    expect(renewalSave().disabled).toBe(false);
    expect(renewalWrites()).toHaveLength(0);
  });

  it('hides every renewal control on a secret profile', async () => {
    profiles = [{ ...CERT_PROFILE, credentialType: 'ACCESS_TOKEN', trustAnchor: null, secretIssued: true }];
    renderDetail();
    await screen.findByRole('button', { name: 'Rotate secret' });
    expect(screen.queryByRole('heading', { name: 'Certificate renewal' })).toBeNull();
    expect(screen.queryByRole('textbox', { name: graceLabel })).toBeNull();
  });

  it('shows the policy without editable controls to a member without device:write', async () => {
    h.claims.authorities = ['device:read'];
    renderDetail();
    const enabled = await screen.findByRole<HTMLButtonElement>('checkbox', { name: renewalEnabled });
    expect(enabled.disabled).toBe(true);
    expect(screen.getByRole<HTMLInputElement>('textbox', { name: graceLabel }).disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>('checkbox', { name: retirement }).disabled).toBe(true);
    expect(screen.queryByRole('button', { name: 'Save renewal settings' })).toBeNull();
    fireEvent.click(enabled);
    expect(enabled.getAttribute('aria-checked')).toBe('false');
    expect(renewalWrites()).toHaveLength(0);
  });

  it('offers no secret rotation and raises no Rotate required alarm', async () => {
    renderDetail();
    expect(await screen.findByText('Certificate fleet')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Rotate secret/ })).toBeNull();
    expect(screen.queryByText('Rotate required')).toBeNull();
    expect(screen.queryByText(/chosen before the platform generated secrets/)).toBeNull();
    expect(screen.getAllByText('Certificate').length).toBeGreaterThan(0);
  });

  it('links the trust anchor and states the derived-token rule', async () => {
    renderDetail();
    const link = await screen.findByRole('link', { name: 'Acme device CA' });
    expect(link.getAttribute('href')).toBe('/trust-anchors/acme-ca');
    expect(screen.getByText(/takes its token from its certificate: pv- followed by the common name/)).toBeTruthy();
  });

  it('shows the anchor picker instead of a provision key, and does not offer a withdrawn anchor', async () => {
    renderDetail();
    await screen.findByText('Certificate fleet');
    expect(screen.queryByLabelText('Provision key')).toBeNull();
    fireEvent.click(document.getElementById('pp-anchor') as HTMLButtonElement);
    // The disabled anchor is not offered as a new target.
    expect(screen.queryByText('Withdrawn CA')).toBeNull();
  });
});

describe('the earmark picker on the device form', () => {
  it('states the pv- derived-token rule when the chosen profile is a certificate profile', async () => {
    profiles = [CERT_PROFILE, { ...CERT_PROFILE, id: 'p-1', token: 'secret-fleet', name: 'Secret fleet', trustAnchor: null }];
    const Harness = () => {
      const [v, setV] = useState('cert-fleet');
      return <ProvisioningProfilePicker value={v} onChange={setV} deviceTypeToken="gateway" />;
    };
    render(<Harness />);
    expect(await screen.findByText(/derived from its certificate's common name as pv- followed by the CN/)).toBeTruthy();
  });

  it('keeps the ordinary help for a secret profile', async () => {
    profiles = [{ ...CERT_PROFILE, token: 'secret-fleet', trustAnchor: null }];
    render(<ProvisioningProfilePicker value="secret-fleet" onChange={() => {}} deviceTypeToken="gateway" />);
    expect(await screen.findByText(/Only this profile can adopt the device/)).toBeTruthy();
    expect(screen.queryByText(/pv-/)).toBeNull();
  });
});
