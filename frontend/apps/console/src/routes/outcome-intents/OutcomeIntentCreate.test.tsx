// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';

const h = vi.hoisted(() => ({ gql: vi.fn(), authorities: [] as string[], superuser: false }));
vi.mock('@devicechain/client', async importOriginal => ({ ...await importOriginal<typeof import('@devicechain/client')>(), gql: h.gql }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({
  claims: { typ: 'access', tenant: 'acme', username: 'ann@example.com', authorities: h.authorities, scopeAnchors: [], actingAsSuperuser: h.superuser },
  identityToken: 'session', logout: vi.fn(), stepUp: vi.fn(),
}) }));
import { DECLARATION, publication, SPEC } from './fixtures';
import OutcomeIntentCreatePage from './OutcomeIntentCreatePage';

type Variables = Record<string, unknown>;
let answers: Record<string, (variables: Variables) => unknown>;
const refuse = (message: string, code?: string) => () => { throw new GraphQLRequestError(message, 200, [{ message, ...code && { extensions: { code } } }]); };
const sent = (operation: string) => h.gql.mock.calls.filter(([, document]) => String(document).includes(operation)).map(call => call[2] as Variables);
// The empty document that asks whether the Preview is on is not a check of anything.
const checks = () => sent('query CheckOutcomeIntent').filter(({ spec }) => spec !== '{}');
const deviceWith = (outcome: string | null) => () => ({ devicesByToken: [{ token: 'ahu-201', deviceType: { profile: { token: 'air-handler', name: 'Air handler', activeProfileVersion: { version: 3, outcome } } } }] });
const answer = (change: object = {}) => ({ canonicalSpec: SPEC, specDigest: 'sha256:rule', nextVersion: 4, targetDigest: 'sha256:checked', profileVersion: 'air-handler@3',
  trialAllowed: true, actingAvailable: false, reasons: ['PROFILE_NOT_APPROVED'], ...change });
let checked: (variables: Variables) => unknown;

