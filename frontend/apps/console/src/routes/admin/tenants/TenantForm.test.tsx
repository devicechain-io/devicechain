// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Exercise the real form and transport variables. Only changed keys belong in an
// edit, while create still has to account for every governance field.
import i18n from '@/i18n/config';
import { GraphQLRequestError } from '@devicechain/client';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock, IDENTITY } = vi.hoisted(() => ({
  gqlMock: vi.fn(),
  // header.payload.signature, payload {"sub":"operator-1"}
  IDENTITY: `e30.${btoa('{"sub":"operator-1"}')}.sig`,
}));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});

// The CREATE form renders a TokenField, which reads the entity token masks over
// whichever session is live and therefore needs the auth flags. An admin screen holds
// an identity session and — for the operator creating the instance's first tenant — no
// tenant session, so that is the pair given here.
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: false, isIdentityAuthenticated: true, identityToken: IDENTITY }),
}));

import { TenantForm } from './TenantForm';
import { listTenants } from '@/lib/api/admin';
import type { AdminTenant, AdminTenantUpdateRequest } from '@/lib/api/admin';

const TIER = { token: 'gold', name: 'Gold', color: '#d4af37' };

// Every override carries a DISTINCT non-null value. Distinct because a fixture that
// repeats a number lets "the value survived" be confused with "the form sent some other
// field's value"; non-null because a null override cannot demonstrate preservation at
// all — there is nothing to lose.
//
// Deliberately NOT cast with `as AdminTenant`. The old fixture was, which is the second
// half of how this stayed invisible: the cast let the object omit `shedPriority` while
// still typechecking, so the test data had the same hole as the code under test.
function tenant(overrides: Partial<AdminTenant> = {}): AdminTenant {
  return {
    id: 't-1',
    revision: 'r1',
    token: 'acme',
    name: 'Acme Corp',
    enabled: true,
    purgeState: 'active',
    purgeEpoch: null,
    ssoEnforced: false,
    mfaRequired: false,
    mfaRequiredByTier: false,
    tier: TIER,
    config: '{"region":"eu-west"}',
    ingestReadingsPerSecond: 500,
    ingestBurst: 1000,
    outboundCallsPerSecond: 250,
    outboundBurst: 750,
    aiExternalEnabled: true,
    aiInferenceRequestsPerMinute: 12,
    aiInferenceBurst: 30,
    provisioningRegistrationsPerSecond: 20,
    provisioningBurst: 500,
    heldCommandCeiling: 2500,
    shedPriority: 77,
    geoFencePositionCeiling: 640,
    geoFenceCeiling: 320,
    geoFencePositionBudget: 44000,
    effectiveSettings: [],
    effectiveScalarSettings: [],
    createdAt: '2026-08-01T00:00:00Z',
    updatedAt: '2026-08-01T00:00:00Z',
    ...overrides,
  };
}

// Only an explicit reassignment sends tierToken. Derive the remaining fields
// from the schema so adding a governance override requires a new expectation.
type UnchangedTierRequest = Record<Exclude<keyof AdminTenantUpdateRequest, 'tierToken' | 'expectedRevision'>, unknown>;
// Clearing a populated form should send every null and the explicit consent revoke.
const CLEARED = {
  name: null,
  config: null,
  ingestReadingsPerSecond: null,
  ingestBurst: null,
  outboundCallsPerSecond: null,
  outboundBurst: null,
  // Not an override but a recorded decision: an unchecked box means "not opted in",
  // which is false rather than absent.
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
} satisfies UnchangedTierRequest;

/** The mutation requests actually sent — the tier picker's query is not one. */
function requests(): Record<string, unknown>[] {
  return gqlMock.mock.calls
    .filter((call) => call[0] === 'user-management/admin')
    .map((call) => (call[2] as { request?: Record<string, unknown> } | undefined)?.request)
    .filter((r): r is Record<string, unknown> => r != null);
}

afterEach(cleanup);
beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  gqlMock.mockReset();
  gqlMock.mockImplementation(() =>
    Promise.resolve({
      // The tier picker. Save stays DISABLED until a tier is selected, so an empty
      // list here would leave every assertion below about a button that never fired.
      tenantTiers: [
        { id: 'tier-1', ...TIER, description: null, displayOrder: 1 },
        { id: 'tier-2', ...TIER, token: 'bronze', name: 'Bronze', description: null, displayOrder: 2 },
      ],
      updateTenant: tenant(),
      createTenant: {},
    }),
  );
});

/** Renders the real tabbed edit form (Effective tab supplied, as the detail page does). */
function renderEdit(entity: AdminTenant) {
  return render(<TenantForm tenant={entity} onDone={vi.fn()} effectiveSettingsPanel={<div />} />);
}

async function clickSave() {
  const index = requests().length;
  const save = await screen.findByRole('button', { name: 'Save changes' });
  await waitFor(() => expect((save as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(save);
  await waitFor(() => expect(requests()).toHaveLength(index + 1));
  return requests()[index];
}

/**
 * Asserts the request carries exactly the expected fields and nothing else.
 *
 * Both directions matter. Missing keys are the defect this file exists for; EXTRA keys
 * mean the form is sending something the schema does not declare, which
 * graphql-go now rejects at the server — better to fail here than to ship a request the
 * API refuses. `toStrictEqual` covers both, and also catches a key present with an
 * `undefined` value, which is the shape a half-applied fix would take.
 */
function expectRequest(request: Record<string, unknown>, want: Record<string, unknown>) {
  expect(request).toStrictEqual('token' in want ? want : { expectedRevision: 'r1', ...want });
}

describe('editing a tenant', () => {
  it('never promotes refreshed consent to a user edit while a rename is pending', async () => {
    const view = renderEdit(tenant({ aiExternalEnabled: false }));
    const name = await screen.findByLabelText('Name');
    fireEvent.change(name, { target: { value: 'B' } });
    let finish!: (result: { updateTenant: AdminTenant }) => void;
    gqlMock.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    await clickSave();
    view.rerender(<TenantForm tenant={tenant({ aiExternalEnabled: true })} onDone={vi.fn()} effectiveSettingsPanel={<div />} />);
    finish({ updateTenant: tenant({ name: 'B', aiExternalEnabled: false, revision: 'r3' }) });
    await waitFor(() => expect((screen.getByRole('button', { name: 'Save changes' }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.change(name, { target: { value: 'C' } });
    expect(await clickSave()).toStrictEqual({ name: 'C', expectedRevision: 'r3' });
  });

  // A rate holding text that is not a number is read as blank, which would clear the tenant's
  // override. The form is a validating one, so the browser refuses the submit until it is fixed.
  it('does not save while a setting holds text that is not a number', async () => {
    renderEdit(tenant());
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Settings' }));
    const held = await screen.findByLabelText('Held command ceiling');
    fireEvent.change(held, { target: { value: '-' } });
    const index = requests().length;
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    expect(requests()).toHaveLength(index);
    fireEvent.change(held, { target: { value: '2600' } });
    expect((await clickSave()).heldCommandCeiling).toBe(2600);
  });

  it('adopts a tightened ceiling after equivalent input and resets on token reuse', async () => {
    const view = renderEdit(tenant());
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Settings' }));
    fireEvent.change(await screen.findByLabelText('Held command ceiling'), { target: { value: '2500.0' } });
    const refresh = (row: AdminTenant) => view.rerender(<TenantForm tenant={row} onDone={vi.fn()} effectiveSettingsPanel={<div />} />);
    refresh(tenant({ heldCommandCeiling: 100 }));
    fireEvent.change(await screen.findByDisplayValue('100'), { target: { value: '80' } });
    refresh(tenant({ id: 'replacement', heldCommandCeiling: 50 }));
    expect(screen.getByDisplayValue('50')).toBeDefined();
  });

  it('keeps the draft and reports a tenant conflict', async () => {
    renderEdit(tenant());
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'Draft' } });
    gqlMock.mockRejectedValueOnce(new GraphQLRequestError('refused', 200, [{ message: 'changed', extensions: { code: 'CONFLICT' } }]));
    await clickSave();
    await screen.findByText('This tenant changed while you were editing. Review the latest settings and retry.');
    expect(screen.getByDisplayValue('Draft')).toBeDefined();
  });

  it('retries a failed reassignment and omits the saved assignment on a later rename', async () => {
    renderEdit(tenant());
    fireEvent.click(document.getElementById('t-tier')!);
    fireEvent.click(await screen.findByText('Bronze'));
    gqlMock.mockRejectedValueOnce(new Error('Save failed'));
    expectRequest(await clickSave(), { tierToken: 'bronze' });
    await screen.findByText('Save failed');
    gqlMock.mockResolvedValueOnce({ updateTenant: tenant({ tier: { ...TIER, token: 'bronze' } }) });
    expectRequest(await clickSave(), { tierToken: 'bronze' });
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Acme Industrial' } });
    expectRequest(await clickSave(), { name: 'Acme Industrial' });
  });

  it('omits untouched overrides and equivalent numbers on rename', async () => {
    renderEdit(tenant());
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: ' Acme Industrial ' } });
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Settings' }));
    fireEvent.change(await screen.findByLabelText('Held command ceiling'), { target: { value: '2500.0' } });
    expectRequest(await clickSave(), { name: 'Acme Industrial' });
  });

  it('omits untouched blanks and unchecked consent', async () => {
    renderEdit(tenant({ config: null, ingestBurst: null, aiExternalEnabled: null }));
    expectRequest(await clickSave(), {});
  });

  it('sends explicit clears and false when the operator clears all values', async () => {
    renderEdit(tenant());
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: ' ' } });
    fireEvent.change(document.getElementById('t-config')!, { target: { value: '' } });
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Settings' }));
    await screen.findByLabelText('Held command ceiling');
    for (const field of screen.getAllByRole('spinbutton')) {
      fireEvent.change(field, { target: { value: '' } });
    }
    fireEvent.click(screen.getByRole('checkbox'));
    expectRequest(await clickSave(), CLEARED);
  });

  it('adopts the returned tier and refreshed limits while preserving in-flight edits', async () => {
    const view = renderEdit(tenant());
    const name = await screen.findByLabelText('Name');
    fireEvent.change(name, { target: { value: 'Renamed' } });
    const moved = tenant({ name: 'Renamed', tier: { ...TIER, name: 'Bronze', token: 'bronze' } });
    let finish!: (result: { updateTenant: AdminTenant }) => void;
    const pending = new Promise<{ updateTenant: AdminTenant }>((resolve) => { finish = resolve; });
    gqlMock.mockReturnValueOnce(pending);
    expectRequest(await clickSave(), { name: 'Renamed' });
    fireEvent.change(name, { target: { value: 'Next' } });
    finish({ updateTenant: moved });
    await screen.findByText('Bronze');
    view.rerender(<TenantForm tenant={{ ...moved, ingestBurst: 200 }} onDone={vi.fn()} effectiveSettingsPanel={<div />} />);
    fireEvent.click(document.getElementById('t-tier')!);
    fireEvent.click(await screen.findByText('Gold'));
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Settings' }));
    await screen.findByDisplayValue('200');
    expectRequest(await clickSave(), { name: 'Next', tierToken: 'gold' });
  });

  // The backend resolves override -> TIER -> platform default, so a hint that says "inherit
  // the platform default" skips the middle level and misdescribes what blank does.
  it('says a blank rate or burst inherits the tier first, then the platform default', async () => {
    renderEdit(tenant());
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Settings' }));
    await screen.findByLabelText('Held command ceiling');
    const hints = screen.getAllByText(/Leave blank to inherit the tier's value, then the platform default\./);
    // ingest rate + burst, outbound rate + burst, self-registration rate + burst, AI rate + burst
    expect(hints).toHaveLength(8);
    expect(screen.queryByText(/inherit the platform default\.$/)).toBeNull();
  });

  it('sends the held-command ceiling the operator typed', async () => {
    renderEdit(tenant());
    // Radix activates a tab on mousedown, not click.
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Settings' }));
    fireEvent.change(await screen.findByLabelText('Held command ceiling'), { target: { value: '400' } });

    expect((await clickSave()).heldCommandCeiling).toBe(400);
  });

  // Shed priority had no input control at all, so it could not be authored from the
  // console even before the save destroyed it. Typing it is the other half of the fix.
  it('sends the shed priority the operator typed', async () => {
    renderEdit(tenant());
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Settings' }));
    fireEvent.change(await screen.findByLabelText('Shed priority'), { target: { value: '42' } });

    expect((await clickSave()).shedPriority).toBe(42);
  });

  // The three geofence caps, each typed into its own control and read back off the request.
  //
  // 🔑 THEY ARE EDITED ONE AT A TIME AND ASSERTED TOGETHER, which the two tests above do not
  // need to do and these do: three same-typed numeric inputs whose labels differ by one word
  // is the shape in which one control writes another's state, and a test that only checked
  // the field it typed would pass while the other two were quietly overwritten.
  it.each([
    ['Points per geofence', 'geoFencePositionCeiling', 900],
    ['Geofence count', 'geoFenceCeiling', 150],
    ['Geofence point budget', 'geoFencePositionBudget', 30000],
  ])('sends the %s the operator typed, and leaves the other caps alone', async (label, field, typed) => {
    renderEdit(tenant());
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Settings' }));
    fireEvent.change(await screen.findByLabelText(label as string), { target: { value: String(typed) } });

    expectRequest(await clickSave(), { [field as string]: typed });
  });
});