beforeEach(() => {
  vi.resetAllMocks(); h.authorities = ['intent:read', 'intent:write', 'device:read']; h.superuser = false;
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  checked = () => ({ checkOutcomeIntent: answer() });
  answers = {
    'query CheckOutcomeIntent': variables => variables.spec === '{}' ? refuse('invalid spec', 'INVALID_SPEC')() : checked(variables),
    'query OutcomeIntents': () => ({ outcomeIntents: { rows: [publication()], nextCursor: null } }),
    'query OutcomeDevice': deviceWith(DECLARATION),
    'query DeviceGroupTargets': () => ({ entityGroups: { pagination: { totalRecords: 3 }, results: [
      { token: 'room-201-unit', name: 'Room 201 unit', membershipMode: 'dynamic', activeVersion: 2 },
      { token: 'all-units', name: null, membershipMode: 'dynamic', activeVersion: 1 },
      { token: 'by-hand', name: null, membershipMode: 'static', activeVersion: null },
    ] } }),
    'query OutcomeGroupMembers': () => ({ entityGroupsByToken: [
      { token: 'room-201-unit', members: { results: [{ token: 'ahu-201' }] } }, { token: 'all-units', members: { results: [{ token: 'ahu-201' }, { token: 'ahu-202' }] } },
    ] }),
    'mutation PublishOutcomeIntent': () => ({ publishOutcomeIntent: { version: 4 } }),
  };
  h.gql.mockImplementation(async (_area: string, document: unknown, variables: Variables) => {
    const match = Object.keys(answers).find(key => String(document).includes(key));
    if (!match) throw new Error(`unanswered operation: ${String(document).slice(0, 80)}`);
    return answers[match](variables);
  });
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

function Where() { const { pathname, search } = useLocation(); return <output>{pathname + search}</output>; }
const show = (path = '/outcome-intents/new?from=room-201-comfort') => render(<MemoryRouter initialEntries={[path]}><ConfirmProvider><Routes>
  <Route path="outcome-intents/new" element={<OutcomeIntentCreatePage />} /><Route path="*" element={<Where />} />
</Routes></ConfirmProvider></MemoryRouter>);
const button = (name: string) => screen.findByRole<HTMLButtonElement>('button', { name });
const check = async () => { await waitFor(async () => expect((await button('Check')).disabled).toBe(false)); fireEvent.click(await button('Check')); };
const publish = async () => {
  fireEvent.click(await button('Publish and start the trial'));
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish and start the trial' }));
};

describe('creating an outcome intent', () => {
  it('checks the chosen device and range beside the declaration exactly as published', async () => {
    show(); await check();
    await screen.findByText(/This can be published as version 4/);
    expect(checks()).toHaveLength(1);
    expect(checks()[0].token).toBe('room-201-comfort');
    expect(checks()[0].spec).toBe(`{"groupToken":"room-201-unit","groupVersion":2,"deviceToken":"ahu-201","low":205,"high":225,${DECLARATION.slice(1)}`);
    // A trial is possible, starting is not: both are said.
    screen.getByText(/Starting is not available yet, for any equipment/); screen.getByText('PROFILE_NOT_APPROVED');
    screen.getByText(/For slow comfort adjustments only/);
  });

  it('publishes exactly what was checked: its document, version and digest', async () => {
    checked = () => ({ checkOutcomeIntent: answer({ canonicalSpec: '{"canonical":"as checked"}' }) });
    show(); await check(); await publish();
    await screen.findByText('/outcome-intents/room-201-comfort?version=4');
    expect(sent('mutation PublishOutcomeIntent')).toEqual([{ token: 'room-201-comfort', spec: '{"canonical":"as checked"}', expectedVersion: 4, targetDigest: 'sha256:checked' }]);
    expect(checks()).toHaveLength(1);
  });

  it('takes the check back after any edit', async () => {
    show(); await check();
    await button('Publish and start the trial');
    fireEvent.change(screen.getByLabelText('Keep it at or below (°C)'), { target: { value: '23' } });
    expect(screen.queryByRole('button', { name: 'Publish and start the trial' })).toBeNull();
    expect(screen.queryByText(/This can be published/)).toBeNull();
  });

  it('takes the check back while a bound is not a number, and does not bring it back afterwards', async () => {
    show(); await check();
    await button('Publish and start the trial');
    const low = screen.getByLabelText('Keep it at or above (°C)');
    fireEvent.change(low, { target: { value: '-' } });
    expect(screen.queryByRole('button', { name: 'Publish and start the trial' })).toBeNull();
    expect(screen.queryByText(/This can be published/)).toBeNull();
    fireEvent.change(low, { target: { value: '20.5' } });
    expect(screen.queryByRole('button', { name: 'Publish and start the trial' })).toBeNull();
    await waitFor(async () => expect((await button('Check')).disabled).toBe(false));
  });

  it('does not promise that the version it replaces stops at once', async () => {
    show(); await check();
    await screen.findByText(/ends only when the device service confirms the stop/);
    fireEvent.click(await button('Publish and start the trial'));
    expect((await screen.findByRole('dialog')).textContent).toContain('ends only when the device service confirms the stop');
  });

  it('does not offer to publish what was refused, and says why', async () => {
    checked = () => ({ checkOutcomeIntent: answer({ trialAllowed: false, targetDigest: '', reasons: ['BASELINE_CHANGED'] }) });
    show(); await check();
    await screen.findByText('This cannot be published.');
    screen.getByText(/needs a current configuration/);
    expect(screen.queryByRole('button', { name: 'Publish and start the trial' })).toBeNull();
  });

  it('asks for a new check after a refused publication', async () => {
    answers['mutation PublishOutcomeIntent'] = refuse('moved', 'TARGET_REJECTED');
    show(); await check(); await publish();
    await screen.findByText(/Nothing is confirmed as published/);
    expect(screen.queryByRole('button', { name: 'Publish and start the trial' })).toBeNull();
    expect((await button('Check')).disabled).toBe(false);
  });

  it.each([['20.55', /Use steps of 0.1 °C/], ['60', /outside the readings accepted/], ['23', /lower end must not be above/]])('refuses %s as the lower end', async (value, words) => {
    show();
    fireEvent.change(await screen.findByLabelText('Keep it at or above (°C)'), { target: { value } });
    await screen.findByText(words);
    expect((await button('Check')).disabled).toBe(true);
  });

  it('says so when the profile declares no limits', async () => {
    answers['query OutcomeDevice'] = deviceWith(null);
    show();
    await screen.findByText(/declares no limits for outcome intents/);
    expect(screen.getByRole('link', { name: 'Open the device profile' }).getAttribute('href')).toBe('/device-profiles/air-handler');
    expect((await button('Check')).disabled).toBe(true);
  });

  it('says so when no group holds only this device', async () => {
    answers['query OutcomeGroupMembers'] = () => ({ entityGroupsByToken: [{ token: 'all-units', members: { results: [{ token: 'ahu-201' }, { token: 'ahu-202' }] } }] });
    show();
    await screen.findByText(/No published device group holds only this device/);
    expect((await button('Check')).disabled).toBe(true);
  });

  it('starts empty without a device, and reads nothing for one', async () => {
    show('/outcome-intents/new');
    expect((await button('Check')).disabled).toBe(true);
    expect(sent('query OutcomeDevice')).toHaveLength(0);
  });

  it('explains itself while the previous release answers', async () => {
    answers['query CheckOutcomeIntent'] = refuse('Cannot query field "checkOutcomeIntent" on type "Query".');
    show('/outcome-intents/new');
    await screen.findByText(/after the upgrade/);
    expect(screen.queryByRole('button', { name: 'Check' })).toBeNull();
    screen.getByRole('link', { name: 'Back to the list' });
  });

  it('keeps the form where it is not known whether the Preview is on', async () => {
    answers['query CheckOutcomeIntent'] = refuse('the observation seam query is not served');
    show();
    await screen.findByText(/It is not known whether this instance takes outcome intents/);
    await check();
    await screen.findByText(/The service did not take this/);
    expect(screen.queryByText(/are switched off on this instance/)).toBeNull();
  });

  it('explains to a superuser why creating is not offered, and asks for nothing', async () => {
    h.superuser = true;
    show();
    await screen.findByText(/takes the personal session of a member/);
    expect(h.gql).not.toHaveBeenCalled();
  });
});