// The create half of the same form. It was untested, and it shares one payload object
// with the edit half — so a field dropped from `tenantValues` breaks both, while a field the
// create path alone forgets (token, tierToken) breaks only here.
//
// It is also the only mode that renders a TokenField, which is why the auth mock above
// exists: without it this whole describe throws rather than fails, and "throws on mount"
// is the kind of breakage that gets a test deleted rather than fixed.
describe('creating a tenant', () => {
  const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

  /** The generated id the form shows (its copy control carries it). */
  function shownId(): string {
    const control = screen.getByRole('button', { name: /^Copy .* to clipboard$/ });
    return control.getAttribute('aria-label')!.replace(/^Copy /, '').replace(/ to clipboard$/, '');
  }

  async function fillAndPick(name = 'NewCo') {
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: name } });
    // A tenant is never un-tiered, so save stays disabled until one is picked — the
    // client-side half of the required FK. Addressed by id: the trigger takes its accessible
    // name from the selected option, so a name-based query would query the state we establish.
    fireEvent.click(document.getElementById('t-tier')!);
    fireEvent.click(await screen.findByText('Gold'));
  }

  async function clickCreate() {
    const index = requests().length;
    const save = await screen.findByRole('button', { name: 'Create tenant' });
    await waitFor(() => expect((save as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(save);
    await waitFor(() => expect(requests()).toHaveLength(index + 1));
    return requests()[index];
  }

  /** Answers the registry read with these tenants and lets every other call fall through. */
  function registryHas(rows: AdminTenant[]) {
    const base = gqlMock.getMockImplementation()!;
    gqlMock.mockImplementation((...args: unknown[]) =>
      String(args[1]).includes('query Tenants') ? Promise.resolve({ tenants: rows }) : base(...args),
    );
  }

  const refusal = (code: string) =>
    new GraphQLRequestError('refused', 200, [{ message: code, extensions: { code } }]);

  it('sends every field of the create request, with a generated id nobody typed', async () => {
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await fillAndPick();
    expect(screen.queryByLabelText('ID')).toBeNull();
    const id = shownId();
    expect(id).toMatch(UUID);

    // Every governance key present and null (nothing was typed), plus the two the
    // create path owns. Asserted whole, so a key the form stops sending fails here.
    expectRequest(await clickCreate(), { ...CLEARED, tierToken: 'gold', name: 'NewCo', token: id });
  });

  it('reports a created tenant by its name, not its generated ID', async () => {
    const onDone = vi.fn();
    render(<MemoryRouter><TenantForm onDone={onDone} /></MemoryRouter>);
    await fillAndPick();
    await clickCreate();
    await waitFor(() => expect(onDone).toHaveBeenCalledWith(i18n.t('tenants:tenantCreatedToast', { name: 'NewCo' })));
  });

  it('keeps the same id across a reload', async () => {
    const first = render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await screen.findByLabelText('Name');
    const id = shownId();
    first.unmount();
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await screen.findByLabelText('Name');
    expect(shownId()).toBe(id);
  });

  it('uses different IDs in two tabs', () => {
    const first = render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    const firstId = shownId();
    first.unmount();
    // Model a new tab with empty session storage and the same shared local storage.
    window.sessionStorage.clear();
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    expect(shownId()).not.toBe(firstId);
  });

  it('restores the sent limit and AI consent on reload', async () => {
    const first = render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await fillAndPick();
    fireEvent.change(screen.getByLabelText('Held command ceiling'), { target: { value: '42' } });
    fireEvent.click(screen.getByRole('checkbox'));
    gqlMock.mockRejectedValueOnce(new Error('network down'));
    const sent = await clickCreate();
    await screen.findByText('network down');
    fireEvent.change(screen.getByLabelText('Held command ceiling'), { target: { value: '84' } });
    fireEvent.click(screen.getByRole('checkbox'));
    gqlMock.mockRejectedValueOnce(new Error('still offline'));
    await clickCreate();
    await screen.findByText('still offline');
    first.unmount();

    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    expect(screen.getByLabelText('Held command ceiling')).toHaveProperty('value', '42');
    expect(screen.getByRole('checkbox').getAttribute('aria-checked')).toBe('true');
    expect(await clickCreate()).toEqual(sent);
  });

  it('resends the same request when the answer was lost, so one tenant exists', async () => {
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    gqlMock.mockRejectedValueOnce(new Error('network down'));
    const first = await clickCreate();
    await screen.findByText('network down');
    expect(shownId()).toBe(id);
    const second = await clickCreate();
    expect(first.token).toBe(id);
    expect(second.token).toBe(id);
  });

  it('shows success when a conflict on the id is our own earlier request', async () => {
    const onDone = vi.fn();
    render(<MemoryRouter><TenantForm onDone={onDone} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    registryHas([tenant({ ...CLEARED, token: id, name: 'NewCo' })]);
    gqlMock.mockRejectedValueOnce(refusal('CONFLICT'));
    await clickCreate();
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(window.sessionStorage.length).toBe(0);
  });

  it('links to the tenant created before a lost answer and never offers a second ID after an edit', async () => {
    const onDone = vi.fn();
    render(<MemoryRouter><TenantForm onDone={onDone} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    gqlMock.mockRejectedValueOnce(new Error('network down'));
    await clickCreate();
    await screen.findByText('network down');

    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'EditedCo' } });
    registryHas([tenant({ ...CLEARED, token: id, name: 'NewCo' })]);
    gqlMock.mockRejectedValueOnce(refusal('CONFLICT'));
    expect(await clickCreate()).toMatchObject({ token: id, name: 'EditedCo' });
    await screen.findByText('NewCo was already created with the settings first submitted. Open it to make your changes.');
    expect(screen.getByRole('link', { name: 'Open tenant' }).getAttribute('href')).toBe(`/admin/tenants/${id}`);
    expect(screen.queryByRole('button', { name: 'Start a new attempt' })).toBeNull();
    expect((screen.getByRole('button', { name: 'Create tenant' }) as HTMLButtonElement).disabled).toBe(true);
    expect(shownId()).toBe(id);
    expect(onDone).not.toHaveBeenCalled();
  });

  it('judges a conflict against the corrected request after the server refused the first one', async () => {
    const onDone = vi.fn();
    render(<MemoryRouter><TenantForm onDone={onDone} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    gqlMock.mockRejectedValueOnce(refusal('VALIDATION_FAILED'));
    await clickCreate();
    await screen.findByText('refused');

    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'FixedCo' } });
    gqlMock.mockRejectedValueOnce(new Error('network down'));
    await clickCreate();
    await screen.findByText('network down');

    registryHas([tenant({ ...CLEARED, token: id, name: 'FixedCo' })]);
    gqlMock.mockRejectedValueOnce(refusal('CONFLICT'));
    await clickCreate();
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole('button', { name: 'Start a new attempt' })).toBeNull();
    expect(window.sessionStorage.length).toBe(0);
  });

  it.each([
    ['a differing limit', { heldCommandCeiling: 42 }],
    ['a tenant being deleted', { purgeState: 'purging' }],
  ])('does not claim success for %s', async (_case, difference) => {
    const onDone = vi.fn();
    render(<MemoryRouter><TenantForm onDone={onDone} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    registryHas([tenant({ ...CLEARED, token: id, name: 'NewCo', ...difference })]);
    gqlMock.mockRejectedValueOnce(refusal('CONFLICT'));
    await clickCreate();
    await screen.findByRole('button', { name: 'Start a new attempt' });
    expect(onDone).not.toHaveBeenCalled();
  });

  it('reports a conflict that is not ours with the id, and replaces nothing', async () => {
    const onDone = vi.fn();
    render(<MemoryRouter><TenantForm onDone={onDone} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    registryHas([tenant({ token: id, name: 'Somebody Else', tier: TIER })]);
    gqlMock.mockRejectedValueOnce(refusal('CONFLICT'));
    await clickCreate();
    await screen.findByText(`The ID ${id} is already used by a different tenant, so this one was not created. Nothing was replaced.`);
    expect(onDone).not.toHaveBeenCalled();
    expect(shownId()).toBe(id);
    // Resending would be refused again, so Create waits and a new attempt is the operator's choice.
    expect(((await screen.findByRole('button', { name: 'Create tenant' })) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'Start a new attempt' }));
    await waitFor(() => expect(shownId()).not.toBe(id));
    expect(shownId()).toMatch(UUID);
  });

  it('keeps resending the same id when the lookup after a conflict failed', async () => {
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    const base = gqlMock.getMockImplementation()!;
    gqlMock.mockImplementation((...args: unknown[]) =>
      String(args[1]).includes('query Tenants') ? Promise.reject(new Error('registry down')) : base(...args),
    );
    gqlMock.mockRejectedValueOnce(refusal('CONFLICT'));
    await clickCreate();
    await screen.findByText(/could not confirm whose it is/);
    expect(screen.queryByRole('button', { name: 'Start a new attempt' })).toBeNull();
    expect(((await screen.findByRole('button', { name: 'Create tenant' })) as HTMLButtonElement).disabled).toBe(false);
    expect(shownId()).toBe(id);
  });

  it('offers a new attempt, with a new id, when the id belonged to a deleted tenant', async () => {
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await fillAndPick();
    const id = shownId();
    gqlMock.mockRejectedValueOnce(refusal('TENANT_DELETED'));
    await clickCreate();
    await screen.findByText(/cannot be used again/);
    expect(((await screen.findByRole('button', { name: 'Create tenant' })) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'Start a new attempt' }));
    await waitFor(() => expect(shownId()).not.toBe(id));
    expect(shownId()).toMatch(UUID);
  });

  it('warns about an active namesake and ignores a namesake being deleted', async () => {
    registryHas([tenant({ name: 'NewCo' }), tenant({ name: 'DeletingCo', purgeState: 'purging' })]);
    render(<MemoryRouter><TenantForm onDone={vi.fn()} /></MemoryRouter>);
    await fillAndPick('  NewCo ');
    await screen.findByText(/A tenant with this name already exists/);
    const save = await screen.findByRole('button', { name: 'Create tenant' });
    expect((save as HTMLButtonElement).disabled).toBe(false);
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'DeletingCo' } });
    expect(screen.queryByText(/A tenant with this name already exists/)).toBeNull();
  });
});

// The detail query must seed every field the editor can change.
describe('the query that feeds the form', () => {
  it('reads back every field the update request will replace', async () => {
    await listTenants();

    const document = String(gqlMock.mock.calls[0][1]);

    // 🔴 Match whole LINES at the top level of the tenant selection, not the field name
    // anywhere in the document. Two things would otherwise produce false passes, and the
    // second one bit:
    //
    //   1. `#` comments — harmless as it happens, because codegen prints the document
    //      and strips them (verified in the generated TenantsDocument). Worth stating,
    //      since this query's own comment names shedPriority and heldCommandCeiling in
    //      prose and a future codegen that preserved comments would silently gut this.
    //   2. NESTED selections — live. `name` appears inside `tier { token name color }`,
    //      so a substring match reported `name` as selected even with the top-level
    //      `name` deleted. The check passed for a field it was not looking at.
    //
    // Top-level fields are indented exactly four spaces by the printer; `tier`'s children
    // get six. Anchoring on that is what makes this measure the selection it names.
    //
    // Every field but `revision` comes through the AdminTenantListFields fragment, so the
    // fallback for an older user-management reads the same shape. The printer appends the
    // fragment after the query with ITS top-level fields at two spaces (children at four),
    // so each part is read at its own top level with the same exact anchoring.
    const [query, fragment = ''] = document.split(/^\s*fragment AdminTenantListFields\b/m);
    expect(query).toMatch(/^ {4}\.\.\.AdminTenantListFields$/m);
    const selected = new Set([
      ...[...query.matchAll(/^ {4}(\w+)/gm)].map((m) => m[1]),
      ...[...fragment.matchAll(/^ {2}(\w+)/gm)].map((m) => m[1]),
    ]);
    // tierToken is written as `tier { token }` — an object selection rather than a scalar
    // named for the request field, and the one field whose read-back shape differs from
    // its write-back shape.
    expect(selected.has('tier')).toBe(true);
    expect(selected.has('revision')).toBe(true);
    for (const field of Object.keys(CLEARED)) {
      expect({ field, selected: selected.has(field) }).toStrictEqual({ field, selected: true });
    }
  });
});
